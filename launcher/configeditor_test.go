package launcher

import (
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
