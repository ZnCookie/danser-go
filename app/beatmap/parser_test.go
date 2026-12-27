package beatmap

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestBeatmap(t *testing.T, events, hitObjects string) string {
	t.Helper()
	content := strings.Join([]string{
		"osu file format v14",
		"",
		"[General]",
		"AudioFilename: audio.mp3",
		"Mode: 0",
		"",
		"[Metadata]",
		"Title: Parser Boundary",
		"Artist: Artist",
		"Creator: Creator",
		"Version: Normal",
		"",
		"[TimingPoints]",
		"0,500,4,2,0,100,1,0",
		"",
		"[Events]",
		events,
		"",
		"[HitObjects]",
		hitObjects,
		"",
	}, "\n")
	path := filepath.Join(t.TempDir(), "test.osu")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestHitObjectsFieldBoundaries(t *testing.T) {
	cases := []struct {
		name        string
		line        string
		wantObjects int
		wantCircles int
		wantSliders int
		wantLength  int
	}{
		{"too short 3 fields", "256,192,1000", 0, 0, 0, 0},
		{"circle 4 fields missing hitSound", "256,192,1000,1", 0, 0, 0, 1000},
		{"circle 5 fields valid", "256,192,1000,1,0", 1, 1, 0, 1000},
		{"circle 6 fields valid", "256,192,1000,1,0,0:0:0:0:", 1, 1, 0, 1000},
		{"circle short hitSample no colon", "256,192,1000,1,0,1", 1, 1, 0, 1000},
		{"slider 5 fields missing curve", "256,192,1000,2,0", 0, 0, 0, 1000},
		{"slider 6 fields missing repeats/length", "256,192,1000,2,0,L|300:192", 0, 0, 0, 1000},
		{"slider 7 fields missing length", "256,192,1000,2,0,L|300:192,1", 0, 0, 0, 1000},
		{"slider 8 fields valid", "256,192,1000,2,0,L|300:192,1,100", 1, 0, 1, 1000},
		{"slider short edgeSounds sampleSet", "256,192,1000,2,0,L|300:192,1,100,1|2,0", 1, 0, 1, 1000},
		{"spinner 5 fields missing endTime", "256,192,1000,8,0", 0, 0, 0, 0},
		{"spinner 6 fields valid", "256,192,1000,8,0,2000", 1, 0, 0, 2000},
		{"longnote 5 fields", "256,192,1000,128,0", 0, 0, 0, 0},
		{"longnote 6 fields not playable in std", "256,192,1000,128,0,2000:0", 0, 0, 1, 2000},
		{"mixed valid and malformed", "256,192,1000\n256,192,1200,1,0\n256,192,1300,1\n100,100,1500,2,0,L|200:100,1,50", 2, 1, 1, 1500},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("panicked on %q: %v", tc.line, r)
				}
			}()

			path := writeTestBeatmap(t, "", tc.line)
			bm := NewBeatMap()
			bm.BaseDir, bm.Dir, bm.File = filepath.Dir(path), "", filepath.Base(path)
			if err := ParseBeatMap(bm); err != nil {
				t.Fatalf("ParseBeatMapFromPath failed: %v", err)
			}
			ParseObjects(bm, true, false)

			if len(bm.HitObjects) != tc.wantObjects {
				t.Errorf("len(HitObjects) = %d, want %d", len(bm.HitObjects), tc.wantObjects)
			}
			if bm.Length != tc.wantLength {
				t.Errorf("Length = %d, want %d", bm.Length, tc.wantLength)
			}
		})
	}
}

func TestEventsFieldBoundaries(t *testing.T) {
	cases := []struct {
		name      string
		events    string
		wantBg    string
		wantBreak int
	}{
		{"short background", "0,0", "", 0},
		{"short Background keyword", "Background,0", "", 0},
		{"valid background", "0,0,\"bg.jpg\",0,0", "bg.jpg", 0},
		{"short break", "2,1000", "", 0},
		{"short Break keyword", "Break,1000", "", 0},
		{"valid break", "2,1000,2000", "", 1},
		{"mixed events", "0,0\n2,1000\nBreak,2000,3000\n0,0,\"a.png\"", "a.png", 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("panicked on events %q: %v", tc.events, r)
				}
			}()

			path := writeTestBeatmap(t, tc.events, "256,192,1000,1,0")
			bm := NewBeatMap()
			bm.BaseDir, bm.Dir, bm.File = filepath.Dir(path), "", filepath.Base(path)
			if err := ParseBeatMap(bm); err != nil {
				t.Fatalf("ParseBeatMapFromPath failed: %v", err)
			}
			if bm.Bg != tc.wantBg || len(bm.Pauses) != tc.wantBreak {
				t.Errorf("after ParseBeatMapFromPath: Bg=%q pauses=%d, want %q/%d", bm.Bg, len(bm.Pauses), tc.wantBg, tc.wantBreak)
			}

			bm2 := NewBeatMap()
			bm2.BaseDir, bm2.Dir, bm2.File = filepath.Dir(path), "", filepath.Base(path)
			ParseTimingPointsAndPauses(bm2)
			if len(bm2.Pauses) != tc.wantBreak {
				t.Errorf("ParseTimingPointsAndPauses pauses = %d, want %d", len(bm2.Pauses), tc.wantBreak)
			}
		})
	}
}
