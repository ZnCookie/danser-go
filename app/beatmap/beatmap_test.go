package beatmap

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/framework/env"
	files2 "github.com/wieku/danser-go/framework/files"
)

const cacheBeatmapContent = `osu file format v128

[General]
AudioFilename: audio.mp3

[Metadata]
Title: Cache Test
Artist: Artist
Creator: Creator
Version: Insane
BeatmapID: 42
BeatmapSetID: 21

[Difficulty]
HPDrainRate: 5
CircleSize: 4
OverallDifficulty: 8
ApproachRate: 9
SliderMultiplier: 1.4
SliderTickRate: 1

[TimingPoints]
0,500,4,2,0,100,1,0

[Events]
0,0,"bg.jpg",0,0

[HitObjects]
256,192,1000.5,1,0,0:0:0:0:
256,192,2500.75,12,0,4000.75
`

const songsBeatmapContent = `osu file format v14

[General]
AudioFilename: songs.mp3

[Metadata]
Title: Songs Dir Test
Artist: Artist
Creator: Creator
Version: Normal
BeatmapID: 7
BeatmapSetID: 3

[Difficulty]
HPDrainRate: 5
CircleSize: 4
OverallDifficulty: 5
ApproachRate: 5
SliderMultiplier: 1.4
SliderTickRate: 1

[TimingPoints]
0,500,4,2,0,100,1,0

[Events]
0,0,"songs-bg.jpg",0,0

[HitObjects]
256,192,1000,1,0,0:0:0:0:
256,192,2500,12,0,3000
`

const fractionalBeatmapContent = `osu file format v128

[General]
AudioFilename: audio.mp3

[Metadata]
Title: Fractional
Artist: Artist
Creator: Creator
Version: Insane

[Difficulty]
HPDrainRate: 5
CircleSize: 4
OverallDifficulty: 8
ApproachRate: 9
SliderMultiplier: 1.4
SliderTickRate: 1

[TimingPoints]
0,500,4,2,0,100,1,0

[HitObjects]
256,192,567.9,1,0,0:0:0:0:
256,192,1234.5,1,0,0:0:0:0:
256,192
256,192,1000.25,1,0,0:0:0:0:
`

func writeTestFile(t *testing.T, dir, name, content string) string {
	t.Helper()

	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	return path
}

func configureSongsDir(t *testing.T) string {
	t.Helper()

	env.Init("danser")

	songsDir := t.TempDir()
	original := settings.General.OsuSongsDir
	settings.General.ResetDirCaches()
	t.Cleanup(func() {
		settings.General.OsuSongsDir = original
		settings.General.ResetDirCaches()
	})

	settings.General.OsuSongsDir = songsDir
	if got := settings.General.GetSongsDir(); got != songsDir {
		t.Fatalf("SongsDir was already cached: got %q, want %q", got, songsDir)
	}

	return songsDir
}

