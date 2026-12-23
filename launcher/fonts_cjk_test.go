package launcher

import (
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
	ttcPath := "/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc"
	if data, err := os.ReadFile(ttcPath); err == nil {
		idx, ok := inspectCJKFont(data, -1)
		if !ok {
			t.Fatalf("expected %s to be valid", ttcPath)
		}
		if idx != 2 {
			t.Errorf("expected SC subfont index 2 for %s, got %d", ttcPath, idx)
		}
	}
}
