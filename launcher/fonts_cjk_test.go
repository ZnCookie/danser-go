package launcher

import (
	"encoding/binary"
	"errors"
	"math/bits"
	"os"
	"path/filepath"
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
		{0x4E2D, 0x4E2D, 1}, // '中' -> glyph 1
		{0x6587, 0x6587, 2}, // '文' -> glyph 2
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

	// Valid minimal CFF (Top DICT count=1 with in-bounds 3-glyph CharStrings INDEX at offset 21)
	validCFF := []byte{
		1, 0, 4, 1, // header (4 -> 4)
		0, 1, 1, 1, 2, 'A', // Name INDEX (6 -> 10)
		0, 1, 1, 1, 3, 160, 17, // Top DICT INDEX: CharStrings=21 (160-139) (7 -> 17)
		0, 0, // String INDEX (2 -> 19)
		0, 0, // Global Subr INDEX (2 -> 21)
		0, 3, 1, 1, 2, 3, 4, 14, 14, 14, // CharStrings INDEX at 21 (count=3)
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

func TestInspectCJKFontRejectsMalformedMetricsAndCmap(t *testing.T) {
	f4WithCJK := buildSyntheticCmap(3, 1, buildCmapFormat4([][3]uint16{
		{0x4E2D, 0x4E2D, 1},
		{0x6587, 0x6587, 2},
	}))

	findTableRecord := func(data []byte, tag string) []byte {
		t.Helper()
		numTables := int(binary.BigEndian.Uint16(data[4:6]))
		for i := 0; i < numTables; i++ {
			rec := data[12+i*16 : 12+(i+1)*16]
			if string(rec[:4]) == tag {
				return rec
			}
		}
		t.Fatalf("table %q not found", tag)
		return nil
	}

	t.Run("numberOfHMetrics greater than numGlyphs rejected", func(t *testing.T) {
		font := buildSyntheticSFNT(f4WithCJK, nil)
		hhea, ok := findSFNTTable(font, 0, "hhea")
		if !ok {
			t.Fatal("synthetic font is missing hhea")
		}
		binary.BigEndian.PutUint16(hhea[34:36], 33) // numGlyphs is 32
		if _, ok := inspectCJKFont(font, -1); ok {
			t.Fatal("expected font with numberOfHMetrics > numGlyphs to be rejected")
		}
	})

	t.Run("numberOfHMetrics zero rejected", func(t *testing.T) {
		font := buildSyntheticSFNT(f4WithCJK, nil)
		hhea, ok := findSFNTTable(font, 0, "hhea")
		if !ok {
			t.Fatal("synthetic font is missing hhea")
		}
		binary.BigEndian.PutUint16(hhea[34:36], 0)
		if _, ok := inspectCJKFont(font, -1); ok {
			t.Fatal("expected font with zero numberOfHMetrics to be rejected")
		}
	})

	t.Run("short hmtx rejected", func(t *testing.T) {
		font := buildSyntheticSFNT(f4WithCJK, nil)
		rec := findTableRecord(font, "hmtx")
		binary.BigEndian.PutUint32(rec[12:16], 4) // need 4*32 bytes for 32 glyphs
		if _, ok := inspectCJKFont(font, -1); ok {
			t.Fatal("expected font with short hmtx table to be rejected")
		}
	})

	t.Run("loca offset beyond glyfLen rejected", func(t *testing.T) {
		loca := make([]byte, 33*2)
		binary.BigEndian.PutUint16(loca[32*2:32*2+2], 3) // last offset 6 > glyfLen 4
		font := buildSyntheticSFNTWithTables(f4WithCJK, nil, 32, loca)
		if _, ok := inspectCJKFont(font, -1); ok {
			t.Fatal("expected font with loca offset beyond glyf to be rejected")
		}
	})

	t.Run("non-monotonic loca rejected", func(t *testing.T) {
		loca := make([]byte, 33*2)
		binary.BigEndian.PutUint16(loca[1*2:1*2+2], 2) // offset 4
		binary.BigEndian.PutUint16(loca[2*2:2*2+2], 1) // offset 2, decreasing
		font := buildSyntheticSFNTWithTables(f4WithCJK, nil, 32, loca)
		if _, ok := inspectCJKFont(font, -1); ok {
			t.Fatal("expected font with non-monotonic loca offsets to be rejected")
		}
	})

	t.Run("cmap format 4 idRangeOffset past subtable rejected", func(t *testing.T) {
		f4 := buildCmapFormat4([][3]uint16{{0x4E2D, 0x4E2D, 1}})
		segCount := int(binary.BigEndian.Uint16(f4[6:8])) / 2
		idRangeOffsetBase := 14 + segCount*2 + 2 + segCount*2 + segCount*2
		// Point the first segment at the end of the subtable, where no glyphIdArray exists.
		binary.BigEndian.PutUint16(f4[idRangeOffsetBase:idRangeOffsetBase+2], uint16(len(f4)-idRangeOffsetBase))
		font := buildSyntheticSFNT(buildSyntheticCmap(3, 1, f4), nil)
		if _, ok := inspectCJKFont(font, -1); ok {
			t.Fatal("expected font with out-of-bounds cmap idRangeOffset to be rejected")
		}
	})

	t.Run("cmap format 4 inverted segment rejected", func(t *testing.T) {
		f4 := buildCmapFormat4([][3]uint16{{0x4E2D, 0x4E2D, 1}})
		// First segment: endCode = 0x0040 < startCode = 0x4E2D.
		binary.BigEndian.PutUint16(f4[14:16], 0x0040)
		font := buildSyntheticSFNT(buildSyntheticCmap(3, 1, f4), nil)
		if _, ok := inspectCJKFont(font, -1); ok {
			t.Fatal("expected font with inverted cmap segment to be rejected")
		}
	})
}

func TestInspectCJKFontHardeningRegressions(t *testing.T) {
	f4WithCJK := buildSyntheticCmap(3, 1, buildCmapFormat4([][3]uint16{
		{0x4E2D, 0x4E2D, 1},
		{0x6587, 0x6587, 2},
	}))
	validCFF := []byte{
		1, 0, 4, 1,
		0, 1, 1, 1, 2, 'A',
		0, 1, 1, 1, 3, 160, 17,
		0, 0,
		0, 0,
		0, 3, 1, 1, 2, 3, 4, 14, 14, 14,
	}
	validTT := buildSyntheticSFNT(f4WithCJK, nil)

	t.Run("preferredIndex 1<<32 does not panic", func(t *testing.T) {
		ttc := buildSyntheticTTC(validTT, validTT)
		idx, ok := inspectCJKFont(ttc, 1<<32)
		if !ok || idx != 0 {
			t.Fatalf("got (idx=%d, ok=%v), want (0, true)", idx, ok)
		}
	})

	t.Run("TTC duplicate offsets and oversized name table are bounded", func(t *testing.T) {
		nameTbl := make([]byte, 6+1000*12+1024)
		binary.BigEndian.PutUint16(nameTbl[2:4], 1000)
		binary.BigEndian.PutUint16(nameTbl[4:6], uint16(6+1000*12))
		for i := 0; i < 1000; i++ {
			base := 6 + i*12
			binary.BigEndian.PutUint16(nameTbl[base:base+2], 3)     // Windows
			binary.BigEndian.PutUint16(nameTbl[base+6:base+8], 1)   // Family name
			binary.BigEndian.PutUint16(nameTbl[base+8:base+10], 64) // same span
			binary.BigEndian.PutUint16(nameTbl[base+10:base+12], 0)
		}
		fontWithName := addSFNTTable(validTT, "name", nameTbl)
		offsets := make([]uint32, 256)
		baseOff := uint32(12 + 256*4)
		for i := range offsets {
			offsets[i] = baseOff
		}
		ttc := make([]byte, baseOff)
		copy(ttc[0:4], "ttcf")
		binary.BigEndian.PutUint32(ttc[4:8], 0x00010000)
		binary.BigEndian.PutUint32(ttc[8:12], 256)
		for i, off := range offsets {
			binary.BigEndian.PutUint32(ttc[12+i*4:16+i*4], off)
		}
		ttc = append(ttc, shiftSFNTTableOffsets(fontWithName, baseOff)...)

		if _, ok := inspectCJKFont(ttc, -1); !ok {
			t.Fatal("expected valid TTC with duplicate offsets to succeed quickly")
		}
	})

	t.Run("duplicate SFNT tag with OOB first record is rejected", func(t *testing.T) {
		dup := buildDuplicateTagSFNT(f4WithCJK, validCFF, "CFF ", 0x00010000, 100)
		if _, ok := inspectCJKFont(dup, -1); ok {
			t.Fatal("expected SFNT with OOB first duplicate CFF record to be rejected")
		}
	})

	t.Run("CFF major version != 1 is rejected", func(t *testing.T) {
		badVer := append([]byte(nil), validCFF...)
		badVer[0] = 2
		if _, ok := inspectCJKFont(buildSyntheticSFNT(f4WithCJK, badVer), -1); ok {
			t.Fatal("expected CFF major version 2 to be rejected")
		}
	})

	t.Run("CFF DICT with BCD real before CharStrings is rejected", func(t *testing.T) {
		badReal := []byte{
			1, 0, 4, 1,
			0, 1, 1, 1, 2, 'A',
			0, 1, 1, 1, 5, 0x1e, 0x0f, 162, 17, // BCD real + int + CharStrings op
			0, 0,
			0, 0,
			0, 3, 1, 1, 2, 3, 4, 14, 14, 14,
		}
		if _, ok := inspectCJKFont(buildSyntheticSFNT(f4WithCJK, badReal), -1); ok {
			t.Fatal("expected CFF with BCD real on CharStrings op to be rejected")
		}
	})

	t.Run("CFF DICT with empty or OOB first CharStrings is rejected", func(t *testing.T) {
		emptyFirst := []byte{
			1, 0, 4, 1,
			0, 1, 1, 1, 2, 'A',
			0, 1, 1, 1, 4, 17, 161, 17, // empty op 17, then valid op 17
			0, 0,
			0, 0,
			0, 3, 1, 1, 2, 3, 4, 14, 14, 14,
		}
		if _, ok := inspectCJKFont(buildSyntheticSFNT(f4WithCJK, emptyFirst), -1); ok {
			t.Fatal("expected CFF with empty first CharStrings op to be rejected")
		}

		oobFirst := []byte{
			1, 0, 4, 1,
			0, 1, 1, 1, 2, 'A',
			0, 1, 1, 1, 5, 239, 17, 162, 17, // OOB op 17 (100), then valid op 17 (23)
			0, 0,
			0, 0,
			0, 3, 1, 1, 2, 3, 4, 14, 14, 14,
		}
		if _, ok := inspectCJKFont(buildSyntheticSFNT(f4WithCJK, oobFirst), -1); ok {
			t.Fatal("expected CFF with OOB first CharStrings op to be rejected")
		}
	})

	t.Run("CID CFF FDArray and FDSelect validation", func(t *testing.T) {
		makeCID := func(fdSel []byte, fdDict []byte) []byte {
			var body []byte
			// String INDEX + Global Subr INDEX
			strings := []byte{0, 0, 0, 0}
			cs := []byte{0, 3, 1, 1, 2, 3, 4, 14, 14, 14}
			fdArr := append([]byte{0, 1, 1, 1, byte(1 + len(fdDict))}, fdDict...)
			// TopDICT: (28 hi lo 17) (28 hi lo 12 36) (28 hi lo 12 37) = 4 + 5 + 5 = 14 bytes
			topLen := 14
			prefixLen := 4 + 6 + (5 + topLen) + len(strings)
			csOff := prefixLen
			fdArrOff := csOff + len(cs)
			fdSelOff := fdArrOff + len(fdArr)

			dict := make([]byte, 0, topLen)
			dict = append(dict, 28, byte(csOff>>8), byte(csOff), 17)
			dict = append(dict, 28, byte(fdArrOff>>8), byte(fdArrOff), 12, 36)
			dict = append(dict, 28, byte(fdSelOff>>8), byte(fdSelOff), 12, 37)

			body = append(body, 1, 0, 4, 1)
			body = append(body, 0, 1, 1, 1, 2, 'A')
			body = append(body, 0, 1, 1, 1, byte(1+len(dict)))
			body = append(body, dict...)
			body = append(body, strings...)
			body = append(body, cs...)
			body = append(body, fdArr...)
			body = append(body, fdSel...)
			return body
		}

		// Valid format-3 FDSelect: nRanges=1, range[0]={first=0, fd=0}, sentinel=3
		validFDSel := []byte{3, 0, 1, 0, 0, 0, 0, 3}
		// Empty Font DICT (valid)
		if _, ok := inspectCJKFont(buildSyntheticSFNT(f4WithCJK, makeCID(validFDSel, nil)), -1); !ok {
			t.Fatal("expected valid CID CFF font to be accepted")
		}
		// Out-of-range fdselector (fd=1 >= fdCount=1)
		badFDSel := []byte{3, 0, 1, 0, 0, 1, 0, 3}
		if _, ok := inspectCJKFont(buildSyntheticSFNT(f4WithCJK, makeCID(badFDSel, nil)), -1); ok {
			t.Fatal("expected CID CFF with out-of-range FDSelect fd to be rejected")
		}
		// Sentinel < csCount (2 < 3) leaves GID 2 uncovered
		shortSentinelFDSel := []byte{3, 0, 1, 0, 0, 0, 0, 2}
		if _, ok := inspectCJKFont(buildSyntheticSFNT(f4WithCJK, makeCID(shortSentinelFDSel, nil)), -1); ok {
			t.Fatal("expected CID CFF with FDSelect sentinel < csCount to be rejected")
		}
		// Invalid Private DICT inside FDArray Font DICT (size=10, offset=500 -> OOB)
		badFDPriv := []byte{28, 0, 10, 28, 1, 244, 18}
		if _, ok := inspectCJKFont(buildSyntheticSFNT(f4WithCJK, makeCID(validFDSel, badFDPriv)), -1); ok {
			t.Fatal("expected CID CFF with invalid Font DICT Private to be rejected")
		}
	})

	t.Run("CFF mapped GID >= csCount rejected by coverage check", func(t *testing.T) {
		f4HighGID := buildSyntheticCmap(3, 1, buildCmapFormat4([][3]uint16{
			{0x4E2D, 0x4E2D, 1},
			{0x6587, 0x6587, 5}, // >= csCount=3
		}))
		font := buildSyntheticSFNT(f4HighGID, validCFF)
		if subfontHasCJKGlyphs(font, 0) {
			t.Fatal("expected mapped GID >= csCount to fail coverage check")
		}
	})

	t.Run("CFF mapped GID >= maxp.numGlyphs rejected even when < csCount", func(t *testing.T) {
		f4GID2 := buildSyntheticCmap(3, 1, buildCmapFormat4([][3]uint16{
			{0x4E2D, 0x4E2D, 1},
			{0x6587, 0x6587, 2}, // < csCount=3, but >= maxp.numGlyphs=2
		}))
		font := buildSyntheticSFNTWithTables(f4GID2, validCFF, 2, nil)
		if _, ok := inspectCJKFont(font, -1); ok {
			t.Fatal("expected mapped GID >= maxp.numGlyphs to be rejected during SFNT validation")
		}
		if subfontHasCJKGlyphs(font, 0) {
			t.Fatal("expected mapped GID >= maxp.numGlyphs to fail coverage check")
		}
	})

	t.Run("CFF maxp.numGlyphs below csCount accepted when mappings are in range", func(t *testing.T) {
		f4GID1 := buildSyntheticCmap(3, 1, buildCmapFormat4([][3]uint16{
			{0x4E2D, 0x4E2D, 1},
			{0x6587, 0x6587, 1},
		}))
		font := buildSyntheticSFNTWithTables(f4GID1, validCFF, 2, nil)
		if _, ok := inspectCJKFont(font, -1); !ok {
			t.Fatal("expected CFF with maxp.numGlyphs=2 <= csCount=3 and in-range mappings to pass SFNT validation")
		}
		if !subfontHasCJKGlyphs(font, 0) {
			t.Fatal("expected in-range mappings to pass CJK coverage")
		}
	})

	t.Run("cmap format 14 and bad format 4 binary search header rejected", func(t *testing.T) {
		f14 := buildSyntheticCmap(0, 5, []byte{0, 14, 0, 0, 0, 10, 0, 0, 0, 0})
		if _, ok := inspectCJKFont(buildSyntheticSFNT(f14, nil), -1); ok {
			t.Fatal("expected cmap format 14 to be rejected")
		}

		badF4 := buildCmapFormat4([][3]uint16{{0x4E2D, 0x4E2D, 1}})
		binary.BigEndian.PutUint16(badF4[8:10], 99) // invalid searchRange
		if _, ok := inspectCJKFont(buildSyntheticSFNT(buildSyntheticCmap(3, 1, badF4), nil), -1); ok {
			t.Fatal("expected cmap format 4 with invalid searchRange to be rejected")
		}
	})

	t.Run("truncated loca table rejected", func(t *testing.T) {
		truncLoca := buildSyntheticSFNTWithTables(f4WithCJK, nil, 32, make([]byte, 4))
		if _, ok := inspectCJKFont(truncLoca, -1); ok {
			t.Fatal("expected TrueType font with truncated loca to be rejected")
		}
	})
}

func TestInspectCJKFontCmapGlyphRangeValidation(t *testing.T) {
	const numGlyphs = 32 // TrueType synthetic fonts in this file use 32 glyphs

	t.Run("format 4 out-of-range glyph rejected while CJK mapping stays valid", func(t *testing.T) {
		cmap := buildSyntheticCmap(3, 1, buildCmapFormat4([][3]uint16{
			{0x0041, 0x0041, 0x00EE}, // 'A' -> 238 >= numGlyphs; 中/文 stay in range
			{0x4E2D, 0x4E2D, 1},
			{0x6587, 0x6587, 2},
		}))
		font := buildSyntheticSFNT(cmap, nil)
		if _, ok := inspectCJKFontWithCoverage(font, -1); ok {
			t.Fatal("expected out-of-range cmap glyph ID to be rejected")
		}
		if _, ok := inspectCJKFont(font, -1); ok {
			t.Fatal("expected SFNT validation to reject out-of-range cmap glyph ID")
		}
		if subfontHasCJKGlyphs(font, 0) {
			t.Fatal("expected coverage check to reject out-of-range cmap glyph ID")
		}
	})

	t.Run("format 4 boundary glyph IDs", func(t *testing.T) {
		cases := []struct {
			name string
			seg  [3]uint16
			want bool
		}{
			{"gid 0 accepted", [3]uint16{0x0041, 0x0041, 0}, true},
			{"gid numGlyphs-1 accepted", [3]uint16{0x0041, 0x0041, numGlyphs - 1}, true},
			{"gid numGlyphs rejected", [3]uint16{0x0041, 0x0041, numGlyphs}, false},
			{"range ending at numGlyphs-1 accepted", [3]uint16{0x0041, 0x005A, 6}, true}, // 6+25=31
			{"range crossing numGlyphs rejected", [3]uint16{0x0041, 0x005A, 7}, false},   // 7+25=32
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				segs := [][3]uint16{tc.seg, {0x4E2D, 0x4E2D, 1}, {0x6587, 0x6587, 2}}
				cmap := buildSyntheticCmap(3, 1, buildCmapFormat4(segs))
				font := buildSyntheticSFNT(cmap, nil)
				if _, ok := inspectCJKFontWithCoverage(font, -1); ok != tc.want {
					t.Fatalf("inspectCJKFontWithCoverage ok=%v, want %v", ok, tc.want)
				}
				if _, ok := inspectCJKFont(font, -1); ok != tc.want {
					t.Fatalf("inspectCJKFont ok=%v, want %v", ok, tc.want)
				}
				if got := subfontHasCJKGlyphs(font, 0); got != tc.want {
					t.Fatalf("subfontHasCJKGlyphs=%v, want %v", got, tc.want)
				}
			})
		}
	})

	t.Run("format 4 overlapping segments rejected", func(t *testing.T) {
		segs := []cmap4TestSegment{
			{start: 0x0041, end: 0x005A, delta: -0x0041},
			{start: 0x0050, end: 0x0060, delta: -0x0050},
			{start: 0x4E2D, end: 0x4E2D, delta: int16(1 - 0x4E2D)},
			{start: 0x6587, end: 0x6587, delta: int16(2 - 0x6587)},
		}
		cmap := buildSyntheticCmap(3, 1, buildCmapFormat4WithSegments(segs))
		if _, ok := inspectCJKFont(buildSyntheticSFNT(cmap, nil), -1); ok {
			t.Fatal("expected overlapping format 4 segments to be rejected")
		}
	})

	t.Run("format 12 out-of-range glyph rejected while CJK mapping stays valid", func(t *testing.T) {
		cmap := buildSyntheticCmap(3, 10, buildCmapFormat12([][3]uint32{
			{0x0041, 0x0041, 0x00EE},
			{0x4E2D, 0x4E2D, 1},
			{0x6587, 0x6587, 2},
		}))
		font := buildSyntheticSFNT(cmap, nil)
		if _, ok := inspectCJKFontWithCoverage(font, -1); ok {
			t.Fatal("expected out-of-range format 12 glyph ID to be rejected")
		}
		if subfontHasCJKGlyphs(font, 0) {
			t.Fatal("expected coverage check to reject out-of-range format 12 glyph ID")
		}
	})

	t.Run("format 12 boundary glyph IDs", func(t *testing.T) {
		cases := []struct {
			name string
			seg  [3]uint32
			want bool
		}{
			{"gid 0 accepted", [3]uint32{0x0041, 0x0041, 0}, true},
			{"gid numGlyphs-1 accepted", [3]uint32{0x0041, 0x0041, numGlyphs - 1}, true},
			{"gid numGlyphs rejected", [3]uint32{0x0041, 0x0041, numGlyphs}, false},
			{"range ending at numGlyphs-1 accepted", [3]uint32{0x0041, 0x005A, 6}, true}, // 6+25=31
			{"range crossing numGlyphs rejected", [3]uint32{0x0041, 0x005A, 7}, false},   // 7+25=32
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				groups := [][3]uint32{tc.seg, {0x4E2D, 0x4E2D, 1}, {0x6587, 0x6587, 2}}
				cmap := buildSyntheticCmap(3, 10, buildCmapFormat12(groups))
				font := buildSyntheticSFNT(cmap, nil)
				if _, ok := inspectCJKFontWithCoverage(font, -1); ok != tc.want {
					t.Fatalf("inspectCJKFontWithCoverage ok=%v, want %v", ok, tc.want)
				}
				if _, ok := inspectCJKFont(font, -1); ok != tc.want {
					t.Fatalf("inspectCJKFont ok=%v, want %v", ok, tc.want)
				}
				if got := subfontHasCJKGlyphs(font, 0); got != tc.want {
					t.Fatalf("subfontHasCJKGlyphs=%v, want %v", got, tc.want)
				}
			})
		}
	})

	t.Run("format 13 constant glyph ID checked", func(t *testing.T) {
		cases := []struct {
			name   string
			glyphs [][3]uint32
			want   bool
		}{
			{"gid 0 accepted", [][3]uint32{{0x0041, 0x005A, 0}}, true},
			{"gid numGlyphs-1 accepted", [][3]uint32{{0x0041, 0x005A, numGlyphs - 1}}, true},
			{"gid numGlyphs rejected", [][3]uint32{{0x0041, 0x005A, numGlyphs}}, false},
			{"large range checked once", [][3]uint32{{0x0041, 0x10FFFF, 1}}, true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				cmap := buildSyntheticCmap(0, 6, buildCmapFormat13(tc.glyphs))
				font := buildSyntheticSFNT(cmap, nil)
				if _, ok := inspectCJKFont(font, -1); ok != tc.want {
					t.Fatalf("inspectCJKFont ok=%v, want %v", ok, tc.want)
				}
			})
		}
	})

	t.Run("format 6 glyph array entries checked", func(t *testing.T) {
		cases := []struct {
			name   string
			glyphs []uint16
			want   bool
		}{
			{"all entries valid", []uint16{0, 1, numGlyphs - 1}, true},
			{"gid numGlyphs rejected", []uint16{1, numGlyphs}, false},
			{"later out-of-range entry rejected", []uint16{0, numGlyphs - 1, 0xEE}, false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				cmap := buildSyntheticCmap(3, 1, buildCmapFormat6(0x0041, tc.glyphs))
				font := buildSyntheticSFNT(cmap, nil)
				if _, ok := inspectCJKFont(font, -1); ok != tc.want {
					t.Fatalf("inspectCJKFont ok=%v, want %v", ok, tc.want)
				}
			})
		}
	})

	t.Run("format 0 glyph array entries checked", func(t *testing.T) {
		valid := [256]byte{}
		valid[0x41] = numGlyphs - 1
		if _, ok := inspectCJKFont(buildSyntheticSFNT(buildSyntheticCmap(0, 0, buildCmapFormat0(valid)), nil), -1); !ok {
			t.Fatal("expected in-range format 0 glyph IDs to be accepted")
		}

		invalid := [256]byte{}
		invalid[0x41] = numGlyphs
		if _, ok := inspectCJKFont(buildSyntheticSFNT(buildSyntheticCmap(0, 0, buildCmapFormat0(invalid)), nil), -1); ok {
			t.Fatal("expected format 0 glyph ID equal to numGlyphs to be rejected")
		}

		high := [256]byte{}
		high[0x41] = 0xEE
		if _, ok := inspectCJKFont(buildSyntheticSFNT(buildSyntheticCmap(0, 0, buildCmapFormat0(high)), nil), -1); ok {
			t.Fatal("expected out-of-range format 0 glyph ID to be rejected")
		}
	})

	t.Run("format 0 oversized length bytes checked", func(t *testing.T) {
		sub := buildCmapFormat0([256]byte{})
		sub = append(sub, 1, 0xEE, 0)
		binary.BigEndian.PutUint16(sub[2:4], uint16(len(sub))) // stb_truetype reaches bytes past the 256-entry array
		font := buildSyntheticSFNT(buildSyntheticCmap(0, 0, sub), nil)
		if _, ok := inspectCJKFont(font, -1); ok {
			t.Fatal("expected out-of-range byte reachable through oversized format 0 length to be rejected")
		}
	})

	t.Run("format 4 glyphIdArray glyph IDs checked", func(t *testing.T) {
		cases := []struct {
			name   string
			glyphs []uint16
			delta  int16
			want   bool
		}{
			{"gid 0 accepted", []uint16{0}, 0, true},
			{"gid numGlyphs-1 accepted", []uint16{numGlyphs - 1}, 0, true},
			{"gid numGlyphs rejected", []uint16{numGlyphs}, 0, false},
			{"out-of-range array value rejected", []uint16{0xEE}, 0, false},
			{"later array entry rejected", []uint16{1, 0xEE}, 0, false},
			{"delta-adjusted gid at numGlyphs rejected", []uint16{30}, 10, false},
			{"delta-adjusted gid in range accepted", []uint16{1}, 1, true},
			{"zero array value ignores delta", []uint16{0}, 500, true},
			{"negative delta wrap rejected", []uint16{1}, -5, false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				segs := []cmap4TestSegment{
					{start: 0x0041, end: uint16(0x0041 + len(tc.glyphs) - 1), delta: tc.delta, glyphs: tc.glyphs},
					{start: 0x4E2D, end: 0x4E2D, delta: int16(1 - 0x4E2D)},
					{start: 0x6587, end: 0x6587, delta: int16(2 - 0x6587)},
				}
				cmap := buildSyntheticCmap(3, 1, buildCmapFormat4WithSegments(segs))
				font := buildSyntheticSFNT(cmap, nil)
				if _, ok := inspectCJKFontWithCoverage(font, -1); ok != tc.want {
					t.Fatalf("inspectCJKFontWithCoverage ok=%v, want %v", ok, tc.want)
				}
				if _, ok := inspectCJKFont(font, -1); ok != tc.want {
					t.Fatalf("inspectCJKFont ok=%v, want %v", ok, tc.want)
				}
			})
		}
	})
}

