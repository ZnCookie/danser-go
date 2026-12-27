package realm

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func bitsInnerNode32(elems []uint64) []byte {
	buf := &bytes.Buffer{}
	buf.Write(makeHeader(true, wtypeBits, 32, uint32(len(elems))))
	for _, v := range elems {
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], uint32(v))
		buf.Write(b[:])
	}
	return buf.Bytes()
}

func makeHeader(inner bool, wtype uint8, width uint8, size uint32) []byte {
	var widthEnc uint8
	for enc := uint8(0); enc <= 7; enc++ {
		w := uint8(0)
		if enc > 0 {
			w = 1 << (enc - 1)
		}
		if w == width {
			widthEnc = enc
			break
		}
	}
	flags := (wtype&3)<<3 | (widthEnc & 7)
	if inner {
		flags |= 0x80
	}
	return []byte{
		'A', 'A', 'A', 'A', flags,
		byte(size >> 16), byte(size >> 8), byte(size),
	}
}

// bptreeCompactMeta is the compact-form BPlusTreeInner elem[0]: a tagged
// elems_per_child value (odd), never a child ref. 2001 == (1000<<1)|1 mirrors the
// real v24 large skin Files root (0x7d1); the old traversal treated it as child 0x7d1.
const bptreeCompactMeta uint64 = 2001

func bitsNode(width uint8, elems []uint64) []byte {
	buf := &bytes.Buffer{}
	buf.Write(makeHeader(false, wtypeBits, width, uint32(len(elems))))
	var cur uint64
	curBits := uint8(0)
	for _, v := range elems {
		cur |= (v & ((uint64(1) << width) - 1)) << curBits
		curBits += width
		for curBits >= 8 {
			buf.WriteByte(byte(cur))
			cur >>= 8
			curBits -= 8
		}
	}
	if curBits > 0 {
		buf.WriteByte(byte(cur))
	}
	return buf.Bytes()
}

func multiplyNode(width uint8, slots [][]byte) []byte {
	buf := &bytes.Buffer{}
	buf.Write(makeHeader(false, wtypeMultiply, width, uint32(len(slots))))
	for _, s := range slots {
		padded := make([]byte, width)
		copy(padded, s)
		buf.Write(padded)
	}
	return buf.Bytes()
}

func ignoreNode(payload []byte) []byte {
	buf := &bytes.Buffer{}
	buf.Write(makeHeader(false, wtypeIgnore, 0, uint32(len(payload))))
	buf.Write(payload)
	return buf.Bytes()
}

// fixedBytesNode builds a wtypeMultiply/width=1 leaf carrying an
// ArrayFixedBytes payload (realm-core ArrayFixedBytes<UUID,16> / ArrayUUIDNull).
func fixedBytesNode(payload []byte) []byte {
	buf := &bytes.Buffer{}
	buf.Write(makeHeader(false, wtypeMultiply, 1, uint32(len(payload))))
	buf.Write(payload)
	return buf.Bytes()
}

// uuidBlockPayload packs 16-byte UUID values into ArrayFixedBytes blocks of up
// to 8 elements. Each block is a null-bitmap byte followed by the fixed slots;
// nullAt may be nil, and a null slot still occupies its 16 data bytes.
func uuidBlockPayload(uuids [][]byte, nullAt func(int) bool) []byte {
	var buf bytes.Buffer
	n := len(uuids)
	for start := 0; start < n; start += 8 {
		end := start + 8
		if end > n {
			end = n
		}
		var bitmap byte
		for i := start; i < end; i++ {
			if nullAt != nil && nullAt(i) {
				bitmap |= 1 << uint(i-start)
			}
		}
		buf.WriteByte(bitmap)
		for i := start; i < end; i++ {
			if nullAt != nil && nullAt(i) {
				buf.Write(make([]byte, 16))
			} else {
				buf.Write(uuids[i])
			}
		}
	}
	return buf.Bytes()
}

func shortSlot(width int, s string) []byte {
	slot := make([]byte, width)
	copy(slot, s)
	slot[width-1] = byte(width - 1 - len(s))
	return slot
}

func appendAt(buf *bytes.Buffer, nodes ...[]byte) uint64 {
	for buf.Len()%8 != 0 {
		buf.WriteByte(0)
	}
	off := uint64(buf.Len())
	for _, n := range nodes {
		for buf.Len()%8 != 0 {
			buf.WriteByte(0)
		}
		buf.Write(n)
	}
	return off
}

// buildFixture constructs a minimal v24 file with one table "class_Test" and
// a linked table "class_Target" (2 rows).
type fixture struct {
	data      []byte
	groupRef  uint64
	tableRef  uint64
	targetRef uint64
}

func buildFixture() fixture {
	buf := &bytes.Buffer{}
	buf.Write(make([]byte, fileHeaderSize)) // placeholder for file header

	// Target table: 1 column "Value" (Int, non-nullable), 2 rows.
	targetTypes := appendAt(buf, bitsNode(8, []uint64{uint64(TypeInt)}))
	targetNames := appendAt(buf, multiplyNode(32, [][]byte{shortSlot(32, "Value")}))
	targetAttrs := appendAt(buf, bitsNode(8, []uint64{0}))
	targetKeys := appendAt(buf, bitsNode(32, []uint64{uint64(decodeColKeyVal(0, TypeInt, 0))}))
	targetSpec := appendAt(buf, bitsNode(16, []uint64{targetTypes, targetNames, targetAttrs, 0, 0, targetKeys}))
	targetData := appendAt(buf, bitsNode(16, []uint64{42, 99}))
	targetCluster := appendAt(buf, bitsNode(32, []uint64{5, targetData})) // 2 rows tagged
	targetTop := appendAt(buf, bitsNode(16, []uint64{targetSpec, 0, targetCluster, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}))

	// Test table columns:
	// 0: Count (Int, nullable)     -> leaf 0
	// 1: Flag (Bool, non-nullable) -> leaf 1
	// 2: Name (String nullable, compact) -> leaf 2
	// 3: When (Timestamp nullable) -> leaf 3
	// 4: Target (Link nullable)    -> leaf 4
	// 5: Refs (LinkList)           -> leaf 5
	// 6: Inline (String inline)    -> leaf 6
	blob := []byte("alpha\x00beta\x00\x00") // alpha (0..5), beta (6..10), empty (11)
	compactOffsets := appendAt(buf, bitsNode(16, []uint64{6, 11, 12}))
	compactBlob := appendAt(buf, ignoreNode(blob))
	compactNulls := appendAt(buf, bitsNode(1, []uint64{0, 1, 0}))
	compactRef := appendAt(buf, bitsNode(32, []uint64{compactOffsets, compactBlob, compactNulls}))

	secSentinel := uint64(0x7fffffff)
	secData := appendAt(buf, bitsNode(32, []uint64{secSentinel, secSentinel, 1700000000, 1700000123}))
	nsecData := appendAt(buf, bitsNode(32, []uint64{0, 500000000, 0}))
	tsRef := appendAt(buf, bitsNode(32, []uint64{secData, nsecData}))

	linkRef := appendAt(buf, bitsNode(16, []uint64{0, 1, 2})) // null, row 0, row 1 (ArrayKey adj=1)

	listRow0 := appendAt(buf, bitsNode(8, []uint64{0, 1}))
	listRow1 := appendAt(buf, bitsNode(8, []uint64{1}))
	listRow2 := appendAt(buf, bitsNode(8, []uint64{1}))
	listRef := appendAt(buf, bitsNode(32, []uint64{listRow0, listRow1, listRow2}))

	intNullSentinel := uint64(0xfffffffb)
	countRef := appendAt(buf, bitsNode(32, []uint64{intNullSentinel, 7, intNullSentinel, -3 & 0xffffffff}))
	flagRef := appendAt(buf, bitsNode(1, []uint64{1, 0, 1}))
	inlineRef := appendAt(buf, multiplyNode(16, [][]byte{shortSlot(16, "ab"), shortSlot(16, "xyz"), shortSlot(16, "")}))

	cluster := appendAt(buf, bitsNode(32, []uint64{
		7, // 3 rows tagged
		countRef, flagRef, compactRef, tsRef, linkRef, listRef, inlineRef,
	}))

	typRef := appendAt(buf, bitsNode(8, []uint64{
		uint64(TypeInt), uint64(TypeBool), uint64(TypeString),
		uint64(TypeTimestamp), uint64(TypeLink), uint64(TypeLink), uint64(TypeString),
	}))
	nameSlots := make([][]byte, 0, 7)
	for _, n := range []string{"Count", "Flag", "Name", "When", "Target", "Refs", "Inline"} {
		nameSlots = append(nameSlots, shortSlot(32, n))
	}
	nameRef := appendAt(buf, multiplyNode(32, nameSlots))
	attrRef := appendAt(buf, bitsNode(8, []uint64{
		uint64(AttrNullable), 0, uint64(AttrNullable),
		uint64(AttrNullable), uint64(AttrNullable), uint64(AttrList), uint64(AttrNullable),
	}))
	keyRef := appendAt(buf, bitsNode(32, []uint64{
		decodeColKeyVal(0, TypeInt, AttrNullable),
		decodeColKeyVal(1, TypeBool, 0),
		decodeColKeyVal(2, TypeString, AttrNullable),
		decodeColKeyVal(3, TypeTimestamp, AttrNullable),
		decodeColKeyVal(4, TypeLink, AttrNullable),
		decodeColKeyVal(5, TypeLink, AttrList),
		decodeColKeyVal(6, TypeString, AttrNullable),
	}))
	specRef := appendAt(buf, bitsNode(16, []uint64{typRef, nameRef, attrRef, 0, 0, keyRef}))
	tableTop := appendAt(buf, bitsNode(16, []uint64{specRef, 0, cluster, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}))

	groupNames := appendAt(buf, multiplyNode(64, [][]byte{shortSlot(64, "class_Test"), shortSlot(64, "class_Target")}))
	groupTables := appendAt(buf, bitsNode(32, []uint64{tableTop, targetTop}))
	groupRef := appendAt(buf, bitsNode(32, []uint64{groupNames, groupTables}))

	data := buf.Bytes()
	binary.LittleEndian.PutUint64(data[0:8], groupRef)
	binary.LittleEndian.PutUint64(data[8:16], uint64(len(data)))
	copy(data[16:20], "T-DB")
	data[20] = supportedVersion
	return fixture{data: data, groupRef: groupRef, tableRef: tableTop, targetRef: targetTop}
}

// decodeColKeyVal builds a ColKey integer for synthetic test fixtures.
func decodeColKeyVal(index uint16, typ ColumnType, attr ColumnAttr) uint64 {
	return uint64(index) | (uint64(typ) << 16) | (uint64(attr) << 22) | (1 << 30)
}

func TestFileHeaderValidation(t *testing.T) {
	t.Run("too small", func(t *testing.T) {
		if _, _, err := parseFileHeader([]byte("T-DB")); err == nil {
			t.Fatal("expected error for truncated header")
		}
	})
	t.Run("bad magic", func(t *testing.T) {
		d := make([]byte, fileHeaderSize)
		copy(d[16:20], "XXXX")
		d[20] = supportedVersion
		if _, _, err := parseFileHeader(d); err == nil || !strings.Contains(err.Error(), "magic") {
			t.Fatalf("expected bad magic error, got %v", err)
		}
	})
	t.Run("unsupported version", func(t *testing.T) {
		d := make([]byte, fileHeaderSize)
		copy(d[16:20], "T-DB")
		d[20] = 9
		if _, _, err := parseFileHeader(d); err == nil || !strings.Contains(err.Error(), "version 9") {
			t.Fatalf("expected unsupported version error, got %v", err)
		}
	})
	t.Run("valid", func(t *testing.T) {
		d := make([]byte, fileHeaderSize)
		binary.LittleEndian.PutUint64(d[0:8], 0x100)
		copy(d[16:20], "T-DB")
		d[20] = supportedVersion
		top, ver, err := parseFileHeader(d)
		if err != nil || top != 0x100 || ver != supportedVersion {
			t.Fatalf("got top=%#x ver=%d err=%v", top, ver, err)
		}
	})
}

func TestNodeHeaderAndBits(t *testing.T) {
	for enc := uint8(0); enc <= 7; enc++ {
		wantWidth := uint8(0)
		if enc > 0 {
			wantWidth = 1 << (enc - 1)
		}
		h := makeHeader(false, wtypeBits, wantWidth, 0x010203)
		got, err := parseNodeHeader(h)
		if err != nil || got.width != wantWidth || got.size != 0x010203 || got.inner {
			t.Fatalf("enc=%d got %+v err=%v", enc, got, err)
		}
	}
	if h, err := parseNodeHeader(makeHeader(true, wtypeIgnore, 0, 3)); err != nil || !h.inner || h.wtype != wtypeIgnore || h.width != 0 {
		t.Fatalf("inner header: %+v err=%v", h, err)
	}
	payload := []byte{0xAB}
	for width, want := range map[uint8]uint64{1: 1, 2: 3, 4: 0xB} {
		v, err := readBitsElem(payload, 0, width)
		if err != nil || v != want {
			t.Fatalf("width=%d got %d want %d err=%v", width, v, want, err)
		}
	}
	if _, err := readBitsElem(payload, 8, 8); err == nil {
		t.Fatal("expected out of bounds error")
	}
	if _, err := readBitsElem(payload, 0, 3); err == nil {
		t.Fatal("expected invalid width error")
	}
}

func TestShortStringAndColKey(t *testing.T) {
	cases := []struct {
		name     string
		slot     []byte
		nullable bool
		want     string
		wantNull bool
		wantErr  bool
	}{
		{"valid", shortSlot(32, "hello"), false, "hello", false, false},
		{"empty string", shortSlot(16, ""), false, "", false, false},
		{"nullable null tail equals width", append(make([]byte, 7), 8), true, "", true, false},
		{"non-nullable tail equals width", append(make([]byte, 7), 8), false, "", false, true},
		{"nullable tail exceeds width", []byte{0, 0, 4}, true, "", false, true},
		{"invalid large tail", []byte{0, 0, 255}, false, "", false, true},
		{"empty slot", nil, true, "", false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, isNull, err := decodeShortString(tc.slot, tc.nullable)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got s=%q isNull=%v", s, isNull)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if isNull != tc.wantNull || s != tc.want {
				t.Fatalf("got s=%q isNull=%v, want s=%q isNull=%v", s, isNull, tc.want, tc.wantNull)
			}
		})
	}
	idx, typ, attr := decodeColKey(decodeColKeyVal(7, TypeTimestamp, AttrNullable))
	if idx != 7 || typ != TypeTimestamp || attr != AttrNullable {
		t.Fatalf("ColKey: idx=%d typ=%d attr=%d", idx, typ, attr)
	}
}

func TestSyntheticFixtureValues(t *testing.T) {
	fix := buildFixture()
	f, err := FromBytes(fix.data)
	if err != nil {
		t.Fatalf("FromBytes: %v", err)
	}
	if f.Version != supportedVersion || len(f.Tables()) != 2 {
		t.Fatalf("version=%d tables=%d", f.Version, len(f.Tables()))
	}
	table := f.Table("class_Test")
	if table == nil || table.RowCount() != 3 {
		t.Fatalf("row count: %+v", table)
	}

	r0, err := table.Row(0)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r0.Int64("Count"); err != nil || got != 7 {
		t.Fatalf("Count=%d err=%v", got, err)
	}
	if got, err := r0.Bool("Flag"); err != nil || !got {
		t.Fatalf("Flag=%v err=%v", got, err)
	}
	if got, err := r0.String("Name"); err != nil || got != "alpha" {
		t.Fatalf("Name=%q err=%v", got, err)
	}
	if _, present, err := r0.Timestamp("When"); err != nil || present {
		t.Fatalf("nullable Timestamp row0 should be null: present=%v err=%v", present, err)
	}
	if _, err := r0.Link("Target"); err == nil {
		t.Fatal("expected error for null link")
	}
	if got, err := r0.String("Inline"); err != nil || got != "ab" {
		t.Fatalf("Inline=%q err=%v", got, err)
	}
	if items, err := r0.List("Refs"); err != nil || len(items) != 2 || items[1].I != 1 {
		t.Fatalf("Refs=%v err=%v", items, err)
	}

	r1, err := table.Row(1)
	if err != nil {
		t.Fatal(err)
	}
	ts, err := r1.Get("When")
	if err != nil || ts.Kind != KindTimestamp || ts.I != 1700000000 || ts.Nanos != 500000000 {
		t.Fatalf("When=%+v err=%v", ts, err)
	}
	if got, present, err := r1.Timestamp("When"); err != nil || !present || !got.Equal(time.Unix(1700000000, 500000000).UTC()) {
		t.Fatalf("Timestamp accessor: got=%v present=%v err=%v", got, present, err)
	}
	if tm, ok := ts.Timestamp(); !ok || !tm.Equal(time.Unix(1700000000, 500000000).UTC()) {
		t.Fatalf("Timestamp conversion: %v %v", tm, ok)
	}
	link, err := r1.Link("Target")
	if err != nil || link != 0 {
		t.Fatalf("Target link=%d err=%v", link, err)
	}
	target, err := f.ResolveLink("class_Target", link)
	if err != nil {
		t.Fatal(err)
	}
	if v, verr := target.Int64("Value"); verr != nil || v != 42 {
		t.Fatalf("resolved Value=%d err=%v", v, verr)
	}
	if name, err := r1.Get("Name"); err != nil || !name.IsNull() {
		t.Fatalf("row1 Name should be null: %+v err=%v", name, err)
	}

	r2, err := table.Row(2)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r2.Int64("Count"); err != nil || got != -3 {
		t.Fatalf("Count sign extension: %d err=%v", got, err)
	}
	if fref, err := r2.Link("Target"); err != nil || fref != 1 {
		t.Fatalf("row2 Target link=%d err=%v", fref, err)
	}
	if items, err := r2.List("Refs"); err != nil || len(items) != 1 {
		t.Fatalf("row2 Refs=%v err=%v", items, err)
	}
}

