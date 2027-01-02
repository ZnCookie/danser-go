package beatmap

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/framework/env"
)

func TestBeatMapConcurrentPathCacheInit(t *testing.T) {
	env.Init("danser")
	dir := t.TempDir()
	savedSongsDir := settings.General.OsuSongsDir
	t.Cleanup(func() {
		settings.General.OsuSongsDir = savedSongsDir
		settings.General.ResetDirCaches()
	})
	settings.General.OsuSongsDir = dir
	settings.General.ResetDirCaches()

	relDir := "concurrent-set"
	bMap := NewBeatMap()
	bMap.Dir = relDir
	bMap.Audio = "audio.mp3"

	// While directory is missing, concurrent lazy pathCache initialization must be race-free.
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				_ = bMap.getPathCache()
			}
		}()
	}
	wg.Wait()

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
}
