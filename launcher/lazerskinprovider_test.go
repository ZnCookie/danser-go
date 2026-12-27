package launcher

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wieku/danser-go/app/i18n"
	"github.com/wieku/danser-go/app/lazer"
	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/framework/env"
)

func waitForSkinProviderIdle(t *testing.T, p *lazerSkinOptionsProvider) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		p.mu.Lock()
		idle := !p.statInFlight
		p.mu.Unlock()
		if idle {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("timed out waiting for async lazer skin provider refresh")
}

func TestBuildLazerSkinOptions(t *testing.T) {
	isolateLauncherConfig(t)

	file := lazer.FileRef{Filename: "skin.ini", Exists: true}
	skins := []lazer.Skin{
		{ID: "bbb222", Name: "Zebra Legacy", Kind: lazer.SkinLegacy, FileCount: 1, Files: []lazer.FileRef{file}},
		{ID: "aaa111", Name: "Alpha Legacy", Kind: lazer.SkinLegacy, FileCount: 1, Files: []lazer.FileRef{file}},
		{ID: "prot333", Name: "Protected", Kind: lazer.SkinLegacy, Protected: true, FileCount: 1, Files: []lazer.FileRef{file}},
		{ID: "part444", Name: "Retro", Kind: lazer.SkinLegacyPartial, FileCount: 1, Files: []lazer.FileRef{file}},
		{ID: "arg555", Name: "Argon", Kind: lazer.SkinOther, FileCount: 1, Files: []lazer.FileRef{file}},
		{ID: "empty666", Name: "Builtin", Kind: lazer.SkinLegacy, FileCount: 0},
		{ID: "../evil", Name: "Unsafe", Kind: lazer.SkinLegacy, FileCount: 1, Files: []lazer.FileRef{file}},
		{ID: "noname777", Name: "", Kind: lazer.SkinLegacy, FileCount: 1, Files: []lazer.FileRef{file}},
	}

	got := buildLazerSkinOptions(skins)
	want := []string{
		"default",
		"lazer:aaa111|Alpha Legacy (Lazer)",
		"lazer:noname777|noname777 (Lazer)",
		"lazer:bbb222|Zebra Legacy (Lazer)",
	}
	if !slices.Equal(got, want) {
		t.Errorf("buildLazerSkinOptions() = %v, want %v", got, want)
	}
}