func TestMalformedInputsNeverPanic(t *testing.T) {
	fix := buildFixture()
	// Every truncated prefix must return an error or valid parse without panicking.
	for n := 0; n < len(fix.data); n++ {
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("panic on truncation at %d: %v", n, r)
				}
			}()
			f, err := FromBytes(fix.data[:n])
			if err != nil {
				return
			}
			for _, tbl := range f.Tables() {
				for i := 0; i < tbl.RowCount(); i++ {
					r, err := tbl.Row(i)
					if err != nil {
						continue
					}
					for _, col := range tbl.Columns {
						_, _ = r.Get(col.Name)
					}
				}
			}
		}()
	}

	// Corrupt node magic inside the data region.
	corrupt := append([]byte(nil), fix.data...)
	copy(corrupt[fileHeaderSize:fileHeaderSize+4], "BAD!")
	if _, err := FromBytes(corrupt); err == nil {
		t.Fatal("expected error for corrupted node magic")
	}
	// Out-of-bounds top ref.
	badTop := append([]byte(nil), fix.data...)
	binary.LittleEndian.PutUint64(badTop[0:8], 0xFFFFFFFFFFFF)
	if _, err := FromBytes(badTop); err == nil {
		t.Fatal("expected error for out-of-bounds top ref")
	}
}

func TestFileHeaderSelectsActiveSlot(t *testing.T) {
	d := make([]byte, fileHeaderSize)
	binary.LittleEndian.PutUint64(d[0:8], 0x1111)
	binary.LittleEndian.PutUint64(d[8:16], 0x2222)
	copy(d[16:20], "T-DB")
	d[20] = supportedVersion
	d[21] = supportedVersion

	// Slot 0 selected by default (m_flags bit 0 == 0).
	top, ver, err := parseFileHeader(d)
	if err != nil || top != 0x1111 || ver != supportedVersion {
		t.Fatalf("slot 0: top=%#x ver=%d err=%v", top, ver, err)
	}

	// Slot 1 selected when m_flags bit 0 is set; version comes from m_file_format[1].
	d[23] |= 0x01
	d[20] = 23 // inactive slot 0 version must be ignored
	top, ver, err = parseFileHeader(d)
	if err != nil || top != 0x2222 || ver != supportedVersion {
		t.Fatalf("slot 1: top=%#x ver=%d err=%v", top, ver, err)
	}

	// Inactive slot version mismatch must not fail, active slot mismatch must fail.
	d[21] = 9
	if _, ver, err = parseFileHeader(d); err == nil || ver != 9 {
		t.Fatalf("expected active slot version error, got ver=%d err=%v", ver, err)
	}
}

func TestObjKeyMappingAndMultiCluster(t *testing.T) {
	buf := &bytes.Buffer{}
	buf.Write(make([]byte, fileHeaderSize))
	specRef := func() uint64 {
		typRef := appendAt(buf, bitsNode(8, []uint64{uint64(TypeInt)}))
		nameRef := appendAt(buf, multiplyNode(32, [][]byte{shortSlot(32, "Value")}))
		attrRef := appendAt(buf, bitsNode(8, []uint64{0}))
		keyRef := appendAt(buf, bitsNode(32, []uint64{decodeColKeyVal(0, TypeInt, 0)}))
		return appendAt(buf, bitsNode(16, []uint64{typRef, nameRef, attrRef, 0, 0, keyRef}))
	}()
	tableRef := func(cr uint64) uint64 {
		return appendAt(buf, bitsNode(16, []uint64{specRef, 0, cr, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}))
	}
	colLeaf := func(vals ...uint64) uint64 {
		return appendAt(buf, bitsNode(32, vals))
	}

	// Table A: general inner node with explicit child offsets [0, 10] and leaves with sparse relative keys.
	aL0Keys := appendAt(buf, bitsNode(32, []uint64{0, 2}))
	aL0 := appendAt(buf, bitsNode(32, []uint64{aL0Keys, colLeaf(10, 20)}))
	aL1Keys := appendAt(buf, bitsNode(32, []uint64{0, 4}))
	aL1 := appendAt(buf, bitsNode(32, []uint64{aL1Keys, colLeaf(30, 40)}))
	aInnerKeys := appendAt(buf, bitsNode(32, []uint64{0, 10}))
	aRoot := appendAt(buf, bitsInnerNode32([]uint64{aInnerKeys, 3, 9, aL0, aL1}))
	aTable := tableRef(aRoot)
	// Expected real ObjKeys for Table A: [0, 2] and [10, 14] -> values [10, 20, 30, 40].

	// Table B: compact inner node (keys ref = 0) with sub_tree_depth = 1 (tagged 3) -> child offsets 0, 256;
	// compact leaves use relative keys 0..rows-1, so real ObjKeys are [0, 1] and [256, 257].
	bL0 := appendAt(buf, bitsNode(32, []uint64{5, colLeaf(1, 2)}))
	bL1 := appendAt(buf, bitsNode(32, []uint64{5, colLeaf(3, 4)}))
	bRoot := appendAt(buf, bitsInnerNode32([]uint64{0, 3, 9, bL0, bL1}))
	bTable := tableRef(bRoot)

	// Table L: 2 rows linking to Table B via nullable single link and non-nullable link list.
	// Nullable link raw values are ObjKey+1 (0 = null): target ObjKey 256 -> raw 257, ObjKey 1 -> raw 2.
	linkCol := appendAt(buf, bitsNode(32, []uint64{257, 2}))
	listRow0 := appendAt(buf, bitsNode(32, []uint64{257, 0}))
	listRow1 := appendAt(buf, bitsNode(32, []uint64{1}))
	listCol := appendAt(buf, bitsNode(32, []uint64{listRow0, listRow1}))
	lCluster := appendAt(buf, bitsNode(32, []uint64{5, linkCol, listCol}))
	lSpecTypes := appendAt(buf, bitsNode(8, []uint64{uint64(TypeLink), uint64(TypeLink)}))
	lSpecNames := appendAt(buf, multiplyNode(32, [][]byte{shortSlot(32, "One"), shortSlot(32, "Many")}))
	lSpecAttrs := appendAt(buf, bitsNode(8, []uint64{uint64(AttrNullable), uint64(AttrList)}))
	lSpecKeys := appendAt(buf, bitsNode(32, []uint64{
		decodeColKeyVal(0, TypeLink, AttrNullable),
		decodeColKeyVal(1, TypeLink, AttrList),
	}))
	lSpec := appendAt(buf, bitsNode(16, []uint64{lSpecTypes, lSpecNames, lSpecAttrs, 0, 0, lSpecKeys}))
	lTable := appendAt(buf, bitsNode(16, []uint64{lSpec, 0, lCluster, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}))

	groupNames := appendAt(buf, multiplyNode(64, [][]byte{
		shortSlot(64, "class_A"), shortSlot(64, "class_B"), shortSlot(64, "class_L"),
	}))
	groupTables := appendAt(buf, bitsNode(32, []uint64{aTable, bTable, lTable}))
	groupRef := appendAt(buf, bitsNode(32, []uint64{groupNames, groupTables}))

	data := buf.Bytes()
	// Put active root in slot 1 to exercise dual-root selection end-to-end.
	binary.LittleEndian.PutUint64(data[0:8], 0x9999)
	binary.LittleEndian.PutUint64(data[8:16], groupRef)
	copy(data[16:20], "T-DB")
	data[20] = supportedVersion
	data[21] = supportedVersion
	data[23] = 1

	f, err := FromBytes(data)
	if err != nil {
		t.Fatalf("FromBytes: %v", err)
	}

	ta := f.Table("class_A")
	if ta.RowCount() != 4 {
		t.Fatalf("class_A row count = %d, want 4", ta.RowCount())
	}
	for i, want := range []int64{10, 20, 30, 40} {
		r, err := ta.Row(i)
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := r.Int64("Value"); got != want {
			t.Fatalf("class_A Row(%d) Value = %d, want %d", i, got, want)
		}
	}
	for key, want := range map[uint64]int64{0: 10, 2: 20, 10: 30, 14: 40} {
		r, err := ta.RowByKey(key)
		if err != nil {
			t.Fatalf("class_A RowByKey(%d): %v", key, err)
		}
		if got, _ := r.Int64("Value"); got != want {
			t.Fatalf("class_A RowByKey(%d) = %d, want %d", key, got, want)
		}
	}
	for _, missing := range []uint64{1, 3, 4, 9, 11, 12, 13, 15, 99} {
		if _, err := ta.RowByKey(missing); err == nil {
			t.Fatalf("class_A RowByKey(%d) unexpectedly succeeded", missing)
		}
	}

	tb := f.Table("class_B")
	if tb.RowCount() != 4 {
		t.Fatalf("class_B row count = %d, want 4", tb.RowCount())
	}
	for key, want := range map[uint64]int64{0: 1, 1: 2, 256: 3, 257: 4} {
		r, err := tb.RowByKey(key)
		if err != nil {
			t.Fatalf("class_B RowByKey(%d): %v", key, err)
		}
		if got, _ := r.Int64("Value"); got != want {
			t.Fatalf("class_B RowByKey(%d) = %d, want %d", key, got, want)
		}
	}
	if _, err := tb.RowByKey(2); err == nil {
		t.Fatal("class_B RowByKey(2) unexpectedly succeeded (256-offset leaf keys must not collide)")
	}

	tl := f.Table("class_L")
	r0, err := tl.Row(0)
	if err != nil {
		t.Fatal(err)
	}
	one0, err := r0.Link("One")
	if err != nil || one0 != 256 {
		t.Fatalf("One link = %d, %v; want 256", one0, err)
	}
	target, err := f.ResolveLink("class_B", one0)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := target.Int64("Value"); got != 3 {
		t.Fatalf("ResolveLink One -> Value = %d, want 3", got)
	}
	many0, err := r0.List("Many")
	if err != nil || len(many0) != 2 {
		t.Fatalf("Many list = %v, %v", many0, err)
	}
	k0, _ := many0[0].Link()
	k1, _ := many0[1].Link()
	rk0, err := f.ResolveLink("class_B", k0)
	if err != nil {
		t.Fatalf("ResolveLink Many[0] (key %d): %v", k0, err)
	}
	rk1, err := f.ResolveLink("class_B", k1)
	if err != nil {
		t.Fatalf("ResolveLink Many[1] (key %d): %v", k1, err)
	}
	if v0, _ := rk0.Int64("Value"); v0 != 4 {
		t.Fatalf("Many[0] Value = %d, want 4", v0)
	}
	if v1, _ := rk1.Int64("Value"); v1 != 1 {
		t.Fatalf("Many[1] Value = %d, want 1", v1)
	}
}

func TestReadNodeElemsHardening(t *testing.T) {
	t.Run("multiply width zero size zero", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		off := appendAt(buf, makeHeader(false, wtypeMultiply, 0, 0))
		elems, err := readNodeElems(buf.Bytes(), off, false)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(elems) != 0 {
			t.Fatalf("got %d elems, want 0", len(elems))
		}
	})

	t.Run("bits width zero oversized size rejected", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		off := appendAt(buf, makeHeader(false, wtypeBits, 0, 0xFFFFFF))
		if _, err := readNodeElems(buf.Bytes(), off, false); err == nil {
			t.Fatal("expected error for oversized zero-width bit array")
		}
	})

	t.Run("bits width zero small size succeeds", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		off := appendAt(buf, makeHeader(false, wtypeBits, 0, 3))
		elems, err := readNodeElems(buf.Bytes(), off, false)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(elems) != 3 || elems[0] != 0 || elems[1] != 0 || elems[2] != 0 {
			t.Fatalf("got %v, want [0 0 0]", elems)
		}
	})
}

func TestIsCompactStringRefsRejectsInvalidLengths(t *testing.T) {
	buf := &bytes.Buffer{}
	buf.Write(make([]byte, fileHeaderSize))
	offsets := appendAt(buf, bitsNode(16, []uint64{6}))
	blob := appendAt(buf, ignoreNode([]byte("alpha\x00")))
	nulls := appendAt(buf, bitsNode(1, []uint64{0}))
	data := buf.Bytes()

	cases := []struct {
		name string
		refs []uint64
		want bool
	}{
		{"empty", nil, false},
		{"one", []uint64{offsets}, false},
		{"two", []uint64{offsets, blob}, true},
		{"three", []uint64{offsets, blob, nulls}, true},
		{"four", []uint64{offsets, blob, nulls, offsets}, false},
		{"five", []uint64{offsets, blob, nulls, offsets, blob}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isCompactStringRefs(data, tc.refs); got != tc.want {
				t.Errorf("isCompactStringRefs(len=%d) = %v, want %v", len(tc.refs), got, tc.want)
			}
		})
	}
}

