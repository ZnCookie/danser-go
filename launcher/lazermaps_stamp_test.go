package launcher

import (
	"errors"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wieku/danser-go/app/beatmap"
	"github.com/wieku/danser-go/app/settings"
)

func TestLazerMapsNeedRebuildTracksRealmPathAndFileStamp(t *testing.T) {
	realmPath := buildTestTwoSetRealm(t)
	idx, err := buildLazerBeatmaps(realmPath, t.TempDir())
	if err != nil {
		t.Fatalf("buildLazerBeatmaps failed: %v", err)
	}

	l := &launcher{}
	if !l.lazerMapsNeedRebuild(realmPath) {
		t.Fatal("launcher with no cached maps should need a rebuild")
	}

	l.setLazerBeatmapIndex(realmPath, idx)
	if l.lazerMapsNeedRebuild(realmPath) {
		t.Fatal("freshly cached maps should not need a rebuild")
	}
	if !l.lazerMapsNeedRebuild(realmPath + ".other") {
		t.Fatal("renamed realm path should invalidate the cached maps")
	}

	info, err := os.Stat(realmPath)
	if err != nil {
		t.Fatalf("failed to stat realm: %v", err)
	}
	newModTime := info.ModTime().Add(2 * time.Second)
	if err := os.Chtimes(realmPath, newModTime, newModTime); err != nil {
		t.Fatalf("failed to change realm mtime: %v", err)
	}

	if !l.lazerMapsNeedRebuild(realmPath) {
		t.Fatal("modified realm file should invalidate the cached maps")
	}

	// Re-publishing an index built from the old file version must not refresh
	// it to the new stamp: that would mark an old index as current.
	l.setLazerBeatmapIndex(realmPath, idx)
	if !l.lazerMapsNeedRebuild(realmPath) {
		t.Fatal("re-publishing an old index must not mark it as built from the new realm")
	}

	fresh, err := buildLazerBeatmaps(realmPath, t.TempDir())
	if err != nil {
		t.Fatalf("rebuilding Lazer maps failed: %v", err)
	}
	l.setLazerBeatmapIndex(realmPath, fresh)
	if l.lazerMapsNeedRebuild(realmPath) {
		t.Fatal("freshly rebuilt maps should match the current realm stamp")
	}

	l.clearLazerBeatmaps()
	if !l.lazerMapsNeedRebuild(realmPath) {
		t.Fatal("cleared cached maps should need a rebuild")
	}
}

func taggedLazerBeatmapIndex(tag string) lazerBeatmapIndex {
	m := beatmap.NewBeatMap()
	m.MD5 = tag
	return lazerBeatmapIndex{maps: []*beatmap.BeatMap{m}}
}

