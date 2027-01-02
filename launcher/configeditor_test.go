package launcher

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/framework/env"
)

// The settings editor owns the skins directory field and mirrors it onto the
// global settings before drawing. Changing it must invalidate the resolved-dir
// cache, otherwise settings.SkinOptions keeps listing the previous directory
// until the launcher restarts (SkinOptions itself is covered in app/settings).
func TestPrepareDirCachesInvalidatesSkinsCacheOnChange(t *testing.T) {
	env.Init("danser")

	origSkinsDir := settings.General.OsuSkinsDir
	t.Cleanup(func() {
		settings.General.OsuSkinsDir = origSkinsDir
		settings.General.ResetDirCaches()
	})

	dirA := t.TempDir()
	dirB := t.TempDir()

	editor := newSettingsEditor(settings.NewConfigFile())

	editor.combined.General.OsuSkinsDir = dirA
	editor.prepareDirCaches()

	if got := settings.General.GetSkinsDir(); got != dirA {
		t.Fatalf("GetSkinsDir() = %q, want %q", got, dirA)
	}

	// Re-syncing an unchanged value keeps the resolved directory stable and
	// exercises the unchanged branch.
	editor.prepareDirCaches()
	if got := settings.General.GetSkinsDir(); got != dirA {
		t.Fatalf("GetSkinsDir() = %q after a no-op sync, want %q", got, dirA)
	}

	editor.combined.General.OsuSkinsDir = dirB
	editor.prepareDirCaches()

	if got := settings.General.OsuSkinsDir; got != dirB {
		t.Fatalf("General.OsuSkinsDir = %q, want %q", got, dirB)
	}

	if got := settings.General.GetSkinsDir(); got != dirB {
		t.Fatalf("GetSkinsDir() = %q after the directory changed, want %q (caches must be invalidated)", got, dirB)
	}
}

// newSettingsEditor records the config's directory values so the first prepare
// only invalidates a cache when the mirrored value actually differs.
func TestNewSettingsEditorDirCachesAreRecordedOnFirstPrepare(t *testing.T) {
	env.Init("danser")

	origSkinsDir := settings.General.OsuSkinsDir
	t.Cleanup(func() {
		settings.General.OsuSkinsDir = origSkinsDir
		settings.General.ResetDirCaches()
	})

	dir := t.TempDir()
	cfg := settings.NewConfigFile()
	cfg.General.OsuSkinsDir = dir
	cfg.General.OsuReplaysDir = dir

	editor := newSettingsEditor(cfg)

	if editor.syncedSkinsDir != dir {
		t.Fatalf("syncedSkinsDir = %q, want %q", editor.syncedSkinsDir, dir)
	}
	if editor.syncedReplaysDir != dir {
		t.Fatalf("syncedReplaysDir = %q, want %q", editor.syncedReplaysDir, dir)
	}

	editor.prepareDirCaches()

	if got := settings.General.OsuSkinsDir; got != dir {
		t.Fatalf("General.OsuSkinsDir = %q after prepareDirCaches, want %q", got, dir)
	}
	if got := settings.General.GetSkinsDir(); got != dir {
		t.Fatalf("GetSkinsDir() = %q after prepareDirCaches, want %q", got, dir)
	}
	if got := cfg.General.GetReplaysDir(); got != dir {
		t.Fatalf("GetReplaysDir() = %q after prepareDirCaches, want %q", got, dir)
	}
}

func TestPrepareDirCachesToleratesMissingState(t *testing.T) {
	// A nil receiver and a missing combined config are possible while the
	// editor is built lazily during launcher startup.
	(*settingsEditor)(nil).prepareDirCaches()
	(&settingsEditor{}).prepareDirCaches()
	(&settingsEditor{combined: &settings.CombinedConfig{}}).prepareDirCaches()
}

func TestPrepareDirCachesInvalidatesSkinsCacheWhenGeneralAliases(t *testing.T) {
	env.Init("danser")

	origSkinsDir := settings.General.OsuSkinsDir
	t.Cleanup(func() {
		settings.General.OsuSkinsDir = origSkinsDir
		settings.General.ResetDirCaches()
	})

	dirA := t.TempDir()
	dirB := t.TempDir()

	settings.General.OsuSkinsDir = dirA
	settings.General.ResetDirCaches()
	editor := &settingsEditor{combined: &settings.CombinedConfig{General: settings.General}, syncedSkinsDir: dirA}

	editor.prepareDirCaches()
	if got := settings.General.GetSkinsDir(); got != dirA {
		t.Fatalf("GetSkinsDir() = %q, want %q", got, dirA)
	}

	// When the editor and the global settings share General, editing the field
	// updates both at once; GetSkinsDir must reflect the new directory right away
	// and stay consistent after prepareDirCaches syncs.
	editor.combined.General.OsuSkinsDir = dirB
	if got := settings.General.GetSkinsDir(); got != dirB {
		t.Fatalf("GetSkinsDir() after alias edit = %q, want %q", got, dirB)
	}

	editor.prepareDirCaches()
	if got := settings.General.GetSkinsDir(); got != dirB {
		t.Fatalf("GetSkinsDir() after sync = %q, want %q", got, dirB)
	}
}