func TestCompactClusterRowLimitAndZeroWidthPreAllocGuards(t *testing.T) {
	t.Run("compact cluster exceeding maxClusterLeafRows rejected", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		specTypes := appendAt(buf, bitsNode(8, []uint64{uint64(TypeInt)}))
		specNames := appendAt(buf, multiplyNode(32, [][]byte{shortSlot(32, "V")}))
		specAttrs := appendAt(buf, bitsNode(8, []uint64{0}))
		specKeys := appendAt(buf, bitsNode(32, []uint64{decodeColKeyVal(0, TypeInt, 0)}))
		specRef := appendAt(buf, bitsNode(16, []uint64{specTypes, specNames, specAttrs, 0, 0, specKeys}))
		cluster := appendAt(buf, bitsNode(32, []uint64{((maxClusterLeafRows + 1) << 1) | 1}))
		tableTop := appendAt(buf, bitsNode(16, []uint64{specRef, 0, cluster, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}))
		groupNames := appendAt(buf, multiplyNode(32, [][]byte{shortSlot(32, "class_Big")}))
		groupTables := appendAt(buf, bitsNode(32, []uint64{tableTop}))
		groupRef := appendAt(buf, bitsNode(32, []uint64{groupNames, groupTables}))
		// Pad file so len(data)/8 > maxClusterLeafRows, ensuring the per-leaf cap is what fires.
		pad := make([]byte, (maxClusterLeafRows+100)*8)
		buf.Write(pad)
		data := buf.Bytes()
		binary.LittleEndian.PutUint64(data[0:8], groupRef)
		binary.LittleEndian.PutUint64(data[8:16], uint64(len(data)))
		copy(data[16:20], "T-DB")
		data[20] = supportedVersion

		if _, err := FromBytes(data); err == nil || !strings.Contains(err.Error(), "implausible row count") {
			t.Fatalf("expected implausible row count error, got %v", err)
		}
	})

	t.Run("zero width oversized arrays rejected before allocation", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		hugeZero := appendAt(buf, makeHeader(false, wtypeBits, 0, 0xFFFFFF))
		emptyBlob := appendAt(buf, ignoreNode(nil))
		compactRef := appendAt(buf, bitsNode(32, []uint64{hugeZero, emptyBlob}))
		tsLeaf := appendAt(buf, bitsNode(32, []uint64{hugeZero, hugeZero}))
		data := buf.Bytes()

		if _, err := readStringLeafModeLimit(data, hugeZero, true, false, 1, false); err == nil {
			t.Error("readStringLeafModeLimit accepted oversized zero-width ref array")
		}
		if _, err := readCompactStringsModeLimit(data, []uint64{hugeZero, emptyBlob}, true, false, 1, false); err == nil {
			t.Error("readCompactStringsModeLimit accepted oversized zero-width offsets array")
		}
		rem := 4
		if _, err := readStringLeafValuesBudget(data, compactRef, true, false, &rem); err == nil {
			t.Error("readStringLeafValuesBudget accepted oversized zero-width compact string")
		}
		rem = 4
		if _, err := readTimestampListLeaf(data, tsLeaf, &rem); err == nil {
			t.Error("readTimestampListLeaf accepted oversized zero-width timestamp seconds")
		}
	})

	t.Run("strict list element budget rejects before allocation", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		offsets := appendAt(buf, bitsNode(16, []uint64{2, 4, 6}))
		blob := appendAt(buf, ignoreNode([]byte("a\x00b\x00c\x00")))
		compactRef := appendAt(buf, bitsNode(32, []uint64{offsets, blob}))
		data := buf.Bytes()

		rem := 2
		if _, err := readStringLeafValuesBudget(data, compactRef, false, false, &rem); err == nil || !strings.Contains(err.Error(), "budget") {
			t.Fatalf("expected budget error, got %v", err)
		}
	})

	t.Run("strict mode preserves corruption errors instead of masking as budget", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		bad := appendAt(buf, []byte("ZZZZ\x00\x00\x00\x00"))
		emptyBlob := appendAt(buf, ignoreNode(nil))
		data := buf.Bytes()

		_, err := readCompactStringsModeLimit(data, []uint64{bad, emptyBlob}, false, false, 4, true)
		if err == nil || strings.Contains(err.Error(), "budget") || !strings.Contains(err.Error(), "magic") {
			t.Fatalf("expected bad magic error, got %v", err)
		}
	})

	t.Run("file-wide list budget shared across decodeListColumn calls", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		inner := appendAt(buf, bitsNode(8, []uint64{1, 2, 3}))
		outer := appendAt(buf, bitsNode(32, []uint64{inner}))
		data := buf.Bytes()

		var budget atomic.Int64
		budget.Store(4)
		col := Column{Name: "Nums", Type: TypeInt, Attr: AttrList}
		if _, err := decodeColumnBudget(data, outer, col, 1, &budget); err != nil {
			t.Fatalf("first decodeColumnBudget failed: %v", err)
		}
		if _, err := decodeColumnBudget(data, outer, col, 1, &budget); err == nil || !strings.Contains(err.Error(), "budget") {
			t.Fatalf("second decodeColumnBudget should fail shared budget, got %v", err)
		}
	})
}

func TestSpecValidationBackLinkRowListCloneAndMultiplyFloats(t *testing.T) {
	t.Run("truncated spec attrs rejected", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		typRef := appendAt(buf, bitsNode(8, []uint64{uint64(TypeInt), uint64(TypeString)}))
		nameRef := appendAt(buf, multiplyNode(32, [][]byte{shortSlot(32, "A"), shortSlot(32, "B")}))
		attrRef := appendAt(buf, bitsNode(8, []uint64{0})) // only 1 attr for 2 columns
		keyRef := appendAt(buf, bitsNode(32, []uint64{decodeColKeyVal(0, TypeInt, 0), decodeColKeyVal(1, TypeString, 0)}))
		specRef := appendAt(buf, bitsNode(16, []uint64{typRef, nameRef, attrRef, 0, 0, keyRef}))
		tableTop := appendAt(buf, bitsNode(16, []uint64{specRef, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}))
		groupNames := appendAt(buf, multiplyNode(32, [][]byte{shortSlot(32, "class_Bad")}))
		groupTables := appendAt(buf, bitsNode(32, []uint64{tableTop}))
		groupRef := appendAt(buf, bitsNode(32, []uint64{groupNames, groupTables}))
		data := buf.Bytes()
		binary.LittleEndian.PutUint64(data[0:8], groupRef)
		binary.LittleEndian.PutUint64(data[8:16], uint64(len(data)))
		copy(data[16:20], "T-DB")
		data[20] = supportedVersion

		if _, err := FromBytes(data); err == nil || !strings.Contains(err.Error(), "attr count mismatch") {
			t.Fatalf("expected attr count mismatch error, got %v", err)
		}
	})

	t.Run("TypeBackLink skips column name slot", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		typRef := appendAt(buf, bitsNode(8, []uint64{uint64(TypeBackLink), uint64(TypeInt)}))
		nameRef := appendAt(buf, multiplyNode(32, [][]byte{shortSlot(32, "Count")}))
		attrRef := appendAt(buf, bitsNode(8, []uint64{0, 0}))
		keyRef := appendAt(buf, bitsNode(32, []uint64{decodeColKeyVal(0, TypeBackLink, 0), decodeColKeyVal(1, TypeInt, 0)}))
		specRef := appendAt(buf, bitsNode(16, []uint64{typRef, nameRef, attrRef, 0, 0, keyRef}))
		tableTop := appendAt(buf, bitsNode(16, []uint64{specRef, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}))
		groupNames := appendAt(buf, multiplyNode(32, [][]byte{shortSlot(32, "class_BL")}))
		groupTables := appendAt(buf, bitsNode(32, []uint64{tableTop}))
		groupRef := appendAt(buf, bitsNode(32, []uint64{groupNames, groupTables}))
		data := buf.Bytes()
		binary.LittleEndian.PutUint64(data[0:8], groupRef)
		binary.LittleEndian.PutUint64(data[8:16], uint64(len(data)))
		copy(data[16:20], "T-DB")
		data[20] = supportedVersion

		f, err := FromBytes(data)
		if err != nil {
			t.Fatalf("FromBytes: %v", err)
		}
		tbl := f.Table("class_BL")
		if tbl.ColumnIndex("Count") != 1 {
			t.Fatalf("ColumnIndex(Count) = %d, want 1", tbl.ColumnIndex("Count"))
		}
	})

	t.Run("Row.List clones cached slice", func(t *testing.T) {
		fix := buildFixture()
		f, err := FromBytes(fix.data)
		if err != nil {
			t.Fatalf("FromBytes: %v", err)
		}
		tbl := f.Table("class_Test")
		r, err := tbl.Row(0)
		if err != nil {
			t.Fatalf("Row(0): %v", err)
		}
		first, err := r.List("Refs")
		if err != nil || len(first) == 0 {
			t.Fatalf("first Row.List: %v err=%v", first, err)
		}
		orig := first[0]
		first[0] = Value{Kind: KindInt, I: 999999}
		second, err := r.List("Refs")
		if err != nil || second[0].Kind != orig.Kind || second[0].I != orig.I {
			t.Fatalf("mutating Row.List corrupted cache: got %+v want %+v", second[0], orig)
		}
	})

	t.Run("wtypeMultiply float and double columns", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		f32 := make([]byte, 8)
		binary.LittleEndian.PutUint32(f32[0:4], math.Float32bits(3.5))
		binary.LittleEndian.PutUint32(f32[4:8], 0x7fc00000) // quiet NaN
		f32Ref := appendAt(buf, multiplyNode(4, [][]byte{f32[0:4], f32[4:8]}))

		f64a := make([]byte, 8)
		f64b := make([]byte, 8)
		binary.LittleEndian.PutUint64(f64a, math.Float64bits(99.25))
		binary.LittleEndian.PutUint64(f64b, 0x7ff8000000000000)
		f64Ref := appendAt(buf, multiplyNode(8, [][]byte{f64a, f64b}))
		data := buf.Bytes()

		fVals, err := decodeColumn(data, f32Ref, Column{Name: "F", Type: TypeFloat, Attr: AttrNullable}, 2)
		if err != nil || fVals[0].F != 3.5 || !fVals[1].IsNull() {
			t.Fatalf("multiply float = %+v err=%v", fVals, err)
		}
		dVals, err := decodeColumn(data, f64Ref, Column{Name: "D", Type: TypeDouble, Attr: AttrNullable}, 2)
		if err != nil || dVals[0].F != 99.25 || !dVals[1].IsNull() {
			t.Fatalf("multiply double = %+v err=%v", dVals, err)
		}
	})

	t.Run("Open retries when snapshot changes concurrently", func(t *testing.T) {
		fix := buildFixture()
		dir := t.TempDir()
		p := filepath.Join(dir, "client.realm")
		if err := os.WriteFile(p, fix.data, 0o644); err != nil {
			t.Fatal(err)
		}
		f, err := Open(p)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		if f.Table("class_Test") == nil {
			t.Fatal("missing class_Test")
		}

		// Verify snapshotChanged detects header mutations.
		var hdr [fileHeaderSize]byte
		copy(hdr[:], fix.data[:fileHeaderSize])
		if snapshotChanged(p, len(fix.data), hdr) {
			t.Error("snapshotChanged reported change for identical file")
		}
		hdr[0] ^= 1
		if !snapshotChanged(p, len(fix.data), hdr) {
			t.Error("snapshotChanged failed to detect header change")
		}
	})
}

func TestNullableFloatAndDoubleColumns(t *testing.T) {
	buf := &bytes.Buffer{}
	buf.Write(make([]byte, fileHeaderSize))

	f32QuietNaN := uint64(0x7fc00000)
	f32One := uint64(math.Float32bits(1.5))
	f32Neg := uint64(math.Float32bits(-2.25))
	floatRef := appendAt(buf, bitsNode(32, []uint64{f32One, f32QuietNaN, f32Neg}))

	f64QuietNaN := uint64(0x7ff8000000000000)
	f64PP := math.Float64bits(421.75)
	f64Zero := math.Float64bits(0)
	doubleRef := appendAt(buf, bitsNode(64, []uint64{f64PP, f64QuietNaN, f64Zero}))
	data := buf.Bytes()

	t.Run("nullable float column has no leading sentinel", func(t *testing.T) {
		col := Column{Name: "F", Type: TypeFloat, Attr: AttrNullable}
		vals, err := decodeColumn(data, floatRef, col, 3)
		if err != nil {
			t.Fatalf("decodeColumn: %v", err)
		}
		if vals[0].Kind != KindFloat || vals[0].F != 1.5 {
			t.Fatalf("row 0 = %+v, want 1.5", vals[0])
		}
		if !vals[1].IsNull() {
			t.Fatalf("row 1 = %+v, want null", vals[1])
		}
		if vals[2].Kind != KindFloat || vals[2].F != -2.25 {
			t.Fatalf("row 2 = %+v, want -2.25", vals[2])
		}
	})

	t.Run("nullable double column has no leading sentinel", func(t *testing.T) {
		col := Column{Name: "PP", Type: TypeDouble, Attr: AttrNullable}
		vals, err := decodeColumn(data, doubleRef, col, 3)
		if err != nil {
			t.Fatalf("decodeColumn: %v", err)
		}
		if vals[0].Kind != KindFloat || vals[0].F != 421.75 {
			t.Fatalf("row 0 = %+v, want 421.75", vals[0])
		}
		if !vals[1].IsNull() {
			t.Fatalf("row 1 = %+v, want null", vals[1])
		}
		if vals[2].Kind != KindFloat || vals[2].F != 0 {
			t.Fatalf("row 2 = %+v, want 0", vals[2])
		}
	})

	t.Run("non-nullable double keeps NaN", func(t *testing.T) {
		col := Column{Name: "PP", Type: TypeDouble}
		vals, err := decodeColumn(data, doubleRef, col, 3)
		if err != nil {
			t.Fatalf("decodeColumn: %v", err)
		}
		if vals[1].Kind != KindFloat || !math.IsNaN(vals[1].F) {
			t.Fatalf("row 1 = %+v, want NaN float", vals[1])
		}
	})

	t.Run("scalarListLeaf nullable float and double", func(t *testing.T) {
		fVals, err := scalarListLeaf(data, floatRef, TypeFloat, true)
		if err != nil {
			t.Fatalf("float scalarListLeaf: %v", err)
		}
		if len(fVals) != 3 || fVals[0].F != 1.5 || !fVals[1].IsNull() || fVals[2].F != -2.25 {
			t.Fatalf("float list = %+v", fVals)
		}
		dVals, err := scalarListLeaf(data, doubleRef, TypeDouble, true)
		if err != nil {
			t.Fatalf("double scalarListLeaf: %v", err)
		}
		if len(dVals) != 3 || dVals[0].F != 421.75 || !dVals[1].IsNull() || dVals[2].F != 0 {
			t.Fatalf("double list = %+v", dVals)
		}
	})
}

func TestNullableShortStringLeaves(t *testing.T) {
	nullSlot := func(width int) []byte {
		s := make([]byte, width)
		s[width-1] = byte(width)
		return s
	}

	buf := &bytes.Buffer{}
	buf.Write(make([]byte, fileHeaderSize))
	directRef := appendAt(buf, multiplyNode(16, [][]byte{
		shortSlot(16, "hi"),
		nullSlot(16),
		shortSlot(16, ""),
	}))
	perRowOK := appendAt(buf, multiplyNode(16, [][]byte{shortSlot(16, "ok")}))
	perRowNull := appendAt(buf, multiplyNode(16, [][]byte{nullSlot(16)}))
	perRowRefs := appendAt(buf, bitsNode(32, []uint64{perRowOK, perRowNull, 0}))
	data := buf.Bytes()

	t.Run("direct multiply leaf nullable", func(t *testing.T) {
		vals, err := readStringLeaf(data, directRef, true)
		if err != nil {
			t.Fatalf("readStringLeaf: %v", err)
		}
		if len(vals) != 3 || vals[0].S != "hi" || !vals[1].IsNull() || vals[2].Kind != KindString || vals[2].S != "" {
			t.Fatalf("got %+v", vals)
		}
	})

	t.Run("direct multiply leaf non-nullable rejects null slot", func(t *testing.T) {
		if _, err := readStringLeaf(data, directRef, false); err == nil {
			t.Fatal("expected error for null slot in non-nullable short string leaf")
		}
	})

	t.Run("per-row multiply ref nullable", func(t *testing.T) {
		vals, err := readStringLeaf(data, perRowRefs, true)
		if err != nil {
			t.Fatalf("readStringLeaf: %v", err)
		}
		if len(vals) != 3 || vals[0].S != "ok" || !vals[1].IsNull() || !vals[2].IsNull() {
			t.Fatalf("got %+v", vals)
		}
	})

	t.Run("per-row multiply ref non-nullable rejects null slot", func(t *testing.T) {
		if _, err := readStringLeaf(data, perRowRefs, false); err == nil {
			t.Fatal("expected error for null slot in non-nullable per-row short string ref")
		}
	})
}

func TestCollectLeafRefsBPlusTreeTrailingSize(t *testing.T) {
	buf := &bytes.Buffer{}
	buf.Write(make([]byte, fileHeaderSize))
	leaf0 := appendAt(buf, bitsNode(32, []uint64{10, 20}))
	leaf1 := appendAt(buf, bitsNode(32, []uint64{30, 40}))
	leaf2 := appendAt(buf, bitsNode(32, []uint64{50}))

	// BPlusTreeInner layout: [compactMeta(odd tagged), children..., tagged tree size].
	// Compact nested tree: inner0 has leaf0,leaf1; root has inner0,leaf2.
	inner0 := appendAt(buf, bitsInnerNode32([]uint64{bptreeCompactMeta, leaf0, leaf1, (4 << 1) | 1}))
	root := appendAt(buf, bitsInnerNode32([]uint64{bptreeCompactMeta, inner0, leaf2, (5 << 1) | 1}))

	// Non-compact form: elem[0] is an even m_offsets array ref; it must be skipped.
	offsetsDummy := appendAt(buf, ignoreNode([]byte{0, 0, 0, 0}))
	ncInner := appendAt(buf, bitsInnerNode32([]uint64{offsetsDummy, leaf0, leaf1, (2 << 1) | 1}))

	// Malformed inner nodes: fewer than meta + 1 child + tree size (3 elems).
	tooShort1 := appendAt(buf, bitsInnerNode32([]uint64{leaf0}))
	tooShort2 := appendAt(buf, bitsInnerNode32([]uint64{bptreeCompactMeta, (0 << 1) | 1}))

	data := buf.Bytes()

	got, err := collectLeafRefs(data, root, 0)
	if err != nil {
		t.Fatalf("collectLeafRefs compact root: %v", err)
	}
	want := []uint64{leaf0, leaf1, leaf2}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("leaf[%d] = %#x, want %#x", i, got[i], want[i])
		}
	}

	ncLeaves, err := collectLeafRefs(data, ncInner, 0)
	if err != nil {
		t.Fatalf("collectLeafRefs non-compact inner: %v", err)
	}
	if len(ncLeaves) != 2 || ncLeaves[0] != leaf0 || ncLeaves[1] != leaf1 {
		t.Fatalf("non-compact offsets meta must be skipped, got %v want [%#x %#x]", ncLeaves, leaf0, leaf1)
	}
	for _, l := range ncLeaves {
		if l == offsetsDummy {
			t.Fatal("m_offsets meta ref (elem[0]) was traversed as a child")
		}
	}

	for _, bad := range []uint64{tooShort1, tooShort2} {
		if _, err := collectLeafRefs(data, bad, 0); err == nil {
			t.Fatalf("expected error for malformed short inner node at %#x", bad)
		}
	}
}

