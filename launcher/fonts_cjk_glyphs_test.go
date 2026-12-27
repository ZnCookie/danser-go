package launcher

import (
	"encoding/binary"
	"testing"
)

// testCJKFont builds a 32-glyph TrueType font whose cmap maps 中 to glyph 1
// and 文 to glyph 2, so the glyph data exercises the CJK coverage paths too.
func testCJKFont(t *testing.T, glyphs [][]byte) []byte {
	t.Helper()
	const numGlyphs = 32
	cmap := buildSyntheticCmap(3, 1, buildCmapFormat4([][3]uint16{
		{0x4E2D, 0x4E2D, 1},
		{0x6587, 0x6587, 2},
	}))

	glyf := make([]byte, 0)
	loca := make([]byte, (numGlyphs+1)*2)
	for i := 0; i < numGlyphs; i++ {
		binary.BigEndian.PutUint16(loca[i*2:i*2+2], uint16(len(glyf)/2))
		if i < len(glyphs) {
			glyf = append(glyf, glyphs[i]...)
			if len(glyf)%2 != 0 {
				glyf = append(glyf, 0) // short loca stores offsets in 2-byte units
			}
		}
	}
	binary.BigEndian.PutUint16(loca[numGlyphs*2:numGlyphs*2+2], uint16(len(glyf)/2))
	return buildSyntheticSFNTWithGlyf(cmap, nil, numGlyphs, glyf, loca)
}

func testCJKComposite(records ...[]byte) []byte {
	out := make([]byte, 10)
	binary.BigEndian.PutUint16(out[0:2], 0xFFFF) // numberOfContours = -1
	for _, rec := range records {
		out = append(out, rec...)
	}
	return out
}

func testCJKComponent(flags, glyphIndex uint16, extra ...byte) []byte {
	out := make([]byte, 4+len(extra))
	binary.BigEndian.PutUint16(out[0:2], flags)
	binary.BigEndian.PutUint16(out[2:4], glyphIndex)
	copy(out[4:], extra)
	return out
}

// testCJKSimpleRaw builds a simple glyph with the given endPts and raw
// run-length encoded flag bytes. All decoded flags used by these tests set the
// x/y "same" bits, so the glyph has no coordinate bytes.
func testCJKSimpleRaw(endPts []uint16, rawFlags ...byte) []byte {
	out := make([]byte, 10)
	binary.BigEndian.PutUint16(out[0:2], uint16(len(endPts)))
	for _, end := range endPts {
		out = binary.BigEndian.AppendUint16(out, end)
	}
	out = binary.BigEndian.AppendUint16(out, 0) // instructionLength
	out = append(out, rawFlags...)
	return out
}

// testCJKSimple builds a simple glyph with one flag byte per point.
func testCJKSimple(endPts []uint16, flags ...byte) []byte {
	return testCJKSimpleRaw(endPts, flags...)
}

// testCJKComponents builds a composite glyph that references each target once.
func testCJKComponents(targets ...uint16) []byte {
	records := make([][]byte, 0, len(targets))
	for i, target := range targets {
		flags := uint16(0x0002) // ARGS_ARE_XY_VALUES, byte args
		if i != len(targets)-1 {
			flags |= 0x0020 // MORE_COMPONENTS
		}
		records = append(records, testCJKComponent(flags, target, 0, 0))
	}
	return testCJKComposite(records...)
}

// testCJKRepeatComponents builds a composite glyph with count components that
// all reference target.
func testCJKRepeatComponents(target uint16, count int) []byte {
	records := make([][]byte, 0, count)
	for i := 0; i < count; i++ {
		flags := uint16(0x0002)
		if i != count-1 {
			flags |= 0x0020
		}
		records = append(records, testCJKComponent(flags, target, 0, 0))
	}
	return testCJKComposite(records...)
}

