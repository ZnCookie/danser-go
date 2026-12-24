package settings

import (
	"slices"
	"testing"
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