func TestCompactStringsEdgeCases(t *testing.T) {
	buf := &bytes.Buffer{}
	buf.Write(make([]byte, fileHeaderSize))

	// Zero-byte null entry (endRaw == start) between "a\x00" and "bc\x00".
	blob := appendAt(buf, ignoreNode([]byte("a\x00bc\x00")))
	offs := appendAt(buf, bitsNode(8, []uint64{2, 2, 5}))
	nulls := appendAt(buf, bitsNode(1, []uint64{0, 1, 0}))
	zeroNullRef16 := appendAt(buf, bitsNode(16, []uint64{offs, blob, nulls}))
	zeroNullRef64 := appendAt(buf, bitsNode(64, []uint64{offs, blob, nulls}))

	// All-zero nulls array encoded with width 0.
	nullsW0 := appendAt(buf, makeHeader(false, wtypeBits, 0, 2))
	offsTwo := appendAt(buf, bitsNode(4, []uint64{2, 5}))
	w0Ref := appendAt(buf, bitsNode(16, []uint64{offsTwo, blob, nullsW0}))

	// Invalid offset widths / null widths.
	offsW0 := appendAt(buf, makeHeader(false, wtypeBits, 0, 1))
	offsW1 := appendAt(buf, bitsNode(1, []uint64{1}))
	offsW2 := appendAt(buf, bitsNode(2, []uint64{2}))
	offsW64 := appendAt(buf, bitsNode(64, []uint64{2}))
	nullsW2 := appendAt(buf, bitsNode(2, []uint64{0}))

	// Out-of-bounds and non-monotonic offsets.
	badMonoOffs := appendAt(buf, bitsNode(8, []uint64{3, 2}))
	badOOBOffs := appendAt(buf, bitsNode(8, []uint64{6}))

	// 16-bit and 64-bit compact string headers without nulls (for readListItems/readStringLeafValues).
	noNullRef16 := appendAt(buf, bitsNode(16, []uint64{offsTwo, blob}))
	noNullRef64 := appendAt(buf, bitsNode(64, []uint64{offsTwo, blob}))

	data := buf.Bytes()

	t.Run("zero-byte null succeeds without error", func(t *testing.T) {
		vals, err := readCompactStrings(data, []uint64{offs, blob, nulls}, true)
		if err != nil {
			t.Fatalf("readCompactStrings: %v", err)
		}
		if len(vals) != 3 || vals[0].S != "a" || !vals[1].IsNull() || vals[2].S != "bc" {
			t.Fatalf("got %+v", vals)
		}
	})

	t.Run("non-monotonic and out-of-bounds offsets rejected", func(t *testing.T) {
		if _, err := readCompactStrings(data, []uint64{badMonoOffs, blob}, false); err == nil {
			t.Fatal("expected error for non-monotonic offsets")
		}
		if _, err := readCompactStrings(data, []uint64{badOOBOffs, blob}, false); err == nil {
			t.Fatal("expected error for out-of-bounds offset")
		}
	})

	t.Run("isCompactStringRefs widths", func(t *testing.T) {
		cases := []struct {
			name string
			refs []uint64
			want bool
		}{
			{"off w0", []uint64{offsW0, blob}, true},
			{"off w1", []uint64{offsW1, blob}, true},
			{"off w2", []uint64{offsW2, blob}, true},
			{"off w4", []uint64{offsTwo, blob}, true},
			{"off w8", []uint64{offs, blob}, true},
			{"off w64", []uint64{offsW64, blob}, true},
			{"null w0", []uint64{offsTwo, blob, nullsW0}, true},
			{"null w1", []uint64{offs, blob, nulls}, true},
			{"null w2 rejected", []uint64{offs, blob, nullsW2}, false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if got := isCompactStringRefs(data, tc.refs); got != tc.want {
					t.Errorf("got %v, want %v", got, tc.want)
				}
			})
		}
	})

	t.Run("width-0 nulls array decodes via readStringLeaf", func(t *testing.T) {
		vals, err := readStringLeaf(data, w0Ref, true)
		if err != nil {
			t.Fatalf("readStringLeaf: %v", err)
		}
		if len(vals) != 2 || vals[0].S != "a" || vals[1].S != "bc" {
			t.Fatalf("got %+v", vals)
		}
	})

	t.Run("16-bit and 64-bit compact headers in readListItems and readStringLeafValues", func(t *testing.T) {
		col := Column{Name: "Tags", Type: TypeString, Attr: AttrList}
		for _, tc := range []struct {
			name string
			ref  uint64
		}{
			{"16-bit no nulls", noNullRef16},
			{"64-bit no nulls", noNullRef64},
			{"16-bit with nulls header", zeroNullRef16},
			{"64-bit with nulls header", zeroNullRef64},
		} {
			t.Run(tc.name, func(t *testing.T) {
				listVals, err := readListItems(data, tc.ref, col)
				if err != nil {
					t.Fatalf("readListItems: %v", err)
				}
				strVals, err := readStringLeafValues(data, tc.ref)
				if err != nil {
					t.Fatalf("readStringLeafValues: %v", err)
				}
				if len(listVals) == 0 || listVals[0].S != "a" || len(strVals) != len(listVals) {
					t.Fatalf("listVals=%+v strVals=%+v", listVals, strVals)
				}
			})
		}
	})
}

func TestCollectRowsOOMAndDAGGuards(t *testing.T) {
	buildTable := func(buildRoot func(buf *bytes.Buffer) uint64) ([]byte, error) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		specTypes := appendAt(buf, bitsNode(8, []uint64{uint64(TypeInt)}))
		specNames := appendAt(buf, multiplyNode(32, [][]byte{shortSlot(32, "V")}))
		specAttrs := appendAt(buf, bitsNode(8, []uint64{0}))
		specKeys := appendAt(buf, bitsNode(32, []uint64{decodeColKeyVal(0, TypeInt, 0)}))
		specRef := appendAt(buf, bitsNode(16, []uint64{specTypes, specNames, specAttrs, 0, 0, specKeys}))
		root := buildRoot(buf)
		tableTop := appendAt(buf, bitsNode(16, []uint64{specRef, 0, root, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}))
		groupNames := appendAt(buf, multiplyNode(32, [][]byte{shortSlot(32, "class_T")}))
		groupTables := appendAt(buf, bitsNode(32, []uint64{tableTop}))
		groupRef := appendAt(buf, bitsNode(32, []uint64{groupNames, groupTables}))
		data := buf.Bytes()
		binary.LittleEndian.PutUint64(data[0:8], groupRef)
		copy(data[16:20], "T-DB")
		data[20] = supportedVersion
		_, err := FromBytes(data)
		return data, err
	}

	t.Run("duplicate leaf ref rejected", func(t *testing.T) {
		_, err := buildTable(func(buf *bytes.Buffer) uint64 {
			leaf := appendAt(buf, bitsNode(32, []uint64{3})) // 1 row compact
			return appendAt(buf, bitsInnerNode32([]uint64{0, 3, 5, leaf, leaf}))
		})
		if err == nil || !strings.Contains(err.Error(), "duplicate cluster tree node") {
			t.Fatalf("expected duplicate node error, got %v", err)
		}
	})

	t.Run("duplicate inner node DAG rejected", func(t *testing.T) {
		_, err := buildTable(func(buf *bytes.Buffer) uint64 {
			leaf := appendAt(buf, bitsNode(32, []uint64{3}))
			inner := appendAt(buf, bitsInnerNode32([]uint64{0, 3, 3, leaf}))
			return appendAt(buf, bitsInnerNode32([]uint64{0, 5, 5, inner, inner}))
		})
		if err == nil || !strings.Contains(err.Error(), "duplicate cluster tree node") {
			t.Fatalf("expected duplicate node error, got %v", err)
		}
	})

	t.Run("table-wide compact row count exceeds file size rejected", func(t *testing.T) {
		_, err := buildTable(func(buf *bytes.Buffer) uint64 {
			// Each leaf claims 180 rows (tagged 361); individually < file size (~250B),
			// combined > file size.
			leaf0 := appendAt(buf, bitsNode(32, []uint64{(180 << 1) | 1}))
			leaf1 := appendAt(buf, bitsNode(32, []uint64{(180 << 1) | 1}))
			return appendAt(buf, bitsInnerNode32([]uint64{0, 3, (360 << 1) | 1, leaf0, leaf1}))
		})
		if err == nil || !strings.Contains(err.Error(), "implausible row count") {
			t.Fatalf("expected implausible row count error, got %v", err)
		}
	})
}

func TestScalarListLeafNullLink(t *testing.T) {
	buf := &bytes.Buffer{}
	buf.Write(make([]byte, fileHeaderSize))
	// ArrayKey values: 0 -> null, 1 -> row 0, 5 -> row 4.
	ref := appendAt(buf, bitsNode(16, []uint64{0, 1, 5}))
	vals, err := scalarListLeaf(buf.Bytes(), ref, TypeLink, true)
	if err != nil {
		t.Fatalf("scalarListLeaf: %v", err)
	}
	if len(vals) != 3 {
		t.Fatalf("len = %d, want 3", len(vals))
	}
	if !vals[0].IsNull() {
		t.Fatalf("vals[0] = %+v, want KindNull", vals[0])
	}
	if vals[1].Kind != KindLink || vals[1].I != 0 {
		t.Fatalf("vals[1] = %+v, want Link(0)", vals[1])
	}
	if vals[2].Kind != KindLink || vals[2].I != 4 {
		t.Fatalf("vals[2] = %+v, want Link(4)", vals[2])
	}
}

func TestCollectLeafRefsGuards(t *testing.T) {
	t.Run("null ref rejected", func(t *testing.T) {
		data := make([]byte, fileHeaderSize)
		if _, err := collectLeafRefs(data, 0, 0); err == nil {
			t.Fatal("expected error for ref == 0")
		}
	})

	t.Run("DAG diamond rejected", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		leaf := appendAt(buf, bitsNode(32, []uint64{1}))
		inner := appendAt(buf, bitsInnerNode32([]uint64{bptreeCompactMeta, leaf, leaf, 5}))
		if _, err := collectLeafRefs(buf.Bytes(), inner, 0); err == nil || !strings.Contains(err.Error(), "duplicate node reference") {
			t.Fatalf("expected duplicate node reference error, got %v", err)
		}
	})

	t.Run("self cycle rejected", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		selfRef := uint64(fileHeaderSize)
		// [compactMeta, child=selfRef, tagged tree size]; selfRef sits in child range.
		appendAt(buf, bitsInnerNode32([]uint64{bptreeCompactMeta, selfRef, 3}))
		if _, err := collectLeafRefs(buf.Bytes(), selfRef, 0); err == nil || !strings.Contains(err.Error(), "duplicate node reference") {
			t.Fatalf("expected cycle error, got %v", err)
		}
	})
}

// TestPerRowListBPlusTreeInnerLayout reproduces the real v24 large-list B+ tree
// (a legacy skin Files column with >1000 ObjKeys): a per-row list root is a
// BPlusTreeInner whose elem[0] is compact meta (odd tagged; 0x7d1=2001 in the wild),
// followed by child leaves and a tagged tree size. The old traversal treated
// elem[0] as the first child and failed with "invalid offset ... 0x7d1".
func TestPerRowListBPlusTreeInnerLayout(t *testing.T) {
	buf := &bytes.Buffer{}
	buf.Write(make([]byte, fileHeaderSize))

	// Two ArrayKeyNonNullable leaves holding 3 + 2 ObjKeys (width 16).
	keyLeaf0 := appendAt(buf, bitsNode(16, []uint64{572, 573, 574}))
	keyLeaf1 := appendAt(buf, bitsNode(16, []uint64{575, 576}))
	// Per-row list BPlusTreeInner: [compactMeta, child0, child1, taggedSize=5].
	listInner := appendAt(buf, bitsInnerNode32([]uint64{bptreeCompactMeta, keyLeaf0, keyLeaf1, (5 << 1) | 1}))

	// Outer per-row refs leaf for a Link+List column: row0 empty (ref 0),
	// row1 = listInner, row2 empty (ref 0).
	outerRefs := appendAt(buf, bitsNode(32, []uint64{0, listInner, 0}))
	data := buf.Bytes()

	col := Column{Name: "Files", Type: TypeLink, Attr: AttrList}
	out := make([]Value, 3)
	for i := range out {
		out[i] = nullValue()
	}
	if err := decodeListColumn(data, outerRefs, col, out, nil); err != nil {
		t.Fatalf("decodeListColumn: %v", err)
	}
	if !out[0].IsNull() {
		t.Fatalf("row0 should be a null/empty list, got %+v", out[0])
	}
	if !out[2].IsNull() {
		t.Fatalf("row2 should be a null/empty list, got %+v", out[2])
	}
	if out[1].Kind != KindList || len(out[1].List) != 5 {
		t.Fatalf("row1 expected a 5-element list, got %+v", out[1])
	}
	wantKeys := []uint64{572, 573, 574, 575, 576}
	for i, want := range wantKeys {
		got, ok := out[1].List[i].Link()
		if !ok || got != want {
			t.Fatalf("Files[%d] = %d ok=%v, want ObjKey %d", i, got, ok, want)
		}
	}
}

func TestListColumnTruncationAndEmptyListSemantics(t *testing.T) {
	col := Column{Name: "Nums", Type: TypeInt, Attr: AttrList}
	intList := func(elems ...uint64) []byte {
		return bitsNode(8, elems)
	}

	t.Run("short outer refs rejected", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		item := appendAt(buf, intList(1, 2))
		// Two rows requested, but the collection column only has one ref.
		outer := appendAt(buf, bitsNode(32, []uint64{item}))
		data := buf.Bytes()

		_, err := decodeColumn(data, outer, col, 2)
		if err == nil || !strings.Contains(err.Error(), "list column truncated: got 1 values, need 2") {
			t.Fatalf("decodeColumn error = %v, want list column truncation error", err)
		}
	})

	t.Run("short refs across B+ tree leaves rejected", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		item := appendAt(buf, intList(2))
		leaf0 := appendAt(buf, bitsNode(32, []uint64{0}))
		leaf1 := appendAt(buf, bitsNode(32, []uint64{item}))
		root := appendAt(buf, bitsInnerNode32([]uint64{bptreeCompactMeta, leaf0, leaf1, (2 << 1) | 1}))
		data := buf.Bytes()

		_, err := decodeColumn(data, root, col, 3)
		if err == nil || !strings.Contains(err.Error(), "list column truncated: got 2 values, need 3") {
			t.Fatalf("decodeColumn error = %v, want list column truncation error", err)
		}
	})

	t.Run("null and non-null list refs accepted", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		item := appendAt(buf, intList(3, 4))
		outer := appendAt(buf, bitsNode(32, []uint64{0, item}))
		data := buf.Bytes()

		vals, err := decodeColumn(data, outer, col, 2)
		if err != nil {
			t.Fatalf("decodeColumn: %v", err)
		}
		if !vals[0].IsNull() {
			t.Fatalf("row0 should be a legal null/empty list, got %+v", vals[0])
		}
		if vals[1].Kind != KindList || len(vals[1].List) != 2 {
			t.Fatalf("row1 = %+v, want a 2-element list", vals[1])
		}
	})

	t.Run("all refs zero is a legal empty list column", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		outer := appendAt(buf, bitsNode(32, []uint64{0, 0}))
		data := buf.Bytes()

		vals, err := decodeColumn(data, outer, col, 2)
		if err != nil {
			t.Fatalf("decodeColumn: %v", err)
		}
		if !vals[0].IsNull() || !vals[1].IsNull() {
			t.Fatalf("all-zero refs should decode as legal null/empty lists, got %+v", vals)
		}
	})

	t.Run("empty list node accepted", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		empty := appendAt(buf, intList())
		outer := appendAt(buf, bitsNode(32, []uint64{empty}))
		data := buf.Bytes()

		vals, err := decodeColumn(data, outer, col, 1)
		if err != nil {
			t.Fatalf("decodeColumn: %v", err)
		}
		if vals[0].Kind != KindList || len(vals[0].List) != 0 {
			t.Fatalf("empty list node = %+v, want an empty KindList", vals[0])
		}
	})
}