func TestBeatMapBaseDirAndLength(t *testing.T) {
	songsDir := configureSongsDir(t)
	cacheDir := t.TempDir()

	const relDir = "sets/123"
	writeTestFile(t, filepath.Join(songsDir, relDir), "test.osu", songsBeatmapContent)
	writeTestFile(t, filepath.Join(songsDir, relDir), "songs.mp3", "")
	writeTestFile(t, filepath.Join(cacheDir, relDir), "test.osu", cacheBeatmapContent)
	writeTestFile(t, filepath.Join(cacheDir, relDir), "audio.mp3", "")
	osbName := files2.FixName("Artist - Cache Test (Creator).osb")
	writeTestFile(t, filepath.Join(cacheDir, relDir), osbName, "[General]\nWidescreenStoryboard: 1\n")
	writeTestFile(t, filepath.Join(songsDir, "fractional"), "fractional.osu", fractionalBeatmapContent)

	t.Run("BaseDir overrides SongsDir", func(t *testing.T) {
		bMap := NewBeatMap()
		bMap.BaseDir = cacheDir
		bMap.Dir = relDir
		bMap.File = "test.osu"

		if got, want := bMap.GetBaseDir(), cacheDir; got != want {
			t.Fatalf("GetBaseDir() = %q, want %q", got, want)
		}

		if got, want := bMap.GetPath(bMap.File), filepath.Join(cacheDir, relDir, "test.osu"); got != want {
			t.Fatalf("GetPath() = %q, want %q", got, want)
		}

		if err := ParseBeatMap(bMap); err != nil {
			t.Fatalf("ParseBeatMap() error = %v", err)
		}

		if got, want := bMap.Name, "Cache Test"; got != want {
			t.Errorf("Name = %q, want %q", got, want)
		}
		if got, want := bMap.Length, 4000; got != want {
			t.Errorf("Length = %d, want %d", got, want)
		}
		if got, want := bMap.Circles, 1; got != want {
			t.Errorf("Circles = %d, want %d", got, want)
		}
		if got, want := bMap.Spinners, 1; got != want {
			t.Errorf("Spinners = %d, want %d", got, want)
		}

		ParseTimingPointsAndPauses(bMap)
		if !bMap.Timings.HasPoints() {
			t.Error("ParseTimingPointsAndPauses() did not load timing points")
		}

		ParseObjects(bMap, false, false)
		if got, want := len(bMap.HitObjects), 2; got != want {
			t.Fatalf("len(HitObjects) = %d, want %d", got, want)
		}
		if got, want := bMap.HitObjects[0].GetStartTime(), 1000.5; got != want {
			t.Errorf("first object StartTime = %v, want %v", got, want)
		}

		related, err := bMap.GetRelatedFile("audio.mp3")
		if err != nil {
			t.Fatalf("GetRelatedFile(audio.mp3) error = %v", err)
		}
		if got, want := related, filepath.Join(cacheDir, relDir, "audio.mp3"); got != want {
			t.Errorf("GetRelatedFile() = %q, want %q", got, want)
		}

		if _, err := bMap.GetRelatedFile("songs.mp3"); err == nil {
			t.Error("GetRelatedFile(songs.mp3) unexpectedly resolved a file from SongsDir")
		}

		osbPath, err := bMap.GetRelatedFile(fmt.Sprintf("%s - %s (%s).osb", bMap.Artist, bMap.Name, bMap.Creator))
		if err != nil {
			t.Fatalf("GetRelatedFile(osb) error = %v", err)
		}
		if got, want := osbPath, filepath.Join(cacheDir, relDir, osbName); got != want {
			t.Errorf("GetRelatedFile(osb) = %q, want %q", got, want)
		}
	})

	t.Run("Empty BaseDir falls back to SongsDir", func(t *testing.T) {
		bMap := NewBeatMap()
		bMap.Dir = relDir
		bMap.File = "test.osu"

		if got, want := bMap.GetBaseDir(), songsDir; got != want {
			t.Fatalf("GetBaseDir() = %q, want %q", got, want)
		}

		if err := ParseBeatMap(bMap); err != nil {
			t.Fatalf("ParseBeatMap() error = %v", err)
		}

		if got, want := bMap.Name, "Songs Dir Test"; got != want {
			t.Errorf("Name = %q, want %q", got, want)
		}
		if got, want := bMap.Length, 3000; got != want {
			t.Errorf("Length = %d, want %d", got, want)
		}

		related, err := bMap.GetAudioFile()
		if err != nil {
			t.Fatalf("GetAudioFile() error = %v", err)
		}
		if got, want := related, filepath.Join(songsDir, relDir, "songs.mp3"); got != want {
			t.Errorf("GetAudioFile() = %q, want %q", got, want)
		}
	})

	t.Run("Fractional object times produce non-zero Length", func(t *testing.T) {
		bMap := NewBeatMap()
		bMap.Dir = "fractional"
		bMap.File = "fractional.osu"

		if err := ParseBeatMap(bMap); err != nil {
			t.Fatalf("ParseBeatMap() error = %v", err)
		}

		if got, want := bMap.Length, 1234; got != want {
			t.Errorf("Length = %d, want %d", got, want)
		}
		if got, want := bMap.Circles, 3; got != want {
			t.Errorf("Circles = %d, want %d", got, want)
		}

		ParseTimingPointsAndPauses(bMap)
		ParseObjects(bMap, false, false)

		if got, want := len(bMap.HitObjects), 3; got != want {
			t.Fatalf("len(HitObjects) = %d, want %d", got, want)
		}
		if got, want := bMap.HitObjects[0].GetStartTime(), 567.9; got != want {
			t.Errorf("first object StartTime = %v, want %v", got, want)
		}
		if got, want := bMap.HitObjects[2].GetStartTime(), 1234.5; got != want {
			t.Errorf("last object StartTime = %v, want %v", got, want)
		}
	})
}

