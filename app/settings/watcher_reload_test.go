package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

// A settings reload must never terminate the process: a non-atomic save
// (os.WriteFile truncates before writing) can be observed mid-write, and the
// completed file is picked up on the next write event.
func TestLoadWatcherConfigSurvivesInvalidJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "danser.json")

	if err := os.WriteFile(path, []byte(`{"General": {"OsuSkinsDir": `), 0644); err != nil {
		t.Fatal(err)
	}

	cfg, ok := loadWatcherConfig(path)
	if ok || cfg != nil {
		t.Fatalf("loadWatcherConfig() = (%v, %v), want (nil, false) for invalid JSON", cfg, ok)
	}
}

func TestLoadWatcherConfigReportsMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "absent.json")

	var buf bytes.Buffer
	origLogWriter := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(origLogWriter) })

	cfg, ok := loadWatcherConfig(path)
	if ok || cfg != nil {
		t.Fatalf("loadWatcherConfig() = (%v, %v), want (nil, false) for a missing file", cfg, ok)
	}

	out := buf.String()
	if !strings.Contains(out, path) || !strings.Contains(out, "ignoring config reload") {
		t.Fatalf("missing file log = %q, want the path and the ignored reload message", out)
	}
}

func TestLoadWatcherConfigRepairsNullSections(t *testing.T) {
	// JSON nulls mean "use the default for this section", and an empty legacy
	// color list means "no legacy colors". None of them may reject the file or
	// crash the process.
	cases := map[string]string{
		"null General":            `{"General": null}`,
		"null Gameplay":           `{"Gameplay": null}`,
		"null HitCounter":         `{"Gameplay": {"HitCounter": null}}`,
		"empty HitCounter colors": `{"Gameplay": {"HitCounter": {"Color": []}}}`,
		"null Recording":          `{"Recording": null}`,
		"null MotionBlur":         `{"Recording": {"MotionBlur": null}}`,
		"null Statistics Color":   `{"Gameplay": {"Statistics": [{"Color": null}]}}`,
		"null Statistics element": `{"Gameplay": {"Statistics": [null]}}`,
	}

	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "danser.json")
			if err := os.WriteFile(path, []byte(body), 0644); err != nil {
				t.Fatal(err)
			}

			cfg, ok := loadWatcherConfig(path)
			if !ok || cfg == nil {
				t.Fatalf("loadWatcherConfig() = (%v, %v), want a repaired config for %s", cfg != nil, ok, body)
			}

			if err := validateReloadConfig(cfg); err != nil {
				t.Fatalf("repaired config is still invalid for %s: %v", body, err)
			}
		})
	}
}

func TestLoadConfigReportsParseError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "danser.json")
	if err := os.WriteFile(path, []byte(`{"General": `), 0644); err != nil {
		t.Fatal(err)
	}

	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	cfg, err := LoadConfig(file)
	if cfg != nil || err == nil || !strings.Contains(err.Error(), "Failed to parse") {
		t.Fatalf("LoadConfig() = (%v, %v), want (nil, Failed to parse error)", cfg, err)
	}
}

func TestLoadConfigRejectsNilFile(t *testing.T) {
	cfg, err := LoadConfig(nil)
	if cfg != nil || err == nil {
		t.Fatalf("LoadConfig(nil) = (%v, %v), want an error", cfg, err)
	}
}

func isolateSettingsDirs(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	cfgDir := filepath.Join(root, "settings")
	if err := os.MkdirAll(cfgDir, 0755); err != nil {
		t.Fatal(err)
	}
	origCfgDir := settingsConfigDir
	origDataDir := settingsDataDir
	settingsConfigDir = func() string { return cfgDir }
	settingsDataDir = func() string { return root }
	t.Cleanup(func() {
		settingsConfigDir = origCfgDir
		settingsDataDir = origDataDir
	})
	return cfgDir
}