func TestScalarListLeafZeroWidthGuards(t *testing.T) {
	t.Run("zero-width bits oversized rejected", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		ref := appendAt(buf, makeHeader(false, wtypeBits, 0, 0xFFFFFF))
		if _, err := scalarListLeaf(buf.Bytes(), ref, TypeInt, false); err == nil {
			t.Fatal("expected error for oversized zero-width bit list")
		}
	})

	t.Run("zero-width multiply non-zero size rejected", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		ref := appendAt(buf, makeHeader(false, wtypeMultiply, 0, 4))
		if _, err := scalarListLeaf(buf.Bytes(), ref, TypeInt, false); err == nil {
			t.Fatal("expected error for zero multiply width with non-zero size")
		}
	})

	t.Run("zero-width multiply zero size empty", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		ref := appendAt(buf, makeHeader(false, wtypeMultiply, 0, 0))
		vals, err := scalarListLeaf(buf.Bytes(), ref, TypeInt, false)
		if err != nil || len(vals) != 0 {
			t.Fatalf("got vals=%v err=%v, want empty nil error", vals, err)
		}
	})
}

func TestParseGroupDuplicateAndRowBudgetGuards(t *testing.T) {
	makeFileWithTables := func(names []string, buildTable func(buf *bytes.Buffer, idx int) uint64) ([]byte, error) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		tableRefs := make([]uint64, len(names))
		nameSlots := make([][]byte, len(names))
		for i, n := range names {
			tableRefs[i] = buildTable(buf, i)
			nameSlots[i] = shortSlot(32, n)
		}
		groupNames := appendAt(buf, multiplyNode(32, nameSlots))
		groupTables := appendAt(buf, bitsNode(32, tableRefs))
		groupRef := appendAt(buf, bitsNode(32, []uint64{groupNames, groupTables}))
		data := buf.Bytes()
		binary.LittleEndian.PutUint64(data[0:8], groupRef)
		copy(data[16:20], "T-DB")
		data[20] = supportedVersion
		_, err := FromBytes(data)
		return data, err
	}

	t.Run("duplicate table ref rejected", func(t *testing.T) {
		var shared uint64
		_, err := makeFileWithTables([]string{"class_A", "class_B"}, func(buf *bytes.Buffer, idx int) uint64 {
			if idx == 0 {
				specTypes := appendAt(buf, bitsNode(8, []uint64{uint64(TypeInt)}))
				specNames := appendAt(buf, multiplyNode(32, [][]byte{shortSlot(32, "V")}))
				specAttrs := appendAt(buf, bitsNode(8, []uint64{0}))
				specKeys := appendAt(buf, bitsNode(32, []uint64{decodeColKeyVal(0, TypeInt, 0)}))
				specRef := appendAt(buf, bitsNode(16, []uint64{specTypes, specNames, specAttrs, 0, 0, specKeys}))
				shared = appendAt(buf, bitsNode(16, []uint64{specRef, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}))
			}
			return shared
		})
		if err == nil || !strings.Contains(err.Error(), "duplicate table reference") {
			t.Fatalf("expected duplicate table reference error, got %v", err)
		}
	})

	t.Run("duplicate table name rejected", func(t *testing.T) {
		_, err := makeFileWithTables([]string{"class_A", "class_A"}, func(buf *bytes.Buffer, idx int) uint64 {
			specTypes := appendAt(buf, bitsNode(8, []uint64{uint64(TypeInt)}))
			specNames := appendAt(buf, multiplyNode(32, [][]byte{shortSlot(32, "V")}))
			specAttrs := appendAt(buf, bitsNode(8, []uint64{0}))
			specKeys := appendAt(buf, bitsNode(32, []uint64{decodeColKeyVal(0, TypeInt, 0)}))
			specRef := appendAt(buf, bitsNode(16, []uint64{specTypes, specNames, specAttrs, 0, 0, specKeys}))
			return appendAt(buf, bitsNode(16, []uint64{specRef, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}))
		})
		if err == nil || !strings.Contains(err.Error(), "duplicate table name") {
			t.Fatalf("expected duplicate table name error, got %v", err)
		}
	})

	t.Run("file-wide row budget across tables rejected", func(t *testing.T) {
		_, err := makeFileWithTables([]string{"class_A", "class_B"}, func(buf *bytes.Buffer, idx int) uint64 {
			specTypes := appendAt(buf, bitsNode(8, []uint64{uint64(TypeInt)}))
			specNames := appendAt(buf, multiplyNode(32, [][]byte{shortSlot(32, "V")}))
			specAttrs := appendAt(buf, bitsNode(8, []uint64{0}))
			specKeys := appendAt(buf, bitsNode(32, []uint64{decodeColKeyVal(0, TypeInt, 0)}))
			specRef := appendAt(buf, bitsNode(16, []uint64{specTypes, specNames, specAttrs, 0, 0, specKeys}))
			// Each table claims 400 rows; individually < file size (~550B), combined > file size.
			cluster := appendAt(buf, bitsNode(32, []uint64{(400 << 1) | 1}))
			return appendAt(buf, bitsNode(16, []uint64{specRef, 0, cluster, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}))
		})
		if err == nil || !strings.Contains(err.Error(), "implausible row count") {
			t.Fatalf("expected implausible row count error, got %v", err)
		}
	})
}

func TestReadListItemsDoesNotMisclassifyIntOrLinkLists(t *testing.T) {
	buf := &bytes.Buffer{}
	buf.Write(make([]byte, fileHeaderSize))

	// Create valid offsets/blob/nulls nodes so 2- and 3-element lists whose values
	// equal those exact node offsets match isCompactStringRefs == true.
	offsets := appendAt(buf, bitsNode(16, []uint64{6}))
	blob := appendAt(buf, ignoreNode([]byte("alpha\x00")))
	nulls := appendAt(buf, bitsNode(1, []uint64{0}))
	list2 := appendAt(buf, bitsNode(32, []uint64{offsets, blob}))
	list3 := appendAt(buf, bitsNode(32, []uint64{offsets, blob, nulls}))
	data := buf.Bytes()

	if !isCompactStringRefs(data, []uint64{offsets, blob}) || !isCompactStringRefs(data, []uint64{offsets, blob, nulls}) {
		t.Fatal("test setup failed: expected offsets/blob(/nulls) to satisfy isCompactStringRefs")
	}

	intCol := Column{Name: "Ints", Type: TypeInt, Attr: AttrList}
	linkCol := Column{Name: "Links", Type: TypeLink, Attr: AttrList}

	gotInt2, err := readListItems(data, list2, intCol)
	if err != nil || len(gotInt2) != 2 || gotInt2[0].Kind != KindInt || gotInt2[0].I != int64(offsets) || gotInt2[1].I != int64(blob) {
		t.Fatalf("List<Int> len=2 misclassified: got=%+v err=%v", gotInt2, err)
	}
	gotLink3, err := readListItems(data, list3, linkCol)
	if err != nil || len(gotLink3) != 3 || gotLink3[0].Kind != KindLink || gotLink3[0].I != int64(offsets) || gotLink3[2].I != int64(nulls) {
		t.Fatalf("List<Link> len=3 misclassified: got=%+v err=%v", gotLink3, err)
	}
}

func TestNullableStringListsAndBinaryPreservation(t *testing.T) {
	nullSlot := func(width int) []byte {
		s := make([]byte, width)
		s[width-1] = byte(width)
		return s
	}

	buf := &bytes.Buffer{}
	buf.Write(make([]byte, fileHeaderSize))
	// Compact nullable strings without nulls bitmap: zero-byte entry => null; "a\x00" => "a".
	blob := appendAt(buf, ignoreNode([]byte("a\x00\x00")))
	offs := appendAt(buf, bitsNode(8, []uint64{2, 2, 3})) // "a\x00", "" (null), "\x00" (empty string)
	compactNoBitmap := appendAt(buf, bitsNode(16, []uint64{offs, blob}))

	// Short string nullable list.
	shortList := appendAt(buf, multiplyNode(16, [][]byte{shortSlot(16, "ok"), nullSlot(16)}))

	// Binary payload preserving trailing 0x00.
	binPayload := appendAt(buf, ignoreNode([]byte{'x', 'y', 0}))
	binPerRow := appendAt(buf, bitsNode(32, []uint64{binPayload}))
	binOffs := appendAt(buf, bitsNode(8, []uint64{3}))
	binCompact := appendAt(buf, bitsNode(16, []uint64{binOffs, binPayload}))

	data := buf.Bytes()

	t.Run("nullable compact string list without nulls bitmap", func(t *testing.T) {
		col := Column{Name: "S", Type: TypeString, Attr: AttrList | AttrNullable}
		vals, err := readListItems(data, compactNoBitmap, col)
		if err != nil {
			t.Fatalf("readListItems: %v", err)
		}
		if len(vals) != 3 || vals[0].S != "a" || !vals[1].IsNull() || vals[2].Kind != KindString || vals[2].S != "" {
			t.Fatalf("got %+v", vals)
		}
	})

	t.Run("nullable short string list", func(t *testing.T) {
		col := Column{Name: "S", Type: TypeString, Attr: AttrList | AttrNullable}
		vals, err := readListItems(data, shortList, col)
		if err != nil {
			t.Fatalf("readListItems: %v", err)
		}
		if len(vals) != 2 || vals[0].S != "ok" || !vals[1].IsNull() {
			t.Fatalf("got %+v", vals)
		}
	})

	t.Run("TypeBinary preserves trailing NUL", func(t *testing.T) {
		if TypeBinary != ColumnType(4) {
			t.Fatalf("TypeBinary = %d, want realm-core col_type_Binary = 4", TypeBinary)
		}
		col := Column{Name: "B", Type: TypeBinary}
		for _, tc := range []struct {
			name string
			ref  uint64
		}{
			{"direct ignore", binPayload},
			{"per-row ignore", binPerRow},
			{"compact", binCompact},
		} {
			t.Run(tc.name, func(t *testing.T) {
				vals, err := decodeColumn(data, tc.ref, col, 1)
				if err != nil {
					t.Fatalf("decodeColumn: %v", err)
				}
				if len(vals) != 1 || vals[0].S != "xy\x00" {
					t.Fatalf("got %q, want %q", vals[0].S, "xy\x00")
				}
			})
		}
	})
}

func TestUUIDColumnValidation(t *testing.T) {
	u1 := []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}
	u2 := []byte{16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31}
	hex1 := hex.EncodeToString(u1)
	hex2 := hex.EncodeToString(u2)

	// mkUUID builds distinct 16-byte values for block-boundary tests.
	mkUUID := func(seed byte) []byte {
		b := make([]byte, 16)
		for j := range b {
			b[j] = seed + byte(j)
		}
		return b
	}

	buf := &bytes.Buffer{}
	buf.Write(make([]byte, fileHeaderSize))

	leaf1 := appendAt(buf, fixedBytesNode(uuidBlockPayload([][]byte{u1}, nil)))
	leaf2 := appendAt(buf, fixedBytesNode(uuidBlockPayload([][]byte{u2}, nil)))
	validLeaf := appendAt(buf, fixedBytesNode(uuidBlockPayload([][]byte{u1, u2}, nil)))

	// n=8: exactly one full 129-byte block (bitmap + 8 UUID slots).
	u8 := make([][]byte, 8)
	for i := range u8 {
		u8[i] = mkUUID(byte(0x10 + i))
	}
	leaf8 := appendAt(buf, fixedBytesNode(uuidBlockPayload(u8, nil)))

	// n=9: full block plus a one-element partial block; exercises the 129-byte
	// block stride and the second block's bitmap offset.
	u9 := make([][]byte, 9)
	for i := range u9 {
		u9[i] = mkUUID(byte(0x30 + i))
	}
	leaf9 := appendAt(buf, fixedBytesNode(uuidBlockPayload(u9, nil)))

	// Null bitmap: [u1, null, u2] -> bitmap bit 1 set; the null slot is 16 zero
	// bytes that the decoder must skip based on the bitmap rather than decode.
	nullLeaf := appendAt(buf, fixedBytesNode(uuidBlockPayload([][]byte{u1, u2, u2}, func(i int) bool {
		return i == 1
	})))

	// Multi-leaf BPlusTreeInner: [compactMeta, leaf1, leaf2, tagged tree size].
	bptree := appendAt(buf, bitsInnerNode32([]uint64{bptreeCompactMeta, leaf1, leaf2, 5}))

	// Malformed leaves.
	truncatedShort := appendAt(buf, fixedBytesNode(uuidBlockPayload([][]byte{u1, u2}, nil)[:10]))
	truncatedMisaligned := appendAt(buf, fixedBytesNode(uuidBlockPayload([][]byte{u1, u2}, nil)[:20]))
	wrongWtype := appendAt(buf, ignoreNode(append([]byte{0}, u1...)))

	data := buf.Bytes()
	col := Column{Name: "ID", Type: TypeUUID, Attr: AttrNullable}

	t.Run("valid leaf n=2", func(t *testing.T) {
		vals, err := decodeColumn(data, validLeaf, col, 2)
		if err != nil {
			t.Fatalf("decodeColumn: %v", err)
		}
		if len(vals) != 2 || vals[0].S != hex1 || vals[1].S != hex2 {
			t.Fatalf("got %+v", vals)
		}
	})
	t.Run("n=1 single block", func(t *testing.T) {
		vals, err := decodeColumn(data, leaf1, col, 1)
		if err != nil || len(vals) != 1 || vals[0].S != hex1 {
			t.Fatalf("got %+v err=%v", vals, err)
		}
	})
	t.Run("n=8 full block", func(t *testing.T) {
		vals, err := decodeColumn(data, leaf8, col, 8)
		if err != nil || len(vals) != 8 {
			t.Fatalf("got len=%d err=%v", len(vals), err)
		}
		for i := 0; i < 8; i++ {
			if want := hex.EncodeToString(u8[i]); vals[i].S != want {
				t.Fatalf("[%d] got %s want %s", i, vals[i].S, want)
			}
		}
	})
	t.Run("n=9 crosses block boundary", func(t *testing.T) {
		vals, err := decodeColumn(data, leaf9, col, 9)
		if err != nil || len(vals) != 9 {
			t.Fatalf("got len=%d err=%v", len(vals), err)
		}
		for i := 0; i < 9; i++ {
			if want := hex.EncodeToString(u9[i]); vals[i].S != want {
				t.Fatalf("[%d] got %s want %s", i, vals[i].S, want)
			}
		}
	})
	t.Run("null bitmap decoded", func(t *testing.T) {
		vals, err := decodeColumn(data, nullLeaf, col, 3)
		if err != nil {
			t.Fatalf("decodeColumn: %v", err)
		}
		if len(vals) != 3 || vals[0].S != hex1 || !vals[1].IsNull() || vals[2].S != hex2 {
			t.Fatalf("got %+v", vals)
		}
	})
	t.Run("valid B+tree", func(t *testing.T) {
		vals, err := decodeColumn(data, bptree, col, 2)
		if err != nil {
			t.Fatalf("decodeColumn: %v", err)
		}
		if vals[0].S != hex1 || vals[1].S != hex2 {
			t.Fatalf("got %+v", vals)
		}
	})
	t.Run("truncated short block rejected", func(t *testing.T) {
		if _, err := decodeColumn(data, truncatedShort, col, 2); err == nil {
			t.Fatal("expected error for truncated UUID block")
		}
	})
	t.Run("misaligned block rejected", func(t *testing.T) {
		if _, err := decodeColumn(data, truncatedMisaligned, col, 2); err == nil {
			t.Fatal("expected error for misaligned UUID block data")
		}
	})
	t.Run("wrong leaf wtype rejected", func(t *testing.T) {
		if _, err := decodeColumn(data, wrongWtype, col, 1); err == nil {
			t.Fatal("expected error for wtypeIgnore UUID leaf")
		}
	})
	t.Run("fewer UUIDs than rows rejected", func(t *testing.T) {
		if _, err := decodeColumn(data, leaf1, col, 2); err == nil {
			t.Fatal("expected error when UUID column has fewer values than rows")
		}
	})
}

