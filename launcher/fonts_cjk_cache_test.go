package launcher

import (
	"encoding/binary"
	"math/rand"
	"testing"
	"time"
	"unicode/utf16"
)

type sharedTTCSubfontSpec struct {
	// name is the platform-3 nameID-1 family name; empty uses a shared non-SC name.
	name string
	// cmap optionally overrides the shared base font's cmap table.
	cmap []byte
}

func buildTestCJKNameTable(family string) []byte {
	u16s := utf16.Encode([]rune(family))
	str := make([]byte, 2*len(u16s))
	for i, u := range u16s {
		binary.BigEndian.PutUint16(str[i*2:i*2+2], u)
	}
	out := make([]byte, 18, 18+len(str))
	binary.BigEndian.PutUint16(out[2:4], 1)   // count = 1
	binary.BigEndian.PutUint16(out[4:6], 18)  // stringOffset
	binary.BigEndian.PutUint16(out[6:8], 3)   // platformID = Windows
	binary.BigEndian.PutUint16(out[8:10], 1)  // encodingID = Unicode BMP
	binary.BigEndian.PutUint16(out[10:12], 0) // languageID
	binary.BigEndian.PutUint16(out[12:14], 1) // nameID = font family
	binary.BigEndian.PutUint16(out[14:16], uint16(len(str)))
	binary.BigEndian.PutUint16(out[16:18], 0) // offset into string storage
	return append(out, str...)
}

// buildSharedTableTTC builds a TTC whose subfont directories live at distinct
// offsets but point to the same underlying shared tables (except optional
// per-subfont name/cmap overrides). Every subfont gets a name table record so all
// directories have the same numTables and layout size.
func buildSharedTableTTC(t *testing.T, baseFont []byte, specs []sharedTTCSubfontSpec) []byte {
	t.Helper()
	if string(baseFont[:4]) == "ttcf" {
		t.Fatal("baseFont must be a single SFNT, not a TTC")
	}
	baseNumTables := int(binary.BigEndian.Uint16(baseFont[4:6]))
	tags := make([]string, 0, baseNumTables+1)
	bodies := make(map[string][]byte, baseNumTables+1)
	for i := 0; i < baseNumTables; i++ {
		rec := baseFont[12+i*16 : 12+(i+1)*16]
		tag := string(rec[:4])
		if tag == "name" {
			continue
		}
		tOff := binary.BigEndian.Uint32(rec[8:12])
		tLen := binary.BigEndian.Uint32(rec[12:16])
		tags = append(tags, tag)
		bodies[tag] = baseFont[tOff : tOff+tLen]
	}
	tags = append(tags, "name")

	const defaultFamily = "Example Sans"
	defaultNameBody := buildTestCJKNameTable(defaultFamily)
	bodies["name"] = defaultNameBody

	dirSize := 12 + 16*len(tags)
	headerLen := 12 + 4*len(specs)
	cur := uint32(headerLen + len(specs)*dirSize)
	align4 := func(v uint32) uint32 { return (v + 3) &^ 3 }

	type span struct{ off, length uint32 }
	sharedSpan := make(map[string]span, len(tags))
	out := make([]byte, int(cur))
	copy(out[:4], "ttcf")
	binary.BigEndian.PutUint32(out[4:8], 0x00010000)
	binary.BigEndian.PutUint32(out[8:12], uint32(len(specs)))

	appendTable := func(body []byte) span {
		cur = align4(uint32(len(out)))
		if uint64(len(out)) < uint64(cur) {
			out = append(out, make([]byte, int(cur)-len(out))...)
		}
		sp := span{off: cur, length: uint32(len(body))}
		out = append(out, body...)
		return sp
	}

	for _, tag := range tags {
		sharedSpan[tag] = appendTable(bodies[tag])
	}

	specCmap := make([]span, len(specs))
	specCmapValid := make([]bool, len(specs))
	specName := make([]span, len(specs))
	for i, sp := range specs {
		specName[i] = sharedSpan["name"]
		if sp.cmap != nil {
			specCmap[i] = appendTable(sp.cmap)
			specCmapValid[i] = true
		}
		if sp.name != "" {
			specName[i] = appendTable(buildTestCJKNameTable(sp.name))
		}
	}

	for i := range specs {
		hOff := uint32(headerLen + i*dirSize)
		binary.BigEndian.PutUint32(out[12+i*4:16+i*4], hOff)
		copy(out[hOff:hOff+4], baseFont[0:4])
		binary.BigEndian.PutUint16(out[hOff+4:hOff+6], uint16(len(tags)))
		for j, tag := range tags {
			rec := out[int(hOff)+12+j*16 : int(hOff)+12+(j+1)*16]
			copy(rec[:4], tag)
			s := sharedSpan[tag]
			if tag == "cmap" && specCmapValid[i] {
				s = specCmap[i]
			} else if tag == "name" {
				s = specName[i]
			}
			binary.BigEndian.PutUint32(rec[8:12], s.off)
			binary.BigEndian.PutUint32(rec[12:16], s.length)
		}
	}
	return out
}

