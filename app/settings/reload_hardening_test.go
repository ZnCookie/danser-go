package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

// writeCanonicalWidthFile writes a full default config in canonical
// MarshalIndent form with the given Graphics.Width, so reloading it needs no
// normalization write unless a listener or test changes the on-disk payload.
func writeCanonicalWidthFile(t *testing.T, path string, width int64) []byte {
	t.Helper()

	cfg := NewConfigFile()
	cfg.Graphics.Width = width
	data, err := json.MarshalIndent(cfg, "", "\t")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}

	return data
}

// reverseCompactTopLevelKeys marshals a config with top-level keys in reverse
// alphabetical order (Skin first, General near the end), which differs from
// Config's field order even after json.Compact.
func reverseCompactTopLevelKeys(t *testing.T, data []byte) []byte {
	t.Helper()

	var m map[string]json.RawMessage
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}

	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(keys)))

	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		keyJSON, err := json.Marshal(k)
		if err != nil {
			t.Fatal(err)
		}
		buf.Write(keyJSON)
		buf.WriteByte(':')
		buf.Write(m[k])
	}
	buf.WriteByte('}')

	return buf.Bytes()
}

func readConfigFromDisk(t *testing.T, path string) (*Config, []byte) {
	t.Helper()

	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()

	cfg, err := LoadConfig(f)
	if err != nil {
		t.Fatalf("failed to load %q from disk: %v", path, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	return cfg, raw
}

func newActiveTestWatcher(t *testing.T) *fsnotify.Watcher {
	t.Helper()

	w, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	configMu.Lock()
	watcher = w
	configMu.Unlock()

	return w
}

// startWidthWatcherForTest starts a real setupWatcher goroutine on path and
// reports Graphics.Width from post-reload listeners. The watcher is closed and
// its goroutine joined in t.Cleanup before isolateWatcherSettings restores globals.
func startWidthWatcherForTest(t *testing.T, path string) (<-chan int64, func() bool) {
	t.Helper()
	isolateWatcherSettings(t)

	initial, ok := loadWatcherConfig(path)
	if !ok {
		t.Fatal("failed to load initial watcher config")
	}

	configMu.Lock()
	RECORD = false
	JsonPatch = ""
	filePath = path
	watcher = nil
	currentConfig = initial
	initial.attachToGlobals()
	configMu.Unlock()

	applied := make(chan int64, 64)
	AddReloadListener(func() {
		configMu.Lock()
		width := int64(0)
		if currentConfig != nil && currentConfig.Graphics != nil {
			width = currentConfig.Graphics.Width
		}
		configMu.Unlock()

		select {
		case applied <- width:
		default:
		}
	})

	configMu.Lock()
	done := setupWatcher(path)
	w := watcher
	configMu.Unlock()
	if w == nil {
		t.Fatal("setupWatcher did not create a watcher")
	}

	t.Cleanup(func() {
		CloseWatcher()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("watcher goroutine did not exit within 10s after CloseWatcher")
		}
	})

	return applied, func() bool { return isActiveWatcher(w) }
}

func waitForWidth(t *testing.T, applied <-chan int64, want int64, timeout time.Duration, label string) {
	t.Helper()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	var seen []int64
	for {
		select {
		case got := <-applied:
			if got == want {
				return
			}
			seen = append(seen, got)
		case <-timer.C:
			t.Fatalf("timed out waiting for reload %s (Width=%d); seen widths: %v", label, want, seen)
		}
	}
}

// --- MAJOR 1: -sPatch and pre-listener transient values never reach disk ---

func TestReloadNormalizationDoesNotPersistPatchOrPreListener(t *testing.T) {
	t.Run("JsonPatch applied in memory only", func(t *testing.T) {
		isolateWatcherSettings(t)
		w := newActiveTestWatcher(t)

		path := filepath.Join(t.TempDir(), "default.json")
		// Compact partial JSON with a null section needs normalization on disk.
		body := []byte(`{"Skin":null,"Graphics":{"Width":1000}}`)
		if err := os.WriteFile(path, body, 0644); err != nil {
			t.Fatal(err)
		}

		configMu.Lock()
		RECORD = false
		JsonPatch = `{"Graphics":{"Width":2222}}`
		filePath = path
		base := NewConfigFile()
		currentConfig = base
		base.attachToGlobals()
		configMu.Unlock()

		loaded, ok := loadWatcherConfig(path)
		if !ok {
			t.Fatal("failed to load test config")
		}

		applyWatcherReload(w, path, loaded)

		configMu.Lock()
		cur := currentConfig
		globalWidth := Graphics.Width
		configMu.Unlock()
		if cur != loaded || cur.Graphics.Width != 2222 || globalWidth != 2222 {
			t.Fatalf("patch not applied to in-memory runtime config: cur=%p loaded=%p width=%d global=%d",
				cur, loaded, cur.Graphics.Width, globalWidth)
		}

		diskCfg, diskRaw := readConfigFromDisk(t, path)
		if diskCfg.Graphics.Width != 1000 {
			t.Fatalf("JsonPatch leaked into file written on reload: disk Width=%d, want 1000 (disk: %s)", diskCfg.Graphics.Width, diskRaw)
		}
		if strings.Contains(string(diskRaw), "2222") {
			t.Fatalf("file written on reload contains patch value: %s", diskRaw)
		}
		if !bytes.HasPrefix(diskRaw, []byte("{\n\t\"General\":")) {
			t.Fatalf("normalization write did not format file canonically: %.80q", diskRaw)
		}
	})

	t.Run("already normalized file untouched by patch reload", func(t *testing.T) {
		isolateWatcherSettings(t)
		w := newActiveTestWatcher(t)

		path := filepath.Join(t.TempDir(), "default.json")
		canonical := writeCanonicalWidthFile(t, path, 1000)

		configMu.Lock()
		RECORD = false
		JsonPatch = `{"Graphics":{"Width":2222}}`
		filePath = path
		base := NewConfigFile()
		currentConfig = base
		base.attachToGlobals()
		configMu.Unlock()

		loaded, ok := loadWatcherConfig(path)
		if !ok {
			t.Fatal("failed to load test config")
		}
		applyWatcherReload(w, path, loaded)

		configMu.Lock()
		gotWidth := currentConfig.Graphics.Width
		configMu.Unlock()
		if gotWidth != 2222 {
			t.Fatalf("in-memory Width = %d, want patched 2222", gotWidth)
		}

		after, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(after, canonical) {
			t.Fatalf("reload rewrote an already-normalized file when only JsonPatch differed")
		}
	})

	t.Run("pre-listener transient values stay in memory only", func(t *testing.T) {
		isolateWatcherSettings(t)
		w := newActiveTestWatcher(t)

		path := filepath.Join(t.TempDir(), "default.json")
		if err := os.WriteFile(path, []byte(`{"Graphics":{"Width":1000}}`), 0644); err != nil {
			t.Fatal(err)
		}

		configMu.Lock()
		RECORD = false
		JsonPatch = ""
		filePath = path
		base := NewConfigFile()
		currentConfig = base
		base.attachToGlobals()
		configMu.Unlock()

		AddPreReloadListener(func(c *Config) {
			c.Graphics.Width = 1999
			c.Graphics.Height = 1888
		})

		loaded, ok := loadWatcherConfig(path)
		if !ok {
			t.Fatal("failed to load test config")
		}
		applyWatcherReload(w, path, loaded)

		configMu.Lock()
		gotW, gotH := currentConfig.Graphics.Width, currentConfig.Graphics.Height
		configMu.Unlock()
		if gotW != 1999 || gotH != 1888 {
			t.Fatalf("pre-listener mutation not applied in memory: got %dx%d", gotW, gotH)
		}

		diskCfg, _ := readConfigFromDisk(t, path)
		if diskCfg.Graphics.Width != 1000 || diskCfg.Graphics.Height == 1888 {
			t.Fatalf("pre-listener transient values persisted to disk: Width=%d Height=%d",
				diskCfg.Graphics.Width, diskCfg.Graphics.Height)
		}
	})
}

// --- MAJOR 2: external write during reload wins; atomic normalization otherwise ---

func TestWatcherReloadDoesNotOverwriteExternalSaveFromPostListener(t *testing.T) {
	isolateWatcherSettings(t)
	w := newActiveTestWatcher(t)

	path := filepath.Join(t.TempDir(), "default.json")
	if err := os.WriteFile(path, []byte(`{"Graphics":{"Width":1000}}`), 0644); err != nil {
		t.Fatal(err)
	}

	configMu.Lock()
	RECORD = false
	JsonPatch = ""
	filePath = path
	base := NewConfigFile()
	currentConfig = base
	base.attachToGlobals()
	configMu.Unlock()

	// Config B saved externally while post-reload listeners are running.
	bData := []byte(`{"Graphics":{"Width":3333}}`)
	AddReloadListener(func() {
		if err := os.WriteFile(path, bData, 0644); err != nil {
			t.Errorf("post-listener external save failed: %v", err)
		}
	})

	loaded, ok := loadWatcherConfig(path)
	if !ok {
		t.Fatal("failed to load config A")
	}
	applyWatcherReload(w, path, loaded)

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, bData) {
		t.Fatalf("delayed normalization write overwrote newer external save B: got %q, want %q", after, bData)
	}

	// A subsequent reload must see B (Width 3333, not A's 1000).
	listenersMu.Lock()
	reloadListeners = nil
	listenersMu.Unlock()

	loadedB, ok := loadWatcherConfig(path)
	if !ok {
		t.Fatal("failed to reload external config B")
	}
	applyWatcherReload(w, path, loadedB)

	configMu.Lock()
	cur := currentConfig
	width := currentConfig.Graphics.Width
	configMu.Unlock()
	if cur != loadedB || width != 3333 {
		t.Fatalf("subsequent reload did not pick up external config B: currentMatch=%v Width=%d, want 3333", cur == loadedB, width)
	}
}