func TestNullableBoolPre1970TimestampAndSignedLink(t *testing.T) {
	buf := &bytes.Buffer{}
	buf.Write(make([]byte, fileHeaderSize))

	// ArrayBoolNull has no leading sentinel: packed 2-bit values are
	// 0=false, 1=true, 3=null for rows [false, true, null].
	boolRef := appendAt(buf, bitsNode(2, []uint64{0, 1, 3}))
	// Timestamp pre-1970 with negative 32-bit nanoseconds (-500_000_000).
	secRef := appendAt(buf, bitsNode(32, []uint64{0x7fffffff, uint64(uint32(^uint32(10) + 1))})) // -10s
	nanoRef := appendAt(buf, bitsNode(32, []uint64{uint64(uint32(^uint32(500000000) + 1))}))
	tsRef := appendAt(buf, bitsNode(32, []uint64{secRef, nanoRef}))
	// Non-nullable 16-bit link value 0xFFFF -> -1.
	linkRef := appendAt(buf, bitsNode(16, []uint64{0xFFFF, 5}))
	data := buf.Bytes()

	t.Run("nullable bool", func(t *testing.T) {
		vals, err := decodeColumn(data, boolRef, Column{Name: "B", Type: TypeBool, Attr: AttrNullable}, 3)
		if err != nil {
			t.Fatalf("decodeColumn: %v", err)
		}
		if vals[0].Kind != KindBool || vals[0].B || vals[1].Kind != KindBool || !vals[1].B || !vals[2].IsNull() {
			t.Fatalf("got %+v", vals)
		}
	})

	t.Run("pre-1970 negative nanos", func(t *testing.T) {
		vals, err := decodeColumn(data, tsRef, Column{Name: "T", Type: TypeTimestamp, Attr: AttrNullable}, 1)
		if err != nil {
			t.Fatalf("decodeColumn: %v", err)
		}
		if vals[0].Kind != KindTimestamp || vals[0].I != -10 || vals[0].Nanos != -500000000 {
			t.Fatalf("got %+v, want I=-10 Nanos=-500000000", vals[0])
		}
	})

	t.Run("non-nullable link sign extension", func(t *testing.T) {
		vals, err := decodeColumn(data, linkRef, Column{Name: "L", Type: TypeLink}, 2)
		if err != nil {
			t.Fatalf("decodeColumn: %v", err)
		}
		if vals[0].Kind != KindLink || vals[0].I != -1 || vals[1].I != 5 {
			t.Fatalf("got %+v, want [-1, 5]", vals)
		}
	})

	t.Run("decodeColumn null slot returns nil without alloc", func(t *testing.T) {
		vals, err := decodeColumn(data, 0, Column{Name: "X", Type: TypeInt}, 10)
		if err != nil || vals != nil {
			t.Fatalf("got vals=%v err=%v, want nil, nil", vals, err)
		}
	})
}

func TestLazyRowSkipsUnsupportedColumnsAndZeroValue(t *testing.T) {
	var zero Row
	if _, err := zero.Get("X"); err == nil {
		t.Fatal("expected error on zero-value Row.Get")
	}

	buf := &bytes.Buffer{}
	buf.Write(make([]byte, fileHeaderSize))
	goodCol := appendAt(buf, bitsNode(16, []uint64{123}))
	dummySlot := appendAt(buf, ignoreNode([]byte("unsupported")))
	cluster := appendAt(buf, bitsNode(32, []uint64{3, goodCol, dummySlot, dummySlot, dummySlot}))

	specTypes := appendAt(buf, bitsNode(8, []uint64{uint64(TypeInt), uint64(TypeInt), uint64(typeMixed), uint64(typeTypedLink)}))
	specNames := appendAt(buf, multiplyNode(32, [][]byte{shortSlot(32, "Good"), shortSlot(32, "Dict"), shortSlot(32, "Mix"), shortSlot(32, "TLink")}))
	specAttrs := appendAt(buf, bitsNode(8, []uint64{0, uint64(AttrDictionary), 0, 0}))
	specKeys := appendAt(buf, bitsNode(32, []uint64{
		decodeColKeyVal(0, TypeInt, 0),
		decodeColKeyVal(1, TypeInt, AttrDictionary),
		decodeColKeyVal(2, typeMixed, 0),
		decodeColKeyVal(3, typeTypedLink, 0),
	}))
	specRef := appendAt(buf, bitsNode(16, []uint64{specTypes, specNames, specAttrs, 0, 0, specKeys}))
	tableTop := appendAt(buf, bitsNode(16, []uint64{specRef, 0, cluster, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}))
	groupNames := appendAt(buf, multiplyNode(32, [][]byte{shortSlot(32, "class_Lazy")}))
	groupTables := appendAt(buf, bitsNode(32, []uint64{tableTop}))
	groupRef := appendAt(buf, bitsNode(32, []uint64{groupNames, groupTables}))
	data := buf.Bytes()
	binary.LittleEndian.PutUint64(data[0:8], groupRef)
	copy(data[16:20], "T-DB")
	data[20] = supportedVersion

	f, err := FromBytes(data)
	if err != nil {
		t.Fatalf("FromBytes: %v", err)
	}
	r, err := f.Table("class_Lazy").Row(0)
	if err != nil {
		t.Fatalf("Row(0) should be lazy and succeed, got %v", err)
	}
	if v, err := r.Int64("Good"); err != nil || v != 123 {
		t.Fatalf("Good = %d, err=%v", v, err)
	}
	if _, err := r.Get("Dict"); err == nil || !strings.Contains(err.Error(), "dictionary") {
		t.Fatalf("expected unsupported dictionary error, got %v", err)
	}
	if _, err := r.Get("Mix"); err == nil || !strings.Contains(err.Error(), "Mixed") {
		t.Fatalf("expected unsupported Mixed error, got %v", err)
	}
	if _, err := r.Get("TLink"); err == nil || !strings.Contains(err.Error(), "TypedLink") {
		t.Fatalf("expected unsupported TypedLink error, got %v", err)
	}
	if got := typeTypedLink.String(); got != "TypedLink" {
		t.Fatalf("typeTypedLink.String() = %q, want TypedLink", got)
	}
	if _, err := readListItems(data, dummySlot, Column{Name: "TLinks", Type: typeTypedLink, Attr: AttrList}); err == nil || !strings.Contains(err.Error(), "TypedLink") {
		t.Fatalf("expected unsupported TypedLink list error, got %v", err)
	}
}

func TestCollectRowsOverflowGuards(t *testing.T) {
	buildWithRoot := func(makeRoot func(buf *bytes.Buffer) uint64) error {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		specTypes := appendAt(buf, bitsNode(8, []uint64{uint64(TypeInt)}))
		specNames := appendAt(buf, multiplyNode(32, [][]byte{shortSlot(32, "V")}))
		specAttrs := appendAt(buf, bitsNode(8, []uint64{0}))
		specKeys := appendAt(buf, bitsNode(32, []uint64{decodeColKeyVal(0, TypeInt, 0)}))
		specRef := appendAt(buf, bitsNode(16, []uint64{specTypes, specNames, specAttrs, 0, 0, specKeys}))
		root := makeRoot(buf)
		tableTop := appendAt(buf, bitsNode(16, []uint64{specRef, 0, root, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}))
		groupNames := appendAt(buf, multiplyNode(32, [][]byte{shortSlot(32, "class_T")}))
		groupTables := appendAt(buf, bitsNode(32, []uint64{tableTop}))
		groupRef := appendAt(buf, bitsNode(32, []uint64{groupNames, groupTables}))
		data := buf.Bytes()
		binary.LittleEndian.PutUint64(data[0:8], groupRef)
		copy(data[16:20], "T-DB")
		data[20] = supportedVersion
		_, err := FromBytes(data)
		return err
	}

	t.Run("tagged keys_ref rejected", func(t *testing.T) {
		err := buildWithRoot(func(buf *bytes.Buffer) uint64 {
			return appendAt(buf, bitsInnerNode32([]uint64{1, 3, 3, 0}))
		})
		if err == nil || !strings.Contains(err.Error(), "keys_ref") {
			t.Fatalf("expected keys_ref error, got %v", err)
		}
	})

	t.Run("untagged sub_tree_depth rejected", func(t *testing.T) {
		err := buildWithRoot(func(buf *bytes.Buffer) uint64 {
			return appendAt(buf, bitsInnerNode32([]uint64{0, 2, 3, 0}))
		})
		if err == nil || !strings.Contains(err.Error(), "untagged sub_tree_depth") {
			t.Fatalf("expected untagged depth error, got %v", err)
		}
	})

	t.Run("shift overflow rejected", func(t *testing.T) {
		err := buildWithRoot(func(buf *bytes.Buffer) uint64 {
			leaf := appendAt(buf, bitsNode(32, []uint64{3}))
			return appendAt(buf, bitsInnerNode32([]uint64{0, (8 << 1) | 1, 5, leaf, leaf}))
		})
		if err == nil || !strings.Contains(err.Error(), "shift depth") {
			t.Fatalf("expected shift depth error, got %v", err)
		}
	})

	t.Run("keyOffset addition overflow rejected", func(t *testing.T) {
		err := buildWithRoot(func(buf *bytes.Buffer) uint64 {
			keys := appendAt(buf, bitsNode(64, []uint64{math.MaxUint64}))
			leaf := appendAt(buf, bitsNode(32, []uint64{5})) // 2 rows: keyOffset + 1 overflows!
			return appendAt(buf, bitsInnerNode32([]uint64{keys, 3, 5, leaf}))
		})
		if err == nil || !strings.Contains(err.Error(), "overflow") {
			t.Fatalf("expected overflow error, got %v", err)
		}
	})
}

func TestAlignmentAndHeaderBounds(t *testing.T) {
	data := make([]byte, 64)
	for _, off := range []uint64{0, 8, 16, 25, 31, 33} {
		if _, _, err := nodeAt(data, off); err == nil {
			t.Fatalf("nodeAt(%#x) succeeded, want alignment/header bounds error", off)
		}
		if _, err := nodeHeaderAt(data, off); err == nil {
			t.Fatalf("nodeHeaderAt(%#x) succeeded, want alignment/header bounds error", off)
		}
	}
}

func TestStringRefAmplificationBudgetAndSizeCheck(t *testing.T) {
	buf := &bytes.Buffer{}
	buf.Write(make([]byte, fileHeaderSize))
	// A 16-byte string repeated 100 times -> 1600 bytes total.
	big := appendAt(buf, ignoreNode([]byte("0123456789abcdef")))
	refs := make([]uint64, 100)
	for i := range refs {
		refs[i] = big
	}
	arr := appendAt(buf, bitsNode(32, refs))
	multiBad := appendAt(buf, multiplyNode(16, [][]byte{shortSlot(16, "a"), shortSlot(16, "b")}))
	multiRef := appendAt(buf, bitsNode(32, []uint64{multiBad}))
	data := buf.Bytes()

	vals, err := readStringLeaf(data, arr, false)
	if err != nil || len(vals) != 100 || vals[99].S != "0123456789abcdef" {
		t.Fatalf("cached repeated refs: len=%d err=%v", len(vals), err)
	}
	if _, err := readStringLeaf(data, multiRef, false); err == nil {
		t.Fatal("expected error for per-row multiply ref with size != 1")
	}
}

func TestListTimestampAndUUID(t *testing.T) {
	buf := &bytes.Buffer{}
	buf.Write(make([]byte, fileHeaderSize))
	sec := appendAt(buf, bitsNode(32, []uint64{0x7fffffff, 100, 200}))
	nsec := appendAt(buf, bitsNode(32, []uint64{10, 20}))
	tsList := appendAt(buf, bitsNode(32, []uint64{sec, nsec}))
	u := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	uuidList := appendAt(buf, fixedBytesNode(uuidBlockPayload([][]byte{u}, nil)))
	data := buf.Bytes()

	tsVals, err := readListItems(data, tsList, Column{Name: "Ts", Type: TypeTimestamp, Attr: AttrList})
	if err != nil || len(tsVals) != 2 || tsVals[0].I != 100 || tsVals[1].Nanos != 20 {
		t.Fatalf("List<Timestamp>: got %+v err=%v", tsVals, err)
	}
	uVals, err := readListItems(data, uuidList, Column{Name: "Ids", Type: TypeUUID, Attr: AttrList})
	if err != nil || len(uVals) != 1 || uVals[0].S != "0102030405060708090a0b0c0d0e0f10" {
		t.Fatalf("List<UUID>: got %+v err=%v", uVals, err)
	}

	t.Run("multi-leaf B+Tree Timestamp column and list", func(t *testing.T) {
		mb := &bytes.Buffer{}
		mb.Write(make([]byte, fileHeaderSize))
		sec1 := appendAt(mb, bitsNode(32, []uint64{0x7fffffff, 100, 0x7fffffff}))
		nsec1 := appendAt(mb, bitsNode(32, []uint64{10, 0}))
		leaf1 := appendAt(mb, bitsNode(32, []uint64{sec1, nsec1}))
		sec2 := appendAt(mb, bitsNode(32, []uint64{0x7fffffff, 200, 300}))
		nsec2 := appendAt(mb, bitsNode(32, []uint64{20, 30}))
		leaf2 := appendAt(mb, bitsNode(32, []uint64{sec2, nsec2}))
		tree := appendAt(mb, bitsInnerNode32([]uint64{bptreeCompactMeta, leaf1, leaf2, 9}))
		mdata := mb.Bytes()

		out := make([]Value, 4)
		if err := decodeTimestampColumn(mdata, tree, out); err != nil {
			t.Fatalf("decodeTimestampColumn(B+Tree): %v", err)
		}
		if out[0].I != 100 || out[0].Nanos != 10 || !out[1].IsNull() || out[2].I != 200 || out[2].Nanos != 20 || out[3].I != 300 || out[3].Nanos != 30 {
			t.Fatalf("decodeTimestampColumn(B+Tree) got %+v", out)
		}

		// List<Timestamp> across multiple leaves.
		listVals, err := readListItems(mdata, tree, Column{Name: "Ts", Type: TypeTimestamp, Attr: AttrList})
		if err != nil || len(listVals) != 4 {
			t.Fatalf("readListItems(B+Tree Timestamp): len=%d err=%v", len(listVals), err)
		}
		if listVals[0].I != 100 || !listVals[1].IsNull() || listVals[2].I != 200 || listVals[3].I != 300 || listVals[3].Nanos != 30 {
			t.Fatalf("readListItems(B+Tree Timestamp) got %+v", listVals)
		}

		// Budget enforcement across leaves.
		budget := 3
		if _, err := readTimestampListLeaf(mdata, tree, &budget); err == nil {
			t.Fatal("expected budget exceeded error for multi-leaf List<Timestamp>")
		}
	})
}

func TestElementBitsNoOverflow(t *testing.T) {
	for _, w := range []uint8{8, 16, 32, 64} {
		h := nodeHeader{wtype: wtypeMultiply, width: w}
		if got := elementBits(h); got != 64 {
			t.Fatalf("elementBits(width=%d) = %d, want 64", w, got)
		}
	}
}

func TestOpenHappyPathAndNonRegular(t *testing.T) {
	fix := buildFixture()
	dir := t.TempDir()
	path := filepath.Join(dir, "client.realm")
	if err := os.WriteFile(path, fix.data, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if len(f.Tables()) != 2 {
		t.Fatalf("tables = %d, want 2", len(f.Tables()))
	}
	if _, err := Open(dir); err == nil {
		t.Fatal("expected error when opening a directory")
	}
}

func TestRowColumnAttr(t *testing.T) {
	fix := buildFixture()
	f, err := FromBytes(fix.data)
	if err != nil {
		t.Fatal(err)
	}
	r, err := f.Table("class_Test").Row(0)
	if err != nil {
		t.Fatal(err)
	}
	if attr, ok := r.ColumnAttr("Count"); !ok || attr&AttrNullable == 0 {
		t.Fatalf("ColumnAttr(Count) = (%#x, %v), want a nullable column", attr, ok)
	}
	if attr, ok := r.ColumnAttr("Flag"); !ok || attr&AttrNullable != 0 {
		t.Fatalf("ColumnAttr(Flag) = (%#x, %v), want a non-nullable column", attr, ok)
	}
	if _, ok := r.ColumnAttr("Missing"); ok {
		t.Fatal("ColumnAttr(Missing) reported a missing column as present")
	}
	var empty Row
	if _, ok := empty.ColumnAttr("Count"); ok {
		t.Fatal("ColumnAttr on an empty Row reported a column as present")
	}
}

func TestConcurrentTableRowAccess(t *testing.T) {
	fix := buildFixture()
	f, err := FromBytes(fix.data)
	if err != nil {
		t.Fatal(err)
	}
	tbl := f.Table("class_Test")
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for iter := 0; iter < 50; iter++ {
				for i := 0; i < tbl.RowCount(); i++ {
					r, err := tbl.Row(i)
					if err != nil {
						t.Errorf("Row(%d): %v", i, err)
						return
					}
					for _, col := range tbl.Columns {
						if _, err := r.Get(col.Name); err != nil {
							t.Errorf("Get(%q): %v", col.Name, err)
							return
						}
					}
				}
			}
		}()
	}
	wg.Wait()
}