func TestBuildLazerSkinOptionsDuplicatesAndSpecialChars(t *testing.T) {
	isolateLauncherConfig(t)

	file := lazer.FileRef{Filename: "skin.ini", Exists: true}
	skins := []lazer.Skin{
		{ID: "1234abcd-0000-0000", Name: "Dup Skin", Kind: lazer.SkinLegacy, FileCount: 1, Files: []lazer.FileRef{file}},
		{ID: "5678ef90-0000-0000", Name: "dup skin", Kind: lazer.SkinLegacy, FileCount: 1, Files: []lazer.FileRef{file}},
		{ID: "samepref-1111", Name: "Prefix", Kind: lazer.SkinLegacy, FileCount: 1, Files: []lazer.FileRef{file}},
		{ID: "samepref-2222", Name: "Prefix", Kind: lazer.SkinLegacy, FileCount: 1, Files: []lazer.FileRef{file}},
		{ID: "pipe1234", Name: "A|B|C", Kind: lazer.SkinLegacy, FileCount: 1, Files: []lazer.FileRef{file}},
		{ID: "hash1234", Name: "Foo##Bar###Baz", Kind: lazer.SkinLegacy, FileCount: 1, Files: []lazer.FileRef{file}},
		{ID: "trail1234", Name: "Skin#", Kind: lazer.SkinLegacy, FileCount: 1, Files: []lazer.FileRef{file}},
	}

	got := buildLazerSkinOptions(skins)
	want := []string{
		"default",
		"lazer:pipe1234|A|B|C (Lazer)",
		"lazer:1234abcd-0000-0000|Dup Skin (Lazer, 1234abcd)",
		"lazer:5678ef90-0000-0000|dup skin (Lazer, 5678ef90)",
		"lazer:hash1234|Foo# #Bar# # #Baz (Lazer)",
		"lazer:samepref-1111|Prefix (Lazer, samepref-1111)",
		"lazer:samepref-2222|Prefix (Lazer, samepref-2222)",
		"lazer:trail1234|Skin# (Lazer)",
	}
	if !slices.Equal(got, want) {
		t.Errorf("buildLazerSkinOptions() =\n%v\nwant\n%v", got, want)
	}

	// Verify splitComboOption preserves pipes and full labels after the first '|'.
	val, label := splitComboOption("lazer:pipe1234|A|B|C (Lazer)")
	if val != "lazer:pipe1234" || label != "A|B|C (Lazer)" {
		t.Errorf("splitComboOption(pipe) = (%q, %q), want (%q, %q)", val, label, "lazer:pipe1234", "A|B|C (Lazer)")
	}
	val, label = splitComboOption("default")
	if val != "default" || label != "default" {
		t.Errorf("splitComboOption(default) = (%q, %q), want (%q, %q)", val, label, "default", "default")
	}

	// Verify sanitizeImGuiLabel strips NUL bytes, removes all '##' sequences, and guards trailing '#'.
	for _, tc := range []struct{ in, want string }{
		{"plain", "plain"},
		{"a\x00b", "ab"},
		{"\x00##test\x00", "# #test"},
		{"#", "# "},
		{"Skin#", "Skin# "},
		{"User##1", "User# #1"},
		{"##test", "# #test"},
		{"A###B", "A# # #B"},
		{"Foo##Bar", "Foo# #Bar"},
		{"###", "# # # "},
		{"####", "# # # # "},
	} {
		if got := sanitizeImGuiLabel(tc.in); got != tc.want {
			t.Errorf("sanitizeImGuiLabel(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// Verify skins with FileCount > 0 and nil Files (as returned by SkinsWithOptions(false, false, false)) are kept.
	unstat := []lazer.Skin{
		{ID: "fast111", Name: "Fast Legacy", Kind: lazer.SkinLegacy, FileCount: 3},
		{ID: "empty222", Name: "Empty", Kind: lazer.SkinLegacy, FileCount: 0},
	}
	gotFast := buildLazerSkinOptions(unstat)
	wantFast := []string{"default", "lazer:fast111|Fast Legacy (Lazer)"}
	if !slices.Equal(gotFast, wantFast) {
		t.Errorf("buildLazerSkinOptions(unstat) = %v, want %v", gotFast, wantFast)
	}
}

func TestSkinOptionsProviderToggleAndCache(t *testing.T) {
	isolateLauncherConfig(t)

	env.Init("danser")
	skinsDir := t.TempDir()
	origSkinsDir := settings.General.OsuSkinsDir
	origOverride := settings.SkinOptionsOverride
	t.Cleanup(func() {
		settings.General.OsuSkinsDir = origSkinsDir
		settings.General.ResetDirCaches()
		settings.SkinOptionsOverride = origOverride
	})
	settings.General.OsuSkinsDir = skinsDir
	settings.General.ResetDirCaches()

	cfg := settings.NewConfigFile()
	provider := &lazerSkinOptionsProvider{getConfig: func() *settings.Config { return cfg }}
	settings.SkinOptionsOverride = provider.options

	stable := settings.DefaultsFactory.SkinOptions()
	if !slices.Equal(stable, []string{"default"}) {
		t.Fatalf("stable options = %v, want [default]", stable)
	}

	// Disabled: stable list even when realm path is set.
	cfg.General.OsuLazerRealmPath = filepath.Join(t.TempDir(), "client.realm")
	if got := settings.DefaultsFactory.SkinOptions(); !slices.Equal(got, stable) {
		t.Errorf("disabled UseLazerSkins = %v, want stable %v", got, stable)
	}

	// Enabled but no configured realm path: stable fallback.
	cfg.Skin.UseLazerSkins = true
	cfg.General.OsuLazerRealmPath = ""
	if got := settings.DefaultsFactory.SkinOptions(); !slices.Equal(got, stable) {
		t.Errorf("empty realm path = %v, want stable %v", got, stable)
	}

	// Enabled with a cached provider hit (realm path + mtime match): Lazer options.
	realmPath := filepath.Join(t.TempDir(), "client.realm")
	if err := os.WriteFile(realmPath, []byte("placeholder"), 0600); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(realmPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.General.OsuLazerRealmPath = realmPath
	wantLazer := []string{"default", "lazer:abc123|My Legacy Skin (Lazer)"}
	provider.key = lazerSkinCacheKey{
		realmPath: realmPath,
		exists:    true,
		modTime:   st.ModTime(),
		size:      st.Size(),
		lang:      i18n.GetLanguage(),
	}
	provider.lastRealmPath = realmPath
	provider.lastStatCheck = time.Now()
	provider.hasStat = true
	provider.lastStatKey = provider.key
	provider.hasCache = true
	provider.cachedOptions = wantLazer
	provider.valid = true

	got := settings.DefaultsFactory.SkinOptions()
	if !slices.Equal(got, wantLazer) {
		t.Errorf("enabled UseLazerSkins = %v, want %v", got, wantLazer)
	}

	// Toggling off immediately restores stable options.
	cfg.Skin.UseLazerSkins = false
	if got := settings.DefaultsFactory.SkinOptions(); !slices.Equal(got, stable) {
		t.Errorf("toggled off = %v, want stable %v", got, stable)
	}

	// Changing mtime invalidates the provider cache (invalid realm -> stable fallback).
	cfg.Skin.UseLazerSkins = true
	future := st.ModTime().Add(time.Minute)
	if err := os.Chtimes(realmPath, future, future); err != nil {
		t.Fatal(err)
	}
	if opts, ok := provider.refreshSync(realmPath); ok || opts != nil {
		t.Errorf("expected cache invalidation fallback, got (%v, %v)", opts, ok)
	}
}

func TestSkinOptionsProviderNilAndInvalidReflections(t *testing.T) {
	isolateLauncherConfig(t)

	var nilProvider *lazerSkinOptionsProvider
	if opts, ok := nilProvider.options(); ok || opts != nil {
		t.Errorf("nil provider = (%v, %v), want (nil, false)", opts, ok)
	}

	cfg := settings.NewConfigFile()
	provider := &lazerSkinOptionsProvider{getConfig: func() *settings.Config { return cfg }}
	cfg.General.OsuLazerRealmPath = filepath.Join(t.TempDir(), "client.realm")
	cfg.Skin.UseLazerSkins = true
	// First call dispatches async stat without blocking the main thread.
	if opts, ok := provider.options(); !ok || !slices.Equal(opts, []string{"default"}) {
		t.Errorf("initial missing realm async options = (%v, %v), want ([default], true)", opts, ok)
	}
	waitForSkinProviderIdle(t, provider)
	if opts, ok := provider.options(); ok || opts != nil {
		t.Errorf("missing realm after async stat = (%v, %v), want (nil, false)", opts, ok)
	}

	// Verify the settings struct still exposes the combo tags used by the editor.
	f, ok := reflect.TypeOf(*cfg.Skin).FieldByName("UseLazerSkins")
	if !ok || f.Tag.Get("label") != "Show Lazer skins" || f.Tag.Get("tooltip") == "" {
		t.Errorf("UseLazerSkins tags = %+v", f.Tag)
	}
	if !strings.Contains(f.Tag.Get("tooltip"), "osu!lazer") {
		t.Errorf("UseLazerSkins tooltip = %q", f.Tag.Get("tooltip"))
	}
}

func TestSkinOptionsProviderErrorCachingAndInvalidation(t *testing.T) {
	isolateLauncherConfig(t)

	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "files"), 0755); err != nil {
		t.Fatal(err)
	}
	realmPath := filepath.Join(dir, "client.realm")
	if err := os.WriteFile(realmPath, []byte("corrupt realm"), 0600); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(realmPath)
	if err != nil {
		t.Fatal(err)
	}

	cfg := settings.NewConfigFile()
	cfg.Skin.UseLazerSkins = true
	cfg.General.OsuLazerRealmPath = realmPath
	provider := &lazerSkinOptionsProvider{getConfig: func() *settings.Config { return cfg }}

	countLines := func() int {
		s := strings.TrimSpace(logBuf.String())
		if s == "" {
			return 0
		}
		return strings.Count(s, "\n") + 1
	}

	// First failed open logs once; repeated calls with unchanged mtime/size do not retry or spam logs.
	if opts, ok := provider.refreshSync(realmPath); ok || opts != nil {
		t.Fatalf("first corrupt realm call = (%v, %v), want (nil, false)", opts, ok)
	}
	if got := countLines(); got != 1 {
		t.Fatalf("log lines after first failure = %d, want 1 (%q)", got, logBuf.String())
	}

	if opts, ok := provider.refreshSync(realmPath); ok || opts != nil {
		t.Fatalf("cached failure call = (%v, %v), want (nil, false)", opts, ok)
	}
	if got := countLines(); got != 1 {
		t.Fatalf("log lines after cached failure = %d, want 1 (%q)", got, logBuf.String())
	}

	// Concurrent calls under -race must stay safe and hit the cached failure.
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if opts, ok := provider.refreshSync(realmPath); ok || opts != nil {
				t.Errorf("concurrent cached failure = (%v, %v), want (nil, false)", opts, ok)
			}
		}()
	}
	wg.Wait()
	if got := countLines(); got != 1 {
		t.Fatalf("log lines after concurrent cached calls = %d, want 1 (%q)", got, logBuf.String())
	}

	// Changing mtime invalidates cache and logs once for the new key.
	future := st.ModTime().Add(time.Minute)
	if err := os.Chtimes(realmPath, future, future); err != nil {
		t.Fatal(err)
	}
	if opts, ok := provider.refreshSync(realmPath); ok || opts != nil {
		t.Fatalf("after mtime change = (%v, %v), want (nil, false)", opts, ok)
	}
	if got := countLines(); got != 2 {
		t.Fatalf("log lines after mtime change = %d, want 2 (%q)", got, logBuf.String())
	}

	// Changing size while preserving mtime also invalidates cache.
	if err := os.WriteFile(realmPath, []byte("corrupt realm with different size"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(realmPath, future, future); err != nil {
		t.Fatal(err)
	}
	if opts, ok := provider.refreshSync(realmPath); ok || opts != nil {
		t.Fatalf("after size change = (%v, %v), want (nil, false)", opts, ok)
	}
	if got := countLines(); got != 3 {
		t.Fatalf("log lines after size change = %d, want 3 (%q)", got, logBuf.String())
	}

	// Changing path to empty invalidates cache and logs once without spamming.
	cfg.General.OsuLazerRealmPath = ""
	if opts, ok := provider.refreshSync(""); ok || opts != nil {
		t.Fatalf("after empty path = (%v, %v), want (nil, false)", opts, ok)
	}
	if opts, ok := provider.refreshSync(""); ok || opts != nil {
		t.Fatalf("repeated empty path = (%v, %v), want (nil, false)", opts, ok)
	}
	if got := countLines(); got != 4 {
		t.Fatalf("log lines after repeated empty path = %d, want 4 (%q)", got, logBuf.String())
	}
}

func TestSkinOptionsProviderAsyncAndStatThrottle(t *testing.T) {
	isolateLauncherConfig(t)

	realmPath := filepath.Join(t.TempDir(), "client.realm")
	if err := os.WriteFile(realmPath, []byte("placeholder"), 0600); err != nil {
		t.Fatal(err)
	}
	baseTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(realmPath, baseTime, baseTime); err != nil {
		t.Fatal(err)
	}

	var (
		clockMu sync.Mutex
		now     = baseTime
	)
	started := make(chan struct{}, 4)
	release := make(chan struct{})
	var (
		loadMu    sync.Mutex
		loadCalls int
		skinsResp = []lazer.Skin{
			{ID: "skin-1", Name: "First Skin", Kind: lazer.SkinLegacy, FileCount: 2},
		}
	)

	cfg := settings.NewConfigFile()
	cfg.Skin.UseLazerSkins = true
	cfg.General.OsuLazerRealmPath = realmPath
	provider := &lazerSkinOptionsProvider{
		getConfig: func() *settings.Config { return cfg },
		now: func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		},
		loadSkins: func(path string) ([]lazer.Skin, error) {
			loadMu.Lock()
			loadCalls++
			resp := skinsResp
			loadMu.Unlock()
			started <- struct{}{}
			<-release
			return resp, nil
		},
	}

	// Cache miss returns ["default"] immediately without blocking while async refresh runs.
	opts, ok := provider.options()
	if !ok || !slices.Equal(opts, []string{"default"}) {
		t.Fatalf("initial async options = (%v, %v), want ([default], true)", opts, ok)
	}
	<-started

	// Repeated calls while loading do not spawn duplicate refreshes.
	if opts2, ok2 := provider.options(); !ok2 || !slices.Equal(opts2, []string{"default"}) {
		t.Fatalf("in-flight async options = (%v, %v), want ([default], true)", opts2, ok2)
	}
	close(release)

	// Wait until background refresh populates the cache.
	deadline := time.Now().Add(2 * time.Second)
	wantFirst := []string{"default", "lazer:skin-1|First Skin (Lazer)"}
	for time.Now().Before(deadline) {
		got, gotOK := provider.options()
		if gotOK && slices.Equal(got, wantFirst) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got, gotOK := provider.options(); !gotOK || !slices.Equal(got, wantFirst) {
		t.Fatalf("loaded async options = (%v, %v), want (%v, true)", got, gotOK, wantFirst)
	}

	// Mutating mtime within the 1s stat throttle window keeps serving cached options without re-statting.
	newTime := baseTime.Add(time.Minute)
	if err := os.Chtimes(realmPath, newTime, newTime); err != nil {
		t.Fatal(err)
	}
	loadMu.Lock()
	skinsResp = []lazer.Skin{
		{ID: "skin-2", Name: "Second Skin", Kind: lazer.SkinLegacy, FileCount: 1},
	}
	loadMu.Unlock()

	if got, gotOK := provider.options(); !gotOK || !slices.Equal(got, wantFirst) {
		t.Fatalf("throttled options = (%v, %v), want cached %v", got, gotOK, wantFirst)
	}
	loadMu.Lock()
	if loadCalls != 1 {
		t.Errorf("loadCalls within throttle window = %d, want 1", loadCalls)
	}
	loadMu.Unlock()

	// Advancing past the throttle detects the mtime change, keeps returning previous valid options while refreshing, then swaps in new options.
	clockMu.Lock()
	now = baseTime.Add(2 * time.Second)
	clockMu.Unlock()

	if got, gotOK := provider.options(); !gotOK || !slices.Equal(got, wantFirst) {
		t.Fatalf("stale-while-revalidate options = (%v, %v), want previous %v", got, gotOK, wantFirst)
	}
	<-started

	wantSecond := []string{"default", "lazer:skin-2|Second Skin (Lazer)"}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		got, gotOK := provider.options()
		if gotOK && slices.Equal(got, wantSecond) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got, gotOK := provider.options(); !gotOK || !slices.Equal(got, wantSecond) {
		t.Fatalf("reloaded async options = (%v, %v), want (%v, true)", got, gotOK, wantSecond)
	}
}

func TestBuildLazerSkinOptionsStripsNULAndCancelsInFlightOnCacheHit(t *testing.T) {
	isolateLauncherConfig(t)

	skins := []lazer.Skin{
		{ID: "nul-1", Name: "\x00", Kind: lazer.SkinLegacy, FileCount: 1},
		{ID: "nul-2", Name: "Skin\x00A", Kind: lazer.SkinLegacy, FileCount: 1},
		{ID: "nul-3", Name: "Skin\x00B", Kind: lazer.SkinLegacy, FileCount: 1},
	}
	got := buildLazerSkinOptions(skins)
	want := []string{
		"default",
		"lazer:nul-1|nul-1 (Lazer)",
		"lazer:nul-2|SkinA (Lazer)",
		"lazer:nul-3|SkinB (Lazer)",
	}
	if !slices.Equal(got, want) {
		t.Errorf("buildLazerSkinOptions(NUL) = %v, want %v", got, want)
	}

	dir := t.TempDir()
	realmA := filepath.Join(dir, "a.realm")
	realmB := filepath.Join(dir, "b.realm")
	for _, p := range []string{realmA, realmB} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := settings.NewConfigFile()
	cfg.Skin.UseLazerSkins = true
	cfg.General.OsuLazerRealmPath = realmA

	releaseB := make(chan struct{})
	startedB := make(chan struct{}, 1)
	p := &lazerSkinOptionsProvider{
		getConfig: func() *settings.Config { return cfg },
		loadSkins: func(path string) ([]lazer.Skin, error) {
			if path == realmA {
				return []lazer.Skin{{ID: "skin-a", Name: "A", Kind: lazer.SkinLegacy, FileCount: 1}}, nil
			}
			startedB <- struct{}{}
			<-releaseB
			return []lazer.Skin{{ID: "skin-b", Name: "B", Kind: lazer.SkinLegacy, FileCount: 1}}, nil
		},
	}
	wantA := []string{"default", "lazer:skin-a|A (Lazer)"}
	if opts, ok := p.refreshSync(realmA); !ok || !slices.Equal(opts, wantA) {
		t.Fatalf("refreshSync(realmA) = (%v, %v), want %v", opts, ok, wantA)
	}

	cfg.General.OsuLazerRealmPath = realmB
	p.options()
	<-startedB

	// Reverting to cached realmA cancels the stale in-flight load for realmB.
	cfg.General.OsuLazerRealmPath = realmA
	if opts, ok := p.options(); !ok || !slices.Equal(opts, wantA) {
		t.Fatalf("revert options() = (%v, %v), want %v", opts, ok, wantA)
	}
	close(releaseB)
	time.Sleep(20 * time.Millisecond)

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.key.realmPath != realmA || !slices.Equal(p.cachedOptions, wantA) {
		t.Fatalf("stale realmB load overwrote cached realmA: key=%q opts=%v", p.key.realmPath, p.cachedOptions)
	}
}

func TestSkinOptionsProviderErrorRetryTTLAndDirectoryReject(t *testing.T) {
	isolateLauncherConfig(t)

	dir := t.TempDir()
	realmPath := filepath.Join(dir, "client.realm")
	if err := os.WriteFile(realmPath, []byte("placeholder"), 0o600); err != nil {
		t.Fatal(err)
	}

	var (
		clockMu sync.Mutex
		now     = time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
		calls   int
		fail    = true
	)
	cfg := settings.NewConfigFile()
	cfg.Skin.UseLazerSkins = true
	cfg.General.OsuLazerRealmPath = dir // directory prefix while typing
	p := &lazerSkinOptionsProvider{
		getConfig: func() *settings.Config { return cfg },
		now: func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		},
		loadSkins: func(path string) ([]lazer.Skin, error) {
			clockMu.Lock()
			defer clockMu.Unlock()
			calls++
			if fail {
				return nil, os.ErrPermission
			}
			return []lazer.Skin{{ID: "recovered1", Name: "Recovered", Kind: lazer.SkinLegacy, FileCount: 1}}, nil
		},
	}

	// Directory paths must be rejected by stat without invoking loadSkins.
	if opts, ok := p.options(); !ok || !slices.Equal(opts, []string{"default"}) {
		t.Fatalf("initial directory path options() = (%v, %v), want ([default], true)", opts, ok)
	}
	waitForSkinProviderIdle(t, p)
	if opts, ok := p.options(); ok || opts != nil {
		t.Fatalf("directory path options() after async stat = (%v, %v), want (nil, false)", opts, ok)
	}
	clockMu.Lock()
	if calls != 0 {
		t.Fatalf("loadSkins called %d times for directory path, want 0", calls)
	}
	clockMu.Unlock()

	// Switch to regular file: first refresh fails transiently and is cached briefly.
	cfg.General.OsuLazerRealmPath = realmPath
	if opts, ok := p.refreshSync(realmPath); ok || opts != nil {
		t.Fatalf("initial failing refreshSync = (%v, %v), want (nil, false)", opts, ok)
	}
	clockMu.Lock()
	if calls != 1 {
		t.Fatalf("loadSkins calls = %d, want 1", calls)
	}
	clockMu.Unlock()

	// Within TTL, cached error is reused without retrying.
	clockMu.Lock()
	fail = false
	now = now.Add(2 * time.Second)
	clockMu.Unlock()
	if opts, ok := p.refreshSync(realmPath); ok || opts != nil {
		t.Fatalf("within-TTL refreshSync = (%v, %v), want (nil, false)", opts, ok)
	}
	clockMu.Lock()
	if calls != 1 {
		t.Fatalf("loadSkins calls within TTL = %d, want 1", calls)
	}
	clockMu.Unlock()

	// After skinErrorRetryTTL, the same unchanged realm file is retried and recovers.
	clockMu.Lock()
	now = now.Add(skinErrorRetryTTL)
	clockMu.Unlock()
	want := []string{"default", "lazer:recovered1|Recovered (Lazer)"}
	if opts, ok := p.refreshSync(realmPath); !ok || !slices.Equal(opts, want) {
		t.Fatalf("post-TTL refreshSync = (%v, %v), want (%v, true)", opts, ok, want)
	}
	clockMu.Lock()
	if calls != 2 {
		t.Fatalf("loadSkins calls after TTL = %d, want 2", calls)
	}
	clockMu.Unlock()

	if got := sanitizeImGuiID("a###b\x00c"); got != "a___bc" {
		t.Errorf("sanitizeImGuiID = %q, want %q", got, "a___bc")
	}
}

func TestLazerSkinFormatFallbackSkinLabel(t *testing.T) {
	isolateLauncherConfig(t)
	origActive := activeLazerSkinProvider.Load()
	t.Cleanup(func() { activeLazerSkinProvider.Store(origActive) })

	dir := t.TempDir()
	realmPath := filepath.Join(dir, "client.realm")
	if err := os.WriteFile(realmPath, []byte("realm"), 0o600); err != nil {
		t.Fatal(err)
	}

	id := "0123456789abcdef0123456789abcdef"
	otherID := "fedcba9876543210fedcba9876543210"
	cfg := settings.NewConfigFile()
	cfg.Skin.UseLazerSkins = true
	cfg.General.OsuLazerRealmPath = realmPath
	p := &lazerSkinOptionsProvider{
		getConfig: func() *settings.Config { return cfg },
		loadSkins: func(string) ([]lazer.Skin, error) {
			return []lazer.Skin{{ID: id, Name: "My Lazer Skin", Kind: lazer.SkinLegacy, FileCount: 1}}, nil
		},
	}
	if _, ok := p.refreshSync(realmPath); !ok {
		t.Fatal("refreshSync should succeed with stubbed skins")
	}

	for _, tc := range []struct {
		name     string
		val      string
		useLazer bool
		want     string
	}{
		{"hidden known", "lazer:" + id, false, "My Lazer Skin (Lazer, hidden)"},
		{"unavailable known", "lazer:" + id, true, "My Lazer Skin (Lazer, unavailable)"},
		{"hidden unknown short id", "lazer:" + otherID, false, "fedcba98 (Lazer, hidden)"},
		{"unavailable unknown short id", "lazer:" + otherID, true, "fedcba98 (Lazer, unavailable)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := p.formatFallbackSkinLabel(tc.val, tc.useLazer); got != tc.want {
				t.Errorf("p.formatFallbackSkinLabel(%q, %v) = %q, want %q", tc.val, tc.useLazer, got, tc.want)
			}
			if got := formatFallbackSkinLabel(tc.val, tc.useLazer); got != tc.want {
				t.Errorf("formatFallbackSkinLabel(%q, %v) = %q, want %q", tc.val, tc.useLazer, got, tc.want)
			}
		})
	}

	// Package-level fallback still works with no active provider (ID prefix only).
	activeLazerSkinProvider.Store(nil)
	if got := formatFallbackSkinLabel("lazer:"+otherID, false); got != "fedcba98 (Lazer, hidden)" {
		t.Errorf("nil-provider fallback = %q", got)
	}
}