func TestWatcherReloadWritesNormalizationAtomicallyWhenUnchanged(t *testing.T) {
	for _, tc := range []struct {
		name string
		bom  bool
	}{
		{"plain", false},
		{"UTF-8 BOM baseline", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateWatcherSettings(t)
			w := newActiveTestWatcher(t)

			dir := t.TempDir()
			path := filepath.Join(dir, "default.json")
			compact := []byte(`{"Graphics":{"Width":1000}}`)
			onDisk := compact
			if tc.bom {
				onDisk = append([]byte{0xEF, 0xBB, 0xBF}, compact...)
			}
			if err := os.WriteFile(path, onDisk, 0600); err != nil {
				t.Fatal(err)
			}

			configMu.Lock()
			RECORD = false
			JsonPatch = `{"Graphics":{"Height":1234}}`
			filePath = path
			base := NewConfigFile()
			currentConfig = base
			base.attachToGlobals()
			configMu.Unlock()

			// Compute expected pristine normalization independently.
			pristineFile, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			pristine, err := LoadConfig(pristineFile)
			_ = pristineFile.Close()
			if err != nil {
				t.Fatal(err)
			}
			expected, err := json.MarshalIndent(pristine, "", "\t")
			if err != nil {
				t.Fatal(err)
			}

			loaded, ok := loadWatcherConfig(path)
			if !ok {
				t.Fatal("failed to load test config")
			}
			applyWatcherReload(w, path, loaded)

			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(after, expected) {
				t.Fatalf("file was not normalized to pristine config: got %.120q want %.120q", after, expected)
			}

			// Existing file mode is preserved by the atomic write.
			if runtime.GOOS != "windows" {
				info, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				if info.Mode().Perm() != 0600 {
					t.Fatalf("atomic write changed file mode to %o, want 0600", info.Mode().Perm())
				}
			}

			// Patch values stay in memory only, and no temp files remain.
			if loaded.Graphics.Height != 1234 {
				t.Fatalf("patch height not applied in memory: %d", loaded.Graphics.Height)
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 || entries[0].Name() != "default.json" {
				t.Fatalf("unexpected leftover files after atomic write: %v", entries)
			}
		})
	}
}

// --- MINOR 2: self-induced normalization event is skipped; formatting-only does not write ---

func TestWatcherFormattingOnlyWriteReloadsOnceWithoutRewrite(t *testing.T) {
	dirInitial := filepath.Join(t.TempDir(), "initial-skins")
	tmpFile, _, applied := startWatcherForTest(t, dirInitial)

	orig, err := os.ReadFile(tmpFile)
	if err != nil {
		t.Fatal(err)
	}
	var indented bytes.Buffer
	if err := json.Indent(&indented, orig, "", "    "); err != nil {
		t.Fatal(err)
	}
	variant := append(indented.Bytes(), '\n', '\n')
	if err := os.WriteFile(tmpFile, variant, 0644); err != nil {
		t.Fatal(err)
	}

	select {
	case got := <-applied:
		if got != dirInitial {
			t.Fatalf("applied skins dir = %q, want %q", got, dirInitial)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("watcher did not reload formatting-only change")
	}

	timer := time.NewTimer(2*configReloadDebounce + 500*time.Millisecond)
	defer timer.Stop()
	select {
	case got := <-applied:
		t.Fatalf("formatting-only write caused an extra reload: %q", got)
	case <-timer.C:
	}

	after, err := os.ReadFile(tmpFile)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, variant) {
		t.Fatal("watcher rewrote a formatting-only file on disk")
	}
}