func TestBuildLazerBeatmapsRetriesWhenRealmChangesDuringBuild(t *testing.T) {
	prevDelay := lazerBeatmapBuildRetryBaseDelay
	lazerBeatmapBuildRetryBaseDelay = 0
	t.Cleanup(func() { lazerBeatmapBuildRetryBaseDelay = prevDelay })

	cases := []struct {
		name   string
		mutate func(t *testing.T, realmPath string)
	}{
		{
			name: "mtime change",
			mutate: func(t *testing.T, realmPath string) {
				t.Helper()
				info, err := os.Stat(realmPath)
				if err != nil {
					t.Fatalf("failed to stat realm: %v", err)
				}
				changed := info.ModTime().Add(2 * time.Second)
				if err := os.Chtimes(realmPath, changed, changed); err != nil {
					t.Fatalf("failed to change realm mtime: %v", err)
				}
			},
		},
		{
			name: "size change",
			mutate: func(t *testing.T, realmPath string) {
				t.Helper()
				f, err := os.OpenFile(realmPath, os.O_APPEND|os.O_WRONLY, 0)
				if err != nil {
					t.Fatalf("failed to open realm for append: %v", err)
				}
				if _, err := f.Write([]byte("x")); err != nil {
					f.Close()
					t.Fatalf("failed to append to realm: %v", err)
				}
				if err := f.Close(); err != nil {
					t.Fatalf("failed to close realm: %v", err)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			realmPath := buildTestTwoSetRealm(t)
			oldIdx := taggedLazerBeatmapIndex("old")
			newIdx := taggedLazerBeatmapIndex("new")
			attempts := 0

			idx, err := buildLazerBeatmapsStable(realmPath, t.TempDir(), lazerRealmFileStamp, func(realmPath, cacheRoot string) (lazerBeatmapIndex, error) {
				attempts++
				if attempts == 1 {
					tc.mutate(t, realmPath)
					return oldIdx, nil
				}
				return newIdx, nil
			})
			if err != nil {
				t.Fatalf("buildLazerBeatmapsStable failed: %v", err)
			}
			if attempts != 2 {
				t.Fatalf("build attempts = %d, want 2", attempts)
			}
			if len(idx.maps) != 1 || idx.maps[0].MD5 != "new" {
				t.Fatalf("published index = %v, want the retried new index", idx.maps)
			}
			if !idx.stamped || idx.stampRealm != realmPath {
				t.Fatalf("stamped = %v, stampRealm = %q, want true and %q", idx.stamped, idx.stampRealm, realmPath)
			}
			if idx.stamp != lazerRealmFileStamp(realmPath) {
				t.Fatalf("index stamp = %+v, want current realm stamp %+v", idx.stamp, lazerRealmFileStamp(realmPath))
			}
		})
	}
}

func TestBuildLazerBeatmapsRejectsRealmThatKeepsChanging(t *testing.T) {
	prevDelay := lazerBeatmapBuildRetryBaseDelay
	lazerBeatmapBuildRetryBaseDelay = 0
	t.Cleanup(func() { lazerBeatmapBuildRetryBaseDelay = prevDelay })

	realmPath := buildTestTwoSetRealm(t)
	staleIdx := taggedLazerBeatmapIndex("stale")
	attempts := 0

	idx, err := buildLazerBeatmapsStable(realmPath, t.TempDir(), lazerRealmFileStamp, func(realmPath, cacheRoot string) (lazerBeatmapIndex, error) {
		attempts++
		info, statErr := os.Stat(realmPath)
		if statErr != nil {
			return lazerBeatmapIndex{}, statErr
		}
		changed := info.ModTime().Add(time.Duration(attempts) * time.Second)
		if err := os.Chtimes(realmPath, changed, changed); err != nil {
			return lazerBeatmapIndex{}, err
		}
		return staleIdx, nil
	})
	if !errors.Is(err, errLazerRealmChanged) {
		t.Fatalf("error = %v, want errLazerRealmChanged", err)
	}
	if attempts != maxLazerBeatmapBuildAttempts {
		t.Fatalf("build attempts = %d, want %d", attempts, maxLazerBeatmapBuildAttempts)
	}
	if len(idx.maps) != 0 || idx.stamped {
		t.Fatalf("index = %v (stamped=%v), want no published stale index", idx.maps, idx.stamped)
	}
}

func TestBuildLazerBeatmapsDoesNotRetryStableRealmBuildError(t *testing.T) {
	realmPath := buildTestTwoSetRealm(t)
	buildErr := errors.New("realm parse failed")
	attempts := 0

	_, err := buildLazerBeatmapsStable(realmPath, t.TempDir(), lazerRealmFileStamp, func(realmPath, cacheRoot string) (lazerBeatmapIndex, error) {
		attempts++
		return lazerBeatmapIndex{}, buildErr
	})
	if !errors.Is(err, buildErr) {
		t.Fatalf("error = %v, want %v", err, buildErr)
	}
	if attempts != 1 {
		t.Fatalf("build attempts = %d, want 1", attempts)
	}
}

func TestSwitchBeatmapSourcePublishesRetriedIndexWhenRealmStabilizes(t *testing.T) {
	isolateLauncherConfig(t)

	realmPath := buildTestTwoSetRealm(t)
	cfg := settings.NewConfigFile()
	cfg.General.OsuLazerRealmPath = realmPath
	seedPersistedShowLazerMaps(t, true)

	stableMap := beatmap.NewBeatMap()
	stableMap.MD5 = "stable-md5"
	stableMap.Length = 1000

	l := &launcher{
		bld:              newBuilder(),
		currentConfig:    cfg,
		mapsLoaded:       true,
		stableMapsLoaded: true,
		stableBeatmaps:   []*beatmap.BeatMap{stableMap},
	}
	l.lazerRealmPath = l.currentLazerRealmPath()

	oldIdx := taggedLazerBeatmapIndex("old")
	newIdx := taggedLazerBeatmapIndex("new")

	prev := lazerBeatmapIndexBuilder
	var attempts atomic.Int32
	lazerBeatmapIndexBuilder = func(realmPath, cacheRoot string) (lazerBeatmapIndex, error) {
		if attempts.Add(1) == 1 {
			info, err := os.Stat(realmPath)
			if err != nil {
				return lazerBeatmapIndex{}, err
			}
			changed := info.ModTime().Add(2 * time.Second)
			if err := os.Chtimes(realmPath, changed, changed); err != nil {
				return lazerBeatmapIndex{}, err
			}
			return oldIdx, nil
		}
		return newIdx, nil
	}
	t.Cleanup(func() { lazerBeatmapIndexBuilder = prev })

	runOnMainLoop(t, func() { l.switchBeatmapSource(true) }, func() bool {
		return l.mapsLoaded && (l.activeLazerSource || l.lazerMapsErr != nil)
	})

	if got := attempts.Load(); got != 2 {
		t.Fatalf("build attempts = %d, want 2", got)
	}
	if l.lazerMapsErr != nil {
		t.Fatalf("lazerMapsErr = %v, want nil after the retried build", l.lazerMapsErr)
	}
	if len(l.lazerBeatmaps) != 1 || l.lazerBeatmaps[0].MD5 != "new" {
		t.Fatalf("cached Lazer maps = %v, want the retried new index", l.lazerBeatmaps)
	}
	if l.lazerMapsStamp != lazerRealmFileStamp(realmPath) {
		t.Fatalf("cached stamp = %+v, want current realm stamp %+v", l.lazerMapsStamp, lazerRealmFileStamp(realmPath))
	}
	if l.lazerMapsNeedRebuild(realmPath) {
		t.Fatal("retried index should match the current realm stamp")
	}
	if !l.activeLazerSource || len(l.beatmaps) != 1 || l.beatmaps[0].MD5 != "new" {
		t.Fatalf("published active maps = %v (active=%v), want the retried Lazer index", l.beatmaps, l.activeLazerSource)
	}
	if l.bld.lazerRealm != realmPath {
		t.Fatalf("bld.lazerRealm = %q, want %q", l.bld.lazerRealm, realmPath)
	}
}

func TestSwitchBeatmapSourceFallsBackWithoutPublishingStaleIndexWhenRealmKeepsChanging(t *testing.T) {
	prevDelay := lazerBeatmapBuildRetryBaseDelay
	lazerBeatmapBuildRetryBaseDelay = 0
	t.Cleanup(func() { lazerBeatmapBuildRetryBaseDelay = prevDelay })

	isolateLauncherConfig(t)

	realmPath := buildTestTwoSetRealm(t)
	cfg := settings.NewConfigFile()
	cfg.General.OsuLazerRealmPath = realmPath
	seedPersistedShowLazerMaps(t, true)

	stableMap := beatmap.NewBeatMap()
	stableMap.MD5 = "stable-md5"
	stableMap.Length = 1000

	l := &launcher{
		bld:              newBuilder(),
		currentConfig:    cfg,
		mapsLoaded:       true,
		stableMapsLoaded: true,
		stableBeatmaps:   []*beatmap.BeatMap{stableMap},
	}
	l.lazerRealmPath = l.currentLazerRealmPath()

	staleIdx := taggedLazerBeatmapIndex("stale")

	prev := lazerBeatmapIndexBuilder
	var attempts atomic.Int32
	lazerBeatmapIndexBuilder = func(realmPath, cacheRoot string) (lazerBeatmapIndex, error) {
		n := attempts.Add(1)
		info, err := os.Stat(realmPath)
		if err != nil {
			return lazerBeatmapIndex{}, err
		}
		changed := info.ModTime().Add(time.Duration(n) * time.Second)
		if err := os.Chtimes(realmPath, changed, changed); err != nil {
			return lazerBeatmapIndex{}, err
		}
		return staleIdx, nil
	}
	t.Cleanup(func() { lazerBeatmapIndexBuilder = prev })

	runOnMainLoop(t, func() { l.switchBeatmapSource(true) }, func() bool {
		return l.mapsLoaded && l.lazerMapsErr != nil && !l.activeLazerSource
	})

	if got := attempts.Load(); got != maxLazerBeatmapBuildAttempts {
		t.Fatalf("build attempts = %d, want %d", got, maxLazerBeatmapBuildAttempts)
	}
	if !errors.Is(l.lazerMapsErr, errLazerRealmChanged) {
		t.Fatalf("lazerMapsErr = %v, want errLazerRealmChanged", l.lazerMapsErr)
	}
	if l.lazerBeatmaps != nil {
		t.Fatalf("cached Lazer maps = %v, want no stale index published", l.lazerBeatmaps)
	}
	if l.lazerMapsRealm != "" || l.lazerMapsStamp != (lazerRealmStamp{}) {
		t.Fatalf("cached realm/stamp = %q/%+v, want cleared stale cache", l.lazerMapsRealm, l.lazerMapsStamp)
	}
	if len(l.beatmaps) != 1 || l.beatmaps[0] != stableMap {
		t.Fatalf("active maps = %v, want Stable fallback [%v]", l.beatmaps, stableMap)
	}
	if l.bld.lazerRealm != "" {
		t.Fatalf("bld.lazerRealm = %q, want empty on Stable fallback", l.bld.lazerRealm)
	}
	if !launcherConfig.ShowLazerMaps || !persistedShowLazerMaps(t) {
		t.Error("configured realm that kept changing should keep ShowLazerMaps enabled")
	}
}
