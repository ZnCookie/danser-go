package launcher

import (
	"encoding/binary"
	"os"
	"testing"
)

func TestInspectCJKFontRejectsInvalidData(t *testing.T) {
	cases := [][]byte{
		nil,
		{},
		[]byte("not a font file at all"),
		[]byte("ttcf\x00\x01\x00\x00\x00\x00\x00\x00"), // 0 subfonts
		[]byte("OTTO\x00\x01\x00\x00\x00\x00\x00\x00"), // truncated table directory
	}

	for i, data := range cases {
		if idx, ok := inspectCJKFont(data, -1); ok {
			t.Errorf("case %d: expected invalid font, got ok=true (idx=%d)", i, idx)
		}
	}
}

func TestInspectCJKFontSelectsSCFromSystemTTC(t *testing.T) {
	// Verify bundled Quicksand-Bold.ttf passes SFNT validation
	if data, err := os.ReadFile("../assets/fonts/Quicksand-Bold.ttf"); err == nil {
		idx, ok := inspectCJKFont(data, -1)
		if !ok || idx != 0 {
			t.Errorf("Quicksand-Bold.ttf: got (idx=%d, ok=%v), want (0, true)", idx, ok)
		}
	}

	// If system NotoSansCJK-Regular.ttc is present, verify SC subfont (index 2) is auto-selected
	for _, ttcPath := range []string{
		"/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc",
		"/usr/share/fonts/noto-cjk/NotoSansCJK-Regular.ttc",
	} {
		if data, err := os.ReadFile(ttcPath); err == nil {
			idx, ok := inspectCJKFont(data, -1)
			if !ok {
				t.Fatalf("expected %s to be valid", ttcPath)
			}
			if idx != 2 {
				t.Errorf("expected SC subfont index 2 for %s, got %d", ttcPath, idx)
			}
			if covIdx, covOK := inspectCJKFontWithCoverage(data, -1); !covOK || covIdx != 2 {
				t.Errorf("inspectCJKFontWithCoverage(%s): got (idx=%d, ok=%v), want (2, true)", ttcPath, covIdx, covOK)
			}
			break
		}
	}
}