func TestWatcherNormalizationWriteDoesNotCauseSecondReload(t *testing.T) {
	cases := []struct {
		name    string
		buildFn func(t *testing.T, dirNext string) []byte
	}{
		{
			name: "key-reordered",
			buildFn: func(t *testing.T, dirNext string) []byte {
				cfg := NewConfigFile()
				cfg.General.OsuSkinsDir = dirNext
				full, err := json.Marshal(cfg)
				if err != nil {
					t.Fatal(err)
				}
				return reverseCompactTopLevelKeys(t, full)
			},
		},
		{
			name: "null-repaired",
			buildFn: func(t *testing.T, dirNext string) []byte {
				cfg := NewConfigFile()
				cfg.General.OsuSkinsDir = dirNext
				full, err := json.Marshal(cfg)
				if err != nil {
					t.Fatal(err)
				}
				var m map[string]any
				if err := json.Unmarshal(full, &m); err != nil {
					t.Fatal(err)
				}
				m["Skin"] = nil
				body, err := json.Marshal(m)
				if err != nil {
					t.Fatal(err)
				}
				return body
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dirInitial := filepath.Join(t.TempDir(), "initial-skins")
			dirNext := filepath.Join(t.TempDir(), "next-skins")

			tmpFile, _, applied := startWatcherForTest(t, dirInitial)

			externalBody := tc.buildFn(t, dirNext)
			if err := os.WriteFile(tmpFile, externalBody, 0644); err != nil {
				t.Fatal(err)
			}

			// One applied notification from the external save.
			appliedCount := 0
			timer := time.NewTimer(5 * time.Second)
			for appliedCount == 0 {
				select {
				case got := <-applied:
					if got != dirNext {
						t.Fatalf("unexpected skins dir applied: %q, want %q", got, dirNext)
					}
					appliedCount++
				case <-timer.C:
					timer.Stop()
					t.Fatal("watcher did not apply external save")
				}
			}
			timer.Stop()

			// Settle window covering several debounce intervals: any second
			// self-induced reload would fire well within this window.
			settle := time.NewTimer(800 * time.Millisecond)
		drainLoop:
			for {
				select {
				case <-applied:
					appliedCount++
				case <-settle.C:
					break drainLoop
				}
			}
			settle.Stop()

			if appliedCount != 1 {
				t.Fatalf("external save caused %d applied reloads, want exactly 1", appliedCount)
			}

			after, err := os.ReadFile(tmpFile)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.HasPrefix(after, []byte("{\n\t\"General\":")) {
				t.Fatalf("file on disk was not normalized to canonical formatting/order: %.120q", after)
			}
			if bytes.Equal(after, externalBody) {
				t.Fatal("expected normalization write-back to change on-disk representation")
			}

			diskCfg, _ := readConfigFromDisk(t, tmpFile)
			if diskCfg.General.OsuSkinsDir != dirNext || diskCfg.Skin == nil {
				t.Fatalf("normalized file lost external values: OsuSkinsDir=%q Skin nil=%v",
					diskCfg.General.OsuSkinsDir, diskCfg.Skin == nil)
			}

			entries, err := os.ReadDir(filepath.Dir(tmpFile))
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 {
				t.Fatalf("temporary write files left behind in settings dir: %v", entries)
			}
		})
	}
}

// --- MINOR 5: legacy Dance in -sPatch and default-nil validator consistency ---

func TestLegacyDancePatchStartupAndReloads(t *testing.T) {
	isolateWatcherSettings(t)

	JsonPatch = `{"Dance":{"Bezier":{"Aggressiveness":88}}}`

	// Startup-style patch application: must migrate Dance and publish globals.
	cfg := NewConfigFile()
	configMu.Lock()
	currentConfig = cfg
	configMu.Unlock()

	ApplyStartupPatch()

	if cfg.Dance != nil {
		t.Fatal("legacy Dance patch was not cleared after migration")
	}
	if CursorDance != cfg.CursorDance || cfg.CursorDance.MoverSettings.BezierAt(0).Aggressiveness != 88 {
		t.Fatalf("legacy Dance Bezier patch not migrated to CursorDance globals: %+v", cfg.CursorDance.MoverSettings.BezierAt(0))
	}

	// Non-watcher reload must pass validation and apply cleanly.
	next := NewConfigFile()
	applyReloadedConfig(next)
	configMu.Lock()
	cur := currentConfig
	globalDance := CursorDance
	configMu.Unlock()
	if cur != next || globalDance != next.CursorDance {
		t.Fatal("subsequent applyReloadedConfig was rejected or did not publish globals")
	}
	if next.CursorDance.MoverSettings.BezierAt(0).Aggressiveness != 88 {
		t.Fatalf("Dance patch not re-applied on reload: Aggressiveness=%v",
			next.CursorDance.MoverSettings.BezierAt(0).Aggressiveness)
	}

	// Full watcher reload path with a real normalization write: Dance patch must
	// pass validation and stay out of the file written back to disk.
	w := newActiveTestWatcher(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "default.json")
	if err := os.WriteFile(path, []byte(`{"Graphics":{"Width":1000}}`), 0644); err != nil {
		t.Fatal(err)
	}

	configMu.Lock()
	filePath = path
	RECORD = false
	base := NewConfigFile()
	currentConfig = base
	base.attachToGlobals()
	configMu.Unlock()

	loaded, ok := loadWatcherConfig(path)
	if !ok {
		t.Fatal("failed to load baseline for watcher reload")
	}
	applyWatcherReload(w, path, loaded)

	configMu.Lock()
	appliedCfg := currentConfig
	aggr := appliedCfg.CursorDance.MoverSettings.BezierAt(0).Aggressiveness
	configMu.Unlock()
	if appliedCfg != loaded || aggr != 88 {
		t.Fatalf("watcher reload with legacy Dance patch failed: applied=%v Aggressiveness=%v", appliedCfg == loaded, aggr)
	}

	diskRaw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(diskRaw), `"Dance"`) || strings.Contains(string(diskRaw), `"Aggressiveness": 88`) {
		t.Fatalf("legacy Dance patch leaked into normalized file on disk: %s", diskRaw)
	}
}

