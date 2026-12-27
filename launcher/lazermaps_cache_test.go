package launcher

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wieku/danser-go/app/beatmap"
	"github.com/wieku/danser-go/app/i18n"
	"github.com/wieku/danser-go/app/settings"
)

func TestSwitchBeatmapSourceRealmChangedKeepsCachedIndexAndSelection(t *testing.T) {
	prevDelay := lazerBeatmapBuildRetryBaseDelay
	lazerBeatmapBuildRetryBaseDelay = 0
	t.Cleanup(func() { lazerBeatmapBuildRetryBaseDelay = prevDelay })

	t.Run("same cached realm keeps index and selection", func(t *testing.T) {
		isolateLauncherConfig(t)

		realmPath := buildTestTwoSetRealm(t)
		cfg := settings.NewConfigFile()
		cfg.General.OsuLazerRealmPath = realmPath
		seedPersistedShowLazerMaps(t, true)

		stableMap := beatmap.NewBeatMap()
		stableMap.MD5 = "stable-md5"
		l := &launcher{
			bld:              newBuilder(),
			currentConfig:    cfg,
			mapsLoaded:       true,
			stableMapsLoaded: true,
			stableBeatmaps:   []*beatmap.BeatMap{stableMap},
		}
		l.lazerRealmPath = realmPath
		l.setLazerBeatmapIndex(realmPath, taggedLazerBeatmapIndex("cached-lazer-md5"))
		cachedMap := l.lazerBeatmaps[0]

		l.bld.currentMap = cachedMap
		l.bld.replayPath = filepath.Join(t.TempDir(), "selected.osr")
		savedReplayPath := l.bld.replayPath

		// Invalidate the stamp so switchBeatmapSource attempts a rebuild.
		info, err := os.Stat(realmPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(realmPath, info.ModTime().Add(2*time.Second), info.ModTime().Add(2*time.Second)); err != nil {
			t.Fatal(err)
		}

		innerErr := errors.New("snapshot parse failed")
		prevBuilder := lazerBeatmapIndexBuilder
		var attempts atomic.Int32
		lazerBeatmapIndexBuilder = func(string, string) (lazerBeatmapIndex, error) {
			n := attempts.Add(1)
			cur, statErr := os.Stat(realmPath)
			if statErr != nil {
				return lazerBeatmapIndex{}, statErr
			}
			changed := cur.ModTime().Add(time.Duration(n) * time.Second)
			if chtErr := os.Chtimes(realmPath, changed, changed); chtErr != nil {
				return lazerBeatmapIndex{}, chtErr
			}
			return lazerBeatmapIndex{}, innerErr
		}
		t.Cleanup(func() { lazerBeatmapIndexBuilder = prevBuilder })

		runOnMainLoop(t, func() { l.switchBeatmapSource(true) }, func() bool {
			return l.mapsLoaded && l.lazerMapsErr != nil
		})

		if got := attempts.Load(); got != maxLazerBeatmapBuildAttempts {
			t.Fatalf("build attempts = %d, want %d", got, maxLazerBeatmapBuildAttempts)
		}
		if len(l.lazerBeatmaps) != 1 || l.lazerBeatmaps[0] != cachedMap {
			t.Fatalf("cached Lazer maps = %v, want preserved cached index", l.lazerBeatmaps)
		}
		if l.lazerMapsRealm != realmPath {
			t.Fatalf("lazerMapsRealm = %q, want %q", l.lazerMapsRealm, realmPath)
		}
		if !l.activeLazerSource || l.bld.lazerRealm != realmPath {
			t.Fatalf("activeLazerSource = %v, bld.lazerRealm = %q, want active Lazer source", l.activeLazerSource, l.bld.lazerRealm)
		}
		if l.bld.currentMap != cachedMap || l.bld.replayPath != savedReplayPath {
			t.Fatalf("selection changed: map=%v replay=%q, want preserved map and replay %q", l.bld.currentMap, l.bld.replayPath, savedReplayPath)
		}
		if !errors.Is(l.lazerMapsErr, errLazerRealmChanged) || !errors.Is(l.lazerMapsErr, innerErr) {
			t.Fatalf("lazerMapsErr = %v, want wrapped errLazerRealmChanged and inner cause", l.lazerMapsErr)
		}
		// Stamp must not be advanced to the failed refresh's stamp so a later
		// manual retry or switch still rebuilds.
		if !l.lazerMapsNeedRebuild(realmPath) {
			t.Fatal("cached index should still be marked stale after skipped refresh")
		}
	})

	t.Run("different cached realm falls back and clears cache", func(t *testing.T) {
		isolateLauncherConfig(t)

		cachedRealm := buildTestTwoSetRealm(t)
		targetRealm := buildTestTwoSetRealm(t)
		cfg := settings.NewConfigFile()
		cfg.General.OsuLazerRealmPath = targetRealm
		seedPersistedShowLazerMaps(t, true)

		stableMap := beatmap.NewBeatMap()
		stableMap.MD5 = "stable-md5"
		l := &launcher{
			bld:              newBuilder(),
			currentConfig:    cfg,
			mapsLoaded:       true,
			stableMapsLoaded: true,
			stableBeatmaps:   []*beatmap.BeatMap{stableMap},
		}
		l.lazerRealmPath = targetRealm
		l.setLazerBeatmapIndex(cachedRealm, taggedLazerBeatmapIndex("other-realm-md5"))

		prevBuilder := lazerBeatmapIndexBuilder
		lazerBeatmapIndexBuilder = func(string, string) (lazerBeatmapIndex, error) {
			cur, statErr := os.Stat(targetRealm)
			if statErr != nil {
				return lazerBeatmapIndex{}, statErr
			}
			changed := cur.ModTime().Add(time.Second)
			if chtErr := os.Chtimes(targetRealm, changed, changed); chtErr != nil {
				return lazerBeatmapIndex{}, chtErr
			}
			return lazerBeatmapIndex{}, errors.New("snapshot parse failed")
		}
		t.Cleanup(func() { lazerBeatmapIndexBuilder = prevBuilder })

		runOnMainLoop(t, func() { l.switchBeatmapSource(true) }, func() bool {
			return l.mapsLoaded && l.lazerMapsErr != nil && !l.activeLazerSource
		})

		if l.lazerBeatmaps != nil || l.lazerMapsRealm != "" {
			t.Fatalf("cached index from another realm was not cleared: %q", l.lazerMapsRealm)
		}
		if len(l.beatmaps) != 1 || l.beatmaps[0] != stableMap || l.bld.lazerRealm != "" {
			t.Fatalf("fallback state = (%v, %q), want Stable fallback", l.beatmaps, l.bld.lazerRealm)
		}
	})
}

func TestBuildLazerBeatmapsChangedErrorUnwrapsAndLocalizes(t *testing.T) {
	prevDelay := lazerBeatmapBuildRetryBaseDelay
	lazerBeatmapBuildRetryBaseDelay = 0
	t.Cleanup(func() { lazerBeatmapBuildRetryBaseDelay = prevDelay })

	origLang := i18n.GetConfiguredLanguage()
	t.Cleanup(func() { i18n.SetLanguage(origLang) })

	realmPath := buildTestTwoSetRealm(t)
	innerErr := errors.New("torn page read")
	attempts := 0
	_, err := buildLazerBeatmapsStable(realmPath, t.TempDir(), lazerRealmFileStamp, func(string, string) (lazerBeatmapIndex, error) {
		attempts++
		cur, statErr := os.Stat(realmPath)
		if statErr != nil {
			return lazerBeatmapIndex{}, statErr
		}
		changed := cur.ModTime().Add(time.Duration(attempts) * time.Second)
		if chtErr := os.Chtimes(realmPath, changed, changed); chtErr != nil {
			return lazerBeatmapIndex{}, chtErr
		}
		return lazerBeatmapIndex{}, innerErr
	})
	if err == nil {
		t.Fatal("expected errLazerRealmChanged after repeated realm changes")
	}
	if !errors.Is(err, errLazerRealmChanged) || !errors.Is(err, innerErr) {
		t.Fatalf("errors.Is checks failed for %v", err)
	}

	i18n.SetLanguage(i18n.LangEn)
	enMsg := err.Error()
	i18n.SetLanguage(i18n.LangZhCN)
	zhMsg := err.Error()

	if !strings.Contains(enMsg, "osu!lazer database changed while loading beatmaps; try again") ||
		!strings.Contains(enMsg, innerErr.Error()) {
		t.Fatalf("English message = %q", enMsg)
	}
	if !strings.Contains(zhMsg, "osu!lazer 数据库在加载谱面时发生变化，请重试") ||
		!strings.Contains(zhMsg, innerErr.Error()) || zhMsg == enMsg {
		t.Fatalf("Chinese message = %q (English was %q)", zhMsg, enMsg)
	}
}

func TestLazerReplaySelectionNeedsMapsReusesSameRealmCache(t *testing.T) {
	realmPath := buildTestTwoSetRealm(t)
	idx, err := buildLazerBeatmaps(realmPath, t.TempDir())
	if err != nil {
		t.Fatalf("buildLazerBeatmaps failed: %v", err)
	}

	l := &launcher{}
	l.setLazerBeatmapIndex(realmPath, idx)

	info, err := os.Stat(realmPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(realmPath, info.ModTime().Add(2*time.Second), info.ModTime().Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	if !l.lazerMapsNeedRebuild(realmPath) {
		t.Fatal("test setup should leave stamp mismatched to cached index")
	}

	for _, tc := range []struct {
		name        string
		maps        []*beatmap.BeatMap
		mapsRealm   string
		realmPath   string
		wantRebuild bool
	}{
		{"cached same realm ignores stamp change", l.lazerBeatmaps, realmPath, realmPath, false},
		{"no cached index builds", nil, "", realmPath, true},
		{"cached realm differs builds", l.lazerBeatmaps, realmPath + ".other", realmPath, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tl := &launcher{lazerBeatmaps: tc.maps, lazerMapsRealm: tc.mapsRealm}
			if got := tl.lazerReplaySelectionNeedsMaps(tc.realmPath); got != tc.wantRebuild {
				t.Fatalf("lazerReplaySelectionNeedsMaps() = %v, want %v", got, tc.wantRebuild)
			}
		})
	}
}
