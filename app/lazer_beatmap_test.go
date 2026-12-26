package app

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wieku/danser-go/app/i18n"
	"github.com/wieku/danser-go/app/lazer"
	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/app/skin"
	"github.com/wieku/danser-go/framework/env"
)

func TestLazerRealmFlagRegistered(t *testing.T) {
	fs := flag.NewFlagSet("danser", flag.ContinueOnError)
	var precise bool
	f := registerFlags(fs, "auto", &precise)

	if f.lazerRealm == nil {
		t.Fatal("registerFlags did not register -lazerRealm")
	}
	if fl := fs.Lookup("lazerRealm"); fl == nil || fl.DefValue != "" {
		t.Fatalf("lazerRealm flag = %v, want empty default", fl)
	}
	if _, ok := valueTakingFlags["lazerRealm"]; !ok {
		t.Fatal("lazerRealm missing from valueTakingFlags")
	}
}

func TestLoadLazerBeatmapErrors(t *testing.T) {
	env.Init("danser")

	origLang := i18n.GetConfiguredLanguage()
	i18n.SetLanguage(i18n.LangEn)
	t.Cleanup(func() { i18n.SetLanguage(origLang) })

	t.Run("empty realm path", func(t *testing.T) {
		if _, err := loadLazerBeatmap("", "abc", -1); err == nil || !strings.Contains(err.Error(), "empty") {
			t.Errorf("expected empty realm path error, got %v", err)
		}
	})

	t.Run("whitespace realm path", func(t *testing.T) {
		if _, err := loadLazerBeatmap("  ", "abc", -1); err == nil {
			t.Error("expected error for whitespace realm path")
		}
	})

	t.Run("zero id and whitespace md5 fail fast", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "client.realm")
		if _, err := loadLazerBeatmap(missing, "   ", 0); err == nil || !strings.Contains(err.Error(), "Specify -md5 or -id") {
			t.Errorf("expected missing selector error for id=0 and blank md5, got %v", err)
		}
	})

	t.Run("missing realm file", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "client.realm")
		if _, err := loadLazerBeatmap(missing, "abc", -1); err == nil {
			t.Error("expected error for missing realm file")
		}
	})

	t.Run("whitespace padded realm path is trimmed", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "files"), 0o755); err != nil {
			t.Fatal(err)
		}
		realm := filepath.Join(dir, "client.realm")
		if err := writeTestFile(realm, []byte("not a realm file")); err != nil {
			t.Fatal(err)
		}
		_, err := loadLazerBeatmap("  "+realm+" \t", "abc", -1)
		if err == nil {
			t.Fatal("expected error for invalid realm file")
		}
		if strings.Contains(err.Error(), "empty") {
			t.Errorf("unexpected empty path error: %v", err)
		}
		if !strings.Contains(err.Error(), realm) {
			t.Errorf("expected trimmed path error referencing %q, got %v", realm, err)
		}
	})

	t.Run("invalid realm file", func(t *testing.T) {
		dir := t.TempDir()
		realm := filepath.Join(dir, "client.realm")
		if err := writeTestFile(realm, []byte("not a realm file")); err != nil {
			t.Fatal(err)
		}
		if err := writeTestFile(filepath.Join(dir, "files", "a", "ab", strings.Repeat("ab", 32)), []byte("x")); err != nil {
			t.Fatal(err)
		}
		if _, err := loadLazerBeatmap(realm, "abc", -1); err == nil {
			t.Error("expected error for invalid realm file")
		}
	})
}

func TestLazerCacheRoot(t *testing.T) {
	env.Init("danser")
	cleanupLazerSession()
	if got, want := lazerCacheRoot(), filepath.Join(env.DataDir(), "lazer-cache"); got != want {
		t.Errorf("lazerCacheRoot() = %q, want %q", got, want)
	}
}