func TestWatcherExternalSameBytesReloadsAfterSelfWriteConsumed(t *testing.T) {
	dirInitial := filepath.Join(t.TempDir(), "initial-skins")
	dirNext := filepath.Join(t.TempDir(), "next-skins")

	tmpFile, _, applied := startWatcherForTest(t, dirInitial)

	cfg := NewConfigFile()
	cfg.General.OsuSkinsDir = dirNext
	full, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tmpFile, reverseCompactTopLevelKeys(t, full), 0644); err != nil {
		t.Fatal(err)
	}

	select {
	case got := <-applied:
		if got != dirNext {
			t.Fatalf("first applied skins dir = %q, want %q", got, dirNext)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("watcher did not apply first external save")
	}

	// Let the self-induced normalization notification be consumed and skipped.
	settle := time.NewTimer(800 * time.Millisecond)
	defer settle.Stop()
settleLoop:
	for {
		select {
		case got := <-applied:
			t.Fatalf("normalization self-write caused a reload: %q", got)
		case <-settle.C:
			break settleLoop
		}
	}

	normalized, err := os.ReadFile(tmpFile)
	if err != nil {
		t.Fatal(err)
	}

	// An external write of exactly the normalized bytes must not be mistaken for
	// a still-pending self-write marker.
	if err := os.WriteFile(tmpFile, normalized, 0644); err != nil {
		t.Fatal(err)
	}

	select {
	case got := <-applied:
		if got != dirNext {
			t.Fatalf("reload after identical external save applied %q, want %q", got, dirNext)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("external save with identical normalized bytes was skipped as a self-write")
	}
}

func TestLegacyDancePatchWithModernCursorDancePrefersModernFields(t *testing.T) {
	isolateWatcherSettings(t)

	JsonPatch = `{
		"Dance": {"Bezier": {"Aggressiveness": 88}, "DoSpinnersTogether": true, "TAGSliderDance": true},
		"CursorDance": {"DoSpinnersTogether": false}
	}`

	cfg := NewConfigFile()
	configMu.Lock()
	currentConfig = cfg
	configMu.Unlock()

	ApplyStartupPatch()

	if cfg.Dance != nil {
		t.Fatal("Dance not migrated when CursorDance also present in patch")
	}
	if cfg.CursorDance.DoSpinnersTogether {
		t.Fatal("modern CursorDance.DoSpinnersTogether=false in same patch was overwritten by legacy Dance")
	}
	if !cfg.CursorDance.TAGSliderDance {
		t.Fatal("legacy Dance TAGSliderDance=true should still migrate when not overridden by modern patch")
	}
	if cfg.CursorDance.MoverSettings.BezierAt(0).Aggressiveness != 88 {
		t.Fatalf("legacy Bezier aggressiveness not preserved alongside modern CursorDance patch: %v",
			cfg.CursorDance.MoverSettings.BezierAt(0).Aggressiveness)
	}

	// BlendWeights legacy migration in LoadPatch should mirror LoadConfig.
	JsonPatch = `{"Recording":{"MotionBlur":{"BlendWeights":{"AutoWeightsID":7,"GaussWeightsMult":2.5}}}}`
	applyReloadedConfig(NewConfigFile())
	configMu.Lock()
	mb := currentConfig.Recording.MotionBlur
	configMu.Unlock()
	if mb.BlendWeights != nil || mb.BlendFunctionID != 7 || mb.GaussWeightsMult != 2.5 {
		t.Fatalf("BlendWeights patch migration mismatch: nil=%v id=%d mult=%v", mb.BlendWeights == nil, mb.BlendFunctionID, mb.GaussWeightsMult)
	}
}

func TestPatchLegacyHitCounterAndBlendWeightsPreferModernFields(t *testing.T) {
	isolateWatcherSettings(t)

	JsonPatch = `{
		"Gameplay": {
			"HitCounter": {
				"Color": [{"Hue": 10, "Saturation": 1, "Value": 1}],
				"Color100": {"Hue": 123, "Saturation": 0.5, "Value": 0.8},
				"ColorMiss": {"Hue": 200, "Saturation": 1, "Value": 1}
			}
		},
		"Recording": {
			"MotionBlur": {
				"BlendWeights": {"AutoWeightsID": 7, "GaussWeightsMult": 2.5},
				"BlendFunctionID": 5,
				"GaussWeightsMult": 0.25
			}
		}
	}`

	cfg := NewConfigFile()
	configMu.Lock()
	currentConfig = cfg
	configMu.Unlock()

	ApplyStartupPatch()

	hc := cfg.Gameplay.HitCounter
	if hc.Color != nil {
		t.Fatal("legacy HitCounter.Color was not cleared after migration")
	}
	if hc.Color100.Hue != 123 || hc.Color100.Saturation != 0.5 || hc.Color100.Value != 0.8 {
		t.Fatalf("explicit modern Color100 was overwritten by legacy Color: %+v", hc.Color100)
	}
	if hc.Color50.Hue != 10 {
		t.Fatalf("Color50 = %+v, want migrated legacy color hue 10", hc.Color50)
	}
	if hc.ColorMiss.Hue != 200 {
		t.Fatalf("explicit modern ColorMiss was overwritten by legacy Color: %+v", hc.ColorMiss)
	}

	mb := cfg.Recording.MotionBlur
	if mb.BlendWeights != nil {
		t.Fatal("legacy BlendWeights was not cleared after migration")
	}
	if mb.BlendFunctionID != 5 || mb.GaussWeightsMult != 0.25 {
		t.Fatalf("explicit modern MotionBlur fields were overwritten by legacy BlendWeights: id=%d mult=%v",
			mb.BlendFunctionID, mb.GaussWeightsMult)
	}
}

func TestValidateReloadConfigDefaultNilSubtreesAndListenerDance(t *testing.T) {
	isolateWatcherSettings(t)

	cfg := NewConfigFile()
	cfg.Dance = &danceOld{
		Flower: DefaultsFactory.InitFlower(),
		// Leave Bezier, HalfCircle, etc. nil like repairNullSections does.
	}
	if err := validateReloadConfig(cfg); err != nil {
		t.Fatalf("non-nil Dance with default-nil nested pointers rejected: %v", err)
	}

	// Pointer fields inside pointer-slice elements keep strict non-nil checks.
	badSlice := NewConfigFile()
	stat := DefaultsFactory.InitStatistic()
	stat.Color = nil
	badSlice.Gameplay.Statistics = []*Statistic{stat}
	if err := validateReloadConfig(badSlice); err == nil || !strings.Contains(err.Error(), "Gameplay.Statistics[0].Color") {
		t.Fatalf("validateReloadConfig did not reject nil Statistics Color alongside Dance allowance: %v", err)
	}

	// A non-nil Dance nested pointer subtree installed by a pre-reload listener
	// passes validation and is published rather than rolling back the reload.
	AddPreReloadListener(func(c *Config) {
		c.Dance = &danceOld{Spline: &spline{RotationalForce: true}}
	})
	next := NewConfigFile()
	applyReloadedConfig(next)
	configMu.Lock()
	cur := currentConfig
	configMu.Unlock()
	if cur != next || next.Dance == nil || next.Dance.Spline == nil || !next.Dance.Spline.RotationalForce {
		t.Fatalf("pre-listener non-nil Dance subtree failed reload validation: applied=%v", cur == next)
	}
}

// --- MINOR 7 & NIT: symlink retarget, dir replacement, overflow/errors, no log.Fatal ---

func TestWatcherRetargetedSymlinkFollowsNewTargetDir(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	linkDir := t.TempDir()

	targetA := filepath.Join(dirA, "target.json")
	targetB := filepath.Join(dirB, "target.json")
	abs := filepath.Join(linkDir, "default.json")

	writeCanonicalWidthFile(t, targetA, 100)
	// Write a non-canonical file to targetB so reload normalization actually
	// writes back through the symlink and exercises symlink preservation.
	if err := os.WriteFile(targetB, []byte(`{"Graphics":{"Width":0}}`), 0644); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(targetA, abs); err != nil {
		t.Skipf("symlinks are not supported in this environment: %v", err)
	}

	applied, active := startWidthWatcherForTest(t, abs)

	// Atomically retarget symlink from dirA/target.json to dirB/target.json.
	newLink := filepath.Join(linkDir, ".default-retarget.link")
	if err := os.Symlink(targetB, newLink); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(newLink, abs); err != nil {
		t.Fatal(err)
	}

	waitForWidth(t, applied, 0, 5*time.Second, "after symlink retarget to dirB")

	// Wait briefly for normalization write-back to complete and verify targetB
	// was normalized while abs remains a symlink.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(targetB)
		if err == nil && bytes.Contains(data, []byte(`"General"`)) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if data, err := os.ReadFile(targetB); err != nil || !bytes.Contains(data, []byte(`"General"`)) {
		t.Fatalf("expected normalization write-back to targetB, err=%v, len=%d", err, len(data))
	}

	// Symlink itself must still be a symlink (normalization must not replace it
	// with a regular file).
	info, err := os.Lstat(abs)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("symlinked settings path was replaced by a regular file")
	}

	// Subsequent in-place edit of dirB/target.json must trigger a reload.
	writeCanonicalWidthFile(t, targetB, 1)
	waitForWidth(t, applied, 1, 5*time.Second, "for in-place edit of dirB target")

	if !active() {
		t.Fatal("watcher no longer active after symlink retarget and target edits")
	}
}

