package launcher

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wieku/danser-go/app/beatmap"
	"github.com/wieku/danser-go/app/i18n"
	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/framework/env"
)

func isolateLauncherConfig(t *testing.T) {
	t.Helper()

	orig := *launcherConfig
	origLang := i18n.GetConfiguredLanguage()
	origLazer := settings.General.OsuLazerRealmPath

	t.Cleanup(func() {
		*launcherConfig = orig
		settings.General.OsuLazerRealmPath = origLazer
		i18n.SetLanguage(origLang)
	})

	env.Init("danser")
	i18n.SetLanguage(i18n.LangEn)
}

func hasFlagValue(args []string, flag, value string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag && args[i+1] == value {
			return true
		}
	}
	return false
}

func TestBuilderPassesLazerRealmOnlyForLazerMaps(t *testing.T) {
	isolateLauncherConfig(t)

	realmPath := filepath.Join(t.TempDir(), "client.realm")
	stableMap := beatmap.NewBeatMap()
	stableMap.MD5 = "stable-md5"
	stableMap.Length = 1000

	lazerMap := beatmap.NewBeatMap()
	lazerMap.BaseDir = filepath.Join(env.DataDir(), "lazer-cache", "beatmap-sets", "abc")
	lazerMap.MD5 = "lazer-md5"
	lazerMap.Length = 1000

	cases := []struct {
		name    string
		mode    Mode
		bMap    *beatmap.BeatMap
		wantLaz bool
	}{
		{"stable cursor dance", CursorDance, stableMap, false},
		{"lazer cursor dance", CursorDance, lazerMap, true},
		{"lazer replay mode", Replay, lazerMap, true},
		{"stable replay mode", Replay, stableMap, false},
		{"lazer play mode", Play, lazerMap, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			launcherConfig.CurrentMode = tc.mode
			launcherConfig.CurrentPMode = Watch
			settings.General.OsuLazerRealmPath = ""

			bld := newBuilder()
			bld.setMap(tc.bMap)
			bld.lazerRealm = realmPath
			bld.replayPath = "/tmp/replay.osr"

			args := bld.getArguments()
			got := hasFlagValue(args, "-lazerRealm", realmPath)
			if got != tc.wantLaz {
				t.Errorf("args contain -lazerRealm %q = %v, want %v; args=%v", realmPath, got, tc.wantLaz, args)
			}
			if !slices.Contains(args, "-lang") {
				t.Errorf("args missing -lang: %v", args)
			}
		})
	}
}

func TestBuilderFallsBackToGeneralLazerRealmPath(t *testing.T) {
	isolateLauncherConfig(t)

	realmPath := filepath.Join(t.TempDir(), "client.realm")
	settings.General.OsuLazerRealmPath = realmPath

	lazerMap := beatmap.NewBeatMap()
	lazerMap.BaseDir = filepath.Join(env.DataDir(), "lazer-cache", "beatmap-sets", "abc")
	lazerMap.Length = 1000

	bld := newBuilder()
	bld.setMap(lazerMap)
	args := bld.getArguments()

	if !hasFlagValue(args, "-lazerRealm", realmPath) {
		t.Errorf("getArguments() = %v, want -lazerRealm %q", args, realmPath)
	}
}

func TestBuildLazerBeatmapsErrors(t *testing.T) {
	isolateLauncherConfig(t)

	cacheRoot := t.TempDir()

	t.Run("empty realm path", func(t *testing.T) {
		if _, err := buildLazerBeatmaps("", cacheRoot); err == nil {
			t.Error("expected error for empty realm path")
		}
	})

	t.Run("missing files directory", func(t *testing.T) {
		dir := t.TempDir()
		realm := filepath.Join(dir, "client.realm")
		if err := os.WriteFile(realm, []byte("not a realm"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := buildLazerBeatmaps(realm, cacheRoot); err == nil {
			t.Error("expected error for missing files directory")
		}
	})

	t.Run("invalid realm file", func(t *testing.T) {
		dir := t.TempDir()
		realm := filepath.Join(dir, "client.realm")
		if err := os.WriteFile(realm, []byte("not a realm"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, "files"), 0755); err != nil {
			t.Fatal(err)
		}
		if _, err := buildLazerBeatmaps(realm, cacheRoot); err == nil {
			t.Error("expected error for invalid realm file")
		}
	})
}

func TestApplyBeatmapSourceFallsBackOnError(t *testing.T) {
	isolateLauncherConfig(t)

	// Establish a known persisted toggle so a stale launcher.json left by
	// earlier tests in the shared temp config dir cannot affect file assertions.
	seedPersistedShowLazerMaps(t, true)

	stable := beatmap.NewBeatMap()
	stable.MD5 = "stable"
	lazer := beatmap.NewBeatMap()
	lazer.MD5 = "lazer"
	lazer.BaseDir = filepath.Join(env.DataDir(), "lazer-cache", "beatmap-sets", "abc")

	cfg := settings.NewConfigFile()
	cfg.General.OsuLazerRealmPath = filepath.Join(t.TempDir(), "client.realm")
	realmPath := cfg.General.GetLazerRealmPath()

	l := &launcher{
		bld:            newBuilder(),
		stableBeatmaps: []*beatmap.BeatMap{stable},
		lazerBeatmaps:  []*beatmap.BeatMap{lazer},
		lazerMapsRealm: realmPath,
	}
	l.currentConfig = cfg
	launcherConfig.CurrentMode = Replay
	l.bld.setMap(stable)

	launcherConfig.ShowLazerMaps = true
	l.applyBeatmapSource(nil)
	l.reconcileSelectedMap()
	if l.beatmaps[0] != lazer || l.bld.currentMap != nil {
		t.Fatalf("Lazer source not applied or mismatched selection not cleared: beatmaps=%v currentMap=%v", l.beatmaps, l.bld.currentMap)
	}
	if l.bld.lazerRealm != realmPath {
		t.Errorf("builder lazerRealm = %q, want %q", l.bld.lazerRealm, realmPath)
	}
	l.bld.setMap(l.beatmaps[0])
	if !hasFlagValue(l.bld.getArguments(), "-lazerRealm", realmPath) {
		t.Errorf("builder args missing -lazerRealm: %v", l.bld.getArguments())
	}

	launcherConfig.ShowLazerMaps = true
	l.applyBeatmapSource(errors.New("boom"))
	l.reconcileSelectedMap()

	// A configured realm with a transient load failure preserves the user's
	// Lazer toggle in memory and on disk; it only falls back to Stable for the
	// session and surfaces the error so the user can retry via the toggle.
	if !launcherConfig.ShowLazerMaps {
		t.Error("ShowLazerMaps should remain enabled after a transient configured-realm load failure")
	}
	if got := persistedShowLazerMaps(t); !got {
		t.Error("launcher.json ShowLazerMaps was persisted as false; transient failure must not disable the toggle")
	}
	if l.beatmaps[0] != stable || l.lazerMapsErr == nil || !strings.Contains(l.lazerMapsErr.Error(), "boom") {
		t.Errorf("fallback failed: beatmaps=%v err=%v", l.beatmaps, l.lazerMapsErr)
	}
	if l.bld.lazerRealm != "" {
		t.Errorf("builder lazerRealm = %q, want empty after fallback", l.bld.lazerRealm)
	}
	l.bld.setMap(l.beatmaps[0])
	if hasFlagValue(l.bld.getArguments(), "-lazerRealm", realmPath) {
		t.Errorf("stable source should not pass -lazerRealm: %v", l.bld.getArguments())
	}
}