// The launcher lists replays through the edited config's General.GetReplaysDir,
// which also caches its resolved path.
func TestPrepareDirCachesInvalidatesReplaysCacheOnChange(t *testing.T) {
	env.Init("danser")

	origReplaysDir := settings.General.OsuReplaysDir
	t.Cleanup(func() {
		settings.General.OsuReplaysDir = origReplaysDir
		settings.General.ResetDirCaches()
	})

	dirA := t.TempDir()
	dirB := t.TempDir()

	cfg := settings.NewConfigFile()
	cfg.General.OsuReplaysDir = dirA
	editor := newSettingsEditor(cfg)

	editor.prepareDirCaches()
	if got := cfg.General.GetReplaysDir(); got != dirA {
		t.Fatalf("GetReplaysDir() = %q, want %q", got, dirA)
	}

	editor.combined.General.OsuReplaysDir = dirB
	editor.prepareDirCaches()

	if got := cfg.General.GetReplaysDir(); got != dirB {
		t.Fatalf("GetReplaysDir() = %q after the directory changed, want %q (cache must be invalidated)", got, dirB)
	}
}

// loadSettingsTestConfig loads a config with the same settings.LoadConfig path
// used by the launcher so null repair and migrations run before the editor
// sees the config.
func loadSettingsTestConfig(t *testing.T, content string) *settings.Config {
	t.Helper()

	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile(%q) error = %v", path, err)
	}

	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("Open(%q) error = %v", path, err)
	}
	t.Cleanup(func() {
		_ = file.Close()
	})

	cfg, err := settings.LoadConfig(file)
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}

	return cfg
}

func assertNullPointerSliceEntry(t *testing.T, name string, slice any, wantLen, nullIndex int) {
	t.Helper()

	v := reflect.ValueOf(slice)
	if v.Kind() != reflect.Slice {
		t.Fatalf("%s kind = %s, want slice", name, v.Kind())
	}
	if v.Len() != wantLen {
		t.Fatalf("%s length = %d, want %d (null entries must not be dropped)", name, v.Len(), wantLen)
	}
	if !v.Index(nullIndex).IsNil() {
		t.Fatalf("%s[%d] is not nil, want the null entry preserved at its original index", name, nullIndex)
	}
	for i := 0; i < v.Len(); i++ {
		if i != nullIndex && v.Index(i).IsNil() {
			t.Fatalf("%s[%d] is nil, want only index %d to be null", name, i, nullIndex)
		}
	}
}