func TestWatcherReloadsWhenSettingsDirectoryReplaced(t *testing.T) {
	parent := t.TempDir()
	settingsDir := filepath.Join(parent, "settings")
	if err := os.MkdirAll(settingsDir, 0755); err != nil {
		t.Fatal(err)
	}

	abs := filepath.Join(settingsDir, "default.json")
	writeCanonicalWidthFile(t, abs, 100)

	applied, active := startWidthWatcherForTest(t, abs)

	// Rename settings dir away, recreate it at the same path and write new config.
	if err := os.Rename(settingsDir, settingsDir+".bak"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(settingsDir, 0755); err != nil {
		t.Fatal(err)
	}
	writeCanonicalWidthFile(t, abs, 200)

	waitForWidth(t, applied, 200, 5*time.Second, "after settings directory replacement")

	// Prove the recreated directory's new inode is watched for later in-place saves.
	writeCanonicalWidthFile(t, abs, 201)
	waitForWidth(t, applied, 201, 5*time.Second, "for follow-up write in recreated settings dir")

	if !active() {
		t.Fatal("watcher no longer active after settings directory replacement")
	}
}

func TestWatcherErrorsChannelTriggersCatchUp(t *testing.T) {
	dirInitial := filepath.Join(t.TempDir(), "initial-skins")
	tmpFile, w, applied := startWatcherForTest(t, dirInitial)

	// Make w report a width-independent marker via OsuSkinsDir channel already in applied.
	dirNext := filepath.Join(t.TempDir(), "after-error-skins")
	writeWatcherConfigFile(t, tmpFile, dirNext)

	errDone := make(chan struct{})
	go func() {
		defer close(errDone)
		select {
		case w.Errors <- errors.New("injected fsnotify error (overflow simulation)"):
		case <-time.After(3 * time.Second):
		}
	}()

	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case got := <-applied:
			if got == dirNext {
				goto caughtUp
			}
		case <-timer.C:
			t.Fatalf("watcher did not catch up on settings content after error event; dirInitial=%q", dirInitial)
		}
	}

caughtUp:
	select {
	case <-errDone:
	case <-time.After(4 * time.Second):
		t.Fatal("error-injection goroutine did not finish")
	}

	if !isActiveWatcher(w) {
		t.Fatal("watcher no longer active after handling w.Errors event")
	}
}

func TestSetupWatcherMissingDirDisablesHotReloadWithoutExit(t *testing.T) {
	isolateWatcherSettings(t)

	var logBuf bytes.Buffer
	origLog := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origLog) })

	missingPath := filepath.Join(t.TempDir(), "does-not-exist", "default.json")

	configMu.Lock()
	watcher = nil
	RECORD = false
	filePath = missingPath
	done := setupWatcher(missingPath)
	gotWatcher := watcher
	configMu.Unlock()

	if gotWatcher != nil {
		t.Fatalf("watcher global was set to a broken watcher: %v", gotWatcher)
	}

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("setupWatcher failure path did not return an already-closed done channel")
	}

	if !strings.Contains(logBuf.String(), "hot reload is disabled") {
		t.Fatalf("expected hot-reload-disabled warning in log, got: %s", logBuf.String())
	}

	// Production StartWatcher must also survive a missing settings directory.
	StartWatcher()
	configMu.Lock()
	wAfterStart := watcher
	configMu.Unlock()
	if wAfterStart != nil {
		t.Fatal("StartWatcher set global watcher after hot-reload setup failure")
	}

	// A later setup on a valid directory must still succeed cleanly.
	validPath := filepath.Join(t.TempDir(), "default.json")
	writeCanonicalWidthFile(t, validPath, 800)
	configMu.Lock()
	validDone := setupWatcher(validPath)
	validWatcher := watcher
	configMu.Unlock()
	if validWatcher == nil {
		t.Fatal("valid setupWatcher after a failed setup did not set watcher global")
	}
	CloseWatcher()
	select {
	case <-validDone:
	case <-time.After(5 * time.Second):
		t.Fatal("valid watcher goroutine did not exit after CloseWatcher")
	}
}

