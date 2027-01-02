package settings

import (
	"bytes"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wieku/danser-go/framework/env"
)

func TestMigrateHitCounterColorsHandlesEmptyList(t *testing.T) {
	cfg := NewConfigFile()
	cfg.Gameplay.HitCounter.Color = []*HSV{}

	cfg.migrateHitCounterColors()

	if cfg.Gameplay.HitCounter.Color != nil {
		t.Fatalf("Color = %v, want nil after migrating an empty list", cfg.Gameplay.HitCounter.Color)
	}
	if cfg.Gameplay.HitCounter.Color100 == nil || cfg.Gameplay.HitCounter.ColorMiss == nil {
		t.Fatal("migrating an empty list discarded the per-hit colors")
	}
}

func TestMigrateHitCounterColorsFillsNullEntries(t *testing.T) {
	cfg := NewConfigFile()
	cfg.Gameplay.HitCounter.Color = []*HSV{nil, nil}

	cfg.migrateHitCounterColors()

	if cfg.Gameplay.HitCounter.Color100 == nil || cfg.Gameplay.HitCounter.Color50 == nil ||
		cfg.Gameplay.HitCounter.ColorMiss == nil {
		t.Fatal("migrating a list with null entries left a null color behind")
	}
	if cfg.Gameplay.HitCounter.Color != nil {
		t.Fatal("Color was not cleared after migration")
	}
	for name, color := range map[string]*HSV{
		"Color100":  cfg.Gameplay.HitCounter.Color100,
		"Color50":   cfg.Gameplay.HitCounter.Color50,
		"ColorMiss": cfg.Gameplay.HitCounter.ColorMiss,
	} {
		if color == nil || color.Hue != 0 || color.Saturation != 0 || color.Value != 1 {
			t.Fatalf("%s for a null legacy color = %+v, want default hit-counter white", name, color)
		}
	}
}

// A patch may replace a section pointer; the globals must follow it, otherwise
// the published globals keep pointing at the previous section.
func TestApplyStartupPatchRepairsNullAndPublishesGlobals(t *testing.T) {
	origConfig := currentConfig
	origGlobals := snapshotSettingsGlobals()
	origPatch := JsonPatch

	t.Cleanup(func() {
		currentConfig = origConfig
		origGlobals.restore()
		JsonPatch = origPatch
	})

	cfg := NewConfigFile()
	currentConfig = cfg
	cfg.attachToGlobals()

	JsonPatch = `{"Skin": null}`
	ApplyStartupPatch()

	if currentConfig.Skin == nil {
		t.Fatal("patch null section was not repaired")
	}
	if Skin != currentConfig.Skin {
		t.Fatal("globals were not republished after the patch replaced a section")
	}
	assertGlobalsMatchConfig(t, cfg)
}

func TestLoadSettingsFallbackWarnsAndRefusesToOverwrite(t *testing.T) {
	env.Init("danser")
	isolateWatcherSettings(t)
	isolateCredentials(t)

	const version = "review-fallback-save"
	path := filepath.Join(env.ConfigDir(), version+".json")
	t.Cleanup(func() { _ = os.Remove(path) })

	body := `{"General": {`
	if err := os.WriteFile(path, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	origLogWriter := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(origLogWriter) })

	if LoadSettingsNoWatch(version) {
		t.Fatal("LoadSettingsNoWatch() = true for an existing invalid config, want false")
	}
	if !UsingFallbackConfig() {
		t.Fatal("UsingFallbackConfig() = false after an invalid config fallback, want true")
	}

	out := buf.String()
	if !strings.Contains(out, "running with default settings") {
		t.Fatalf("fallback was not reported to the user: %s", out)
	}
	if !strings.Contains(out, path) {
		t.Fatalf("fallback message does not name the file: %s", out)
	}

	// Saving must not replace the file the user still has to fix.
	Save()

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != body {
		t.Fatalf("fallback Save overwrote the invalid settings file: %q", after)
	}
}

func TestSaveSkipsRewriteForFormattingOnlyChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "danser.json")

	cfg := NewConfigFile()
	cfg.General.OsuSkinsDir = filepath.Join(t.TempDir(), "skins")

	compact, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, compact, 0644); err != nil {
		t.Fatal(err)
	}

	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	loaded, err := LoadConfig(file)
	if err != nil {
		t.Fatal(err)
	}

	loaded.Save("", false)

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, compact) {
		t.Fatal("Save rewrote the settings file for formatting-only differences")
	}
}