func TestInspectCJKFontSharedTableCacheCollapsesFullChecks(t *testing.T) {
	base := testCJKFont(t, [][]byte{nil, testCJKSimple([]uint16{0}, 0x31)})
	specs := make([]sharedTTCSubfontSpec, 256)
	ttc := buildSharedTableTTC(t, base, specs)

	v := &subfontValidator{data: ttc, requireCJK: true}
	idx, ok := v.selectTTCSubfont(256, -1)
	if !ok || idx != 0 {
		t.Fatalf("selectTTCSubfont(-1) = (%d, %v), want (0, true)", idx, ok)
	}
	if v.fullChecks != 1 {
		t.Fatalf("full isValidSFNTSubfont runs for 256 shared-table subfonts = %d, want 1", v.fullChecks)
	}

	// preferredIndex on a shared-table subfont returns that index and shares cache.
	vPref := &subfontValidator{data: ttc, requireCJK: true}
	idx, ok = vPref.selectTTCSubfont(256, 199)
	if !ok || idx != 199 {
		t.Fatalf("selectTTCSubfont(199) = (%d, %v), want (199, true)", idx, ok)
	}
	if vPref.fullChecks != 1 {
		t.Fatalf("full checks with preferredIndex = %d, want 1", vPref.fullChecks)
	}

	// End-to-end entry points also succeed quickly.
	if gotIdx, gotOK := inspectCJKFontWithCoverage(ttc, -1); !gotOK || gotIdx != 0 {
		t.Fatalf("inspectCJKFontWithCoverage = (%d, %v), want (0, true)", gotIdx, gotOK)
	}

	// preferredIndex pointing to a non-CJK subfont with its own cmap group must not
	// be re-run when the loop reaches it (shared cache), and other subfonts sharing
	// the CJK group run only once more.
	latinOnlyCmap := buildSyntheticCmap(3, 1, buildCmapFormat4([][3]uint16{{0x0041, 0x0041, 1}}))
	specs[200].cmap = latinOnlyCmap
	mixed := buildSharedTableTTC(t, base, specs)
	vMixed := &subfontValidator{data: mixed, requireCJK: true}
	idx, ok = vMixed.selectTTCSubfont(256, 200)
	if !ok || idx != 0 {
		t.Fatalf("selectTTCSubfont(preferred=200 non-CJK) = (%d, %v), want (0, true)", idx, ok)
	}
	if vMixed.fullChecks != 2 {
		t.Fatalf("full checks with one distinct non-CJK preferred subfont = %d, want 2", vMixed.fullChecks)
	}
}

func TestInspectCJKFontSharedTableCachePreservesSelectionSemantics(t *testing.T) {
	base := testCJKFont(t, nil)
	specs := make([]sharedTTCSubfontSpec, 256)
	// Late SC-named subfont must win over earlier valid non-SC subfonts, even though
	// its name table is not part of the shared validation cache key.
	specs[137].name = "Example Sans CJK SC"

	// Index 40 also has an SC name but its own cmap lacks '文' coverage, so coverage
	// must not leak from the shared cache group; index 137 is the next valid SC font.
	missingWenCmap := buildSyntheticCmap(3, 1, buildCmapFormat4([][3]uint16{{0x4E2D, 0x4E2D, 1}}))
	specs[40].name = "Another CJK SC"
	specs[40].cmap = missingWenCmap

	ttc := buildSharedTableTTC(t, base, specs)
	v := &subfontValidator{data: ttc, requireCJK: true}
	idx, ok := v.selectTTCSubfont(256, -1)
	if !ok || idx != 137 {
		t.Fatalf("selectTTCSubfont = (%d, %v), want (137, true) skipping non-CJK index 40", idx, ok)
	}
	// One full check for the shared group (indices 0..39, 41..136...) and one for
	// index 40's distinct cmap group. Index 137's shared tables hit the first group.
	if v.fullChecks != 2 {
		t.Fatalf("full checks across two cmap groups and differing names = %d, want 2", v.fullChecks)
	}

	// preferredIndex = 40 fails coverage and falls back to index 137 using cache.
	v2 := &subfontValidator{data: ttc, requireCJK: true}
	idx, ok = v2.selectTTCSubfont(256, 40)
	if !ok || idx != 137 {
		t.Fatalf("selectTTCSubfont(preferred=40) = (%d, %v), want (137, true)", idx, ok)
	}
	if v2.fullChecks != 2 {
		t.Fatalf("full checks with preferred=40 = %d, want 2", v2.fullChecks)
	}

	// requireCJK=false mode also honors cache and SC name priority.
	vNoCov := &subfontValidator{data: ttc, requireCJK: false}
	idx, ok = vNoCov.selectTTCSubfont(256, -1)
	if !ok || idx != 40 {
		t.Fatalf("selectTTCSubfont(requireCJK=false) = (%d, %v), want first SC-named index 40", idx, ok)
	}
	if vNoCov.fullChecks != 2 {
		t.Fatalf("requireCJK=false full checks = %d, want 2 (distinct cmap span groups)", vNoCov.fullChecks)
	}
}