// --- MINOR 8: concurrent Save, GetCompressedString, UpdateFullscreenSize, reload ---

func TestConcurrentSaveCompressUpdateAndReloadAreRaceFree(t *testing.T) {
	isolateWatcherSettings(t)
	w := newActiveTestWatcher(t)

	dir := t.TempDir()
	mainPath := filepath.Join(dir, "main.json")
	reloadPath := filepath.Join(dir, "reload.json")

	base := NewConfigFile()
	base.Graphics.Fullscreen = true
	base.Graphics.Width = 1280
	mainData, err := json.MarshalIndent(base, "", "\t")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mainPath, mainData, 0644); err != nil {
		t.Fatal(err)
	}

	reloadSrc := NewConfigFile()
	reloadSrc.Graphics.Fullscreen = true
	reloadSrc.Graphics.Width = 1400
	reloadData, err := json.MarshalIndent(reloadSrc, "", "\t")
	if err != nil {
		t.Fatal(err)
	}

	// Load base via LoadConfig so srcPath points at mainPath (non-empty srcPath
	// is required by package Save()).
	loadedBase, ok := loadWatcherConfig(mainPath)
	if !ok {
		t.Fatal("failed to load base config from mainPath")
	}
	configMu.Lock()
	RECORD = false
	JsonPatch = ""
	filePath = mainPath
	watcher = w
	currentConfig = loadedBase
	loadedBase.attachToGlobals()
	configMu.Unlock()

	var wg sync.WaitGroup
	wg.Add(4)

	// 1. Package Save() writes atomically outside configMu after marshalling under it.
	go func() {
		defer wg.Done()
		for i := 0; i < 40; i++ {
			Save()
		}
	}()

	// 2. Package GetCompressedString() marshals under configMu.
	go func() {
		defer wg.Done()
		for i := 0; i < 40; i++ {
			if s := GetCompressedString(); s == "" {
				t.Error("GetCompressedString returned empty string")
				return
			}
		}
	}()

	// 3. UpdateFullscreenSize mutates currentConfig.Graphics (under configMu).
	go func() {
		defer wg.Done()
		for i := int64(0); i < 160; i++ {
			UpdateFullscreenSize(1280+(i%40), 720)
		}
	}()

	// 4. Watcher reload applies new configs and writes normalization back to reloadPath.
	go func() {
		defer wg.Done()
		for i := 0; i < 40; i++ {
			body := append([]byte(nil), reloadData...)
			// Toggle a field so prepareSave sees normalization work on some passes.
			if i%2 == 0 {
				body = []byte(`{"Graphics":{"Fullscreen":true,"Width":` + strconv.FormatInt(int64(1500+i), 10) + `}}`)
			}
			if err := os.WriteFile(reloadPath, body, 0644); err != nil {
				t.Errorf("reload worker write failed: %v", err)
				return
			}
			loaded, ok := loadWatcherConfig(reloadPath)
			if !ok {
				t.Errorf("reload worker failed to load written config on iteration %d", i)
				return
			}
			applyWatcherReload(w, reloadPath, loaded)
		}
	}()

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("concurrent Save/GetCompressedString/UpdateFullscreenSize/applyWatcherReload deadlocked")
	}

	// Atomic writes must leave main.json valid and complete, never half-written.
	mainAfter, err := os.ReadFile(mainPath)
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(mainAfter) {
		t.Fatalf("main settings file is not valid JSON after concurrent atomic saves: %.120q", mainAfter)
	}

	configMu.Lock()
	cur := currentConfig
	curGraphicsNil := cur == nil || cur.Graphics == nil
	configMu.Unlock()
	if curGraphicsNil {
		t.Fatal("currentConfig or Graphics nil after concurrent operations")
	}
}