func TestInspectCJKFontRejectsMalformedCompositeGraph(t *testing.T) {
	// Chain helpers: glyph i references glyph i+1 with byte XY args.
	chain := func(first, last int) [][]byte {
		glyphs := make([][]byte, last+2)
		for gid := first; gid <= last; gid++ {
			glyphs[gid] = testCJKComposite(testCJKComponent(0x0002, uint16(gid+1), 0, 0))
		}
		return glyphs
	}

	rejectCases := []struct {
		name   string
		glyphs [][]byte
	}{
		{
			"component glyph ID equals numGlyphs",
			[][]byte{nil, testCJKComposite(testCJKComponent(0x0002, 32, 0, 0))},
		},
		{
			"component glyph ID out of range",
			[][]byte{nil, testCJKComposite(testCJKComponent(0x0002, 0xFFFF, 0, 0))},
		},
		{
			"self-referencing composite",
			[][]byte{nil, testCJKComposite(testCJKComponent(0x0002, 1, 0, 0))},
		},
		{
			"mutually recursive composites",
			[][]byte{
				nil,
				testCJKComposite(testCJKComponent(0x0002, 2, 0, 0)),
				testCJKComposite(testCJKComponent(0x0002, 1, 0, 0)),
			},
		},
		{
			"composite chain deeper than limit",
			chain(1, 17), // glyph 1 -> ... -> glyph 18 (empty): depth 17
		},
		{
			"matching-point component without XY args",
			[][]byte{nil, testCJKComposite(testCJKComponent(0x0000, 2, 0, 0))},
		},
	}
	for _, tc := range rejectCases {
		t.Run(tc.name, func(t *testing.T) {
			font := testCJKFont(t, tc.glyphs)
			if isValidSFNTSubfont(font, 0) {
				t.Fatalf("isValidSFNTSubfont accepted %s", tc.name)
			}
			if _, ok := inspectCJKFontWithCoverage(font, -1); ok {
				t.Fatalf("inspectCJKFontWithCoverage accepted %s", tc.name)
			}
		})
	}

	acceptCases := []struct {
		name   string
		glyphs [][]byte
	}{
		{
			"composite referencing empty glyph",
			[][]byte{nil, testCJKComposite(testCJKComponent(0x0002, 2, 0, 0))},
		},
		{
			"composite chain at depth limit",
			chain(1, 16), // glyph 1 -> ... -> glyph 17 (empty): depth 16
		},
		{
			"two sibling components",
			[][]byte{
				nil,
				testCJKComposite(
					testCJKComponent(0x0022, 2, 0, 0), // MORE_COMPONENTS
					testCJKComponent(0x0002, 3, 0, 0),
				),
				{0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00},
				{0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00},
			},
		},
	}
	for _, tc := range acceptCases {
		t.Run(tc.name, func(t *testing.T) {
			font := testCJKFont(t, tc.glyphs)
			if !isValidSFNTSubfont(font, 0) {
				t.Fatalf("isValidSFNTSubfont rejected valid %s", tc.name)
			}
			if _, ok := inspectCJKFontWithCoverage(font, -1); !ok {
				t.Fatalf("inspectCJKFontWithCoverage rejected valid %s", tc.name)
			}
		})
	}
}

func TestInspectCJKFontRejectsSimpleGlyphContourStartOOB(t *testing.T) {
	// stbtt__GetGlyphShapeTT reads vertices[off+i+1] when a contour starts on
	// an off-curve point. At the final point that is one past the allocated
	// vertices, so the last contour must not start off-curve on that point.
	rejectCases := []struct {
		name   string
		glyphs [][]byte
	}{
		{
			"single off-curve point",
			[][]byte{nil, testCJKSimple([]uint16{0}, 0x30)},
		},
		{
			"off-curve single-point last contour after a full contour",
			// next_move reaches point 1 (the final point) as a contour start.
			[][]byte{nil, testCJKSimple([]uint16{0, 1}, 0x31, 0x30)},
		},
		{
			"run-length encoded off-curve single point",
			// 0x38 = off-curve + x/y same + REPEAT, repeat count 0 covers 1 point.
			[][]byte{nil, testCJKSimpleRaw([]uint16{0}, 0x38, 0x00)},
		},
		{
			"non-monotonic endPts still trigger final off-curve start",
			// next_move=2 from endPts[0]=1, so point 2 is a contour start.
			[][]byte{nil, testCJKSimple([]uint16{1, 0, 2}, 0x31, 0x31, 0x30)},
		},
	}
	for _, tc := range rejectCases {
		t.Run(tc.name+" rejected", func(t *testing.T) {
			font := testCJKFont(t, tc.glyphs)
			if isValidSFNTSubfont(font, 0) {
				t.Fatalf("isValidSFNTSubfont accepted %s", tc.name)
			}
			if _, ok := inspectCJKFontWithCoverage(font, -1); ok {
				t.Fatalf("inspectCJKFontWithCoverage accepted %s", tc.name)
			}
		})
	}

	acceptCases := []struct {
		name   string
		glyphs [][]byte
	}{
		{
			"single on-curve point",
			[][]byte{nil, testCJKSimple([]uint16{0}, 0x31)},
		},
		{
			"run-length repeated on-curve flags",
			// 0x39 = on-curve + x/y same + REPEAT, repeat 3 covers 4 points.
			[][]byte{nil, testCJKSimpleRaw([]uint16{1, 3}, 0x39, 0x03)},
		},
		{
			"run-length count beyond remaining points is truncated",
			// repeat 255 covers 256 points, but only 2 points exist.
			[][]byte{nil, testCJKSimpleRaw([]uint16{0, 1}, 0x39, 0xFF)},
		},
		{
			"last point off-curve but not a contour start",
			[][]byte{nil, testCJKSimple([]uint16{1}, 0x31, 0x30)},
		},
		{
			"first and last points off-curve across contours",
			[][]byte{nil, testCJKSimple([]uint16{1, 3}, 0x30, 0x31, 0x30, 0x30)},
		},
		{
			"skipped start prevents reaching final off-curve point",
			// The contour 2 start (point 2) is consumed as point 1's start,
			// so stbtt stops updating next_move before reaching point 4.
			[][]byte{nil, testCJKSimple([]uint16{0, 1, 3, 4}, 0x31, 0x30, 0x31, 0x31, 0x30)},
		},
		{
			"endPts with contiguous final contour",
			[][]byte{nil, testCJKSimple([]uint16{1, 2}, 0x31, 0x31, 0x31)},
		},
		{
			"non-monotonic endPts with on-curve final point",
			// Triggers at 0 and 2: endPts[1]=0 resets next_move to 1.
			[][]byte{nil, testCJKSimple([]uint16{1, 0, 2}, 0x31, 0x31, 0x31)},
		},
		{
			"non-monotonic endPts keeps final off-curve point out of triggers",
			// next_move stops at 1 after point 2, so point 3 is never a start.
			[][]byte{nil, testCJKSimple([]uint16{1, 0, 3}, 0x31, 0x31, 0x31, 0x30)},
		},
	}
	for _, tc := range acceptCases {
		t.Run(tc.name+" accepted", func(t *testing.T) {
			font := testCJKFont(t, tc.glyphs)
			if !isValidSFNTSubfont(font, 0) {
				t.Fatalf("isValidSFNTSubfont rejected %s", tc.name)
			}
			if _, ok := inspectCJKFontWithCoverage(font, -1); !ok {
				t.Fatalf("inspectCJKFontWithCoverage rejected %s", tc.name)
			}
		})
	}
}