func TestLoadSettingsFallsBackOnInvalidConfig(t *testing.T) {
	cfgDir := isolateSettingsDirs(t)
	isolateWatcherSettings(t)
	isolateCredentials(t)

	const version = "review-invalid-config"
	path := filepath.Join(cfgDir, version+".json")

	cases := []struct {
		name string
		body string
	}{
		{"truncated JSON", `{"General": {`},
		{"not an object", `[]`},
		{"wrong field type", `{"Graphics": {"Width": "not-a-number"}}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(tc.body), 0644); err != nil {
				t.Fatal(err)
			}

			if got := LoadSettingsNoWatch(version); got {
				t.Fatal("LoadSettingsNoWatch() = true for an existing invalid config, want false")
			}

			configMu.Lock()
			loaded := currentConfig
			configMu.Unlock()
			if loaded == nil || loaded.General == nil || loaded.Skin == nil {
				t.Fatal("invalid startup config did not fall back to defaults")
			}

			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(after) != tc.body {
				t.Fatalf("invalid startup config was overwritten: %q", after)
			}
		})
	}
}

func TestLoadSettingsStartsWatcher(t *testing.T) {
	cfgDir := isolateSettingsDirs(t)
	isolateWatcherSettings(t)
	isolateCredentials(t)

	const version = "review-watcher-start"
	path := filepath.Join(cfgDir, version+".json")
	writeWatcherConfigFile(t, path, t.TempDir())

	if got := LoadSettings(version); got {
		t.Fatal("LoadSettings() = true for an existing config, want false")
	}

	configMu.Lock()
	w := watcher
	configMu.Unlock()
	if w == nil {
		t.Fatal("LoadSettings did not start the settings watcher")
	}

	CloseWatcher()
}

func TestLoadWatcherConfigRepairsNullPointers(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
	}{
		{"null General", func(c *Config) { c.General = nil }},
		{"null Graphics", func(c *Config) { c.Graphics = nil }},
		{"null Audio", func(c *Config) { c.Audio = nil }},
		{"null Input", func(c *Config) { c.Input = nil }},
		{"null Gameplay", func(c *Config) { c.Gameplay = nil }},
		{"null Skin", func(c *Config) { c.Skin = nil }},
		{"null Cursor", func(c *Config) { c.Cursor = nil }},
		{"null Objects", func(c *Config) { c.Objects = nil }},
		{"null Playfield", func(c *Config) { c.Playfield = nil }},
		{"null CursorDance", func(c *Config) { c.CursorDance = nil }},
		{"null Knockout", func(c *Config) { c.Knockout = nil }},
		{"null Recording", func(c *Config) { c.Recording = nil }},
		{"null Debug", func(c *Config) { c.Debug = nil }},
		{"null Skin.Cursor", func(c *Config) { c.Skin.Cursor = nil }},
		{"null Graphics.Experimental", func(c *Config) { c.Graphics.Experimental = nil }},
		{"null Playfield.Background.Blur", func(c *Config) { c.Playfield.Background.Blur = nil }},
		{"null Gameplay.PPCounter.Color", func(c *Config) { c.Gameplay.PPCounter.Color = nil }},
		{"null Recording.X264Settings", func(c *Config) { c.Recording.X264Settings = nil }},
		{"null Statistics element", func(c *Config) { c.Gameplay.Statistics = []*Statistic{nil} }},
		{"null Statistics Color", func(c *Config) {
			stat := DefaultsFactory.InitStatistic()
			stat.Color = nil
			c.Gameplay.Statistics = []*Statistic{stat}
		}},
		{"null ComboColors element", func(c *Config) { c.Objects.Colors.ComboColors = []*HSV{nil} }},
		{"null HitCounter Color element", func(c *Config) { c.Gameplay.HitCounter.Color = []*HSV{nil} }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := NewConfigFile()
			tc.mutate(cfg)
			data, err := json.MarshalIndent(cfg, "", "\t")
			if err != nil {
				t.Fatal(err)
			}

			path := filepath.Join(t.TempDir(), "danser.json")
			if err := os.WriteFile(path, data, 0644); err != nil {
				t.Fatal(err)
			}

			loaded, ok := loadWatcherConfig(path)
			if !ok || loaded == nil {
				t.Fatalf("loadWatcherConfig() = (cfg != nil: %v, %v), want a repaired config for %s", loaded != nil, ok, tc.name)
			}

			if err := validateReloadConfig(loaded); err != nil {
				t.Fatalf("repaired config is still invalid for %s: %v", tc.name, err)
			}

			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(after, data) {
				t.Fatalf("loadWatcherConfig rewrote the file on disk")
			}
		})
	}
}

func TestValidateReloadConfigRejectsNestedPointerInSlice(t *testing.T) {
	cfg := NewConfigFile()
	stat := DefaultsFactory.InitStatistic()
	stat.Color = nil
	cfg.Gameplay.Statistics = []*Statistic{stat}

	err := validateReloadConfig(cfg)
	if err == nil || !strings.Contains(err.Error(), "Gameplay.Statistics[0].Color") {
		t.Fatalf("validateReloadConfig() error = %v, want missing Statistics[0].Color", err)
	}
}

func TestValidateReloadConfigRejectsNil(t *testing.T) {
	err := validateReloadConfig(nil)
	if err == nil || !strings.Contains(err.Error(), "config is nil") {
		t.Fatalf("validateReloadConfig(nil) = %v, want config is nil", err)
	}
}

func TestWatcherEventMatches(t *testing.T) {
	path := filepath.Join(t.TempDir(), "default.json")
	dir := filepath.Dir(path)

	cases := []struct {
		name  string
		event string
		want  bool
	}{
		{"empty event name", "", false},
		{"same path", path, true},
		{"uncleaned same path", dir + string(filepath.Separator) + "." + string(filepath.Separator) + "default.json", true},
		{"sibling file", filepath.Join(dir, "other.json"), false},
		{"directory itself", dir, false},
	}

	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		cases = append(cases, struct {
			name  string
			event string
			want  bool
		}{"case-insensitive path", strings.ToUpper(path), true})
	} else {
		cases = append(cases, struct {
			name  string
			event string
			want  bool
		}{"case-sensitive path", strings.ToUpper(path), false})
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := watcherEventMatches(tc.event, path); got != tc.want {
				t.Fatalf("watcherEventMatches(%q, %q) = %v, want %v", tc.event, path, got, tc.want)
			}
		})
	}

	resolved := filepath.Join(t.TempDir(), "default.json")
	if !watcherEventMatches(resolved, path, resolved) {
		t.Fatal("watcherEventMatches did not match the second watched path")
	}
	if watcherEventMatches(filepath.Join(t.TempDir(), "other.json"), path, resolved) {
		t.Fatal("watcherEventMatches matched an unrelated path")
	}
	if watcherEventMatches(path) {
		t.Fatal("watcherEventMatches matched without watched paths")
	}
}

func TestLoadWatcherConfigAcceptsOptionalNilAndMigrations(t *testing.T) {
	t.Run("empty object keeps defaults", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "danser.json")
		if err := os.WriteFile(path, []byte(`{}`), 0644); err != nil {
			t.Fatal(err)
		}

		cfg, ok := loadWatcherConfig(path)
		if !ok || cfg == nil || cfg.General == nil || cfg.Skin == nil || cfg.Skin.Cursor == nil {
			t.Fatalf("loadWatcherConfig() = (cfg != nil: %v, %v), want valid default config", cfg != nil, ok)
		}
	})

	t.Run("legacy Dance migration", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "danser.json")
		if err := os.WriteFile(path, []byte(`{"Dance": {}}`), 0644); err != nil {
			t.Fatal(err)
		}

		cfg, ok := loadWatcherConfig(path)
		if !ok || cfg == nil {
			t.Fatal("loadWatcherConfig() rejected legacy Dance migration")
		}
		if cfg.Dance != nil || cfg.CursorDance == nil || cfg.CursorDance.Movers == nil {
			t.Fatalf("legacy Dance not migrated cleanly: Dance != nil (%v)", cfg.Dance != nil)
		}
	})

	t.Run("optional BlendWeights null", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "danser.json")
		if err := os.WriteFile(path, []byte(`{"Recording":{"MotionBlur":{"BlendWeights":null}}}`), 0644); err != nil {
			t.Fatal(err)
		}

		cfg, ok := loadWatcherConfig(path)
		if !ok || cfg == nil || cfg.Recording == nil || cfg.Recording.MotionBlur == nil || cfg.Recording.MotionBlur.BlendWeights != nil {
			t.Fatalf("loadWatcherConfig() rejected null optional BlendWeights: ok=%v", ok)
		}
	})

	t.Run("statistics with colors", func(t *testing.T) {
		cfg := NewConfigFile()
		cfg.Gameplay.Statistics = []*Statistic{DefaultsFactory.InitStatistic()}
		data, err := json.MarshalIndent(cfg, "", "\t")
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "danser.json")
		if err := os.WriteFile(path, data, 0644); err != nil {
			t.Fatal(err)
		}

		loaded, ok := loadWatcherConfig(path)
		if !ok || loaded == nil || len(loaded.Gameplay.Statistics) != 1 ||
			loaded.Gameplay.Statistics[0] == nil || loaded.Gameplay.Statistics[0].Color == nil {
			t.Fatalf("loadWatcherConfig() rejected statistics with colors: ok=%v", ok)
		}
	})

	t.Run("HitCounter Color slice consumed by migration", func(t *testing.T) {
		cfg := NewConfigFile()
		cfg.Gameplay.HitCounter.Color = []*HSV{cfg.Gameplay.HitCounter.Color100, cfg.Gameplay.HitCounter.Color50}
		data, err := json.MarshalIndent(cfg, "", "\t")
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "danser.json")
		if err := os.WriteFile(path, data, 0644); err != nil {
			t.Fatal(err)
		}

		loaded, ok := loadWatcherConfig(path)
		if !ok || loaded == nil {
			t.Fatalf("loadWatcherConfig() rejected valid HitCounter.Color migration")
		}
		if loaded.Gameplay.HitCounter.Color != nil || loaded.Gameplay.HitCounter.Color100 == nil {
			t.Fatalf("HitCounter.Color migration result unexpected: Color=%v Color100=%p",
				loaded.Gameplay.HitCounter.Color != nil, loaded.Gameplay.HitCounter.Color100)
		}
	})

	t.Run("HitCounter Color null", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "danser.json")
		if err := os.WriteFile(path, []byte(`{"Gameplay": {"HitCounter": {"Color": null}}}`), 0644); err != nil {
			t.Fatal(err)
		}

		cfg, ok := loadWatcherConfig(path)
		if !ok || cfg == nil || cfg.Gameplay == nil || cfg.Gameplay.HitCounter == nil {
			t.Fatalf("loadWatcherConfig() rejected null HitCounter.Color: ok=%v", ok)
		}
	})

	t.Run("BOM and CRLF", func(t *testing.T) {
		skinsDir := filepath.Join(t.TempDir(), "bom-skins")
		body := []byte(`{` + "\r\n" + `"General": {"OsuSkinsDir": "` + filepath.ToSlash(skinsDir) + `"}` + "\r\n" + `}` + "\r\n")
		body = append([]byte{0xEF, 0xBB, 0xBF}, body...)

		path := filepath.Join(t.TempDir(), "danser.json")
		if err := os.WriteFile(path, body, 0644); err != nil {
			t.Fatal(err)
		}

		cfg, ok := loadWatcherConfig(path)
		if !ok || cfg == nil || cfg.General == nil || cfg.General.OsuSkinsDir != filepath.ToSlash(skinsDir) {
			t.Fatalf("loadWatcherConfig() rejected BOM/CRLF config: ok=%v", ok)
		}
	})
}

func TestLoadWatcherConfigReadsValidFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "danser.json")
	skinsDir := filepath.Join(t.TempDir(), "custom-skins")

	saved := NewConfigFile()
	saved.General.OsuSkinsDir = skinsDir
	saved.Save(path, true)

	cfg, ok := loadWatcherConfig(path)
	if !ok || cfg == nil || cfg.General.OsuSkinsDir != skinsDir {
		t.Fatalf("loadWatcherConfig() = (cfg != nil: %v, %v), want OsuSkinsDir %q", cfg != nil, ok, skinsDir)
	}
}

func isolateWatcherSettings(t *testing.T) {
	t.Helper()

	configMu.Lock()
	origFilePath := filePath
	origWatcher := watcher
	origConfig := currentConfig
	configMu.Unlock()
	origRecord := RECORD
	origPatch := JsonPatch
	origGlobals := snapshotSettingsGlobals()

	selfWriteMu.Lock()
	origSelfWritten := lastSelfWritten
	origSelfWritePath := lastSelfWritePath
	lastSelfWritten = nil
	lastSelfWritePath = ""
	selfWriteMu.Unlock()

	listenersMu.Lock()
	origPre := slices.Clone(preReloadListeners)
	origPost := slices.Clone(reloadListeners)
	preReloadListeners = nil
	reloadListeners = nil
	listenersMu.Unlock()

	t.Cleanup(func() {
		CloseWatcher()

		configMu.Lock()
		filePath = origFilePath
		watcher = origWatcher
		currentConfig = origConfig
		configMu.Unlock()
		RECORD = origRecord
		JsonPatch = origPatch
		origGlobals.restore()

		selfWriteMu.Lock()
		lastSelfWritten = origSelfWritten
		lastSelfWritePath = origSelfWritePath
		selfWriteMu.Unlock()

		listenersMu.Lock()
		preReloadListeners = origPre
		reloadListeners = origPost
		listenersMu.Unlock()
	})
}

func isolateCredentials(t *testing.T) {
	t.Helper()

	credPath := filepath.Join(settingsConfigDir(), "credentials.json")
	_, statErr := os.Stat(credPath)
	existed := statErr == nil
	origCredentials := *Credentails
	origSrcData := srcDataCred

	t.Cleanup(func() {
		*Credentails = origCredentials
		srcDataCred = origSrcData
		if !existed {
			_ = os.Remove(credPath)
		}
	})
}

type watcherLogSink struct {
	lines chan string
}

func (s *watcherLogSink) Write(p []byte) (int, error) {
	select {
	case s.lines <- string(p):
	default:
		// Never block the logger if a failing test stops draining the sink.
	}
	return len(p), nil
}

func waitForWatcherRejection(t *testing.T, lines <-chan string, path, wantErr string) {
	t.Helper()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	quotedPath := strconv.Quote(path)

	for {
		select {
		case line := <-lines:
			if strings.Contains(line, quotedPath) &&
				strings.Contains(line, "ignoring invalid config reload of") &&
				(wantErr == "" || strings.Contains(line, wantErr)) {
				return
			}
		case <-timer.C:
			t.Fatalf("timed out waiting for watcher rejection for %s (want error %q)", path, wantErr)
		}
	}
}

func writeWatcherConfigFile(t *testing.T, path, skinsDir string) {
	t.Helper()
	cfg := NewConfigFile()
	cfg.General.OsuSkinsDir = skinsDir
	data, err := json.MarshalIndent(cfg, "", "\t")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
}

func startWatcherForTest(t *testing.T, initialSkinsDir string) (string, *fsnotify.Watcher, <-chan string) {
	t.Helper()

	tmpFile := filepath.Join(t.TempDir(), "default.json")
	writeWatcherConfigFile(t, tmpFile, initialSkinsDir)

	return startWatcherForExistingFileForTest(t, tmpFile)
}

func startWatcherForExistingFileForTest(t *testing.T, tmpFile string) (string, *fsnotify.Watcher, <-chan string) {
	t.Helper()
	isolateWatcherSettings(t)

	initial, ok := loadWatcherConfig(tmpFile)
	if !ok {
		t.Fatal("failed to load initial config")
	}

	configMu.Lock()
	RECORD = false
	JsonPatch = ""
	filePath = tmpFile
	watcher = nil
	currentConfig = initial
	initial.attachToGlobals()
	configMu.Unlock()

	applied := make(chan string, 64)
	AddReloadListener(func() {
		configMu.Lock()
		skinsDir := ""
		if currentConfig != nil && currentConfig.General != nil {
			skinsDir = currentConfig.General.OsuSkinsDir
		}
		configMu.Unlock()

		// Never block the watcher goroutine if the test exits early.
		select {
		case applied <- skinsDir:
		default:
		}
	})

	configMu.Lock()
	done := setupWatcher(tmpFile)
	w := watcher
	configMu.Unlock()
	if w == nil {
		t.Fatal("setupWatcher did not create a watcher")
	}

	// This cleanup runs before isolateWatcherSettings's cleanup (t.Cleanup is
	// LIFO): join the watcher goroutine after CloseWatcher released configMu so
	// it cannot still be sleeping in debounce and race the next test's globals.
	t.Cleanup(func() {
		CloseWatcher()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("watcher goroutine did not exit within 10s after CloseWatcher")
		}
	})

	return tmpFile, w, applied
}

func TestWatcherSurvivesInvalidReloadAndRecovers(t *testing.T) {
	dirInitial := filepath.Join(t.TempDir(), "initial-skins")
	dirInvalid := filepath.Join(t.TempDir(), "invalid-skins")
	dirAfter := filepath.Join(t.TempDir(), "recovered-skins")

	tmpFile, w, applied := startWatcherForTest(t, dirInitial)

	// Write invalid payloads that each carry dirInvalid, then write one valid
	// target config. JSON nulls are repaired instead of rejected, so the
	// rejecting payloads are the ones that cannot be parsed at all.
	badSkinData := []byte(`{"General": {"OsuSkinsDir": "` + filepath.ToSlash(dirInvalid) + `"}, "Skin": ]}`)

	badCases := []struct {
		body    []byte
		wantLog string
	}{
		{[]byte(`{"General": {"OsuSkinsDir": `), "Failed to parse"},
		{badSkinData, "Failed to parse"},
		{[]byte(`{"Graphics": {"Width": "not-a-number"}}`), "Failed to parse"},
	}

	// Capture watcher rejection logs so each bad payload is confirmed to have
	// been read and rejected by the watcher goroutine (rather than overwritten
	// on disk before the debounce window elapsed).
	sink := &watcherLogSink{lines: make(chan string, 1024)}
	origLogWriter := log.Writer()
	log.SetOutput(sink)
	t.Cleanup(func() { log.SetOutput(origLogWriter) })

	for _, bad := range badCases {
		if err := os.WriteFile(tmpFile, bad.body, 0644); err != nil {
			t.Fatalf("WriteFile invalid config failed: %v", err)
		}
		waitForWatcherRejection(t, sink.lines, tmpFile, bad.wantLog)

		select {
		case got := <-applied:
			t.Fatalf("invalid config was applied: OsuSkinsDir = %q", got)
		default:
		}
		configMu.Lock()
		gotDir := currentConfig.General.OsuSkinsDir
		skinOK := currentConfig.Skin != nil && Skin == currentConfig.Skin
		configMu.Unlock()
		if gotDir != dirInitial || !skinOK {
			t.Fatalf("current settings changed after rejected reload: dir=%q skinOK=%v", gotDir, skinOK)
		}
	}

	writeWatcherConfigFile(t, tmpFile, dirAfter)

	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()

waitLoop:
	for {
		select {
		case got := <-applied:
			if got == dirAfter {
				break waitLoop
			}
			t.Fatalf("unexpected config applied during recovery: OsuSkinsDir = %q, want %q", got, dirAfter)
		case <-timer.C:
			t.Fatalf("watcher did not apply valid config after invalid reloads")
		}
	}

	if !isActiveWatcher(w) {
		t.Fatal("watcher is no longer active after invalid reloads")
	}
	configMu.Lock()
	gotDir := currentConfig.General.OsuSkinsDir
	gotSkin := currentConfig.Skin
	globalSkin := Skin
	configMu.Unlock()
	if gotDir != dirAfter || gotSkin == nil || globalSkin != gotSkin {
		t.Fatalf("recovered state inconsistent: dir=%q Skin nil=%v global Skin matches=%v", gotDir, gotSkin == nil, globalSkin == gotSkin)
	}
}

func TestWatcherRecoversAfterMidWriteStall(t *testing.T) {
	dirInitial := filepath.Join(t.TempDir(), "initial-skins")
	dirSlow := filepath.Join(t.TempDir(), "slow-write-skins")

	tmpFile, w, applied := startWatcherForTest(t, dirInitial)

	cfg := NewConfigFile()
	cfg.General.OsuSkinsDir = dirSlow
	data, err := json.MarshalIndent(cfg, "", "\t")
	if err != nil {
		t.Fatal(err)
	}
	mid := len(data) / 2

	sink := &watcherLogSink{lines: make(chan string, 1024)}
	origLogWriter := log.Writer()
	log.SetOutput(sink)
	t.Cleanup(func() { log.SetOutput(origLogWriter) })

	// Non-atomic save: truncate and write only the first half, pause longer than
	// the debounce window and wait until the watcher has observed and rejected the
	// incomplete file, then write the rest; that write is the event which makes
	// the completed file reload.
	f, err := os.OpenFile(tmpFile, os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()

	if _, err := f.Write(data[:mid]); err != nil {
		t.Fatal(err)
	}

	waitForWatcherRejection(t, sink.lines, tmpFile, "Failed to parse")

	select {
	case got := <-applied:
		t.Fatalf("half-written config was applied during stall: OsuSkinsDir = %q", got)
	default:
	}
	configMu.Lock()
	stalledDir := currentConfig.General.OsuSkinsDir
	stalledSkinOK := currentConfig.Skin != nil && currentConfig.Skin == Skin
	configMu.Unlock()
	if stalledDir != dirInitial || !stalledSkinOK {
		t.Fatalf("current settings changed during half-write stall: dir=%q skinOK=%v", stalledDir, stalledSkinOK)
	}
	if !isActiveWatcher(w) {
		t.Fatal("watcher became inactive during half-write stall")
	}

	if _, err := f.Write(data[mid:]); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
waitLoop:
	for {
		select {
		case got := <-applied:
			if got == dirSlow {
				break waitLoop
			}
			t.Fatalf("unexpected config applied after stall: OsuSkinsDir = %q, want %q", got, dirSlow)
		case <-timer.C:
			t.Fatal("watcher did not pick up completed write after mid-write stall without an extra write")
		}
	}

	after, err := os.ReadFile(tmpFile)
	if err != nil {
		t.Fatal(err)
	}
	var saved struct {
		General *general
	}
	if err := json.Unmarshal(after, &saved); err != nil {
		t.Fatalf("file on disk is not valid JSON after recovery: %v", err)
	}
	if saved.General == nil || saved.General.OsuSkinsDir != dirSlow {
		t.Fatalf("file on disk has OsuSkinsDir %v, want %q", saved.General != nil, dirSlow)
	}
}

func TestWatcherReloadsAfterAtomicReplace(t *testing.T) {
	dirInitial := filepath.Join(t.TempDir(), "initial-skins")
	dirReplaced := filepath.Join(t.TempDir(), "replaced-skins")

	tmpFile, w, applied := startWatcherForTest(t, dirInitial)

	cfg := NewConfigFile()
	cfg.General.OsuSkinsDir = dirReplaced
	data, err := json.MarshalIndent(cfg, "", "\t")
	if err != nil {
		t.Fatal(err)
	}

	// Editors commonly save via a temporary file in the same directory followed
	// by rename. The watcher must observe the new file without losing the watch.
	tmpPath := tmpFile + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmpPath, tmpFile); err != nil {
		t.Fatal(err)
	}

	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for {
		select {
		case got := <-applied:
			if got == dirReplaced {
				if !isActiveWatcher(w) {
					t.Fatal("watcher became inactive after atomic replace")
				}
				return
			}
			t.Fatalf("unexpected config applied after atomic replace: OsuSkinsDir = %q, want %q", got, dirReplaced)
		case <-timer.C:
			t.Fatal("watcher did not apply config after atomic replace")
		}
	}
}

func TestWatcherIgnoresUnrelatedFilesInSettingsDir(t *testing.T) {
	dirInitial := filepath.Join(t.TempDir(), "initial-skins")
	tmpFile, _, applied := startWatcherForTest(t, dirInitial)

	unrelated := filepath.Join(filepath.Dir(tmpFile), "other.json")
	if err := os.WriteFile(unrelated, []byte(`{"General": null}`), 0644); err != nil {
		t.Fatal(err)
	}

	select {
	case got := <-applied:
		t.Fatalf("unrelated file event applied a config: OsuSkinsDir = %q", got)
	case <-time.After(configReloadDebounce + 300*time.Millisecond):
	}

	configMu.Lock()
	gotDir := currentConfig.General.OsuSkinsDir
	configMu.Unlock()
	if gotDir != dirInitial {
		t.Fatalf("current config changed after an unrelated file write: %q", gotDir)
	}

	// A real settings change after the ignored event must still reload, which
	// also proves the watcher did not exit after ignoring the unrelated file.
	dirNext := filepath.Join(t.TempDir(), "next-skins")
	writeWatcherConfigFile(t, tmpFile, dirNext)

	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case got := <-applied:
			if got == dirNext {
				return
			}
			t.Fatalf("unexpected config applied: OsuSkinsDir = %q, want %q", got, dirNext)
		case <-timer.C:
			t.Fatal("watcher did not apply a settings change after ignoring an unrelated file")
		}
	}
}

func TestWatcherFollowsSymlinkedSettingsFile(t *testing.T) {
	target := filepath.Join(t.TempDir(), "default.json")
	dirInitial := filepath.Join(t.TempDir(), "initial-skins")
	writeWatcherConfigFile(t, target, dirInitial)

	link := filepath.Join(t.TempDir(), "default.json")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks are not supported in this environment: %v", err)
	}

	_, _, applied := startWatcherForExistingFileForTest(t, link)

	dirNext := filepath.Join(t.TempDir(), "next-skins")
	writeWatcherConfigFile(t, target, dirNext)

	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case got := <-applied:
			if got == dirNext {
				return
			}
			t.Fatalf("unexpected config applied: OsuSkinsDir = %q, want %q", got, dirNext)
		case <-timer.C:
			t.Fatal("watcher did not follow the symlinked settings file target")
		}
	}
}

func TestWatcherFollowsDirectoryAndRelativeFileSymlinks(t *testing.T) {
	root := t.TempDir()
	realDir := filepath.Join(root, "real")
	if err := os.Mkdir(realDir, 0755); err != nil {
		t.Fatal(err)
	}
	aliasDir := filepath.Join(root, "settings")
	if err := os.Symlink(realDir, aliasDir); err != nil {
		t.Skipf("directory symlinks are not supported in this environment: %v", err)
	}

	target := filepath.Join(realDir, "profile.json")
	writeCanonicalWidthFile(t, target, 100)
	link := filepath.Join(aliasDir, "default.json")
	if err := os.Symlink("profile.json", link); err != nil {
		t.Skipf("file symlinks are not supported in this environment: %v", err)
	}

	applied, _ := startWidthWatcherForTest(t, link)
	// Linux may report this write as settings/profile.json.
	writeCanonicalWidthFile(t, target, 200)
	waitForWidth(t, applied, 200, 5*time.Second, "after writing the resolved target")
	writeCanonicalWidthFile(t, link, 201)
	waitForWidth(t, applied, 201, 5*time.Second, "after writing through both symlinks")
}

func encodeASCIISettingsUTF16LE(body []byte) []byte {
	raw := make([]byte, 2+2*len(body))
	raw[0], raw[1] = 0xFF, 0xFE
	for i, b := range body {
		raw[2+i*2] = b
	}
	return raw
}

func TestLoadSettingsStartupNormalizationPreservesExternalChangesDuringRetry(t *testing.T) {
	for _, name := range []string{"external edit", "symlink retarget"} {
		t.Run(name, func(t *testing.T) {
			dir := isolateSettingsDirs(t)
			isolateWatcherSettings(t)
			isolateCredentials(t)

			path := filepath.Join(dir, "default.json")
			target := path
			initial := encodeASCIISettingsUTF16LE([]byte(`{"Graphics":{"Width":1000}}`))
			want := []byte(`{"Graphics":{"Width":4321}}`)

			retarget := name == "symlink retarget"
			nextTarget := filepath.Join(dir, "next.json")
			if retarget {
				target = filepath.Join(dir, "original.json")
				if err := os.WriteFile(nextTarget, initial, 0644); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, path); err != nil {
					t.Skipf("symlinks are not supported in this environment: %v", err)
				}
				// Both files have the same bytes. The path change alone
				// must prevent a write to the old target.
				want = initial
			}
			if err := os.WriteFile(target, initial, 0644); err != nil {
				t.Fatal(err)
			}

			origRename, origClassify, origWait := renameFileFn, isTransientRenameErrFn, renameRetryWait
			t.Cleanup(func() {
				renameFileFn, isTransientRenameErrFn, renameRetryWait = origRename, origClassify, origWait
			})

			attempts := 0
			isTransientRenameErrFn = classifyRenameError
			renameFileFn = func(from, to string) error {
				attempts++
				if attempts == 1 {
					return &os.LinkError{Op: "rename", Old: from, New: to, Err: winErrorSharingViolation}
				}
				return os.Rename(from, to)
			}
			renameRetryWait = func(time.Duration) {
				if retarget {
					if err := os.Remove(path); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(nextTarget, path); err != nil {
						t.Fatal(err)
					}
				} else if err := os.WriteFile(path, want, 0644); err != nil {
					t.Fatal(err)
				}
			}

			if LoadSettingsNoWatch("") || Graphics.Width != 1000 {
				t.Fatalf("startup did not load the original config, Width = %d", Graphics.Width)
			}
			if attempts != 1 {
				t.Fatalf("got %d rename attempts, want 1 before skipping the stale write", attempts)
			}
			for _, file := range []string{target, path} {
				got, err := os.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(got, want) {
					t.Errorf("startup normalization overwrote %q", file)
				}
			}
		})
	}
}

func TestLoadSettingsStartupNormalizesBOMEncodedFiles(t *testing.T) {
	body := []byte(`{"Graphics":{"Width":1357}}`)
	for _, tc := range []struct {
		name string
		raw  []byte
	}{
		{"UTF-8 BOM", append([]byte{0xEF, 0xBB, 0xBF}, body...)},
		{"UTF-16LE BOM", encodeASCIISettingsUTF16LE(body)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := isolateSettingsDirs(t)
			isolateWatcherSettings(t)
			isolateCredentials(t)
			path := filepath.Join(dir, "default.json")
			if err := os.WriteFile(path, tc.raw, 0644); err != nil {
				t.Fatal(err)
			}
			if LoadSettingsNoWatch("") {
				t.Fatal("startup reported an existing config as new")
			}
			cfg, after := readConfigFromDisk(t, path)
			if !json.Valid(after) || cfg.Graphics.Width != 1357 {
				t.Fatal("startup did not normalize settings to UTF-8 JSON and preserve their values")
			}
		})
	}
}

func TestSaveStartupPreservesEditAfterCreatingConfig(t *testing.T) {
	dir := isolateSettingsDirs(t)
	isolateWatcherSettings(t)
	isolateCredentials(t)
	path := filepath.Join(dir, "default.json")

	if !LoadSettingsNoWatch("") {
		t.Fatal("startup did not report a new config")
	}
	Graphics.Width = 1111
	SaveStartup()
	cfg, _ := readConfigFromDisk(t, path)
	if cfg.Graphics.Width != 1111 {
		t.Fatalf("first startup save wrote width %d, want 1111", cfg.Graphics.Width)
	}

	external := writeCanonicalWidthFile(t, path, 2222)
	Graphics.Width = 3333
	SaveStartup()
	_, after := readConfigFromDisk(t, path)
	if !bytes.Equal(after, external) {
		t.Fatal("startup defaults overwrote the external edit")
	}
}

func TestApplyWatcherReloadRecoversFromFailures(t *testing.T) {
	isolateWatcherSettings(t)

	// A real watcher object without an event loop, so any future call on it
	// (for example re-adding a watch) behaves like production instead of
	// panicking on a zero value.
	w, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		configMu.Lock()
		if watcher == w {
			watcher = nil
		}
		configMu.Unlock()

		_ = w.Close()
	})

	dirInitial := filepath.Join(t.TempDir(), "initial-skins")
	tmpFile := filepath.Join(t.TempDir(), "default.json")
	writeWatcherConfigFile(t, tmpFile, dirInitial)

	baseline := NewConfigFile()
	baseline.General.OsuSkinsDir = dirInitial
	baseline.Save(tmpFile, true)

	configMu.Lock()
	RECORD = false
	JsonPatch = ""
	filePath = tmpFile
	watcher = w
	currentConfig = baseline
	baseline.attachToGlobals()
	configMu.Unlock()

	// Each subtest starts from the same baseline, globals and listener set so an
	// earlier failure cannot cascade into later subtests.
	reset := func() {
		configMu.Lock()
		JsonPatch = ""
		currentConfig = baseline
		configMu.Unlock()
		baseline.attachToGlobals()

		listenersMu.Lock()
		preReloadListeners = nil
		reloadListeners = nil
		listenersMu.Unlock()
	}

	t.Run("JsonPatch injecting null is repaired instead of rejecting the reload", func(t *testing.T) {
		reset()

		configMu.Lock()
		JsonPatch = `{"Skin": null}`
		configMu.Unlock()

		loaded, ok := loadWatcherConfig(tmpFile)
		if !ok {
			t.Fatal("failed to load baseline file for reload")
		}
		applyWatcherReload(w, tmpFile, loaded)

		configMu.Lock()
		gotConfig := currentConfig
		gotSkin := Skin
		JsonPatch = ""
		configMu.Unlock()
		if gotConfig != loaded || gotSkin == nil || gotSkin != loaded.Skin {
			t.Fatalf("patched null section was not repaired: configApplied=%v skinPublished=%v", gotConfig == loaded, gotSkin != nil)
		}
		if !isActiveWatcher(w) {
			t.Fatal("watcher not active after the patched reload")
		}
	})

	t.Run("pre-listener injecting null is repaired instead of rejecting the reload", func(t *testing.T) {
		reset()

		AddPreReloadListener(func(c *Config) { c.Skin.Cursor = nil })

		loaded, ok := loadWatcherConfig(tmpFile)
		if !ok {
			t.Fatal("failed to load baseline file for reload")
		}
		applyWatcherReload(w, tmpFile, loaded)

		listenersMu.Lock()
		preReloadListeners = nil
		listenersMu.Unlock()

		configMu.Lock()
		gotConfig := currentConfig
		gotSkinCursor := Skin != nil && Skin.Cursor != nil
		configMu.Unlock()
		if gotConfig != loaded || !gotSkinCursor {
			t.Fatalf("pre-listener nil mutation was not repaired: configApplied=%v skinCursor=%v", gotConfig == loaded, gotSkinCursor)
		}
		if !isActiveWatcher(w) {
			t.Fatal("watcher not active after the pre-listener reload")
		}
	})

	t.Run("panicking pre-listener rolls back and stays alive", func(t *testing.T) {
		reset()

		AddPreReloadListener(func(*Config) { panic("pre-listener boom") })

		loaded, ok := loadWatcherConfig(tmpFile)
		if !ok {
			t.Fatal("failed to load baseline file for reload")
		}
		applyWatcherReload(w, tmpFile, loaded)

		listenersMu.Lock()
		preReloadListeners = nil
		listenersMu.Unlock()

		configMu.Lock()
		gotConfig := currentConfig
		gotGlobals := Skin
		configMu.Unlock()
		if gotConfig != baseline || gotGlobals != baseline.Skin {
			t.Fatalf("panicking pre-listener was not rolled back: configMatchesBaseline=%v globalsMatchBaseline=%v",
				gotConfig == baseline, gotGlobals == baseline.Skin)
		}
		if !isActiveWatcher(w) {
			t.Fatal("watcher not active after pre-listener failure")
		}
	})

	t.Run("Save failure is contained after publishing", func(t *testing.T) {
		reset()

		if runtime.GOOS == "windows" {
			t.Skip("read-only directory permissions do not block file creation on Windows")
		}
		if os.Geteuid() == 0 {
			t.Skip("read-only directory permissions do not block writes as root")
		}

		var logBuf bytes.Buffer
		origLogWriter := log.Writer()
		log.SetOutput(&logBuf)
		t.Cleanup(func() { log.SetOutput(origLogWriter) })

		// Make os.ReadFile succeed against a real readable file while
		// writeSaveAtomicChecked fails to create its temp file in the read-only dir.
		roDir := filepath.Join(t.TempDir(), "readonly-settings")
		if err := os.MkdirAll(roDir, 0755); err != nil {
			t.Fatal(err)
		}
		roFile := filepath.Join(roDir, "default.json")
		initialRaw := []byte(`{"General":{"OsuSkinsDir":"save-fail-skins"}}`)
		if err := os.WriteFile(roFile, initialRaw, 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(roDir, 0555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(roDir, 0755) })

		loaded, ok := loadWatcherConfig(roFile)
		if !ok {
			t.Fatal("failed to load settings from read-only dir")
		}

		applyWatcherReload(w, roFile, loaded)

		if !strings.Contains(logBuf.String(), "saving the normalized settings failed") {
			t.Fatalf("expected writeSaveAtomic failure to be logged, got: %s", logBuf.String())
		}
		configMu.Lock()
		gotConfig := currentConfig
		configMu.Unlock()
		if gotConfig != loaded {
			t.Fatal("currentConfig did not change when the settings file could not be saved")
		}
		if !isActiveWatcher(w) {
			t.Fatal("watcher not active after Save failure")
		}
	})

	t.Run("panicking post listener is contained and next reload works", func(t *testing.T) {
		reset()

		var logBuf bytes.Buffer
		origLogWriter := log.Writer()
		log.SetOutput(&logBuf)
		t.Cleanup(func() { log.SetOutput(origLogWriter) })

		postRuns := 0
		AddReloadListener(func() { panic("post-listener boom") })
		AddReloadListener(func() { postRuns++ })

		dirNext := filepath.Join(t.TempDir(), "next-skins")
		writeWatcherConfigFile(t, tmpFile, dirNext)
		next, ok := loadWatcherConfig(tmpFile)
		if !ok {
			t.Fatal("failed to load next config")
		}
		applyWatcherReload(w, tmpFile, next)

		configMu.Lock()
		appliedDir := currentConfig.General.OsuSkinsDir
		appliedConfig := currentConfig
		configMu.Unlock()
		if appliedDir != dirNext || appliedConfig != next || postRuns != 1 {
			t.Fatalf("post-listener panic handling: dir=%q configApplied=%v postRuns=%d", appliedDir, appliedConfig == next, postRuns)
		}
		output := logBuf.String()
		if !strings.Contains(output, "post-reload listener failed after the new settings were applied") {
			t.Fatalf("post-listener panic was not logged as applied: %s", output)
		}
		if strings.Contains(output, "ignoring failed config reload") {
			t.Fatalf("post-listener panic was mislabeled as a rejected reload: %s", output)
		}

		listenersMu.Lock()
		reloadListeners = nil
		listenersMu.Unlock()

		finalDir := filepath.Join(t.TempDir(), "final-skins")
		writeWatcherConfigFile(t, tmpFile, finalDir)
		final, ok := loadWatcherConfig(tmpFile)
		if !ok {
			t.Fatal("failed to load final config")
		}
		applyWatcherReload(w, tmpFile, final)

		configMu.Lock()
		gotDir := currentConfig.General.OsuSkinsDir
		matches := currentConfig == final
		configMu.Unlock()
		if gotDir != finalDir || !matches || !isActiveWatcher(w) {
			t.Fatalf("watcher did not recover for subsequent reload: dir=%q matches=%v", gotDir, matches)
		}
	})
}

func TestApplyWatcherReloadIgnoresInactiveWatcher(t *testing.T) {
	isolateWatcherSettings(t)

	active, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = active.Close() })

	inactive, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = inactive.Close() })

	baseline := NewConfigFile()
	baseline.General.OsuSkinsDir = t.TempDir()

	configMu.Lock()
	watcher = active
	currentConfig = baseline
	configMu.Unlock()
	baseline.attachToGlobals()

	t.Cleanup(func() {
		configMu.Lock()
		if watcher == active {
			watcher = nil
		}
		configMu.Unlock()
	})

	loaded := NewConfigFile()
	loaded.General.OsuSkinsDir = t.TempDir()
	applyWatcherReload(inactive, "ignored.json", loaded)

	configMu.Lock()
	got := currentConfig
	configMu.Unlock()
	if got != baseline {
		t.Fatal("inactive watcher reload changed currentConfig")
	}
}

// A single save produces several file notifications (truncate, write, rename)
// and the reload itself normalizes the file; the burst must fold into one
// reload instead of re-running every listener for each notification.
func TestWatcherReloadsOncePerSave(t *testing.T) {
	dirInitial := filepath.Join(t.TempDir(), "initial-skins")
	dirNext := filepath.Join(t.TempDir(), "next-skins")

	tmpFile, _, applied := startWatcherForTest(t, dirInitial)

	writeWatcherConfigFile(t, tmpFile, dirNext)

	select {
	case got := <-applied:
		if got != dirNext {
			t.Fatalf("applied skins dir = %q, want %q", got, dirNext)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("watcher did not reload the settings file")
	}

	select {
	case got := <-applied:
		t.Fatalf("one save triggered a second reload with skins dir %q", got)
	case <-time.After(2*configReloadDebounce + 500*time.Millisecond):
	}
}

// A rejected reload must leave the user's file untouched: the normalized save
// only happens after the reload has been accepted and published.
func TestRejectedReloadLeavesFileUntouched(t *testing.T) {
	isolateWatcherSettings(t)

	w, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		configMu.Lock()
		if watcher == w {
			watcher = nil
		}
		configMu.Unlock()
		_ = w.Close()
	})

	baseline := NewConfigFile()
	baseline.General.OsuSkinsDir = filepath.Join(t.TempDir(), "initial-skins")

	tmpFile := filepath.Join(t.TempDir(), "default.json")
	baseline.Save(tmpFile, true)

	newContent := []byte(`{"General":{"OsuSkinsDir":"/new-skins"}}`)
	if err := os.WriteFile(tmpFile, newContent, 0644); err != nil {
		t.Fatal(err)
	}

	configMu.Lock()
	RECORD = false
	JsonPatch = ""
	filePath = tmpFile
	watcher = w
	currentConfig = baseline
	configMu.Unlock()
	baseline.attachToGlobals()

	loaded, ok := loadWatcherConfig(tmpFile)
	if !ok {
		t.Fatal("failed to load the new settings file")
	}

	AddPreReloadListener(func(*Config) { panic("pre-listener boom") })
	applyWatcherReload(w, tmpFile, loaded)

	after, err := os.ReadFile(tmpFile)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, newContent) {
		t.Fatalf("rejected reload rewrote the settings file: %q", after)
	}

	configMu.Lock()
	got := currentConfig
	configMu.Unlock()
	if got != baseline {
		t.Fatal("rejected reload replaced currentConfig")
	}
}

// A failing reload must be logged with the stage that rejected it, and the
// watcher must stay active.
func TestValidationFailureIsReportedAsValidationStage(t *testing.T) {
	isolateWatcherSettings(t)

	w, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		configMu.Lock()
		if watcher == w {
			watcher = nil
		}
		configMu.Unlock()
		_ = w.Close()
	})

	baseline := NewConfigFile()
	baseline.General.OsuSkinsDir = filepath.Join(t.TempDir(), "initial-skins")

	tmpFile := filepath.Join(t.TempDir(), "default.json")
	baseline.Save(tmpFile, true)

	configMu.Lock()
	RECORD = false
	JsonPatch = ""
	filePath = tmpFile
	watcher = w
	currentConfig = baseline
	configMu.Unlock()
	baseline.attachToGlobals()

	var logBuf bytes.Buffer
	origLogWriter := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origLogWriter) })

	loaded, ok := loadWatcherConfig(tmpFile)
	if !ok {
		t.Fatal("failed to load baseline settings")
	}

	origValidate := validateReloadConfigFn
	validateReloadConfigFn = func(*Config) error {
		return errors.New("injected validation failure")
	}
	t.Cleanup(func() { validateReloadConfigFn = origValidate })

	applyWatcherReload(w, tmpFile, loaded)

	output := logBuf.String()
	if !strings.Contains(output, "validation failed") {
		t.Fatalf("validation rejection was not named in the log: %s", output)
	}
	if !isActiveWatcher(w) {
		t.Fatal("watcher not active after a validation failure")
	}

	configMu.Lock()
	got := currentConfig
	configMu.Unlock()
	if got != baseline {
		t.Fatal("validation failure replaced currentConfig")
	}
}

// The watcher serializes the reloaded config before publishing it; runtime
// writes to the published settings (for example the fullscreen size listener)
// must not race with the save. Run with -race to catch a regression.
func TestWatcherReloadSaveDoesNotRaceWithFullscreenUpdate(t *testing.T) {
	isolateWatcherSettings(t)

	w, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		configMu.Lock()
		if watcher == w {
			watcher = nil
		}
		configMu.Unlock()
		_ = w.Close()
	})

	base := NewConfigFile()
	base.Graphics.Fullscreen = true
	base.Graphics.Width = 1280
	base.Graphics.Height = 720

	configMu.Lock()
	RECORD = false
	JsonPatch = ""
	filePath = filepath.Join(t.TempDir(), "default.json")
	watcher = w
	currentConfig = base
	configMu.Unlock()
	base.attachToGlobals()

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := int64(0); ; i++ {
			select {
			case <-stop:
				return
			default:
				UpdateFullscreenSize(2000+i%2, 1000)
			}
		}
	}()

	dir := t.TempDir()
	for i := 0; i < 50; i++ {
		loaded := NewConfigFile()
		loaded.Graphics.Fullscreen = true
		loaded.srcPath = filepath.Join(dir, "danser.json")
		loaded.srcData = []byte("force rewrite")
		applyWatcherReload(w, loaded.srcPath, loaded)
	}

	close(stop)
	wg.Wait()
}

func TestApplyWatcherReloadSkipsNormalizationWhenFileRemovedDuringReload(t *testing.T) {
	isolateWatcherSettings(t)

	w, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		configMu.Lock()
		if watcher == w {
			watcher = nil
		}
		configMu.Unlock()
		_ = w.Close()
	})

	dir := t.TempDir()
	path := filepath.Join(dir, "danser.json")
	raw := []byte(`{"General":{"OsuSkinsDir":""}}`)
	if err := os.WriteFile(path, raw, 0644); err != nil {
		t.Fatal(err)
	}

	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadConfig(f)
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}

	base := NewConfigFile()
	configMu.Lock()
	RECORD = false
	JsonPatch = ""
	filePath = path
	watcher = w
	currentConfig = base
	configMu.Unlock()
	base.attachToGlobals()

	// Simulate the user deleting the settings file while the reload is running.
	AddReloadListener(func() {
		_ = os.Remove(path)
	})

	applyWatcherReload(w, path, loaded)

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("deleted settings file was recreated during normalization save (stat err = %v)", err)
	}
}