func TestWatcherSurvivesDirectoryReplacementDuringDebounce(t *testing.T) {
	parent := t.TempDir()
	settingsDir := filepath.Join(parent, "settings")
	if err := os.MkdirAll(settingsDir, 0755); err != nil {
		t.Fatal(err)
	}

	abs := filepath.Join(settingsDir, "default.json")
	writeCanonicalWidthFile(t, abs, 100)

	applied, active := startWidthWatcherForTest(t, abs)

	// Trigger a Write event so the watcher enters its 200ms debounce sleep.
	writeCanonicalWidthFile(t, abs, 150)
	time.Sleep(60 * time.Millisecond)

	// Replace the settings directory while the watcher is sleeping in debounce.
	if err := os.Rename(settingsDir, settingsDir+".bak"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(settingsDir, 0755); err != nil {
		t.Fatal(err)
	}
	writeCanonicalWidthFile(t, abs, 200)

	waitForWidth(t, applied, 200, 5*time.Second, "after debounce-window directory replacement")

	// Subsequent writes in the recreated directory must still trigger reloads.
	writeCanonicalWidthFile(t, abs, 201)
	waitForWidth(t, applied, 201, 5*time.Second, "after follow-up write post-debounce replacement")

	if !active() {
		t.Fatal("watcher no longer active after debounce-window directory replacement")
	}
}

func TestWatcherRecoversAfterDelayedDirectoryRecreation(t *testing.T) {
	parent := t.TempDir()
	settingsDir := filepath.Join(parent, "settings")
	if err := os.MkdirAll(settingsDir, 0755); err != nil {
		t.Fatal(err)
	}

	abs := filepath.Join(settingsDir, "default.json")
	writeCanonicalWidthFile(t, abs, 100)

	applied, active := startWidthWatcherForTest(t, abs)

	// Move settingsDir away and wait longer than debounce so syncWatches fails
	// to re-add settingsDir and must fall back to watching parent.
	if err := os.Rename(settingsDir, settingsDir+".away"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(350 * time.Millisecond)

	// Recreate settingsDir later and write a new config.
	if err := os.MkdirAll(settingsDir, 0755); err != nil {
		t.Fatal(err)
	}
	writeCanonicalWidthFile(t, abs, 300)

	waitForWidth(t, applied, 300, 5*time.Second, "after delayed settings directory recreation")

	writeCanonicalWidthFile(t, abs, 301)
	waitForWidth(t, applied, 301, 5*time.Second, "for follow-up write after delayed recreation")

	if !active() {
		t.Fatal("watcher no longer active after delayed directory recreation")
	}
}

func TestWatcherRecoversAfterFallbackAncestorRemoved(t *testing.T) {
	root := t.TempDir()
	parent := filepath.Join(root, "parent")
	settingsDir := filepath.Join(parent, "settings")
	if err := os.MkdirAll(settingsDir, 0755); err != nil {
		t.Fatal(err)
	}

	abs := filepath.Join(settingsDir, "default.json")
	writeCanonicalWidthFile(t, abs, 100)

	applied, active := startWidthWatcherForTest(t, abs)

	// Move settingsDir away so the watcher must fall back to watching parent.
	if err := os.Rename(settingsDir, settingsDir+".away"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(350 * time.Millisecond)

	// Remove the watched ancestor itself. The watcher must move its fallback
	// watch to root instead of silently losing every watch.
	if err := os.RemoveAll(parent); err != nil {
		t.Fatal(err)
	}
	time.Sleep(350 * time.Millisecond)

	if err := os.MkdirAll(settingsDir, 0755); err != nil {
		t.Fatal(err)
	}
	writeCanonicalWidthFile(t, abs, 300)
	waitForWidth(t, applied, 300, 5*time.Second, "after fallback ancestor removal and recreation")

	writeCanonicalWidthFile(t, abs, 301)
	waitForWidth(t, applied, 301, 5*time.Second, "for follow-up write after fallback ancestor removal")

	if !active() {
		t.Fatal("watcher no longer active after fallback ancestor removal")
	}
}

func TestLoadPatchPartialLegacyDancePreservesModernCursorDance(t *testing.T) {
	isolateWatcherSettings(t)

	cfg := NewConfigFile()
	cfg.CursorDance.Movers = []*mover{
		{Mover: "spline", SliderDance: true},
		{Mover: "flower", RandomSliderDance: true},
	}
	cfg.CursorDance.Spinners = []*spinner{
		{Mover: "circle", Radius: 120},
		{Mover: "heart", Radius: 80},
	}
	cfg.CursorDance.Battle = true
	cfg.CursorDance.DoSpinnersTogether = true
	cfg.CursorDance.TAGSliderDance = true

	configMu.Lock()
	currentConfig = cfg
	configMu.Unlock()

	JsonPatch = `{"Dance":{"Bezier":{"Aggressiveness":88}}}`
	ApplyStartupPatch()

	if len(CursorDance.Movers) != 2 {
		t.Fatalf("CursorDance.Movers len = %d, want 2", len(CursorDance.Movers))
	}
	if len(CursorDance.Spinners) != 2 {
		t.Fatalf("CursorDance.Spinners len = %d, want 2", len(CursorDance.Spinners))
	}
	if !CursorDance.Battle || !CursorDance.DoSpinnersTogether || !CursorDance.TAGSliderDance {
		t.Fatalf("modern CursorDance booleans were cleared: Battle=%v DoSpinnersTogether=%v TAGSliderDance=%v",
			CursorDance.Battle, CursorDance.DoSpinnersTogether, CursorDance.TAGSliderDance)
	}
	if len(CursorDance.MoverSettings.Bezier) != 1 || CursorDance.MoverSettings.Bezier[0].Aggressiveness != 88 {
		t.Fatalf("legacy Dance.Bezier patch was not migrated: %+v", CursorDance.MoverSettings.Bezier)
	}
}

func TestLegacyDancePatchUpdatesSuppliedFields(t *testing.T) {
	initialMovers := []mover{
		{Mover: "spline", SliderDance: true},
		{Mover: "flower", RandomSliderDance: true},
	}
	initialSpinners := []spinner{
		{Mover: "circle", Radius: 120, CenterOffsetX: 10},
		{Mover: "heart", Radius: 80},
	}

	for _, tc := range []struct {
		name     string
		patch    string
		movers   []mover
		spinners []spinner
	}{
		{
			name:  "slider dance without a list",
			patch: `{"Dance":{"SliderDance":false}}`,
			movers: []mover{
				{Mover: "spline"},
				{Mover: "flower", RandomSliderDance: true},
			},
		},
		{
			name:  "random slider dance without a list",
			patch: `{"Dance":{"RandomSliderDance":true}}`,
			movers: []mover{
				{Mover: "spline", SliderDance: true, RandomSliderDance: true},
				{Mover: "flower", RandomSliderDance: true},
			},
		},
		{
			name:  "replacement lists keep omitted settings by index",
			patch: `{"Dance":{"Movers":["linear","bezier","pippi"],"RandomSliderDance":true,"Spinners":["square","cube","triangle"]}}`,
			movers: []mover{
				{Mover: "linear", SliderDance: true, RandomSliderDance: true},
				{Mover: "bezier", RandomSliderDance: true},
				{Mover: "pippi", RandomSliderDance: true},
			},
			spinners: []spinner{
				{Mover: "square", Radius: 120, CenterOffsetX: 10},
				{Mover: "cube", Radius: 80},
				{Mover: "triangle", Radius: 100},
			},
		},
		{
			name:  "spinner radius without a list",
			patch: `{"Dance":{"SpinnerRadius":150}}`,
			spinners: []spinner{
				{Mover: "circle", Radius: 150, CenterOffsetX: 10},
				{Mover: "heart", Radius: 150},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateWatcherSettings(t)

			currentConfig = NewConfigFile()
			dance := currentConfig.CursorDance
			dance.Movers = nil
			for _, entry := range initialMovers {
				dance.Movers = append(dance.Movers, &entry)
			}
			dance.Spinners = nil
			for _, entry := range initialSpinners {
				dance.Spinners = append(dance.Spinners, &entry)
			}

			JsonPatch = tc.patch
			ApplyStartupPatch()

			if currentConfig.Dance != nil || CursorDance != dance {
				t.Fatal("startup did not publish the migrated config")
			}
			if tc.movers == nil {
				tc.movers = initialMovers
			}
			if tc.spinners == nil {
				tc.spinners = initialSpinners
			}
			if len(dance.Movers) != len(tc.movers) || len(dance.Spinners) != len(tc.spinners) {
				t.Fatalf("got %d movers and %d spinners, want %d and %d",
					len(dance.Movers), len(dance.Spinners), len(tc.movers), len(tc.spinners))
			}
			for i, want := range tc.movers {
				if got := dance.Movers[i]; got == nil || *got != want {
					t.Errorf("mover %d = %+v, want %+v", i, got, want)
				}
			}
			for i, want := range tc.spinners {
				if got := dance.Spinners[i]; got == nil || *got != want {
					t.Errorf("spinner %d = %+v, want %+v", i, got, want)
				}
			}
		})
	}
}

func TestLoadConfigFullLegacyDanceMigrationCompatibility(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy-dance.json")
	data := `{
		"CursorDance":{"Movers":[{"Mover":"spline","SliderDance":true}],"Spinners":[{"Mover":"circle","Radius":80}]},
		"Dance":{"Movers":["linear"],"Spinners":["heart"],"RandomSliderDance":true,"SpinnerRadius":120}
	}`
	if err := os.WriteFile(path, []byte(data), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, _ := readConfigFromDisk(t, path)
	if cfg.Dance != nil || len(cfg.CursorDance.Movers) != 1 || len(cfg.CursorDance.Spinners) != 1 {
		t.Fatal("full file load did not replace the modern lists")
	}
	if got, want := cfg.CursorDance.Movers[0], (mover{Mover: "linear", RandomSliderDance: true}); got == nil || *got != want {
		t.Errorf("mover = %+v, want %+v", got, want)
	}
	if got, want := cfg.CursorDance.Spinners[0], (spinner{Mover: "heart", Radius: 120}); got == nil || *got != want {
		t.Errorf("spinner = %+v, want %+v", got, want)
	}
}

func TestWatcherNormalizesUTF16ConfigToUTF8(t *testing.T) {
	isolateWatcherSettings(t)

	dir := t.TempDir()
	path := filepath.Join(dir, "default.json")

	// Encode a minimal JSON settings file as UTF-16LE with BOM.
	asciiJSON := `{"Graphics":{"Width":1440}}`
	utf16le := make([]byte, 2+len(asciiJSON)*2)
	utf16le[0], utf16le[1] = 0xFF, 0xFE
	for i := 0; i < len(asciiJSON); i++ {
		utf16le[2+i*2] = asciiJSON[i]
		utf16le[2+i*2+1] = 0
	}
	if err := os.WriteFile(path, utf16le, 0644); err != nil {
		t.Fatal(err)
	}

	var logBuf bytes.Buffer
	origLog := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origLog) })

	w, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })

	configMu.Lock()
	watcher = w
	currentConfig = NewConfigFile()
	configMu.Unlock()

	loaded, ok := loadWatcherConfig(path)
	if !ok {
		t.Fatal("failed to load UTF-16LE settings file")
	}
	applyWatcherReload(w, path, loaded)

	if strings.Contains(logBuf.String(), "file changed on disk during reload") {
		t.Fatalf("UTF-16 reload falsely reported disk change: %s", logBuf.String())
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.HasPrefix(after, []byte{0xFF, 0xFE}) || !json.Valid(after) {
		t.Fatalf("expected UTF-16LE file to be normalized to valid UTF-8 JSON, got %q", after[:min(len(after), 40)])
	}
}