func TestSkinOptionsProviderLanguageSwitchReloadsLabels(t *testing.T) {
	isolateLauncherConfig(t)

	realmPath := filepath.Join(t.TempDir(), "client.realm")
	if err := os.WriteFile(realmPath, []byte("realm"), 0o600); err != nil {
		t.Fatal(err)
	}

	var (
		mu    sync.Mutex
		calls int
	)
	cfg := settings.NewConfigFile()
	cfg.Skin.UseLazerSkins = true
	cfg.General.OsuLazerRealmPath = realmPath
	p := &lazerSkinOptionsProvider{
		getConfig: func() *settings.Config { return cfg },
		loadSkins: func(string) ([]lazer.Skin, error) {
			mu.Lock()
			calls++
			mu.Unlock()
			return []lazer.Skin{
				{ID: "dup11111", Name: "Same", Kind: lazer.SkinLegacy, FileCount: 1},
				{ID: "dup22222", Name: "same", Kind: lazer.SkinLegacy, FileCount: 1},
			}, nil
		},
	}

	if _, ok := p.options(); !ok {
		t.Fatal("initial options() should return ok")
	}
	waitForSkinProviderIdle(t, p)
	wantEn := []string{
		"default",
		"lazer:dup11111|Same (Lazer, dup11111)",
		"lazer:dup22222|same (Lazer, dup22222)",
	}
	if got, ok := p.options(); !ok || !slices.Equal(got, wantEn) {
		t.Fatalf("en options = (%v, %v), want %v", got, ok, wantEn)
	}

	i18n.SetLanguage(i18n.LangZhCN)
	p.options()
	waitForSkinProviderIdle(t, p)

	p.mu.Lock()
	gotLang := p.key.lang
	gotOpts := slices.Clone(p.cachedOptions)
	p.mu.Unlock()
	if gotLang != i18n.LangZhCN {
		t.Errorf("cache key lang after switch = %q, want %q", gotLang, i18n.LangZhCN)
	}
	mu.Lock()
	gotCalls := calls
	mu.Unlock()
	if gotCalls != 2 {
		t.Errorf("loadSkins calls after language switch = %d, want 2", gotCalls)
	}
	wantZh := []string{
		"default",
		"lazer:dup11111|Same (Lazer 皮肤, dup11111)",
		"lazer:dup22222|same (Lazer 皮肤, dup22222)",
	}
	if got, ok := p.options(); !ok || !slices.Equal(got, gotOpts) || !slices.Equal(got, wantZh) {
		t.Errorf("zh-CN options = (%v, %v), want %v", got, ok, wantZh)
	}
}

