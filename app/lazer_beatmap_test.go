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

	t.Run("missing realm file", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "client.realm")
		if _, err := loadLazerBeatmap(missing, "abc", -1); err == nil {
			t.Error("expected error for missing realm file")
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
		skin.SetLazerSkinsDir(lazerSessionSkinsDir())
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
		explicitDir := filepath.Join(t.TempDir(), "from-launcher")
		t.Setenv(lazer.EnvSessionCacheDir, explicitDir)

		s := initLazerSession()
		skin.SetLazerSkinsDir(lazerSessionSkinsDir())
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
}

func writeTestFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}