func TestParseBeatMapFromPathOutsideSongsDir(t *testing.T) {
	configureSongsDir(t)
	outsideDir := t.TempDir()
	osuPath := writeTestFile(t, outsideDir, "external.osu", cacheBeatmapContent)

	bMap := NewBeatMap()
	bMap.Dir = "does-not-exist"
	bMap.File = "missing.osu"

	if err := ParseBeatMapFromPath(bMap, osuPath); err != nil {
		t.Fatalf("ParseBeatMapFromPath() error = %v", err)
	}
	if got, want := bMap.Name, "Cache Test"; got != want {
		t.Errorf("Name = %q, want %q", got, want)
	}
	if got, want := bMap.Circles, 1; got != want {
		t.Errorf("Circles = %d, want %d", got, want)
	}
	if got, want := bMap.Spinners, 1; got != want {
		t.Errorf("Spinners = %d, want %d", got, want)
	}
	if got, want := bMap.Length, 4000; got != want {
		t.Errorf("Length = %d, want %d", got, want)
	}
}

func TestBeatMapMissingDirDoesNotPanic(t *testing.T) {
	bMap := NewBeatMap()
	bMap.BaseDir = filepath.Join(t.TempDir(), "does-not-exist")
	bMap.Dir = "missing-set"
	bMap.Audio = "audio.mp3"

	if _, err := bMap.GetRelatedFile("bg.jpg"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("GetRelatedFile() err = %v, want os.ErrNotExist", err)
	}
	if _, err := bMap.GetAudioFile(); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("GetAudioFile() err = %v, want os.ErrNotExist", err)
	}
	bMap.LoadCustomSamples()
}

func TestBeatMapConcurrentPathCacheAccess(t *testing.T) {
	dir := t.TempDir()
	relDir := "concurrent-set"
	bMap := NewBeatMap()
	bMap.BaseDir = dir
	bMap.Dir = relDir
	bMap.Audio = "audio.mp3"

	runConcurrent := func() {
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for range 20 {
					_, _ = bMap.GetRelatedFile("bg.jpg")
					_, _ = bMap.GetAudioFile()
					bMap.LoadCustomSamples()
				}
			}()
		}
		wg.Wait()
	}

	// While directory is missing, concurrent lookups must remain race-free and retryable.
	runConcurrent()

	setDir := filepath.Join(dir, relDir)
	if err := os.MkdirAll(setDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(setDir, "audio.mp3"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(setDir, "bg.jpg"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Once directory appears, concurrent lookups must populate and read pathCache safely.
	runConcurrent()

	got, err := bMap.GetAudioFile()
	if err != nil {
		t.Fatalf("GetAudioFile() error = %v", err)
	}
	if want := filepath.Join(setDir, "audio.mp3"); got != want {
		t.Errorf("GetAudioFile() = %q, want %q", got, want)
	}

	// Leading ./ and inner /./ segments must normalize and match pathCache, while .. escapes fail.
	if err := os.MkdirAll(filepath.Join(setDir, "sb"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(setDir, "sb", "bg.jpg"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Reset pathCache so the newly added sb/bg.jpg is indexed.
	bMap.pathCache = nil
	for _, query := range []string{"./bg.jpg", `.\BG.JPG`, `./sb/./BG.jpg`, `sb//bg.jpg`} {
		if _, err := bMap.GetRelatedFile(query); err != nil {
			t.Errorf("GetRelatedFile(%q) failed: %v", query, err)
		}
	}
	if _, err := bMap.GetRelatedFile("../escape.jpg"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("GetRelatedFile(../escape.jpg) err = %v, want os.ErrNotExist", err)
	}
}

func TestParseObjectsFallsBackToCaseVariantSubdirOSU(t *testing.T) {
	dir := t.TempDir()
	setDir := filepath.Join(dir, "case-set")
	if err := os.MkdirAll(filepath.Join(setDir, "subdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	osuContent := "osu file format v14\n\n[General]\nAudioFilename: audio.mp3\nMode: 0\n\n[Metadata]\nTitle: Case\nArtist: Artist\nCreator: Mapper\nVersion: Normal\n\n[Difficulty]\nHPDrainRate:5\nCircleSize:4\nOverallDifficulty:5\nApproachRate:5\nSliderMultiplier:1.4\nSliderTickRate:1\n\n[TimingPoints]\n0,500,4,1,0,100,1,0\n\n[HitObjects]\n256,192,1000,1,0,0:0:0:0:\n"
	if err := os.WriteFile(filepath.Join(setDir, "subdir", "map.osu"), []byte(osuContent), 0o600); err != nil {
		t.Fatal(err)
	}

	bMap := NewBeatMap()
	bMap.BaseDir = dir
	bMap.Dir = "case-set"
	// Simulate LoadBeatmapSummary retaining raw casing while materialize canonicalized "subdir".
	bMap.File = "SubDir/map.osu"

	ParseTimingPointsAndPauses(bMap)
	ParseObjects(bMap, true, false)
	if len(bMap.HitObjects) != 1 {
		t.Fatalf("len(HitObjects) = %d, want 1", len(bMap.HitObjects))
	}
}