func TestIsSupportedFontPath(t *testing.T) {
	cases := map[string]bool{
		"/usr/share/fonts/NotoSansCJK-Regular.ttf": true,
		"/usr/share/fonts/NotoSansCJK-Regular.otf": true,
		"/usr/share/fonts/NotoSansCJK-Regular.ttc": true,
		"/usr/share/fonts/NotoSansCJK-Regular.otc": true,
		"/usr/share/fonts/NOTOSANS.OTC":            true,
		"/usr/share/fonts/NotoSansCJK.woff2":       false,
		"/usr/share/fonts/README.txt":              false,
	}

	for p, want := range cases {
		if got := isSupportedFontPath(p); got != want {
			t.Errorf("isSupportedFontPath(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestSubfontCJKCoverageAndValidation(t *testing.T) {
	// Bundled Latin-only font must NOT pass CJK glyph coverage check
	if data, err := os.ReadFile("../assets/fonts/Quicksand-Bold.ttf"); err == nil {
		if subfontHasCJKGlyphs(data, 0) {
			t.Errorf("expected Quicksand-Bold.ttf to lack CJK glyphs")
		}
		if _, ok := inspectCJKFontWithCoverage(data, -1); ok {
			t.Errorf("expected inspectCJKFontWithCoverage to reject Quicksand-Bold.ttf")
		}
	}

	// Synthetic SFNT with truncated cmap table must be rejected
	if _, ok := inspectCJKFont(buildSyntheticSFNT([]byte{0x00, 0x00}, nil), -1); ok {
		t.Errorf("expected truncated cmap to be rejected")
	}

	// Synthetic SFNT with cmap containing only Mac Roman encoding (no MS/Unicode) must be rejected
	macOnlyCmap := buildSyntheticCmap(1, 0, []byte{0x00, 0x00})
	if _, ok := inspectCJKFont(buildSyntheticSFNT(macOnlyCmap, nil), -1); ok {
		t.Errorf("expected Mac-only cmap to be rejected")
	}

	// Synthetic SFNT with truncated CFF table must be rejected
	if _, ok := inspectCJKFont(buildSyntheticSFNT(buildSyntheticCmap(3, 1, buildCmapFormat4([][3]uint16{{0x4E2D, 0x4E2D, 1}})), []byte{1, 0, 4}), -1); ok {
		t.Errorf("expected truncated CFF table to be rejected")
	}

	// Synthetic SFNT with Top DICT INDEX count=0 must be rejected (stbtt_InitFont asserts count >= 1)
	emptyTopDictCFF := []byte{
		1, 0, 4, 1, // header (major, minor, hdrSize=4, offSize=1)
		0, 0, // Name INDEX (count=0)
		0, 0, // Top DICT INDEX (count=0)
		0, 0, // String INDEX (count=0)
		0, 0, // Global Subr INDEX (count=0)
	}
	f4WithCJK := buildSyntheticCmap(3, 1, buildCmapFormat4([][3]uint16{
		{0x4E2D, 0x4E2D, 10}, // '中' -> glyph 10
		{0x6587, 0x6587, 11}, // '文' -> glyph 11
	}))
	if _, ok := inspectCJKFont(buildSyntheticSFNT(f4WithCJK, emptyTopDictCFF), -1); ok {
		t.Errorf("expected CFF with Top DICT count=0 to be rejected")
	}

	// Synthetic CFF with non-monotonic INDEX offsets must be rejected
	nonMonotonicCFF := []byte{
		1, 0, 4, 1, // header
		0, 2, 1, 1, 3, 2, 'A', 'B', // Name INDEX with decreasing offsets [1, 3, 2]
		0, 1, 1, 1, 3, 160, 17, // Top DICT INDEX
		0, 0, // String INDEX
		0, 0, // Global Subr INDEX
	}
	if _, ok := inspectCJKFont(buildSyntheticSFNT(f4WithCJK, nonMonotonicCFF), -1); ok {
		t.Errorf("expected CFF with non-monotonic INDEX offsets to be rejected")
	}

	// Synthetic CFF with out-of-bounds CharStrings offset must be rejected
	oobCharStringsCFF := []byte{
		1, 0, 4, 1, // header
		0, 1, 1, 1, 2, 'A', // Name INDEX (ends at 10)
		0, 1, 1, 1, 3, 239, 17, // Top DICT: CharStrings offset = 100 (239-139) -> OOB
		0, 0, // String INDEX
		0, 0, // Global Subr INDEX
	}
	if _, ok := inspectCJKFont(buildSyntheticSFNT(f4WithCJK, oobCharStringsCFF), -1); ok {
		t.Errorf("expected CFF with out-of-bounds CharStrings offset to be rejected")
	}

	// Synthetic CFF with empty CharStrings INDEX (count=0) must be rejected
	emptyCharStringsCFF := []byte{
		1, 0, 4, 1, // header (4 -> 4)
		0, 1, 1, 1, 2, 'A', // Name INDEX (6 -> 10)
		0, 1, 1, 1, 3, 160, 17, // Top DICT INDEX: CharStrings=21 (160-139) (7 -> 17)
		0, 0, // String INDEX (2 -> 19)
		0, 0, // Global Subr INDEX (2 -> 21)
		0, 0, // CharStrings INDEX at 21 (count=0)
	}
	if _, ok := inspectCJKFont(buildSyntheticSFNT(f4WithCJK, emptyCharStringsCFF), -1); ok {
		t.Errorf("expected CFF with empty CharStrings INDEX (count=0) to be rejected")
	}

	// Synthetic CFF with out-of-bounds Private DICT must be rejected
	oobPrivateCFF := []byte{
		1, 0, 4, 1, // header (4)
		0, 1, 1, 1, 2, 'A', // Name INDEX (6 -> 10)
		0, 1, 1, 1, 6, 163, 17, 159, 189, 18, // Top DICT: CharStrings=24 (163-139), Private=[20, 50] -> OOB
		0, 0, // String INDEX (2 -> 22)
		0, 0, // Global Subr INDEX (2 -> 24)
		0, 1, 1, 1, 2, 14, // CharStrings INDEX at 24 (6 -> 30)
	}
	if _, ok := inspectCJKFont(buildSyntheticSFNT(f4WithCJK, oobPrivateCFF), -1); ok {
		t.Errorf("expected CFF with out-of-bounds Private DICT to be rejected")
	}

	// Font data <= 100 bytes must be rejected (matches ImGui AddFontFromMemoryTTF assertion)
	if _, ok := inspectCJKFont(make([]byte, 100), -1); ok {
		t.Errorf("expected 100-byte font data to be rejected")
	}

	// Valid minimal CFF (Top DICT count=1 with in-bounds CharStrings INDEX at offset 21)
	validCFF := []byte{
		1, 0, 4, 1, // header (4 -> 4)
		0, 1, 1, 1, 2, 'A', // Name INDEX (6 -> 10)
		0, 1, 1, 1, 3, 160, 17, // Top DICT INDEX: CharStrings=21 (160-139) (7 -> 17)
		0, 0, // String INDEX (2 -> 19)
		0, 0, // Global Subr INDEX (2 -> 21)
		0, 1, 1, 1, 2, 14, // CharStrings INDEX at 21 (6 -> 27)
	}
	fontF4CJK := buildSyntheticSFNT(f4WithCJK, validCFF)
	if _, ok := inspectCJKFont(fontF4CJK, -1); !ok {
		t.Fatalf("expected synthetic format-4 CFF font to pass SFNT validation")
	}
	if !subfontHasCJKGlyphs(fontF4CJK, 0) {
		t.Errorf("expected synthetic format-4 font with 中/文 to pass CJK coverage")
	}

	f4WithoutCJK := buildSyntheticCmap(3, 1, buildCmapFormat4([][3]uint16{
		{0x0041, 0x005A, 1}, // 'A'-'Z'
	}))
	fontF4Latin := buildSyntheticSFNT(f4WithoutCJK, validCFF)
	if subfontHasCJKGlyphs(fontF4Latin, 0) {
		t.Errorf("expected synthetic format-4 font without 中/文 to fail CJK coverage")
	}

	f12WithCJK := buildSyntheticCmap(3, 10, buildCmapFormat12([][3]uint32{
		{0x4E2D, 0x4E2D, 20},
		{0x6587, 0x6587, 21},
	}))
	fontF12CJK := buildSyntheticSFNT(f12WithCJK, nil)
	if !subfontHasCJKGlyphs(fontF12CJK, 0) {
		t.Errorf("expected synthetic format-12 font with 中/文 to pass CJK coverage")
	}

	f12WithoutCJK := buildSyntheticCmap(3, 10, buildCmapFormat12([][3]uint32{
		{0x0041, 0x005A, 1},
	}))
	fontF12Latin := buildSyntheticSFNT(f12WithoutCJK, nil)
	if subfontHasCJKGlyphs(fontF12Latin, 0) {
		t.Errorf("expected synthetic format-12 font without 中/文 to fail CJK coverage")
	}
}

func buildSyntheticSFNT(cmap, cff []byte) []byte {
	type tbl struct {
		tag  string
		data []byte
	}
	tables := []tbl{
		{tag: "cmap", data: cmap},
		{tag: "head", data: make([]byte, 54)},
		{tag: "hhea", data: make([]byte, 36)},
		{tag: "hmtx", data: make([]byte, 4)},
	}
	var sfntVer uint32 = 0x00010000
	if cff != nil {
		sfntVer = 0x4F54544F // 'OTTO'
		tables = append(tables, tbl{tag: "CFF ", data: cff})
	} else {
		tables = append(tables,
			tbl{tag: "glyf", data: make([]byte, 4)},
			tbl{tag: "loca", data: make([]byte, 4)},
		)
	}

	headerSize := 12 + len(tables)*16
	out := make([]byte, headerSize)
	binary.BigEndian.PutUint32(out[0:4], sfntVer)
	binary.BigEndian.PutUint16(out[4:6], uint16(len(tables)))

	offset := uint32(headerSize)
	for i, tb := range tables {
		rec := out[12+i*16 : 12+(i+1)*16]
		copy(rec[0:4], tb.tag)
		binary.BigEndian.PutUint32(rec[8:12], offset)
		binary.BigEndian.PutUint32(rec[12:16], uint32(len(tb.data)))
		out = append(out, tb.data...)
		offset += uint32(len(tb.data))
	}
	return out
}

func buildSyntheticCmap(platformID, encodingID uint16, subtable []byte) []byte {
	out := make([]byte, 12+len(subtable))
	binary.BigEndian.PutUint16(out[0:2], 0)  // version
	binary.BigEndian.PutUint16(out[2:4], 1)  // numTables
	binary.BigEndian.PutUint16(out[4:6], platformID)
	binary.BigEndian.PutUint16(out[6:8], encodingID)
	binary.BigEndian.PutUint32(out[8:12], 12) // subtable offset
	copy(out[12:], subtable)
	return out
}

// buildCmapFormat4 builds a format 4 subtable with idRangeOffset=0 segments.
// Each entry is {startCode, endCode, glyphIDAtStart}.
func buildCmapFormat4(segs [][3]uint16) []byte {
	segs = append(segs, [3]uint16{0xFFFF, 0xFFFF, 1}) // required sentinel
	segCount := len(segs)
	length := 16 + segCount*8
	out := make([]byte, length)
	binary.BigEndian.PutUint16(out[0:2], 4)
	binary.BigEndian.PutUint16(out[2:4], uint16(length))
	binary.BigEndian.PutUint16(out[6:8], uint16(segCount*2))

	endBase := 14
	startBase := endBase + segCount*2 + 2
	deltaBase := startBase + segCount*2
	for i, s := range segs {
		start, end, glyph := s[0], s[1], s[2]
		binary.BigEndian.PutUint16(out[endBase+i*2:endBase+i*2+2], end)
		binary.BigEndian.PutUint16(out[startBase+i*2:startBase+i*2+2], start)
		delta := int16(int32(glyph) - int32(start))
		binary.BigEndian.PutUint16(out[deltaBase+i*2:deltaBase+i*2+2], uint16(delta))
	}
	return out
}

// buildCmapFormat12 builds a format 12 subtable.
// Each entry is {startCharCode, endCharCode, startGlyphID}.
func buildCmapFormat12(groups [][3]uint32) []byte {
	length := 16 + len(groups)*12
	out := make([]byte, length)
	binary.BigEndian.PutUint16(out[0:2], 12)
	binary.BigEndian.PutUint32(out[4:8], uint32(length))
	binary.BigEndian.PutUint32(out[12:16], uint32(len(groups)))
	for i, g := range groups {
		base := 16 + i*12
		binary.BigEndian.PutUint32(out[base:base+4], g[0])
		binary.BigEndian.PutUint32(out[base+4:base+8], g[1])
		binary.BigEndian.PutUint32(out[base+8:base+12], g[2])
	}
	return out
}