func TestInspectCJKFontCompositeGraphCostAndSharing(t *testing.T) {
	// Shared subgraph: glyph 11 -> ... -> glyph 20 (empty), depth 9, cost 10.
	// Glyphs 2..9 each reference glyph 11, and glyph 1 references glyphs 2..9.
	// stbtt expands glyph 11's chain once per parent/component occurrence:
	// cost = 1 + 8*(1 + 10) = 89, depth = 11, both within the limits.
	shared := make([][]byte, 21)
	for gid := 11; gid <= 19; gid++ {
		shared[gid] = testCJKComposite(testCJKComponent(0x0002, uint16(gid+1), 0, 0))
	}
	for gid := 2; gid <= 9; gid++ {
		shared[gid] = testCJKComposite(testCJKComponent(0x0002, 11, 0, 0))
	}
	shared[1] = testCJKComponents(2, 3, 4, 5, 6, 7, 8, 9)

	acceptCases := []struct {
		name   string
		glyphs [][]byte
	}{
		{
			"diamond DAG reuses shared leaf",
			[][]byte{
				nil,
				testCJKComponents(2, 3),
				testCJKComposite(testCJKComponent(0x0002, 4, 0, 0)),
				testCJKComposite(testCJKComponent(0x0002, 4, 0, 0)),
			},
		},
		{
			"duplicate component references count per occurrence",
			[][]byte{
				nil,
				testCJKRepeatComponents(2, 3),
				testCJKComposite(testCJKComponent(0x0002, 3, 0, 0)),
			},
		},
		{
			"shared deep subgraph reached through many parents",
			shared,
		},
		{
			"expansion cost at budget",
			// 1 root + 4095 leaf components = 4096 stbtt calls.
			[][]byte{nil, testCJKRepeatComponents(2, 4095)},
		},
	}
	for _, tc := range acceptCases {
		t.Run(tc.name+" accepted", func(t *testing.T) {
			font := testCJKFont(t, tc.glyphs)
			if !isValidSFNTSubfont(font, 0) {
				t.Fatalf("isValidSFNTSubfont rejected valid %s", tc.name)
			}
			if _, ok := inspectCJKFontWithCoverage(font, -1); !ok {
				t.Fatalf("inspectCJKFontWithCoverage rejected valid %s", tc.name)
			}
		})
	}

	fanout := make([][]byte, 18) // glyphs 1..16 composite, glyph 17 empty
	for gid := 1; gid <= 16; gid++ {
		fanout[gid] = testCJKRepeatComponents(uint16(gid+1), 8)
	}

	rejectCases := []struct {
		name   string
		glyphs [][]byte
	}{
		{
			"16-level fan-out exceeds expansion budget",
			fanout,
		},
		{
			"expansion cost over budget",
			// 1 root + 4096 leaf components = 4097 stbtt calls.
			[][]byte{nil, testCJKRepeatComponents(2, 4096)},
		},
		{
			"component record count over parser cap",
			// Rejected before the graph cost loop is reached.
			[][]byte{nil, testCJKRepeatComponents(2, 4097)},
		},
	}
	for _, tc := range rejectCases {
		t.Run(tc.name+" rejected", func(t *testing.T) {
			font := testCJKFont(t, tc.glyphs)
			if isValidSFNTSubfont(font, 0) {
				t.Fatalf("isValidSFNTSubfont accepted %s", tc.name)
			}
			if _, ok := inspectCJKFontWithCoverage(font, -1); ok {
				t.Fatalf("inspectCJKFontWithCoverage accepted %s", tc.name)
			}
		})
	}
}