func TestInspectCJKFontSharedTableCacheLooseTiming(t *testing.T) {
	const numGlyphs = 12000
	// Large numGlyphs makes an uncached 256x scan take seconds while a cached scan
	// touches loca only once.
	cmap := buildSyntheticCmap(3, 1, buildCmapFormat4([][3]uint16{
		{0x4E2D, 0x4E2D, 1},
		{0x6587, 0x6587, 2},
	}))
	loca := make([]byte, (numGlyphs+1)*2)
	base := buildSyntheticSFNTWithGlyf(cmap, nil, numGlyphs, make([]byte, 4), loca)
	specs := make([]sharedTTCSubfontSpec, 256)
	ttc := buildSharedTableTTC(t, base, specs)

	start := time.Now()
	v := &subfontValidator{data: ttc, requireCJK: true}
	idx, ok := v.selectTTCSubfont(256, -1)
	elapsed := time.Since(start)
	t.Logf("256 shared-table subfonts (%d glyphs each) selected index=%d ok=%v fullChecks=%d in %s", numGlyphs, idx, ok, v.fullChecks, elapsed)
	if !ok || idx != 0 {
		t.Fatalf("got (%d, %v), want (0, true)", idx, ok)
	}
	if v.fullChecks != 1 {
		t.Fatalf("fullChecks = %d, want 1", v.fullChecks)
	}
	// Loose auxiliary bound only; fullChecks above is the deterministic assertion.
	if elapsed > 2*time.Second {
		t.Fatalf("shared-table TTC validation took %s, want < 2s", elapsed)
	}
}

func TestSubfontHasCJKGlyphsValidationSplit(t *testing.T) {
	// Map 'A' to glyph ID 32 (== numGlyphs 32, out of range) while 中 and 文 map to
	// valid non-zero glyphs 1 and 2.
	cmap := buildSyntheticCmap(3, 1, buildCmapFormat4([][3]uint16{
		{0x0041, 0x0041, 32},
		{0x4E2D, 0x4E2D, 1},
		{0x6587, 0x6587, 2},
	}))
	loca := make([]byte, 33*2)
	font := buildSyntheticSFNTWithGlyf(cmap, nil, 32, make([]byte, 4), loca)

	if isValidSFNTSubfont(font, 0) {
		t.Fatal("expected isValidSFNTSubfont to reject out-of-range cmap GID")
	}
	if subfontHasCJKGlyphs(font, 0) {
		t.Fatal("standalone subfontHasCJKGlyphs must still run validateCmapGlyphMap and reject")
	}
	if !subfontHasCJKGlyphsValidated(font, 0) {
		t.Fatal("subfontHasCJKGlyphsValidated should skip map walk and find 中/文")
	}

	// Malformed and randomly mutated buffers must never panic in either entry.
	r := rand.New(rand.NewSource(20261227))
	for i := 0; i < 2000; i++ {
		m := append([]byte(nil), font...)
		for k := 0; k < 1+r.Intn(8); k++ {
			m[r.Intn(len(m))] = byte(r.Intn(256))
		}
		_ = subfontHasCJKGlyphs(m, 0)
		_ = subfontHasCJKGlyphsValidated(m, 0)
	}
}

