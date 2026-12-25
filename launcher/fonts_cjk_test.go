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
		if _, ok := inspectCJKFont(font, -1); !ok {
			t.Fatal("expected CFF with maxp.numGlyphs=2 <= csCount=3 to pass SFNT validation")
		}
		if subfontHasCJKGlyphs(font, 0) {
			t.Fatal("expected mapped GID >= maxp.numGlyphs to fail coverage check")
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
	type tbl struct {
		tag  string
		data []byte
	}
	maxp := make([]byte, 6)
	binary.BigEndian.PutUint32(maxp[0:4], 0x00010000)
	binary.BigEndian.PutUint16(maxp[4:6], numGlyphs)

	tables := []tbl{
		{tag: "cmap", data: cmap},
		{tag: "head", data: make([]byte, 54)},
		{tag: "hhea", data: make([]byte, 36)},
		{tag: "hmtx", data: make([]byte, 4)},
		{tag: "maxp", data: maxp},
	}
	var sfntVer uint32 = 0x00010000
	if cff != nil {
		sfntVer = 0x4F54544F // 'OTTO'
		binary.BigEndian.PutUint32(maxp[0:4], 0x00005000)
		tables = append(tables, tbl{tag: "CFF ", data: cff})
	} else {
		tables = append(tables,
			tbl{tag: "glyf", data: make([]byte, 4)},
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