func TestInspectCJKFontGlyphDataBounds(t *testing.T) {
	f4WithCJK := buildSyntheticCmap(3, 1, buildCmapFormat4([][3]uint16{
		{0x4E2D, 0x4E2D, 1},
		{0x6587, 0x6587, 2},
	}))

	// buildFont places the glyph at the start of glyf and leaves glyphs 1..31
	// empty at the end, so the final loca offset equals glyfLen.
	buildFont := func(glyph []byte) []byte {
		glyf := append([]byte(nil), glyph...)
		if len(glyf)%2 != 0 {
			glyf = append(glyf, 0) // short loca stores offsets in 2-byte units
		}
		loca := make([]byte, 33*2)
		for i := 1; i <= 32; i++ {
			binary.BigEndian.PutUint16(loca[i*2:i*2+2], uint16(len(glyf)/2))
		}
		return buildSyntheticSFNTWithGlyf(f4WithCJK, nil, 32, glyf, loca)
	}

	t.Run("non-empty glyph shorter than header rejected", func(t *testing.T) {
		font := buildFont(make([]byte, 8))
		if _, ok := inspectCJKFontWithCoverage(font, -1); ok {
			t.Fatal("expected non-empty glyph shorter than the 10-byte header to be rejected")
		}
	})

	t.Run("valid 10-byte simple glyph at end of glyf accepted", func(t *testing.T) {
		font := buildFont(make([]byte, 10)) // numberOfContours == 0, last loca offset == glyfLen
		if _, ok := inspectCJKFontWithCoverage(font, -1); !ok {
			t.Fatal("expected 10-byte simple glyph at the end of glyf to be accepted")
		}
	})

	t.Run("simple contour data past glyf end rejected", func(t *testing.T) {
		glyph := make([]byte, 10)
		binary.BigEndian.PutUint16(glyph[0:2], 1) // one contour, but no endPts data
		font := buildFont(glyph)
		if _, ok := inspectCJKFontWithCoverage(font, -1); ok {
			t.Fatal("expected simple glyph with contour data past glyf to be rejected")
		}
	})

	t.Run("simple coordinate data past glyf end rejected", func(t *testing.T) {
		glyph := make([]byte, 18)
		binary.BigEndian.PutUint16(glyph[0:2], 1)
		// endPts[0]=0 at 10:12, instructionLength=0 at 12:14, flag=0 at 14.
		// Flag 0 asks for 2-byte x and y deltas (4 bytes) but only 3 remain.
		font := buildFont(glyph)
		if _, ok := inspectCJKFontWithCoverage(font, -1); ok {
			t.Fatal("expected simple glyph with truncated coordinate data to be rejected")
		}
	})

	t.Run("valid simple glyph with one contour accepted", func(t *testing.T) {
		glyph := make([]byte, 16)
		binary.BigEndian.PutUint16(glyph[0:2], 1)
		// endPts[0]=0, instructionLength=0, flag 0x31 (on-curve, x/y unchanged).
		glyph[14] = 0x31
		font := buildFont(glyph)
		if _, ok := inspectCJKFontWithCoverage(font, -1); !ok {
			t.Fatal("expected valid minimal simple glyph to be accepted")
		}
	})

	compositeGlyph := func(records ...[]byte) []byte {
		out := make([]byte, 10)
		binary.BigEndian.PutUint16(out[0:2], 0xFFFF) // numberOfContours = -1
		for _, rec := range records {
			out = append(out, rec...)
		}
		return out
	}
	component := func(flags, glyphIndex uint16, extra ...byte) []byte {
		out := make([]byte, 4+len(extra))
		binary.BigEndian.PutUint16(out[0:2], flags)
		binary.BigEndian.PutUint16(out[2:4], glyphIndex)
		copy(out[4:], extra)
		return out
	}
	headerOnlyComposite := make([]byte, 10)
	binary.BigEndian.PutUint16(headerOnlyComposite[0:2], 0xFFFF)

	validCompositeCases := []struct {
		name string
		recs [][]byte
	}{
		{"byte args", [][]byte{component(0x0002, 1, 0, 0)}},
		{"word args", [][]byte{component(0x0003, 1, 0, 0, 0, 0)}},
		{"scale", [][]byte{component(0x000A, 1, 0, 0, 0, 0)}},               // byte args + WE_HAVE_A_SCALE
		{"x and y scale", [][]byte{component(0x0042, 1, 0, 0, 0, 0, 0, 0)}}, // byte args + WE_HAVE_AN_X_AND_Y_SCALE
		{"two by two", [][]byte{component(0x0082, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)}},
		{"multiple components", [][]byte{
			component(0x0022, 1, 0, 0), // MORE_COMPONENTS + byte args
			component(0x0002, 1, 0, 0),
		}},
	}
	for _, tc := range validCompositeCases {
		t.Run("composite "+tc.name+" accepted", func(t *testing.T) {
			font := buildFont(compositeGlyph(tc.recs...))
			if _, ok := inspectCJKFontWithCoverage(font, -1); !ok {
				t.Fatalf("expected composite glyph (%s) to be accepted", tc.name)
			}
		})
	}

	invalidCompositeCases := []struct {
		name  string
		glyph []byte
	}{
		{"header only", headerOnlyComposite},
		{"truncated word args", compositeGlyph(component(0x0003, 1, 0, 0))},
		{"truncated scale", compositeGlyph(component(0x000A, 1, 0, 0))},
		{"more components without next record", compositeGlyph(component(0x0022, 1, 0, 0))},
	}
	for _, tc := range invalidCompositeCases {
		t.Run("composite "+tc.name+" rejected", func(t *testing.T) {
			font := buildFont(tc.glyph)
			if _, ok := inspectCJKFontWithCoverage(font, -1); ok {
				t.Fatalf("expected composite glyph (%s) to be rejected", tc.name)
			}
		})
	}

	t.Run("long loca minimal simple glyph accepted", func(t *testing.T) {
		glyph := make([]byte, 15)
		binary.BigEndian.PutUint16(glyph[0:2], 1)
		// endPts[0]=0, instructionLength=0, flag 0x31 (on-curve, x/y unchanged).
		glyph[14] = 0x31
		loca := make([]byte, 33*4)
		for i := 1; i <= 32; i++ {
			binary.BigEndian.PutUint32(loca[i*4:i*4+4], uint32(len(glyph)))
		}
		font := buildSyntheticSFNTWithGlyf(f4WithCJK, nil, 32, glyph, loca)
		head, ok := findSFNTTable(font, 0, "head")
		if !ok {
			t.Fatal("synthetic font is missing head")
		}
		binary.BigEndian.PutUint16(head[50:52], 1) // long loca offsets
		if _, ok := inspectCJKFontWithCoverage(font, -1); !ok {
			t.Fatal("expected valid long-format loca font to be accepted")
		}
	})
}