func TestMakeSubfontValidationKeyCoversInputs(t *testing.T) {
	base := testCJKFont(t, nil)

	// Two copies of the SFNT header at distinct fontStart offsets pointing to the
	// same shared table records produce equal keys (deduplicated by table spans).
	joined := append(append([]byte(nil), base...), make([]byte, 16)...)
	secondStart := uint32(len(base)) + 16
	for secondStart%4 != 0 {
		secondStart++
	}
	joined = make([]byte, secondStart+uint32(len(base)))
	copy(joined, base)
	copy(joined[secondStart:], base)

	// Point every table record in the second header at absolute offsets in the
	// first copy (they already are absolute file offsets for the first copy).
	k1, ok1 := makeSubfontValidationKey(joined, 0)
	k2, ok2 := makeSubfontValidationKey(joined, secondStart)
	if !ok1 || !ok2 {
		t.Fatal("expected both in-bounds headers to be cacheable")
	}
	if k1 != k2 {
		t.Fatal("expected identical shared-table spans at different fontStart to share cache key")
	}

	// Appending a duplicate table body and redirecting any tracked tag's record to
	// that new offset (or changing its length) must change the cache key.
	numTables := int(binary.BigEndian.Uint16(base[4:6]))
	for i := 0; i < numTables; i++ {
		tag := string(base[12+i*16 : 16+i*16])
		for _, mutate := range []func(rec []byte){
			func(rec []byte) { binary.BigEndian.PutUint32(rec[8:12], uint32(len(base))+4) },
			func(rec []byte) { binary.BigEndian.PutUint32(rec[12:16], binary.BigEndian.Uint32(rec[12:16])+2) },
		} {
			m := append([]byte(nil), base...)
			m = append(m, make([]byte, 256)...)
			mutate(m[12+i*16 : 12+(i+1)*16])
			km, ok := makeSubfontValidationKey(m, 0)
			if !ok {
				t.Fatalf("key for modified %s header not cacheable", tag)
			}
			if km == k1 {
				t.Fatalf("changing span for %s did not change cache key", tag)
			}
		}
	}

	// Scalars populated from table contents appear in the extracted key.
	m := append([]byte(nil), base...)
	for i := 0; i < numTables; i++ {
		tag := string(m[12+i*16 : 16+i*16])
		oldOff := binary.BigEndian.Uint32(m[12+i*16+8 : 12+i*16+12])
		tLen := binary.BigEndian.Uint32(m[12+i*16+12 : 12+i*16+16])
		switch tag {
		case "head", "hhea", "maxp":
			fresh := append([]byte(nil), base[oldOff:oldOff+tLen]...)
			if tag == "head" {
				binary.BigEndian.PutUint16(fresh[50:52], 1)
			} else if tag == "hhea" {
				binary.BigEndian.PutUint16(fresh[34:36], 7)
			} else {
				binary.BigEndian.PutUint16(fresh[4:6], 16)
			}
			newOff := uint32(len(m))
			m = append(m, fresh...)
			// Re-slice after append in case append reallocated the backing array.
			binary.BigEndian.PutUint32(m[12+i*16+8:12+i*16+12], newOff)
		}
	}
	km, ok := makeSubfontValidationKey(m, 0)
	if !ok {
		t.Fatal("expected modified scalar header to be cacheable")
	}
	if km.indexToLocFormat != 1 || km.numberOfHMetrics != 7 || km.numGlyphs != 16 {
		t.Fatalf("extracted scalars = (locFmt=%d, hMetrics=%d, numGlyphs=%d), want (1, 7, 16)", km.indexToLocFormat, km.numberOfHMetrics, km.numGlyphs)
	}
	if km == k1 {
		t.Fatal("expected scalar-bearing table offsets to differ from base key")
	}

	// Direct struct comparability for every scalar field.
	baseKey := subfontValidationKey{version: 1, numTables: 7, numGlyphs: 16, numberOfHMetrics: 7, indexToLocFormat: 1}
	for _, mod := range []subfontValidationKey{
		{version: 2, numTables: 7, numGlyphs: 16, numberOfHMetrics: 7, indexToLocFormat: 1},
		{version: 1, numTables: 8, numGlyphs: 16, numberOfHMetrics: 7, indexToLocFormat: 1},
		{version: 1, numTables: 7, numGlyphs: 17, numberOfHMetrics: 7, indexToLocFormat: 1},
		{version: 1, numTables: 7, numGlyphs: 16, numberOfHMetrics: 8, indexToLocFormat: 1},
		{version: 1, numTables: 7, numGlyphs: 16, numberOfHMetrics: 7, indexToLocFormat: 0},
	} {
		if mod == baseKey {
			t.Fatalf("distinct scalar field value collided: %+v", mod)
		}
	}
}
