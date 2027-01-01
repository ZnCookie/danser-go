package settings

import (
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

// settingsGlobalsSnapshot captures every package-level settings pointer published by
// Config.attachToGlobals so tests can restore all of them in t.Cleanup.
type settingsGlobalsSnapshot struct {
	general     *general
	graphics    *graphics
	audio       *audio
	input       *input
	gameplay    *gameplay
	skin        *skin
	cursor      *cursor
	objects     *objects
	playfield   *playfield
	cursorDance *cursorDance
	knockout    *knockout
	recording   *recording
	debug       *debug
}

func snapshotSettingsGlobals() settingsGlobalsSnapshot {
	return settingsGlobalsSnapshot{
		general:     General,
		graphics:    Graphics,
		audio:       Audio,
		input:       Input,
		gameplay:    Gameplay,
		skin:        Skin,
		cursor:      Cursor,
		objects:     Objects,
		playfield:   Playfield,
		cursorDance: CursorDance,
		knockout:    Knockout,
		recording:   Recording,
		debug:       Debug,
	}
}

func (s settingsGlobalsSnapshot) restore() {
	General = s.general
	Graphics = s.graphics
	Audio = s.audio
	Input = s.input
	Gameplay = s.gameplay
	Skin = s.skin
	Cursor = s.cursor
	Objects = s.objects
	Playfield = s.playfield
	CursorDance = s.cursorDance
	Knockout = s.knockout
	Recording = s.recording
	Debug = s.debug
}

func assertGlobalsMatchConfig(t *testing.T, cfg *Config) {
	t.Helper()

	if General != cfg.General || Graphics != cfg.Graphics || Audio != cfg.Audio ||
		Input != cfg.Input || Gameplay != cfg.Gameplay || Skin != cfg.Skin ||
		Cursor != cfg.Cursor || Objects != cfg.Objects || Playfield != cfg.Playfield ||
		CursorDance != cfg.CursorDance || Knockout != cfg.Knockout ||
		Recording != cfg.Recording || Debug != cfg.Debug {
		t.Fatal("attachToGlobals did not publish every config section to its package global")
	}
}

func assertGlobalsMatchSnapshot(t *testing.T, snap settingsGlobalsSnapshot) {
	t.Helper()

	if General != snap.general || Graphics != snap.graphics || Audio != snap.audio ||
		Input != snap.input || Gameplay != snap.gameplay || Skin != snap.skin ||
		Cursor != snap.cursor || Objects != snap.objects || Playfield != snap.playfield ||
		CursorDance != snap.cursorDance || Knockout != snap.knockout ||
		Recording != snap.recording || Debug != snap.debug {
		t.Fatal("settings globals do not match the restored snapshot")
	}
}

func TestApplyReloadedConfigRunsPreListenersBeforeAttachAndPost(t *testing.T) {
	origConfig := currentConfig
	origGlobals := snapshotSettingsGlobals()
	origPatch := JsonPatch

	listenersMu.Lock()
	origPre := slices.Clone(preReloadListeners)
	origPost := slices.Clone(reloadListeners)
	preReloadListeners = nil
	reloadListeners = nil
	listenersMu.Unlock()

	t.Cleanup(func() {
		currentConfig = origConfig
		origGlobals.restore()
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
	assertGlobalsMatchConfig(t, cfg)
}

func TestUpdateFullscreenSizeDoesNotMutatePublishedStruct(t *testing.T) {
	origConfig := currentConfig
	origGlobals := snapshotSettingsGlobals()

	t.Cleanup(func() {
		currentConfig = origConfig
		origGlobals.restore()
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
	origGlobals := snapshotSettingsGlobals()

	t.Cleanup(func() {
		CloseWatcher()
		filePath = origFilePath
		watcher = origWatcher
		RECORD = origRecord
		currentConfig = origConfig
		origGlobals.restore()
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

	staleWatcher, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = staleWatcher.Close() })

	applyReloadedConfigForWatcher(staleWatcher, staleCfg)
	if currentConfig != origCfg || Graphics.Width != 1280 || Graphics.Height != 720 {
		t.Fatalf("stale watcher reload overwrote active config: got %dx%d", Graphics.Width, Graphics.Height)
	}

	CloseWatcher()
	if isActiveWatcher(second) {
		t.Fatalf("expected closed watcher to report inactive")
	}
}

func TestSettingsGlobalsSnapshotRestoreCoversAttachTargets(t *testing.T) {
	origGlobals := snapshotSettingsGlobals()
	t.Cleanup(origGlobals.restore)

	cfg := NewConfigFile()
	cfg.attachToGlobals()
	assertGlobalsMatchConfig(t, cfg)

	origGlobals.restore()
	assertGlobalsMatchSnapshot(t, origGlobals)
}

func TestApplyReloadedConfigPanicReleasesConfigLock(t *testing.T) {
	origConfig := currentConfig
	origPatch := JsonPatch
	origGlobals := snapshotSettingsGlobals()

	listenersMu.Lock()
	origPre := slices.Clone(preReloadListeners)
	origPost := slices.Clone(reloadListeners)
	listenersMu.Unlock()

	t.Cleanup(func() {
		currentConfig = origConfig
		JsonPatch = origPatch
		origGlobals.restore()

		listenersMu.Lock()
		preReloadListeners = origPre
		reloadListeners = origPost
		listenersMu.Unlock()
	})

	cases := []struct {
		name      string
		jsonPatch string
		pre       func(*Config)
	}{
		{
			name:      "invalid patch",
			jsonPatch: `{"Graphics":`,
		},
		{
			name: "panicking pre-reload listener",
			pre:  func(*Config) { panic("pre-reload listener panic") },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			listenersMu.Lock()
			preReloadListeners = nil
			reloadListeners = nil
			listenersMu.Unlock()

			JsonPatch = tc.jsonPatch
			if tc.pre != nil {
				AddPreReloadListener(tc.pre)
			}

			postRuns := 0
			AddReloadListener(func() { postRuns++ })

			baseline := NewConfigFile()
			currentConfig = baseline

			var recovered any
			func() {
				defer func() { recovered = recover() }()
				applyReloadedConfig(NewConfigFile())
			}()
			if recovered == nil {
				t.Fatal("applyReloadedConfig did not panic, want panic")
			}
			if postRuns != 0 {
				t.Fatalf("post-reload listeners ran %d times after panic, want 0", postRuns)
			}
			if currentConfig != baseline {
				t.Fatal("applyReloadedConfig left the new currentConfig published after a panic")
			}

			// A panic must not leave configMu locked: CloseWatcher must not deadlock.
			done := make(chan struct{})
			go func() {
				defer close(done)
				CloseWatcher()
			}()

			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("CloseWatcher deadlocked; configMu remained locked after reload panic")
			}

			// The critical section must still be usable for a subsequent reload.
			listenersMu.Lock()
			preReloadListeners = nil
			listenersMu.Unlock()

			JsonPatch = ""
			cfg := NewConfigFile()
			applyReloadedConfig(cfg)
			if postRuns != 1 {
				t.Fatalf("post-reload listeners ran %d times after recovery, want 1", postRuns)
			}
			if currentConfig != cfg {
				t.Fatal("subsequent reload did not update currentConfig")
			}
			assertGlobalsMatchConfig(t, cfg)
		})
	}
}