// Index-based pointer slices keep JSON null entries to preserve indices. The
// settings editor must skip those null entries while building its search cache
// and drawing, without dropping them or shifting the entries after them.
func TestSettingsEditorHandlesNullPointerSliceEntries(t *testing.T) {
	env.Init("danser")

	cfg := loadSettingsTestConfig(t, `{
  "CursorDance": {
    "Movers": [null, {"Mover": "flower"}, {"Mover": "spline"}],
    "Spinners": [{"Mover": "circle"}, null, {"Mover": "heart"}],
    "MoverSettings": {
      "Bezier": [null, {"Aggressiveness": 90}]
    }
  },
  "Objects": {
    "Colors": {
      "UseComboColors": true,
      "ComboColors": [{"Hue": 30, "Saturation": 1, "Value": 1}, null, {"Hue": 200, "Saturation": 0.5, "Value": 0.5}]
    }
  }
}`)

	if !cfg.Objects.Colors.UseComboColors {
		t.Fatal("Objects.Colors.UseComboColors = false, want true")
	}
	assertNullPointerSliceEntry(t, "CursorDance.Movers", cfg.CursorDance.Movers, 3, 0)
	if got := cfg.CursorDance.Movers[1].Mover; got != "flower" {
		t.Fatalf("CursorDance.Movers[1].Mover = %q, want %q", got, "flower")
	}
	if got := cfg.CursorDance.Movers[2].Mover; got != "spline" {
		t.Fatalf("CursorDance.Movers[2].Mover = %q, want %q", got, "spline")
	}
	assertNullPointerSliceEntry(t, "CursorDance.Spinners", cfg.CursorDance.Spinners, 3, 1)
	if got := cfg.CursorDance.Spinners[2].Mover; got != "heart" {
		t.Fatalf("CursorDance.Spinners[2].Mover = %q, want %q", got, "heart")
	}
	assertNullPointerSliceEntry(t, "CursorDance.MoverSettings.Bezier", cfg.CursorDance.MoverSettings.Bezier, 2, 0)
	if got := cfg.CursorDance.MoverSettings.Bezier[1].Aggressiveness; got != 90 {
		t.Fatalf("CursorDance.MoverSettings.Bezier[1].Aggressiveness = %v, want 90", got)
	}
	assertNullPointerSliceEntry(t, "Objects.Colors.ComboColors", cfg.Objects.Colors.ComboColors, 3, 1)
	if got := cfg.Objects.Colors.ComboColors[2].Hue; got != 200 {
		t.Fatalf("Objects.Colors.ComboColors[2].Hue = %v, want 200", got)
	}

	// This used to panic with "reflect: call of reflect.Value.NumField on zero
	// Value" while building the search cache for the null slice entries.
	editor := newSettingsEditor(cfg)

	// Building the editor must not mutate the config slices.
	assertNullPointerSliceEntry(t, "CursorDance.Movers", cfg.CursorDance.Movers, 3, 0)
	assertNullPointerSliceEntry(t, "CursorDance.Spinners", cfg.CursorDance.Spinners, 3, 1)
	assertNullPointerSliceEntry(t, "CursorDance.MoverSettings.Bezier", cfg.CursorDance.MoverSettings.Bezier, 2, 0)
	assertNullPointerSliceEntry(t, "Objects.Colors.ComboColors", cfg.Objects.Colors.ComboColors, 3, 1)

	// Non-null entries after the null ones must still be reachable through
	// the keyword search cache.
	searchChecks := []struct {
		keyword string
		path    string
	}{
		{"slider dance", "Main.Cursor dance.Movers"},
		{"radius", "Main.Cursor dance.Spinners"},
		{"hue", "Main.Objects.Colors.Custom combo colors"},
	}
	for _, check := range searchChecks {
		editor.searchString = check.keyword
		editor.search()

		if editor.searchCache[check.path] == 0 {
			t.Errorf("searchCache[%q] = 0 for keyword %q, want non-zero (entries after null must stay searchable)", check.path, check.keyword)
		}
	}

	// Searching again must keep the config slices untouched.
	assertNullPointerSliceEntry(t, "CursorDance.Movers", cfg.CursorDance.Movers, 3, 0)
	assertNullPointerSliceEntry(t, "CursorDance.Spinners", cfg.CursorDance.Spinners, 3, 1)
	assertNullPointerSliceEntry(t, "CursorDance.MoverSettings.Bezier", cfg.CursorDance.MoverSettings.Bezier, 2, 0)
	assertNullPointerSliceEntry(t, "Objects.Colors.ComboColors", cfg.Objects.Colors.ComboColors, 3, 1)
}

// Drawing a null slice entry must return before reflect dereferences it. These
// paths do not touch ImGui, so they can run without an ImGui context.
func TestTraverseChildrenSkipsNullPointerSliceEntries(t *testing.T) {
	cfg := loadSettingsTestConfig(t, `{
  "CursorDance": {
    "Movers": [null, {"Mover": "flower"}],
    "Spinners": [{"Mover": "circle"}, null]
  }
}`)

	editor := &settingsEditor{}

	mover := reflect.ValueOf(cfg.CursorDance.Movers).Index(0)
	if mover.Kind() != reflect.Pointer || !mover.IsNil() {
		t.Fatalf("CursorDance.Movers[0] = %v, want a nil pointer", mover)
	}
	editor.traverseChildren("Main.CursorDance.Movers[0]", "Main.CursorDance.Movers", mover, reflect.StructField{})

	spinner := reflect.ValueOf(cfg.CursorDance.Spinners).Index(1)
	if spinner.Kind() != reflect.Pointer || !spinner.IsNil() {
		t.Fatalf("CursorDance.Spinners[1] = %v, want a nil pointer", spinner)
	}
	editor.traverseChildren("Main.CursorDance.Spinners[1]", "Main.CursorDance.Spinners", spinner, reflect.StructField{})
}