func TestReadBoundedFontFile(t *testing.T) {
	tmp := t.TempDir()

	if _, err := readBoundedFontFile(filepath.Join(tmp, "missing.ttf")); err == nil {
		t.Fatal("expected error for missing file")
	}

	dirPath := filepath.Join(tmp, "subdir")
	if err := os.Mkdir(dirPath, 0755); err != nil {
		t.Fatalf("Mkdir failed: %v", err)
	}
	if _, err := readBoundedFontFile(dirPath); !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("directory: got err=%v, want os.ErrInvalid", err)
	}

	tooSmall := filepath.Join(tmp, "small.ttf")
	if err := os.WriteFile(tooSmall, make([]byte, 100), 0644); err != nil {
		t.Fatalf("WriteFile small failed: %v", err)
	}
	if _, err := readBoundedFontFile(tooSmall); !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("100-byte file: got err=%v, want os.ErrInvalid", err)
	}

	validSize := filepath.Join(tmp, "ok.ttf")
	want := make([]byte, 101)
	if err := os.WriteFile(validSize, want, 0644); err != nil {
		t.Fatalf("WriteFile ok failed: %v", err)
	}
	got, err := readBoundedFontFile(validSize)
	if err != nil {
		t.Fatalf("101-byte file unexpected error: %v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("101-byte file len=%d, want %d", len(got), len(want))
	}
}

