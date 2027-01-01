package launcher

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wieku/danser-go/app/i18n"
	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/framework/platform/gcontext"
)

// isolateProfileFallbackTest points launcherConfig.Profile and gcontext's
// shouldClose flag at test-owned values and restores them afterwards. Config
// persistence is captured in a temporary directory via the injected saveConfig
// closure, so tests never write to a real launcher.json.
func isolateProfileFallbackTest(t *testing.T, selectedProfile string) {
	t.Helper()

	origProfile := launcherConfig.Profile
	profile := selectedProfile
	launcherConfig.Profile = &profile

	origShouldClose := gcontext.ShouldClose()
	gcontext.SetShouldClose(false)

	origLang := i18n.GetConfiguredLanguage()
	i18n.SetLanguage(i18n.LangEn)

	t.Cleanup(func() {
		launcherConfig.Profile = origProfile
		gcontext.SetShouldClose(origShouldClose)
		i18n.SetLanguage(origLang)
	})
}

type profileFallbackHarness struct {
	l           *launcher
	messages    []string
	saveCalls   int
	configPath  string
	initialJSON []byte
}

func newProfileFallbackHarness(t *testing.T, selectedProfile string) *profileFallbackHarness {
	t.Helper()
	isolateProfileFallbackTest(t, selectedProfile)

	tmp := t.TempDir()
	h := &profileFallbackHarness{
		l:          &launcher{bld: &builder{config: selectedProfile}},
		configPath: filepath.Join(tmp, "launcher.json"),
	}

	h.initialJSON = []byte(`{"Profile":` + string(mustJSON(t, selectedProfile)) + `,"sentinel":true}`)
	if err := os.WriteFile(h.configPath, h.initialJSON, 0644); err != nil {
		t.Fatal(err)
	}

	return h
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func (h *profileFallbackHarness) showErr(format string, args ...any) {
	h.messages = append(h.messages, fmt.Sprintf(format, args...))
}

func (h *profileFallbackHarness) saveConfig() {
	h.saveCalls++
	data, err := json.Marshal(launcherConfig)
	if err != nil {
		panic(err)
	}
	if err := os.WriteFile(h.configPath, data, 0644); err != nil {
		panic(err)
	}
}

func (h *profileFallbackHarness) run(selectedProfile string, load func(string) (*settings.Config, error)) (*settings.Config, bool) {
	c, selectedErr, err := loadConfigWithDefaultFallback(selectedProfile, load)
	return h.l.handleProfileLoadResult(selectedProfile, c, selectedErr, err, h.showErr, h.saveConfig)
}

func TestHandleProfileLoadResultSelectedLoadsFine(t *testing.T) {
	h := newProfileFallbackHarness(t, "custom")
	selectedCfg := &settings.Config{}

	calls := []string{}
	cfg, ok := h.run("custom", func(name string) (*settings.Config, error) {
		calls = append(calls, name)
		return selectedCfg, nil
	})

	if !ok || cfg != selectedCfg {
		t.Fatalf("handleProfileLoadResult() = (cfg %v, ok %v), want selected config and continue", cfg, ok)
	}
	if !slices.Equal(calls, []string{"custom"}) {
		t.Fatalf("load calls = %v, want [custom]", calls)
	}
	if len(h.messages) != 0 {
		t.Fatalf("showErr called %d times (%q), want 0", len(h.messages), h.messages)
	}
	if h.saveCalls != 0 {
		t.Fatalf("saveConfig called %d times, want 0", h.saveCalls)
	}
	if h.l.exitCode != 0 {
		t.Fatalf("exitCode = %d, want 0", h.l.exitCode)
	}
	if gcontext.ShouldClose() {
		t.Fatal("ShouldClose is true after a successful profile load")
	}
	if h.l.bld.config != "custom" || *launcherConfig.Profile != "custom" {
		t.Fatalf("profile changed: bld.config=%q launcherConfig.Profile=%q", h.l.bld.config, *launcherConfig.Profile)
	}
}

func TestHandleProfileLoadResultRevertsToDefault(t *testing.T) {
	h := newProfileFallbackHarness(t, "custom")
	defaultCfg := &settings.Config{}
	customErr := errors.New("custom profile is broken")

	calls := []string{}
	cfg, ok := h.run("custom", func(name string) (*settings.Config, error) {
		calls = append(calls, name)
		if name == "custom" {
			return nil, customErr
		}
		return defaultCfg, nil
	})

	if !ok || cfg != defaultCfg {
		t.Fatalf("handleProfileLoadResult() = (cfg %v, ok %v), want default fallback config", cfg, ok)
	}
	if !slices.Equal(calls, []string{"custom", "default"}) {
		t.Fatalf("load calls = %v, want [custom default]", calls)
	}
	if len(h.messages) != 1 {
		t.Fatalf("showErr called %d times (%q), want 1", len(h.messages), h.messages)
	}
	msg := h.messages[0]
	if !strings.Contains(msg, "custom") || !strings.Contains(msg, customErr.Error()) || !strings.Contains(msg, "default") {
		t.Fatalf("revert message %q does not report selected profile and error", msg)
	}
	if h.l.bld.config != "default" {
		t.Fatalf("bld.config = %q, want default", h.l.bld.config)
	}
	if *launcherConfig.Profile != "default" {
		t.Fatalf("launcherConfig.Profile = %q, want default", *launcherConfig.Profile)
	}
	if h.saveCalls != 1 {
		t.Fatalf("saveConfig called %d times, want 1", h.saveCalls)
	}
	saved, err := os.ReadFile(h.configPath)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct{ Profile string }
	if err := json.Unmarshal(saved, &decoded); err != nil || decoded.Profile != "default" {
		t.Fatalf("saved launcher.json = %q (err %v), want Profile default", saved, err)
	}
	if h.l.exitCode != 0 || gcontext.ShouldClose() {
		t.Fatalf("fallback should continue normally, got exitCode=%d shouldClose=%v", h.l.exitCode, gcontext.ShouldClose())
	}
}

func TestHandleProfileLoadResultBothProfilesFail(t *testing.T) {
	h := newProfileFallbackHarness(t, "custom")
	customErr := errors.New("custom json syntax error")
	defaultErr := errors.New("default profile file missing")

	calls := []string{}
	cfg, ok := h.run("custom", func(name string) (*settings.Config, error) {
		calls = append(calls, name)
		if name == "custom" {
			return nil, customErr
		}
		return nil, defaultErr
	})

	if ok || cfg != nil {
		t.Fatalf("handleProfileLoadResult() = (cfg %v, ok %v), want (nil, false)", cfg, ok)
	}
	if !slices.Equal(calls, []string{"custom", "default"}) {
		t.Fatalf("load calls = %v, want [custom default]", calls)
	}
	if h.l.bld.config != "custom" {
		t.Fatalf("bld.config = %q, want original custom", h.l.bld.config)
	}
	if *launcherConfig.Profile != "custom" {
		t.Fatalf("launcherConfig.Profile = %q, want original custom", *launcherConfig.Profile)
	}
	if h.saveCalls != 0 {
		t.Fatalf("saveConfig called %d times, want 0", h.saveCalls)
	}
	onDisk, err := os.ReadFile(h.configPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(onDisk) != string(h.initialJSON) {
		t.Fatalf("launcher.json was modified: got %q, want unchanged %q", onDisk, h.initialJSON)
	}
	if len(h.messages) != 1 {
		t.Fatalf("showErr called %d times (%q), want exactly 1", len(h.messages), h.messages)
	}
	msg := h.messages[0]
	for _, want := range []string{"custom", "default", customErr.Error(), defaultErr.Error()} {
		if !strings.Contains(msg, want) {
			t.Fatalf("combined error message %q does not contain %q", msg, want)
		}
	}
	if strings.Contains(msg, "Reverting") {
		t.Fatalf("error message must not claim a revert happened: %q", msg)
	}
	if h.l.exitCode == 0 {
		t.Fatal("exitCode is 0 after both profiles failed, want non-zero")
	}
	if !gcontext.ShouldClose() {
		t.Fatal("ShouldClose was not set after fatal profile load failure")
	}
}

func TestHandleProfileLoadResultDefaultSelectedAndFails(t *testing.T) {
	h := newProfileFallbackHarness(t, "default")
	defaultErr := errors.New("default json is corrupt")

	calls := []string{}
	cfg, ok := h.run("default", func(name string) (*settings.Config, error) {
		calls = append(calls, name)
		return nil, defaultErr
	})

	if ok || cfg != nil {
		t.Fatalf("handleProfileLoadResult() = (cfg %v, ok %v), want (nil, false)", cfg, ok)
	}
	if !slices.Equal(calls, []string{"default"}) {
		t.Fatalf("load calls = %v, want [default] (no fallback for default)", calls)
	}
	if len(h.messages) != 1 {
		t.Fatalf("showErr called %d times (%q), want exactly 1", len(h.messages), h.messages)
	}
	if !strings.Contains(h.messages[0], "default") || !strings.Contains(h.messages[0], defaultErr.Error()) {
		t.Fatalf("error message %q does not report default and its error", h.messages[0])
	}
	if h.saveCalls != 0 {
		t.Fatalf("saveConfig called %d times, want 0", h.saveCalls)
	}
	onDisk, err := os.ReadFile(h.configPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(onDisk) != string(h.initialJSON) {
		t.Fatalf("launcher.json was modified: got %q, want unchanged %q", onDisk, h.initialJSON)
	}
	if h.l.bld.config != "default" || *launcherConfig.Profile != "default" {
		t.Fatalf("profile changed: bld.config=%q Profile=%q", h.l.bld.config, *launcherConfig.Profile)
	}
	if h.l.exitCode == 0 || !gcontext.ShouldClose() {
		t.Fatalf("expected fatal exit state, got exitCode=%d shouldClose=%v", h.l.exitCode, gcontext.ShouldClose())
	}
}

func TestSaveConfigsOnExitSkipsOnFatalExitCode(t *testing.T) {
	h := newProfileFallbackHarness(t, "default")
	h.l.exitCode = 1

	h.l.saveConfigsOnExit(h.saveConfig)

	if h.saveCalls != 0 {
		t.Fatalf("saveConfig called %d times on fatal exit, want 0", h.saveCalls)
	}
	onDisk, err := os.ReadFile(h.configPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(onDisk) != string(h.initialJSON) {
		t.Fatalf("launcher.json was modified on fatal exit: got %q, want %q", onDisk, h.initialJSON)
	}

	// Normal exit still persists launcher.json.
	h.l.exitCode = 0
	h.l.saveConfigsOnExit(h.saveConfig)
	if h.saveCalls != 1 {
		t.Fatalf("saveConfig called %d times on normal exit, want 1", h.saveCalls)
	}
}

func TestHandleProfileLoadResultBothProfilesFailLocalizedZhCN(t *testing.T) {
	h := newProfileFallbackHarness(t, "custom")
	i18n.SetLanguage(i18n.LangZhCN)

	_, ok := h.run("custom", func(name string) (*settings.Config, error) {
		return nil, errors.New("boom-" + name)
	})
	if ok {
		t.Fatal("expected failure when both profiles fail")
	}
	if len(h.messages) != 1 {
		t.Fatalf("got %d messages, want 1", len(h.messages))
	}
	if strings.Contains(h.messages[0], "fallback") {
		t.Fatalf("Chinese UI message contains unlocalized English: %q", h.messages[0])
	}
	if !strings.Contains(h.messages[0], "回退配置") {
		t.Fatalf("Chinese UI message missing localized fallback text: %q", h.messages[0])
	}
}
