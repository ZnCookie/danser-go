package app

import (
	"flag"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/wieku/danser-go/app/i18n"
	"github.com/wieku/danser-go/app/lazer"
	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/app/skin"
	"github.com/wieku/danser-go/app/states"
	"github.com/wieku/danser-go/framework/env"
	"github.com/wieku/danser-go/framework/platform/gcontext"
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
		if !strings.Contains(err.Error(), realm) && !strings.Contains(err.Error(), strconv.Quote(realm)) {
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
		t.Setenv(lazer.EnvSessionCacheToken, "explicit-session-token")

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
	preservePlayerDisposeState(t)
	env.Init("danser")
	t.Cleanup(func() {
		appClosing.Store(false)
		cleanupLazerSession()
	})

	cleanupLazerSession()
	setPlayer(nil)
	playerMu.Lock()
	playerDisposeDone = nil
	playerMu.Unlock()
	playerDisposeOK.Store(false)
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

// preservePlayerDisposeState snapshots and restores player disposal globals.
// It registers its cleanup before other cleanups so it runs last and restores
// the exact pre-test state after callers' setPlayer/cleanup calls have run.
func preservePlayerDisposeState(t *testing.T) {
	t.Helper()
	playerMu.Lock()
	origPlayer := player
	origDone := playerDisposeDone
	playerMu.Unlock()
	origOK := playerDisposeOK.Load()

	t.Cleanup(func() {
		playerMu.Lock()
		player = origPlayer
		playerDisposeDone = origDone
		playerMu.Unlock()
		playerDisposeOK.Store(origOK)
	})
}

func writeTestFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}

func TestNoBeatmapSpecified(t *testing.T) {
	cases := []struct {
		name       string
		md5        string
		artist     string
		title      string
		difficulty string
		creator    string
		id         int64
		lazerRealm string
		want       bool
	}{
		{name: "empty everything closes", id: -1, want: true},
		{name: "whitespace lazerRealm closes", id: -1, lazerRealm: "  \t", want: true},
		{name: "lone lazerRealm does not close", id: -1, lazerRealm: "/tmp/client.realm", want: false},
		{name: "padded lone lazerRealm does not close", id: -1, lazerRealm: "  /tmp/client.realm  ", want: false},
		{name: "md5 specified", id: -1, md5: "abc", want: false},
		{name: "positive id specified", id: 123, want: false},
		{name: "zero id specified", id: 0, want: false},
		{name: "artist specified", id: -1, artist: "a", want: false},
		{name: "title specified", id: -1, title: "t", want: false},
		{name: "difficulty specified", id: -1, difficulty: "d", want: false},
		{name: "creator specified", id: -1, creator: "c", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := noBeatmapSpecified(tc.md5, tc.artist, tc.title, tc.difficulty, tc.creator, tc.id, tc.lazerRealm)
			if got != tc.want {
				t.Errorf("noBeatmapSpecified(...) = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestLoadLazerBeatmapWithStoreLoneRealmError(t *testing.T) {
	origLang := i18n.GetConfiguredLanguage()
	i18n.SetLanguage(i18n.LangEn)
	t.Cleanup(func() { i18n.SetLanguage(origLang) })

	realm := filepath.Join(t.TempDir(), "client.realm")
	_, _, err := loadLazerBeatmapWithStore(realm, "", -1)
	if err == nil || err.Error() != "Specify -md5 or -id when using -lazerRealm" {
		t.Fatalf("loadLazerBeatmapWithStore without selector error = %v, want %q", err, "Specify -md5 or -id when using -lazerRealm")
	}
}

type fakeTimeoutState struct {
	ok bool
}

func (f *fakeTimeoutState) Show()                                 {}
func (f *fakeTimeoutState) Hide()                                 {}
func (f *fakeTimeoutState) Draw(float64)                          {}
func (f *fakeTimeoutState) Dispose()                              {}
func (f *fakeTimeoutState) DisposeWithTimeout(time.Duration) bool { return f.ok }

type fakeLegacyTimeoutState struct {
	disposed bool
}

func (f *fakeLegacyTimeoutState) Show()                            {}
func (f *fakeLegacyTimeoutState) Hide()                            {}
func (f *fakeLegacyTimeoutState) Draw(float64)                     {}
func (f *fakeLegacyTimeoutState) Dispose()                         { f.disposed = true }
func (f *fakeLegacyTimeoutState) DisposeWithTimeout(time.Duration) { f.disposed = true }

var (
	_ states.State = (*fakeTimeoutState)(nil)
	_ states.State = (*fakeLegacyTimeoutState)(nil)
)

func TestDisposeStateAndWaitPlayerDispose(t *testing.T) {
	preservePlayerDisposeState(t)
	if !disposeState(nil) {
		t.Error("disposeState(nil) = false, want true")
	}
	if disposeState(&fakeTimeoutState{ok: false}) {
		t.Error("disposeState(timeout state) = true, want false")
	}
	if !disposeState(&fakeTimeoutState{ok: true}) {
		t.Error("disposeState(stopped state) = false, want true")
	}
	legacy := &fakeLegacyTimeoutState{}
	if got := disposeState(legacy); !got || !legacy.disposed {
		t.Errorf("disposeState(legacy state) = (%v, disposed=%v), want (true, true)", got, legacy.disposed)
	}

	playerMu.Lock()
	playerDisposeDone = nil
	playerMu.Unlock()

	if !waitPlayerDispose(10 * time.Millisecond) {
		t.Error("waitPlayerDispose with nil done = false, want true")
	}

	done := make(chan struct{})
	playerMu.Lock()
	playerDisposeDone = done
	playerMu.Unlock()
	playerDisposeOK.Store(false)
	if waitPlayerDispose(10 * time.Millisecond) {
		t.Error("waitPlayerDispose timed out = true, want false")
	}
	close(done)
	if waitPlayerDispose(time.Second) {
		t.Error("waitPlayerDispose after done with disposeOK=false = true, want false")
	}
	playerDisposeOK.Store(true)
	if !waitPlayerDispose(time.Second) {
		t.Error("waitPlayerDispose after done with disposeOK=true = false, want true")
	}
}

func TestShouldCleanupLazerSessionAndCloseHandlerTimeout(t *testing.T) {
	preservePlayerDisposeState(t)
	for _, tc := range []struct {
		loopStopped  bool
		stateStopped bool
		want         bool
	}{
		{loopStopped: true, stateStopped: true, want: true},
		{loopStopped: true, stateStopped: false, want: false},
		{loopStopped: false, stateStopped: true, want: false},
		{loopStopped: false, stateStopped: false, want: false},
	} {
		if got := shouldCleanupLazerSession(tc.loopStopped, tc.stateStopped); got != tc.want {
			t.Errorf("shouldCleanupLazerSession(%v, %v) = %v, want %v", tc.loopStopped, tc.stateStopped, got, tc.want)
		}
	}

	env.Init("danser")
	cleanupLazerSession()
	t.Cleanup(func() {
		setPlayer(nil)
		cleanupLazerSession()
		appClosing.Store(false)
		gcontext.SetShouldClose(false)
	})
	appClosing.Store(false)
	setPlayer(nil)
	playerMu.Lock()
	playerDisposeDone = nil
	playerMu.Unlock()
	playerDisposeOK.Store(false)
	t.Setenv(lazer.EnvSessionCacheDir, "")

	s := initLazerSession()
	sentinel := filepath.Join(s.Root(), "beatmap-sets", "x", "a.osu")
	if err := writeTestFile(sentinel, []byte("keep")); err != nil {
		t.Fatal(err)
	}
	skinsDir := s.SkinsDir()

	// A state whose DisposeWithTimeout reports timeout must leave the session
	// directory on disk and reset the skin override to the shared default.
	setPlayer(&fakeTimeoutState{ok: false})
	closeHandler(nil, nil)

	if _, err := os.Stat(sentinel); err != nil {
		t.Fatalf("session cache file removed despite state dispose timeout: %v", err)
	}
	if got, ok := skin.ResolveLazerSkinDir(settings.LazerSkinPrefix + "abcdef"); !ok || got != filepath.Join(env.DataDir(), "lazer-cache", "skins", "abcdef") || strings.Contains(got, skinsDir) {
		t.Fatalf("ResolveLazerSkinDir after skipped cleanup = (%q, %v), want default skins dir", got, ok)
	}
}