func TestParseFontconfigOutput(t *testing.T) {
	p, idx := parseFontconfigOutput("/usr/share/fonts/noto-cjk/NotoSansCJK-VF.ttf.ttc\n65538\n")
	if p != "/usr/share/fonts/noto-cjk/NotoSansCJK-VF.ttf.ttc" || idx != 2 {
		t.Fatalf("got (%q, %d), want (NotoSansCJK-VF.ttf.ttc, 2)", p, idx)
	}

	p, idx = parseFontconfigOutput("/usr/share/fonts/foo.woff2\n0\n")
	if p != "" || idx != -1 {
		t.Fatalf("unsupported extension: got (%q, %d), want (\"\", -1)", p, idx)
	}
}

func shiftSFNTTableOffsets(font []byte, delta uint32) []byte {
	out := append([]byte(nil), font...)
	numTables := int(binary.BigEndian.Uint16(out[4:6]))
	for i := 0; i < numTables; i++ {
		offPos := 12 + i*16 + 8
		oldOff := binary.BigEndian.Uint32(out[offPos : offPos+4])
		binary.BigEndian.PutUint32(out[offPos:offPos+4], oldOff+delta)
	}
	return out
}

func buildSyntheticTTC(fonts ...[]byte) []byte {
	headerLen := 12 + len(fonts)*4
	out := make([]byte, headerLen)
	copy(out[0:4], "ttcf")
	binary.BigEndian.PutUint32(out[4:8], 0x00010000)
	binary.BigEndian.PutUint32(out[8:12], uint32(len(fonts)))
	off := uint32(headerLen)
	for i, f := range fonts {
		binary.BigEndian.PutUint32(out[12+i*4:16+i*4], off)
		out = append(out, shiftSFNTTableOffsets(f, off)...)
		off += uint32(len(f))
	}
	return out
}