func TestStringColumnStopsAfterOutFull(t *testing.T) {
	buf := &bytes.Buffer{}
	buf.Write(make([]byte, fileHeaderSize))

	// First leaf provides the single row's value; trailing leaves are oversized
	// zero-width bit arrays that would error (and waste work) if decoded.
	goodLeaf := appendAt(buf, multiplyNode(16, [][]byte{shortSlot(16, "ok")}))
	const extraLeaves = 300
	// BPlusTreeInner elems: [compactMeta, goodLeaf, extraLeaves..., tagged tree size].
	children := make([]uint64, 0, extraLeaves+3)
	children = append(children, bptreeCompactMeta) // elem[0]: compact meta, skipped
	children = append(children, goodLeaf)
	for i := 0; i < extraLeaves; i++ {
		children = append(children, appendAt(buf, makeHeader(false, wtypeBits, 0, 0xFFFFFF)))
	}
	children = append(children, 3) // last elem: tagged tree size, skipped
	strRoot := appendAt(buf, bitsInnerNode32(children))

	cluster := appendAt(buf, bitsNode(32, []uint64{3, strRoot})) // 1 row tagged
	typRef := appendAt(buf, bitsNode(8, []uint64{uint64(TypeString)}))
	nameRef := appendAt(buf, multiplyNode(32, [][]byte{shortSlot(32, "Name")}))
	attrRef := appendAt(buf, bitsNode(8, []uint64{uint64(AttrNullable)}))
	keyRef := appendAt(buf, bitsNode(32, []uint64{decodeColKeyVal(0, TypeString, AttrNullable)}))
	specRef := appendAt(buf, bitsNode(16, []uint64{typRef, nameRef, attrRef, 0, 0, keyRef}))
	tableTop := appendAt(buf, bitsNode(16, []uint64{specRef, 0, cluster, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}))
	groupNames := appendAt(buf, multiplyNode(64, [][]byte{shortSlot(64, "class_One")}))
	groupTables := appendAt(buf, bitsNode(32, []uint64{tableTop}))
	groupRef := appendAt(buf, bitsNode(32, []uint64{groupNames, groupTables}))

	data := buf.Bytes()
	binary.LittleEndian.PutUint64(data[0:8], groupRef)
	binary.LittleEndian.PutUint64(data[8:16], uint64(len(data)))
	copy(data[16:20], "T-DB")
	data[20] = supportedVersion

	f, err := FromBytes(data)
	if err != nil {
		t.Fatalf("FromBytes: %v", err)
	}
	r, err := f.Table("class_One").Row(0)
	if err != nil {
		t.Fatalf("Row(0): %v", err)
	}
	got, err := r.String("Name")
	if err != nil {
		t.Fatalf("Row.String(Name) decoded past len(out): %v", err)
	}
	if got != "ok" {
		t.Fatalf("Name = %q, want %q", got, "ok")
	}
}

func FuzzFromBytes(f *testing.F) {
	fix := buildFixture()
	f.Add(fix.data)
	f.Add([]byte("T-DB"))
	f.Fuzz(func(t *testing.T, data []byte) {
		db, err := FromBytes(data)
		if err != nil {
			return
		}
		for _, tbl := range db.Tables() {
			limit := tbl.RowCount()
			if limit > 32 {
				limit = 32
			}
			for i := 0; i < limit; i++ {
				r, err := tbl.Row(i)
				if err != nil {
					continue
				}
				for _, col := range tbl.Columns {
					_, _ = r.Get(col.Name)
				}
			}
		}
	})
}

// wrapRawNode wraps a raw header+payload into an aligned test buffer with a
// valid Realm file header.
func wrapRawNode(node []byte) ([]byte, uint64) {
	buf := &bytes.Buffer{}
	buf.Write(make([]byte, fileHeaderSize))
	off := appendAt(buf, node)
	data := buf.Bytes()
	binary.LittleEndian.PutUint64(data[0:8], off)
	copy(data[16:20], "T-DB")
	data[20] = supportedVersion
	return data, off
}

func TestAllocationBudgetAmplification(t *testing.T) {
	t.Run("zero payload multiply array cannot allocate beyond shared budget", func(t *testing.T) {
		// nodeAt permits multiply width=0 only for short-string leaves; integer
		// arrays with width=0,size>0 must still be rejected.
		data, off := wrapRawNode(makeHeader(false, wtypeMultiply, 0, 0xFFFFFF))
		if _, _, err := nodeAt(data, off); err != nil {
			t.Fatalf("nodeAt should defer multiply width=0 handling to leaf readers: %v", err)
		}
		if _, err := readArray(data, off); err == nil {
			t.Fatal("integer readArray must still reject width=0 multiply array")
		}
	})

	t.Run("small bit-packed array element budget shared across arrays", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		// A 1-bit packed array of 1M elements occupies only 128 KiB in the file
		// but decodes to 8 MiB of uint64. With ~40 such nodes (~5 MiB file) the
		// per-node payload check passes while total decoded uint64 exceeds 256 MiB.
		elems := make([]uint64, 1<<20)
		node := bitsNode(1, elems)
		var offs []uint64
		for i := 0; i < 40; i++ {
			offs = append(offs, appendAt(buf, node))
		}
		data := buf.Bytes()
		b := newParseBudget(len(data))
		allowed := 0
		for _, off := range offs {
			if _, err := readArrayB(data, off, b); err != nil {
				if strings.Contains(err.Error(), "budget") {
					goto done
				}
				t.Fatalf("unexpected non-budget error: %v", err)
			}
			allowed++
		}
	done:
		if allowed == len(offs) {
			t.Fatalf("expected shared slice budget to stop before all 40 large arrays, decoded %d", allowed)
		}
	})

	t.Run("short string leaf h.size allocation checked before make", func(t *testing.T) {
		// Direct width=0 nullable short-string leaf: 0 payload bytes, size huge.
		// Budget must reject before allocating ~80-byte Value elements per slot.
		b := &parseBudget{maxCache: 16}
		b.sliceBytes.Store(1 << 20) // 1 MiB budget
		b.strBytes.Store(1 << 20)
		data, off := wrapRawNode(makeHeader(false, wtypeMultiply, 0, 0xFFFFFF))
		if _, err := readStringLeafModeLimitB(data, off, true, false, 0, false, b); err == nil || !strings.Contains(err.Error(), "budget") {
			t.Fatalf("expected budget error for huge width=0 short string leaf, got %v", err)
		}

		// Non-nullable width=0 huge leaf likewise bounded.
		if _, err := readStringLeafModeLimitB(data, off, false, false, 0, false, b); err == nil || !strings.Contains(err.Error(), "budget") {
			t.Fatalf("expected budget error for huge non-nullable width=0 leaf, got %v", err)
		}
	})

	t.Run("cross-leaf shared string refs reuse cache and bound new bytes", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		// Two different short string payloads (width 64) referenced by per-row
		// arrays across many leaves. The shared cache prevents re-copying when
		// the same node is referenced from many leaves, while distinct strings
		// are charged against shared strBytes.
		sA := appendAt(buf, multiplyNode(64, [][]byte{shortSlot(64, strings.Repeat("a", 63))}))
		sB := appendAt(buf, multiplyNode(64, [][]byte{shortSlot(64, strings.Repeat("b", 63))}))
		leaf1 := appendAt(buf, bitsNode(32, []uint64{sA, sB, sA, sB}))
		leaf2 := appendAt(buf, bitsNode(32, []uint64{sB, sA, sB, sA}))
		data := buf.Bytes()

		b := newParseBudget(len(data))
		b.strBytes.Store(130) // fits two unique 63-byte strings once, not four uncached copies
		v1, err := readStringLeafModeLimitB(data, leaf1, false, false, 0, false, b)
		if err != nil {
			t.Fatalf("first leaf should succeed using cached second ref: %v", err)
		}
		if len(v1) != 4 || v1[0].S == "" || v1[1].S == "" {
			t.Fatalf("unexpected values: %+v", v1)
		}
		// Second leaf hits cache only -> must succeed despite exhausted strBytes.
		v2, err := readStringLeafModeLimitB(data, leaf2, false, false, 0, false, b)
		if err != nil || len(v2) != 4 {
			t.Fatalf("cached refs across leaves should not consume more string bytes: %v", err)
		}

	})

	t.Run("distinct per-row string refs across leaves hit shared strBytes budget", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		var leafRefs []uint64
		for i := 0; i < 8; i++ {
			raw := appendAt(buf, ignoreNode([]byte(strings.Repeat(string(rune('a'+i)), 4096))))
			leafRefs = append(leafRefs, appendAt(buf, bitsNode(32, []uint64{raw})))
		}
		b := newParseBudget(1024)
		b.strBytes.Store(10000) // fits ~2 unique 4KB strings, not 8
		allowed := 0
		for _, lr := range leafRefs {
			_, err := readStringLeafModeLimitB(buf.Bytes(), lr, false, false, 0, false, b)
			if err != nil {
				if strings.Contains(err.Error(), "budget") {
					break
				}
				t.Fatalf("unexpected error: %v", err)
			}
			allowed++
		}
		if allowed >= len(leafRefs) || allowed == 0 {
			t.Fatalf("expected shared strBytes to stop between 1 and %d leaves, got %d", len(leafRefs)-1, allowed)
		}
	})

	t.Run("UUID list budget checked before decoding full leaf", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		// One large leaf with 800 UUIDs (100 full 129-byte blocks = 12900 bytes).
		uuids := make([][]byte, 800)
		for i := range uuids {
			uuids[i] = make([]byte, 16)
		}
		payload := uuidBlockPayload(uuids, nil)
		leaf := appendAt(buf, fixedBytesNode(payload))
		data := buf.Bytes()
		rem := 100 // tiny budget; payload decoding previously built 800 Values first
		vals, err := readUUIDListLeaf(data, leaf, &rem)
		if err == nil || !strings.Contains(err.Error(), "budget") || vals != nil {
			t.Fatalf("expected early budget error before allocating UUID values, got len=%d err=%v", len(vals), err)
		}
		// Elements are deducted atomically per block as they are reserved, so the
		// budget is partially consumed when the next block exceeds it.
		if rem < 0 || rem >= 100 {
			t.Fatalf("remaining budget after rejected leaf = %d, want partially deducted in [0, 100)", rem)
		}
	})
}

func TestWidthZeroShortStringLeaves(t *testing.T) {
	buf := &bytes.Buffer{}
	buf.Write(make([]byte, fileHeaderSize))
	w0Size4 := appendAt(buf, makeHeader(false, wtypeMultiply, 0, 4))
	w0Size0 := appendAt(buf, makeHeader(false, wtypeMultiply, 0, 0))
	innerBad := appendAt(buf, append([]byte("x"), makeHeader(true, wtypeMultiply, 0, 3)...))
	_ = innerBad
	data := buf.Bytes()

	t.Run("nodeAt accepts width zero size positive multiply", func(t *testing.T) {
		h, payload, err := nodeAt(data, w0Size4)
		if err != nil || h.width != 0 || h.size != 4 || len(payload) != 0 {
			t.Fatalf("nodeAt: h=%+v payload=%d err=%v", h, len(payload), err)
		}
	})

	t.Run("nullable scalar string column all NULL", func(t *testing.T) {
		out := make([]Value, 4)
		if err := decodeStringColumn(data, w0Size4, true, false, out); err != nil {
			t.Fatalf("decodeStringColumn: %v", err)
		}
		for i, v := range out {
			if !v.IsNull() {
				t.Fatalf("out[%d] = %+v, want KindNull", i, v)
			}
		}
	})

	t.Run("non-nullable scalar string column all empty string", func(t *testing.T) {
		vals, err := readStringLeaf(data, w0Size4, false)
		if err != nil {
			t.Fatalf("readStringLeaf: %v", err)
		}
		if len(vals) != 4 {
			t.Fatalf("len=%d, want 4", len(vals))
		}
		for i, v := range vals {
			if v.Kind != KindString || v.S != "" {
				t.Fatalf("vals[%d] = %+v, want KindString empty", i, v)
			}
		}
	})

	t.Run("list of string width zero leaf", func(t *testing.T) {
		rem := 4
		vals, err := readStringLeafValuesBudget(data, w0Size4, true, false, &rem)
		if err != nil || len(vals) != 4 || rem != 0 {
			t.Fatalf("nullable list: len=%d rem=%d err=%v", len(vals), rem, err)
		}
		for _, v := range vals {
			if !v.IsNull() {
				t.Fatalf("list element = %+v, want null", v)
			}
		}
		rem = 4
		vals, err = readStringLeafValuesBudget(data, w0Size4, false, false, &rem)
		if err != nil || len(vals) != 4 || rem != 0 {
			t.Fatalf("non-nullable list: len=%d rem=%d err=%v", len(vals), rem, err)
		}
		for _, v := range vals {
			if v.Kind != KindString || v.S != "" {
				t.Fatalf("list element = %+v, want empty string", v)
			}
		}
	})

	t.Run("limit caps width zero output and size zero returns empty", func(t *testing.T) {
		vals, err := readStringLeafModeLimit(data, w0Size4, true, false, 2, false)
		if err != nil || len(vals) != 2 {
			t.Fatalf("limit=2: len=%d err=%v", len(vals), err)
		}
		vals, err = readStringLeaf(data, w0Size0, true)
		if err != nil || len(vals) != 0 {
			t.Fatalf("size=0: len=%d err=%v", len(vals), err)
		}
	})

	t.Run("end-to-end FromBytes and lazy Row.Get for all-null string column", func(t *testing.T) {
		fb := &bytes.Buffer{}
		fb.Write(make([]byte, fileHeaderSize))
		nullLeaf := appendAt(fb, makeHeader(false, wtypeMultiply, 0, 3))
		emptyLeaf := appendAt(fb, makeHeader(false, wtypeMultiply, 0, 3))
		cluster := appendAt(fb, bitsNode(32, []uint64{7, nullLeaf, emptyLeaf})) // 3 rows tagged
		typRef := appendAt(fb, bitsNode(8, []uint64{uint64(TypeString), uint64(TypeString)}))
		nameRef := appendAt(fb, multiplyNode(32, [][]byte{shortSlot(32, "NullableS"), shortSlot(32, "EmptyS")}))
		attrRef := appendAt(fb, bitsNode(8, []uint64{uint64(AttrNullable), 0}))
		keyRef := appendAt(fb, bitsNode(32, []uint64{
			decodeColKeyVal(0, TypeString, AttrNullable),
			decodeColKeyVal(1, TypeString, 0),
		}))
		specRef := appendAt(fb, bitsNode(16, []uint64{typRef, nameRef, attrRef, 0, 0, keyRef}))
		tableTop := appendAt(fb, bitsNode(16, []uint64{specRef, 0, cluster, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}))
		groupNames := appendAt(fb, multiplyNode(32, [][]byte{shortSlot(32, "class_W0")}))
		groupTables := appendAt(fb, bitsNode(32, []uint64{tableTop}))
		groupRef := appendAt(fb, bitsNode(32, []uint64{groupNames, groupTables}))
		fdata := fb.Bytes()
		binary.LittleEndian.PutUint64(fdata[0:8], groupRef)
		copy(fdata[16:20], "T-DB")
		fdata[20] = supportedVersion

		f, err := FromBytes(fdata)
		if err != nil {
			t.Fatalf("FromBytes: %v", err)
		}
		tbl := f.Table("class_W0")
		if tbl == nil || tbl.RowCount() != 3 {
			t.Fatalf("table=%v rows=%d", tbl, tbl.RowCount())
		}
		for i := 0; i < 3; i++ {
			r, err := tbl.Row(i)
			if err != nil {
				t.Fatal(err)
			}
			if v, err := r.Get("NullableS"); err != nil || !v.IsNull() {
				t.Fatalf("row %d NullableS = %+v err=%v", i, v, err)
			}
			if s, err := r.String("EmptyS"); err != nil || s != "" {
				t.Fatalf("row %d EmptyS = %q err=%v", i, s, err)
			}
		}
	})
}