func TestLazerSessionEnvAndCleanup(t *testing.T) {
	env.Init("danser")
	t.Cleanup(cleanupLazerSession)

	t.Run("default lazy session", func(t *testing.T) {
		cleanupLazerSession()
		t.Setenv(lazer.EnvSessionCacheDir, "")

		s := initLazerSession()
		if !strings.HasPrefix(filepath.Base(s.Root()), "session-") {
			t.Fatalf("unexpected session root %q", s.Root())
		}
		if got := lazerCacheRoot(); got != s.Root() {
			t.Fatalf("lazerCacheRoot() = %q, want %q", got, s.Root())
		}
		if got, ok := skin.ResolveLazerSkinDir(settings.LazerSkinPrefix + "skin1"); !ok || got != filepath.Join(s.SkinsDir(), "skin1") {
			t.Fatalf("ResolveLazerSkinDir = (%q, %v), want %q", got, ok, filepath.Join(s.SkinsDir(), "skin1"))
		}
		if _, err := os.Stat(s.Root()); !os.IsNotExist(err) {
			t.Fatalf("initLazerSession must be lazy, stat err=%v", err)
		}

		cleanupLazerSession()
		if got, ok := skin.ResolveLazerSkinDir(settings.LazerSkinPrefix + "skin1"); !ok || got != filepath.Join(env.DataDir(), "lazer-cache", "skins", "skin1") {
			t.Fatalf("ResolveLazerSkinDir after cleanup = (%q, %v)", got, ok)
		}
	})

	t.Run("explicit env session cleaned up on exit", func(t *testing.T) {
		cleanupLazerSession()
		explicitDir := filepath.Join(lazer.CacheRoot(env.DataDir()), "session-from-launcher")
		t.Setenv(lazer.EnvSessionCacheDir, explicitDir)

		s := initLazerSession()
		if got := lazerCacheRoot(); got != explicitDir {
			t.Fatalf("lazerCacheRoot() = %q, want %q", got, explicitDir)
		}
		if got, ok := skin.ResolveLazerSkinDir(settings.LazerSkinPrefix + "abc"); !ok || got != filepath.Join(explicitDir, "skins", "abc") {
			t.Fatalf("ResolveLazerSkinDir = (%q, %v)", got, ok)
		}
		if err := writeTestFile(filepath.Join(s.Root(), "beatmap-sets", "x", "a.osu"), []byte("x")); err != nil {
			t.Fatal(err)
		}

		cleanupLazerSession()
		if _, err := os.Stat(explicitDir); !os.IsNotExist(err) {
			t.Fatalf("explicit session dir still exists after cleanup: err=%v", err)
		}
	})

	t.Run("external env session falls back without deleting external dir", func(t *testing.T) {
		cleanupLazerSession()
		externalDir := t.TempDir()
		sentinel := filepath.Join(externalDir, "keep-me.txt")
		if err := os.WriteFile(sentinel, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv(lazer.EnvSessionCacheDir, externalDir)

		s := initLazerSession()
		if got := lazerCacheRoot(); got == externalDir {
			t.Fatalf("initLazerSession accepted external dir %q", externalDir)
		}
		if got, wantParent := filepath.Dir(s.Root()), lazer.CacheRoot(env.DataDir()); got != wantParent {
			t.Fatalf("fallback session parent = %q, want %q", got, wantParent)
		}
		if !strings.HasPrefix(filepath.Base(s.Root()), "session-") {
			t.Fatalf("unexpected fallback session name %q", s.Root())
		}
		if got, ok := skin.ResolveLazerSkinDir(settings.LazerSkinPrefix + "abc"); !ok || got != filepath.Join(s.SkinsDir(), "abc") {
			t.Fatalf("ResolveLazerSkinDir = (%q, %v), want under %q", got, ok, s.SkinsDir())
		}
		if err := writeTestFile(filepath.Join(s.Root(), "beatmap-sets", "x", "a.osu"), []byte("x")); err != nil {
			t.Fatal(err)
		}

		cleanupLazerSession()
		if _, err := os.Stat(s.Root()); !os.IsNotExist(err) {
			t.Fatalf("fallback session dir still exists after cleanup: err=%v", err)
		}
		if data, err := os.ReadFile(sentinel); err != nil || string(data) != "keep" {
			t.Fatalf("external sentinel damaged after cleanup: data=%q err=%v", data, err)
		}
	})
}

func TestCloseHandlerBeforeSDLInitCleansSessionWithoutPanic(t *testing.T) {
	env.Init("danser")
	t.Cleanup(func() {
		appClosing.Store(false)
		cleanupLazerSession()
	})

	cleanupLazerSession()
	t.Setenv(lazer.EnvSessionCacheDir, "")
	s := initLazerSession()
	if err := writeTestFile(filepath.Join(s.Root(), "beatmap-sets", "x", "a.osu"), []byte("x")); err != nil {
		t.Fatal(err)
	}

	// closeHandler(nil, nil) must not panic before SDL library load and must
	// clean up the active session cache.
	closeHandler(nil, nil)
	if _, err := os.Stat(s.Root()); !os.IsNotExist(err) {
		t.Fatalf("session dir %q still exists after closeHandler: err=%v", s.Root(), err)
	}
}

func writeTestFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}