func buildDuplicateTagSFNT(cmap, cff []byte, dupTag string, dupOff, dupLen uint32) []byte {
	base := buildSyntheticSFNT(cmap, cff)
	numTables := int(binary.BigEndian.Uint16(base[4:6]))
	newNum := numTables + 1
	headerShift := uint32(16)
	out := make([]byte, 12+newNum*16)
	copy(out[0:4], base[0:4])
	binary.BigEndian.PutUint16(out[4:6], uint16(newNum))
	// Insert bad record first
	copy(out[12:16], dupTag)
	binary.BigEndian.PutUint32(out[20:24], dupOff)
	binary.BigEndian.PutUint32(out[24:28], dupLen)
	for i := 0; i < numTables; i++ {
		src := base[12+i*16 : 12+(i+1)*16]
		dst := out[12+(i+1)*16 : 12+(i+2)*16]
		copy(dst, src)
		oldOff := binary.BigEndian.Uint32(src[8:12])
		binary.BigEndian.PutUint32(dst[8:12], oldOff+headerShift)
	}
	out = append(out, base[12+numTables*16:]...)
	return out
}

func addSFNTTable(base []byte, tag string, data []byte) []byte {
	numTables := int(binary.BigEndian.Uint16(base[4:6]))
	newNum := numTables + 1
	headerShift := uint32(16)
	out := make([]byte, 12+newNum*16)
	copy(out[0:4], base[0:4])
	binary.BigEndian.PutUint16(out[4:6], uint16(newNum))
	for i := 0; i < numTables; i++ {
		src := base[12+i*16 : 12+(i+1)*16]
		dst := out[12+i*16 : 12+(i+1)*16]
		copy(dst, src)
		oldOff := binary.BigEndian.Uint32(src[8:12])
		binary.BigEndian.PutUint32(dst[8:12], oldOff+headerShift)
	}
	body := base[12+numTables*16:]
	newOff := uint32(len(out) + len(body))
	rec := out[12+numTables*16 : 12+newNum*16]
	copy(rec[0:4], tag)
	binary.BigEndian.PutUint32(rec[8:12], newOff)
	binary.BigEndian.PutUint32(rec[12:16], uint32(len(data)))
	out = append(out, body...)
	out = append(out, data...)
	return out
}