func TestCompactAndIgnoreStringBudgetSharing(t *testing.T) {
	t.Run("many compact leaves sharing same blob reuse cache without recopying", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		// 1 compact string entry of ~64 KiB (one string element, repeated via refs).
		blobBytes := bytes.Repeat([]byte("x"), 64<<10)
		blob := appendAt(buf, ignoreNode(append(blobBytes, 0)))
		offs := appendAt(buf, bitsNode(32, []uint64{uint64(len(blobBytes) + 1)}))

		// Build a string B+tree whose children are many distinct compact leaf
		// nodes (distinct file offsets so duplicate-node guards do not fire)
		// all pointing to the SAME offsets/blob pair. Note h.size must be 2 or 3
		// for compact refs detection, so width 32 refs of len 2 are used.
		const numLeaves = 64 // 64 x 64 KiB = 4 MiB if recopied per leaf
		children := []uint64{bptreeCompactMeta}
		for i := 0; i < numLeaves; i++ {
			children = append(children, appendAt(buf, bitsNode(32, []uint64{offs, blob})))
		}
		children = append(children, (uint64(numLeaves)<<1)|1)
		root := appendAt(buf, bitsInnerNode32(children))
		data := buf.Bytes()

		// Budget fits only 2 blobs' worth of string copies (128 KiB); without a
		// cross-leaf compact cache all 64 leaves (4 MiB) would exceed strBytes.
		b := newParseBudget(len(data))
		b.strBytes.Store(128 << 10)
		out := make([]Value, numLeaves)
		if err := decodeStringColumnB(data, root, true, false, out, b); err != nil {
			t.Fatalf("shared compact blob decoded repeatedly instead of cached: %v", err)
		}
		for i, v := range out {
			if v.Kind != KindString || len(v.S) != len(blobBytes) {
				t.Fatalf("out[%d] len=%d kind=%v", i, len(v.S), v.Kind)
			}
		}
	})

	t.Run("distinct compact blobs charged against strBytes before copying", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		var children []uint64
		children = append(children, bptreeCompactMeta)
		const numBlobs = 16
		for i := 0; i < numBlobs; i++ {
			chunk := bytes.Repeat([]byte{byte('a' + i)}, 16<<10)
			blob := appendAt(buf, ignoreNode(chunk))
			offs := appendAt(buf, bitsNode(32, []uint64{uint64(len(chunk))}))
			children = append(children, appendAt(buf, bitsNode(32, []uint64{offs, blob})))
		}
		children = append(children, (uint64(numBlobs)<<1)|1)
		root := appendAt(buf, bitsInnerNode32(children))
		data := buf.Bytes()

		b := newParseBudget(len(data))
		b.strBytes.Store(64 << 10) // fits 4 x 16 KiB, far short of 16
		out := make([]Value, numBlobs)
		err := decodeStringColumnB(data, root, false, false, out, b)
		if err == nil || !strings.Contains(err.Error(), "budget") {
			t.Fatalf("expected strBytes budget rejection for many distinct compact blobs, got %v", err)
		}
	})

	t.Run("direct wtypeIgnore leaf string copies charged to strBytes", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		ignoreRef := appendAt(buf, ignoreNode(bytes.Repeat([]byte("q"), 32<<10)))
		data := buf.Bytes()

		b := newParseBudget(len(data))
		b.strBytes.Store(10 << 10) // 10 KiB < 32 KiB single string
		if _, err := readStringLeafModeLimitB(data, ignoreRef, false, false, 0, false, b); err == nil || !strings.Contains(err.Error(), "budget") {
			t.Fatalf("expected direct wtypeIgnore leaf to exceed strBytes budget, got %v", err)
		}

		// With sufficient budget it decodes, and repeated reads via ref cache do not re-charge.
		b2 := newParseBudget(len(data))
		b2.strBytes.Store(40 << 10)
		if _, err := readStringLeafModeLimitB(data, ignoreRef, false, false, 0, false, b2); err != nil {
			t.Fatalf("first read: %v", err)
		}
		for i := 0; i < 10; i++ {
			if _, err := readStringLeafModeLimitB(data, ignoreRef, false, false, 0, false, b2); err != nil {
				t.Fatalf("cached read %d should not consume strBytes: %v", i, err)
			}
		}
	})
}

func TestReadStableSnapshotHeaderValidation(t *testing.T) {
	makeHeader := func(magic string, version byte) []byte {
		h := make([]byte, fileHeaderSize)
		copy(h[16:20], magic)
		h[20] = version
		return h
	}
	for _, tc := range []struct {
		name    string
		magic   string
		version byte
		wantErr string
	}{
		{"bad magic", "BAD!", supportedVersion, "magic"},
		{"unsupported version", "T-DB", supportedVersion + 1, "version"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "client.realm")
			if err := os.WriteFile(path, makeHeader(tc.magic, tc.version), 0o600); err != nil {
				t.Fatal(err)
			}
			data, _, retry, err := readStableSnapshot(path)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("readStableSnapshot error = %v, want error containing %q", err, tc.wantErr)
			}
			if retry || data != nil {
				t.Fatalf("readStableSnapshot returned data len=%d retry=%v, want nil,false", len(data), retry)
			}
			if _, err := Open(path); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Open error = %v, want error containing %q", err, tc.wantErr)
			}
		})
	}

	t.Run("valid header still reads the full snapshot", func(t *testing.T) {
		fix := buildFixture()
		path := filepath.Join(t.TempDir(), "client.realm")
		if err := os.WriteFile(path, fix.data, 0o600); err != nil {
			t.Fatal(err)
		}
		data, _, retry, err := readStableSnapshot(path)
		if err != nil || retry || len(data) != len(fix.data) {
			t.Fatalf("readStableSnapshot valid header: data len=%d want=%d retry=%v err=%v", len(data), len(fix.data), retry, err)
		}
		if _, err := Open(path); err != nil {
			t.Fatalf("Open valid header: %v", err)
		}
	})
}

func TestReadStableSnapshotRejectsOversizedFile(t *testing.T) {
	fix := buildFixture()
	path := filepath.Join(t.TempDir(), "client.realm")
	if err := os.WriteFile(path, fix.data, 0o600); err != nil {
		t.Fatal(err)
	}
	// Keep a valid Realm header while extending the file beyond the snapshot
	// limit; the size check must reject it before allocating or reading it.
	if err := os.Truncate(path, maxRealmFileSize+1); err != nil {
		t.Fatal(err)
	}

	data, _, retry, err := readStableSnapshot(path)
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("readStableSnapshot error = %v, want oversized-file error", err)
	}
	if retry || data != nil {
		t.Fatalf("readStableSnapshot returned data len=%d retry=%v, want nil,false", len(data), retry)
	}
	if _, err := Open(path); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("Open error = %v, want oversized-file error", err)
	}
}

func TestCheckRealmSnapshotSizeBoundaries(t *testing.T) {
	const wantLimit int64 = 2 << 30
	if maxRealmFileSize != wantLimit {
		t.Fatalf("maxRealmFileSize = %d, want %d (2 GiB)", maxRealmFileSize, wantLimit)
	}
	for _, tc := range []struct {
		name    string
		size    int64
		wantErr string
	}{
		{"zero", 0, "file too small"},
		{"just below header", fileHeaderSize - 1, "file too small"},
		{"exact header", fileHeaderSize, ""},
		{"below 2 GiB limit", maxRealmFileSize - 1, ""},
		{"exact 2 GiB limit", maxRealmFileSize, ""},
		{"above 2 GiB limit", maxRealmFileSize + 1, "too large"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkRealmSnapshotSize(tc.size)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("checkRealmSnapshotSize(%d) error = %v, want nil", tc.size, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("checkRealmSnapshotSize(%d) error = %v, want containing %q", tc.size, err, tc.wantErr)
			}
		})
	}
}

func TestReadStableSnapshotRetriesWhenHeaderChanges(t *testing.T) {
	fix := buildFixture()
	path := filepath.Join(t.TempDir(), "client.realm")
	invalid := append([]byte(nil), fix.data...)
	copy(invalid[16:20], "BAD!")
	if err := os.WriteFile(path, invalid, 0o600); err != nil {
		t.Fatal(err)
	}

	var hookErr error
	data, _, retry, err := readStableSnapshotWith(path, func() {
		hookErr = os.WriteFile(path, fix.data, 0o600)
	})
	if hookErr != nil {
		t.Fatalf("rewrite hook: %v", hookErr)
	}
	if err == nil || !strings.Contains(err.Error(), "header changed") {
		t.Fatalf("readStableSnapshotWith error = %v, want transient-header retry", err)
	}
	if !retry || data != nil {
		t.Fatalf("readStableSnapshotWith returned data len=%d retry=%v, want nil,true", len(data), retry)
	}

	// The next read observes the rewritten, valid snapshot.
	if data, _, retry, err := readStableSnapshot(path); err != nil || retry || len(data) != len(fix.data) {
		t.Fatalf("settled read: data len=%d want=%d retry=%v err=%v", len(data), len(fix.data), retry, err)
	}
}

func TestOpenRetriesTransientInvalidHeader(t *testing.T) {
	fix := buildFixture()
	path := filepath.Join(t.TempDir(), "client.realm")
	invalid := append([]byte(nil), fix.data...)
	copy(invalid[16:20], "BAD!")
	if err := os.WriteFile(path, invalid, 0o600); err != nil {
		t.Fatal(err)
	}

	calls := 0
	var hookErr error
	readSnapshot := func(p string) ([]byte, [fileHeaderSize]byte, bool, error) {
		calls++
		var hook func()
		if calls == 1 {
			hook = func() {
				hookErr = os.WriteFile(p, fix.data, 0o600)
			}
		}
		return readStableSnapshotWith(p, hook)
	}
	f, err := openWithReader(path, readSnapshot)
	if hookErr != nil {
		t.Fatalf("rewrite hook: %v", hookErr)
	}
	if err != nil {
		t.Fatalf("openWithReader: %v", err)
	}
	if calls != 2 {
		t.Fatalf("snapshot read attempts = %d, want 2 (one transient failure then success)", calls)
	}
	if f.Table("class_Test") == nil {
		t.Fatal("missing class_Test after transient header retry")
	}
}

func TestColumnTypeWhitelistAndShortColumnErrors(t *testing.T) {
	t.Run("short scalar column", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		leaf := appendAt(buf, bitsNode(32, []uint64{7}))
		if _, err := decodeColumn(buf.Bytes(), leaf, Column{Name: "N", Type: TypeInt}, 2); err == nil || !strings.Contains(err.Error(), "truncated") {
			t.Fatalf("short scalar column error = %v, want truncation corruption error", err)
		}
	})

	t.Run("short string column", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		leaf := appendAt(buf, multiplyNode(16, [][]byte{shortSlot(16, "a")}))
		if _, err := decodeColumn(buf.Bytes(), leaf, Column{Name: "S", Type: TypeString}, 2); err == nil || !strings.Contains(err.Error(), "string column truncated") {
			t.Fatalf("short string column error = %v, want truncation corruption error", err)
		}
	})

	t.Run("short timestamp column", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		sec := appendAt(buf, bitsNode(32, []uint64{0x7fffffff, 100}))
		nano := appendAt(buf, bitsNode(32, []uint64{0}))
		tsRef := appendAt(buf, bitsNode(32, []uint64{sec, nano}))
		if _, err := decodeColumn(buf.Bytes(), tsRef, Column{Name: "T", Type: TypeTimestamp}, 2); err == nil || !strings.Contains(err.Error(), "timestamp column truncated") {
			t.Fatalf("short timestamp column error = %v, want truncation corruption error", err)
		}
	})

	t.Run("unknown scalar column type rejected", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		leaf := appendAt(buf, bitsNode(32, []uint64{1}))
		if _, err := decodeColumn(buf.Bytes(), leaf, Column{Name: "X", Type: ColumnType(0x3F)}, 1); err == nil || !strings.Contains(err.Error(), "unsupported column type Unknown(63)") {
			t.Fatalf("unknown scalar column error = %v, want unsupported column type error", err)
		}
	})

	t.Run("unknown list element type rejected", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		item := appendAt(buf, bitsNode(8, []uint64{1}))
		outer := appendAt(buf, bitsNode(32, []uint64{item}))
		col := Column{Name: "X", Type: ColumnType(0x3F), Attr: AttrList}
		if _, err := decodeColumn(buf.Bytes(), outer, col, 1); err == nil || !strings.Contains(err.Error(), "unsupported list element type Unknown(63)") {
			t.Fatalf("unknown list element error = %v, want unsupported list element type error", err)
		}
	})

	t.Run("backlink column rejected explicitly", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		leaf := appendAt(buf, bitsNode(32, []uint64{1}))
		if _, err := decodeColumn(buf.Bytes(), leaf, Column{Name: "BL", Type: TypeBackLink}, 1); err == nil || !strings.Contains(err.Error(), "unsupported column type BackLink") {
			t.Fatalf("backlink column error = %v, want unsupported column type BackLink", err)
		}
	})
}

func TestParseBudgetSharedByScalarAndTimestampColumns(t *testing.T) {
	t.Run("scalar column charges shared parseBudget for leaf traversal", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		leaf := appendAt(buf, bitsNode(32, []uint64{7}))
		data := buf.Bytes()

		b := newParseBudget(len(data))
		b.sliceBytes.Store(1)
		out := make([]Value, 1)
		if err := decodeScalarColumnB(data, leaf, TypeInt, false, out, b); err == nil || !strings.Contains(err.Error(), "budget") {
			t.Fatalf("decodeScalarColumnB error = %v, want shared slice budget error", err)
		}
	})

	t.Run("timestamp column charges shared parseBudget for leaf traversal", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		sec := appendAt(buf, bitsNode(32, []uint64{0x7fffffff, 100}))
		nano := appendAt(buf, bitsNode(32, []uint64{0}))
		tsRef := appendAt(buf, bitsNode(32, []uint64{sec, nano}))
		data := buf.Bytes()

		b := newParseBudget(len(data))
		b.sliceBytes.Store(1)
		out := make([]Value, 1)
		if err := decodeTimestampColumnB(data, tsRef, out, b); err == nil || !strings.Contains(err.Error(), "budget") {
			t.Fatalf("decodeTimestampColumnB error = %v, want shared slice budget error", err)
		}
	})
}

func TestListBudgetReservedBeforeListElementsDecode(t *testing.T) {
	t.Run("later leaf exceeding budget sees earlier deductions", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		leafA := appendAt(buf, bitsNode(8, []uint64{1, 2}))
		leafB := appendAt(buf, bitsNode(8, []uint64{3, 4}))
		itemRef := appendAt(buf, bitsInnerNode32([]uint64{bptreeCompactMeta, leafA, leafB, (4 << 1) | 1}))
		outer := appendAt(buf, bitsNode(32, []uint64{itemRef}))
		data := buf.Bytes()

		var budget atomic.Int64
		budget.Store(2)
		col := Column{Name: "Nums", Type: TypeInt, Attr: AttrList}
		if _, err := decodeColumnBudget(data, outer, col, 1, &budget); err == nil || !strings.Contains(err.Error(), "budget") {
			t.Fatalf("decodeColumnBudget error = %v, want list element budget error", err)
		}
		if got := budget.Load(); got != 0 {
			t.Fatalf("shared list budget after partial decode = %d, want 0 (deducted before elements are decoded)", got)
		}
	})

	t.Run("concurrent decodes cannot overspend shared budget", func(t *testing.T) {
		buf := &bytes.Buffer{}
		buf.Write(make([]byte, fileHeaderSize))
		items := appendAt(buf, bitsNode(8, []uint64{1, 2, 3}))
		outer := appendAt(buf, bitsNode(32, []uint64{items}))
		data := buf.Bytes()
		col := Column{Name: "Nums", Type: TypeInt, Attr: AttrList}

		var budget atomic.Int64
		budget.Store(3)
		var wg sync.WaitGroup
		var successes atomic.Int64
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, err := decodeColumnBudget(data, outer, col, 1, &budget); err == nil {
					successes.Add(1)
				}
			}()
		}
		wg.Wait()
		if got := successes.Load(); got != 1 {
			t.Fatalf("concurrent decodes succeeded %d times, want 1 with a 3-element budget for 3-element lists", got)
		}
		if got := budget.Load(); got != 0 {
			t.Fatalf("shared list budget after concurrent decodes = %d, want 0", got)
		}
	})
}