func TestSkinOptionsProviderAsyncStatOffMainThread(t *testing.T) {
	isolateLauncherConfig(t)

	realmPath := filepath.Join(t.TempDir(), "client.realm")
	if err := os.WriteFile(realmPath, []byte("realm"), 0o600); err != nil {
		t.Fatal(err)
	}

	release := make(chan struct{})
	entered := make(chan struct{})
	cfg := settings.NewConfigFile()
	cfg.Skin.UseLazerSkins = true
	cfg.General.OsuLazerRealmPath = realmPath
	var p *lazerSkinOptionsProvider
	p = &lazerSkinOptionsProvider{
		getConfig: func() *settings.Config { return cfg },
		loadSkins: func(string) ([]lazer.Skin, error) {
			if !p.mu.TryLock() {
				t.Error("fetchSkins called while provider mutex is held")
			} else {
				p.mu.Unlock()
			}
			close(entered)
			<-release
			return []lazer.Skin{{ID: "async1", Name: "Async Skin", Kind: lazer.SkinLegacy, FileCount: 1}}, nil
		},
	}

	start := time.Now()
	opts, ok := p.options()
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Errorf("options() blocked for %v", elapsed)
	}
	if !ok || !slices.Equal(opts, []string{"default"}) {
		t.Fatalf("non-blocking options() = (%v, %v), want ([default], true)", opts, ok)
	}

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("background loadSkins was not entered")
	}
	// Main-thread calls keep returning immediately while background fetch blocks.
	if got, gotOK := p.options(); !gotOK || !slices.Equal(got, []string{"default"}) {
		t.Errorf("in-flight options() = (%v, %v), want ([default], true)", got, gotOK)
	}
	close(release)
	waitForSkinProviderIdle(t, p)

	want := []string{"default", "lazer:async1|Async Skin (Lazer)"}
	if got, gotOK := p.options(); !gotOK || !slices.Equal(got, want) {
		t.Errorf("post-fetch options() = (%v, %v), want %v", got, gotOK, want)
	}
}