func buildSyntheticSFNT(cmap, cff []byte) []byte {
	numGlyphs := uint16(32)
	if cff != nil {
		numGlyphs = 3
	}
	return buildSyntheticSFNTWithTables(cmap, cff, numGlyphs, make([]byte, int(numGlyphs+1)*2))
}

func buildSyntheticSFNTWithTables(cmap, cff []byte, numGlyphs uint16, loca []byte) []byte {
	return buildSyntheticSFNTWithGlyf(cmap, cff, numGlyphs, make([]byte, 4), loca)
}

func buildSyntheticSFNTWithGlyf(cmap, cff []byte, numGlyphs uint16, glyf, loca []byte) []byte {
	type tbl struct {
		tag  string
		data []byte
	}
	maxp := make([]byte, 6)
	binary.BigEndian.PutUint32(maxp[0:4], 0x00010000)
	binary.BigEndian.PutUint16(maxp[4:6], numGlyphs)

	hhea := make([]byte, 36)
	binary.BigEndian.PutUint16(hhea[34:36], numGlyphs) // numberOfHMetrics
	hmtx := make([]byte, 4*int(numGlyphs))

	tables := []tbl{
		{tag: "cmap", data: cmap},
		{tag: "head", data: make([]byte, 54)},
		{tag: "hhea", data: hhea},
		{tag: "hmtx", data: hmtx},
		{tag: "maxp", data: maxp},
	}
	var sfntVer uint32 = 0x00010000
	if cff != nil {
		sfntVer = 0x4F54544F // 'OTTO'
		binary.BigEndian.PutUint32(maxp[0:4], 0x00005000)
		tables = append(tables, tbl{tag: "CFF ", data: cff})
	} else {
		tables = append(tables,
			tbl{tag: "glyf", data: glyf},
			tbl{tag: "loca", data: loca},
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
	binary.BigEndian.PutUint16(out[0:2], 0) // version
	binary.BigEndian.PutUint16(out[2:4], 1) // numTables
	binary.BigEndian.PutUint16(out[4:6], platformID)
	binary.BigEndian.PutUint16(out[6:8], encodingID)
	binary.BigEndian.PutUint32(out[8:12], 12) // subtable offset
	copy(out[12:], subtable)
	return out
}

// buildCmapFormat0 builds a format 0 subtable mapping byte codes 0..255.
func buildCmapFormat0(glyphs [256]byte) []byte {
	out := make([]byte, 262)
	binary.BigEndian.PutUint16(out[0:2], 0)
	binary.BigEndian.PutUint16(out[2:4], 262)
	copy(out[6:], glyphs[:])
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
	entrySelector := bits.Len(uint(segCount)) - 1
	searchRange := (1 << entrySelector) * 2
	rangeShift := segCount*2 - searchRange
	binary.BigEndian.PutUint16(out[8:10], uint16(searchRange))
	binary.BigEndian.PutUint16(out[10:12], uint16(entrySelector))
	binary.BigEndian.PutUint16(out[12:14], uint16(rangeShift))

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

// cmap4TestSegment describes one format 4 segment. When glyphs is non-nil,
// the segment reads glyphIdArray through idRangeOffset; delta stays in effect
// for the delta-based and glyphIdArray-based mappings.
type cmap4TestSegment struct {
	start, end uint16
	delta      int16
	glyphs     []uint16
}

// buildCmapFormat4WithSegments builds a format 4 subtable that can use both
// idDelta-only and glyphIdArray-backed idRangeOffset segments.
func buildCmapFormat4WithSegments(segs []cmap4TestSegment) []byte {
	segs = append(segs, cmap4TestSegment{start: 0xFFFF, end: 0xFFFF, delta: 1}) // required sentinel
	segCount := len(segs)
	roBase := 14 + segCount*2 + 2 + segCount*2 + segCount*2
	glyphArrayStart := roBase + segCount*2

	glyphArray := make([]uint16, 0)
	roOffsets := make([]uint16, segCount)
	for i, s := range segs {
		if s.glyphs == nil {
			continue
		}
		roOffsets[i] = uint16(glyphArrayStart + len(glyphArray)*2 - (roBase + i*2))
		glyphArray = append(glyphArray, s.glyphs...)
	}

	length := glyphArrayStart + len(glyphArray)*2
	out := make([]byte, length)
	binary.BigEndian.PutUint16(out[0:2], 4)
	binary.BigEndian.PutUint16(out[2:4], uint16(length))
	binary.BigEndian.PutUint16(out[6:8], uint16(segCount*2))
	entrySelector := bits.Len(uint(segCount)) - 1
	searchRange := (1 << entrySelector) * 2
	rangeShift := segCount*2 - searchRange
	binary.BigEndian.PutUint16(out[8:10], uint16(searchRange))
	binary.BigEndian.PutUint16(out[10:12], uint16(entrySelector))
	binary.BigEndian.PutUint16(out[12:14], uint16(rangeShift))

	endBase := 14
	startBase := endBase + segCount*2 + 2
	deltaBase := startBase + segCount*2
	for i, s := range segs {
		binary.BigEndian.PutUint16(out[endBase+i*2:endBase+i*2+2], s.end)
		binary.BigEndian.PutUint16(out[startBase+i*2:startBase+i*2+2], s.start)
		binary.BigEndian.PutUint16(out[deltaBase+i*2:deltaBase+i*2+2], uint16(s.delta))
		binary.BigEndian.PutUint16(out[roBase+i*2:roBase+i*2+2], roOffsets[i])
	}
	for i, glyph := range glyphArray {
		binary.BigEndian.PutUint16(out[glyphArrayStart+i*2:glyphArrayStart+i*2+2], glyph)
	}
	return out
}

// buildCmapFormat6 builds a format 6 subtable for a contiguous code range.
func buildCmapFormat6(first uint16, glyphs []uint16) []byte {
	length := 10 + len(glyphs)*2
	out := make([]byte, length)
	binary.BigEndian.PutUint16(out[0:2], 6)
	binary.BigEndian.PutUint16(out[2:4], uint16(length))
	binary.BigEndian.PutUint16(out[6:8], first)
	binary.BigEndian.PutUint16(out[8:10], uint16(len(glyphs)))
	for i, glyph := range glyphs {
		binary.BigEndian.PutUint16(out[10+i*2:12+i*2], glyph)
	}
	return out
}

// buildCmapFormat12 builds a format 12 subtable.
// Each entry is {startCharCode, endCharCode, startGlyphID}.
func buildCmapFormat12(groups [][3]uint32) []byte {
	return buildCmapFormat12Or13(12, groups)
}

// buildCmapFormat13 builds a format 13 subtable.
// Each entry is {startCharCode, endCharCode, glyphID}.
func buildCmapFormat13(groups [][3]uint32) []byte {
	return buildCmapFormat12Or13(13, groups)
}

func buildCmapFormat12Or13(format uint16, groups [][3]uint32) []byte {
	length := 16 + len(groups)*12
	out := make([]byte, length)
	binary.BigEndian.PutUint16(out[0:2], format)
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