// A null section in -sPatch used to make every later reload fail validation,
// which disabled hot reload for the rest of the session.
func TestStartupPatchWithNullKeepsReloadsWorking(t *testing.T) {
	origConfig := currentConfig
	origGlobals := snapshotSettingsGlobals()
	origPatch := JsonPatch

	listenersMu.Lock()
	origPre := append([]func(*Config){}, preReloadListeners...)
	origPost := append([]func(){}, reloadListeners...)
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

	listenersMu.Lock()
	preReloadListeners = nil
	reloadListeners = nil
	listenersMu.Unlock()

	cfg := NewConfigFile()
	currentConfig = cfg
	cfg.attachToGlobals()

	JsonPatch = `{"Skin": null}`
	ApplyStartupPatch()

	for i := 0; i < 2; i++ {
		next := NewConfigFile()
		next.General.OsuSkinsDir = filepath.Join(t.TempDir(), "skins")

		applyReloadedConfig(next)

		if currentConfig != next {
			t.Fatalf("reload %d was not applied after a startup patch with a null section", i+1)
		}
		if Skin != next.Skin {
			t.Fatalf("reload %d did not publish the new globals", i+1)
		}
	}
}

func TestRepairNullSectionsPreservesNilPointerSlices(t *testing.T) {
	cfg := NewConfigFile()
	cfg.Gameplay.HitCounter.Color = nil
	cfg.Gameplay.Statistics = nil

	repairNullSections(cfg)

	if cfg.Gameplay.HitCounter.Color != nil {
		t.Fatalf("Gameplay.HitCounter.Color = %#v, want nil preserved", cfg.Gameplay.HitCounter.Color)
	}
	if cfg.Gameplay.Statistics != nil {
		t.Fatalf("Gameplay.Statistics = %#v, want nil preserved", cfg.Gameplay.Statistics)
	}
}

func TestRepairNullSectionsPreservesIndexBasedNullEntries(t *testing.T) {
	cfg := NewConfigFile()
	combo := cfg.Objects.Colors.ComboColors[0]
	cfg.Objects.Colors.ComboColors = []*HSV{nil, combo, nil}
	moverEntry := cfg.CursorDance.Movers[0]
	cfg.CursorDance.Movers = []*mover{nil, moverEntry}

	repairNullSections(cfg)

	if got := cfg.Objects.Colors.ComboColors; len(got) != 3 || got[0] != nil || got[1] != combo || got[2] != nil {
		t.Fatalf("Objects.Colors.ComboColors = %#v, want [nil %p nil] preserved in place", got, combo)
	}
	if got := cfg.CursorDance.Movers; len(got) != 2 || got[0] != nil || got[1] != moverEntry {
		t.Fatalf("CursorDance.Movers = %#v, want [nil %p] preserved in place", got, moverEntry)
	}

	if err := validateReloadConfig(cfg); err != nil {
		t.Fatalf("repaired config is still invalid: %v", err)
	}
}

func TestSaveDoesNotOverwriteSettingsFileCreatedAfterStartupFailure(t *testing.T) {
	isolateWatcherSettings(t)

	path := filepath.Join(t.TempDir(), "default.json")
	cfg := NewConfigFile()
	srcMetaMu.Lock()
	cfg.pendingCreate = true
	srcMetaMu.Unlock()

	configMu.Lock()
	filePath = path
	currentConfig = cfg
	configMu.Unlock()

	const external = `{"General":{"OsuSkinsDir":"external"}}`
	if err := os.WriteFile(path, []byte(external), 0644); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	origLog := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(origLog) })

	Save()

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != external {
		t.Fatalf("Save overwrote the externally created settings file: %q", after)
	}

	srcMetaMu.Lock()
	pending := cfg.pendingCreate
	srcMetaMu.Unlock()
	if pending {
		t.Fatal("pendingCreate was not cleared after the target file appeared")
	}
	if !strings.Contains(buf.String(), "file appeared there") {
		t.Fatalf("expected target-appeared log, got: %s", buf.String())
	}
}

func TestLoadPatchCaseInsensitiveCursorDanceOverridesLegacyDance(t *testing.T) {
	origConfig := currentConfig
	origGlobals := snapshotSettingsGlobals()
	origPatch := JsonPatch

	t.Cleanup(func() {
		currentConfig = origConfig
		origGlobals.restore()
		JsonPatch = origPatch
	})

	cfg := NewConfigFile()
	currentConfig = cfg
	cfg.attachToGlobals()

	JsonPatch = `{"dance": {"Mover": "bezier"}, "cursordance": {"Movers": [{"Mover": "spline"}]}}`
	ApplyStartupPatch()

	if len(currentConfig.CursorDance.Movers) != 1 || currentConfig.CursorDance.Movers[0].Mover != "spline" {
		t.Fatalf("CursorDance.Movers = %#v, want modern lowercase cursordance override [spline]", currentConfig.CursorDance.Movers)
	}
}
