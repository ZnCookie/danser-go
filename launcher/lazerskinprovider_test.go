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

	"github.com/wieku/danser-go/app/lazer"
	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/framework/env"
)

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
	}
	if !slices.Equal(got, want) {
		t.Errorf("buildLazerSkinOptions() =\n%v\nwant\n%v", got, want)
	}

	// Verify parseComboOption preserves pipes and full labels after the first '|'.
	val, label := parseComboOption("lazer:pipe1234|A|B|C (Lazer)")
	if val != "lazer:pipe1234" || label != "A|B|C (Lazer)" {
		t.Errorf("parseComboOption(pipe) = (%q, %q), want (%q, %q)", val, label, "lazer:pipe1234", "A|B|C (Lazer)")
	}
	val, label = parseComboOption("default")
	if val != "default" || label != "default" {
		t.Errorf("parseComboOption(default) = (%q, %q), want (%q, %q)", val, label, "default", "default")
	}

	// Verify sanitizeImGuiLabel removes all '##' sequences including runs.
	for _, tc := range []struct{ in, want string }{
		{"plain", "plain"},
		{"#", "#"},
		{"Foo##Bar", "Foo# #Bar"},
		{"###", "# # #"},
		{"####", "# # # #"},
	} {
		if got := sanitizeImGuiLabel(tc.in); got != tc.want {
			t.Errorf("sanitizeImGuiLabel(%q) = %q, want %q", tc.in, got, tc.want)
		}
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
	}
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
	if opts, ok := provider.options(); ok || opts != nil {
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
	if opts, ok := provider.options(); ok || opts != nil {
		t.Errorf("missing realm = (%v, %v), want (nil, false)", opts, ok)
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
	if opts, ok := provider.options(); ok || opts != nil {
		t.Fatalf("first corrupt realm call = (%v, %v), want (nil, false)", opts, ok)
	}
	if got := countLines(); got != 1 {
		t.Fatalf("log lines after first failure = %d, want 1 (%q)", got, logBuf.String())
	}

	if opts, ok := provider.options(); ok || opts != nil {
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
			if opts, ok := provider.options(); ok || opts != nil {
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
	if opts, ok := provider.options(); ok || opts != nil {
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
	if opts, ok := provider.options(); ok || opts != nil {
		t.Fatalf("after size change = (%v, %v), want (nil, false)", opts, ok)
	}
	if got := countLines(); got != 3 {
		t.Fatalf("log lines after size change = %d, want 3 (%q)", got, logBuf.String())
	}

	// Changing path to empty invalidates cache and logs once without spamming.
	cfg.General.OsuLazerRealmPath = ""
	if opts, ok := provider.options(); ok || opts != nil {
		t.Fatalf("after empty path = (%v, %v), want (nil, false)", opts, ok)
	}
	if opts, ok := provider.options(); ok || opts != nil {
		t.Fatalf("repeated empty path = (%v, %v), want (nil, false)", opts, ok)
	}
	if got := countLines(); got != 4 {
		t.Fatalf("log lines after repeated empty path = %d, want 4 (%q)", got, logBuf.String())
	}
}
