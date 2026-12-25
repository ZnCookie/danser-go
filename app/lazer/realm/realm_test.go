package realm

import (
	"bytes"
	"encoding/binary"
	"math"
	"strings"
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

func shortSlot(width int, s string) []byte {
	slot := make([]byte, width)
	copy(slot, s)
	slot[width-1] = byte(width - 1 - len(s))
	return slot
}

func appendAt(buf *bytes.Buffer, nodes ...[]byte) uint64 {
	off := uint64(buf.Len())
	for _, n := range nodes {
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
					_, _ = tbl.Row(i)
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
	// BPlusTree inner nodes store children at 0..len-2 and tagged element count last.
	inner0 := appendAt(buf, bitsInnerNode32([]uint64{leaf0, leaf1, (4 << 1) | 1}))
	root := appendAt(buf, bitsInnerNode32([]uint64{inner0, leaf2, (5 << 1) | 1}))
	tooShort := appendAt(buf, bitsInnerNode32([]uint64{leaf0}))
	data := buf.Bytes()

	got, err := collectLeafRefs(data, root, 0)
	if err != nil {
		t.Fatalf("collectLeafRefs: %v", err)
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

	if _, err := collectLeafRefs(data, tooShort, 0); err == nil {
		t.Fatal("expected error for inner node with fewer than 2 elements")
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
