package settings

import (
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/fsnotify/fsnotify"
)

func TestApplyReloadedConfigRunsPreListenersBeforeAttachAndPost(t *testing.T) {
	origConfig := currentConfig
	origGraphics := Graphics
	origPatch := JsonPatch

	listenersMu.Lock()
	origPre := slices.Clone(preReloadListeners)
	origPost := slices.Clone(reloadListeners)
	preReloadListeners = nil
	reloadListeners = nil
	listenersMu.Unlock()

	t.Cleanup(func() {
		currentConfig = origConfig
		Graphics = origGraphics
		JsonPatch = origPatch

		listenersMu.Lock()
		preReloadListeners = origPre
		reloadListeners = origPost
		listenersMu.Unlock()
	})

	JsonPatch = `{"Graphics":{"Width":3840,"Height":2160}}`

	var order []string
	var seenInPostW, seenInPostH int64

	AddPreReloadListener(func(cfg *Config) {
		order = append(order, "pre")
		// LoadPatch should already have run before pre-reload hooks
		if cfg.Graphics.Width != 3840 || cfg.Graphics.Height != 2160 {
			t.Errorf("pre-reload saw %dx%d, want patched 3840x2160", cfg.Graphics.Width, cfg.Graphics.Height)
		}
		// Override fullscreen size before publishing to globals
		cfg.Graphics.Width = 1707
		cfg.Graphics.Height = 960
	})

	AddReloadListener(func() {
		order = append(order, "post")
		seenInPostW = Graphics.Width
		seenInPostH = Graphics.Height
	})

	cfg := NewConfigFile()
	cfg.Graphics.Fullscreen = true
	cfg.Graphics.Width = 2560
	cfg.Graphics.Height = 1440

	applyReloadedConfig(cfg)

	if len(order) != 2 || order[0] != "pre" || order[1] != "post" {
		t.Fatalf("listener order = %v, want [pre post]", order)
	}
	if seenInPostW != 1707 || seenInPostH != 960 {
		t.Fatalf("post-reload saw Graphics=%dx%d, want 1707x960", seenInPostW, seenInPostH)
	}
	if Graphics.Width != 1707 || Graphics.Height != 960 {
		t.Fatalf("final Graphics=%dx%d, want 1707x960", Graphics.Width, Graphics.Height)
	}
}

func TestUpdateFullscreenSizeDoesNotMutatePublishedStruct(t *testing.T) {
	origConfig := currentConfig
	origGraphics := Graphics

	t.Cleanup(func() {
		currentConfig = origConfig
		Graphics = origGraphics
	})

	cfg := NewConfigFile()
	cfg.Graphics.Fullscreen = true
	cfg.Graphics.Width = 2560
	cfg.Graphics.Height = 1440

	currentConfig = cfg
	oldPtr := cfg.Graphics
	Graphics = oldPtr

	if !UpdateFullscreenSize(1707, 960) {
		t.Fatal("UpdateFullscreenSize(1707, 960) = false, want true")
	}

	if oldPtr.Width != 2560 || oldPtr.Height != 1440 {
		t.Errorf("previously published Graphics mutated in place: got %dx%d, want 2560x1440", oldPtr.Width, oldPtr.Height)
	}
	if Graphics == oldPtr {
		t.Error("expected Graphics pointer to be replaced with a shallow copy")
	}
	if Graphics.Width != 1707 || Graphics.Height != 960 {
		t.Errorf("Graphics = %dx%d, want 1707x960", Graphics.Width, Graphics.Height)
	}
	if currentConfig.Graphics != Graphics {
		t.Error("expected currentConfig.Graphics to match published Graphics pointer")
	}

	// No-op when dimensions already match
	if UpdateFullscreenSize(1707, 960) {
		t.Error("UpdateFullscreenSize with unchanged dimensions = true, want false")
	}

	// No-op for invalid dimensions
	if UpdateFullscreenSize(0, 960) || UpdateFullscreenSize(1707, -1) {
		t.Error("UpdateFullscreenSize with invalid dimensions = true, want false")
	}

	// No-op when not fullscreen
	winCfg := NewConfigFile()
	winCfg.Graphics.Fullscreen = false
	winCfg.Graphics.Width = 1280
	winCfg.Graphics.Height = 720
	currentConfig = winCfg
	Graphics = winCfg.Graphics
	if UpdateFullscreenSize(1920, 1080) {
		t.Error("UpdateFullscreenSize for windowed config = true, want false")
	}
}

func TestStartAndCloseWatcherRaceFree(t *testing.T) {
	origFilePath := filePath
	origWatcher := watcher
	origRecord := RECORD
	origConfig := currentConfig

	origGraphics := Graphics

	t.Cleanup(func() {
		CloseWatcher()
		filePath = origFilePath
		watcher = origWatcher
		RECORD = origRecord
		currentConfig = origConfig
		Graphics = origGraphics
	})

	tmpFile := filepath.Join(t.TempDir(), "default.json")
	if err := os.WriteFile(tmpFile, []byte("{}"), 0644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	RECORD = false
	filePath = tmpFile
	watcher = nil
	currentConfig = NewConfigFile()

	for i := 0; i < 20; i++ {
		StartWatcher()

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			CloseWatcher()
		}()
		go func() {
			defer wg.Done()
			CloseWatcher()
		}()
		wg.Wait()
	}

	// Repeated replacement via closeWatcherLocked + setupWatcher closes the previous watcher cleanly.
	configMu.Lock()
	closeWatcherLocked()
	setupWatcher(tmpFile)
	first := watcher
	closeWatcherLocked()
	setupWatcher(tmpFile)
	second := watcher
	configMu.Unlock()

	if first == nil || second == nil || first == second {
		t.Fatalf("expected distinct active watchers on replace, got first=%v second=%v", first, second)
	}
	if isActiveWatcher(first) {
		t.Fatalf("expected replaced watcher to report inactive")
	}
	if !isActiveWatcher(second) {
		t.Fatalf("expected current watcher to report active")
	}

	// Reload originating from a stale watcher must be ignored.
	origCfg := NewConfigFile()
	origCfg.Graphics.Width = 1280
	origCfg.Graphics.Height = 720
	currentConfig = origCfg
	Graphics = origCfg.Graphics

	staleCfg := NewConfigFile()
	staleCfg.Graphics.Width = 3840
	staleCfg.Graphics.Height = 2160
	applyReloadedConfigForWatcher(&fsnotify.Watcher{}, staleCfg)
	if currentConfig != origCfg || Graphics.Width != 1280 || Graphics.Height != 720 {
		t.Fatalf("stale watcher reload overwrote active config: got %dx%d", Graphics.Width, Graphics.Height)
	}

	CloseWatcher()
	if isActiveWatcher(second) {
		t.Fatalf("expected closed watcher to report inactive")
	}
}