func TestLoadSettingsWarnsInsteadOfPanickingOnSaveFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("read-only directory permissions do not block file creation on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("read-only directory permissions do not block writes as root")
	}

	cfgDir := isolateSettingsDirs(t)
	isolateWatcherSettings(t)
	isolateCredentials(t)

	// Pre-create credentials.json so LoadCredentials does not need to write.
	credData, err := json.MarshalIndent(Credentails, "", "\t")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "credentials.json"), credData, 0644); err != nil {
		t.Fatal(err)
	}

	// Write a non-canonical settings file, then make cfgDir read-only so
	// startup normalization write fails.
	path := filepath.Join(cfgDir, "startup-ro.json")
	if err := os.WriteFile(path, []byte(`{"Graphics":{"Width":1366}}`), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(cfgDir, 0555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(cfgDir, 0755) })

	var logBuf bytes.Buffer
	origLog := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origLog) })

	LoadSettingsNoWatch("startup-ro")

	if Graphics.Width != 1366 {
		t.Fatalf("Graphics.Width = %d, want 1366", Graphics.Width)
	}
	if UsingFallbackConfig() {
		t.Fatal("UsingFallbackConfig() = true for a valid settings file, want false")
	}
	if !strings.Contains(logBuf.String(), "WARNING: failed to save settings") {
		t.Fatalf("expected startup save failure warning, got: %s", logBuf.String())
	}
}

func TestLoadSettingsNewConfigAndSaveStartupSurviveReadOnlyDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("read-only directory permissions do not block file creation on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("read-only directory permissions do not block writes as root")
	}

	cfgDir := isolateSettingsDirs(t)
	isolateWatcherSettings(t)
	isolateCredentials(t)

	// Pre-create credentials.json so LoadCredentials does not need to write.
	credData, err := json.MarshalIndent(Credentails, "", "\t")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "credentials.json"), credData, 0644); err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(cfgDir, 0555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(cfgDir, 0755) })

	var logBuf bytes.Buffer
	origLog := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origLog) })

	if !LoadSettingsNoWatch("startup-new-ro") {
		t.Fatal("LoadSettingsNoWatch() = false for a missing config, want true")
	}

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("SaveStartup panicked: %v", r)
		}
	}()

	SaveStartup()

	if !strings.Contains(logBuf.String(), "WARNING: failed to save settings") {
		t.Fatalf("expected startup save failure warning, got: %s", logBuf.String())
	}
}

func TestLoadSettingsMissingCredentialsInReadOnlyDirWarnsInsteadOfPanicking(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("read-only directory permissions do not block file creation on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("read-only directory permissions do not block writes as root")
	}

	cfgDir := isolateSettingsDirs(t)
	isolateWatcherSettings(t)
	isolateCredentials(t)

	if err := os.Chmod(cfgDir, 0555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(cfgDir, 0755) })

	var logBuf bytes.Buffer
	origLog := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origLog) })

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("LoadSettingsNoWatch panicked with missing credentials in read-only dir: %v", r)
		}
	}()

	if !LoadSettingsNoWatch("startup-missing-creds-ro") {
		t.Fatal("LoadSettingsNoWatch() = false for a missing config, want true")
	}

	out := logBuf.String()
	if !strings.Contains(out, "WARNING: failed to create credentials file") {
		t.Fatalf("expected read-only credentials warning, got: %s", out)
	}
	if !strings.Contains(out, "WARNING: failed to save settings") {
		t.Fatalf("expected startup save failure warning, got: %s", out)
	}
}
