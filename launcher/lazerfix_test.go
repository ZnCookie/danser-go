package launcher

import (
	"archive/zip"
	stdctx "context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wieku/danser-go/app/beatmap"
	"github.com/wieku/danser-go/app/database"
	"github.com/wieku/danser-go/app/lazer"
	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/framework/goroutines"
)

// runOnMainLoop runs start on the main thread inside goroutines.RunMain and
// polls cond on the main thread until true or a deadline expires.
func runOnMainLoop(t *testing.T, start func(), cond func() bool) {
	t.Helper()
	goroutines.RunMain(func() {
		goroutines.CallMain(start)
		done := make(chan struct{})
		go func() {
			defer close(done)
			ticker := time.NewTicker(20 * time.Millisecond)
			defer ticker.Stop()
			timer := time.NewTimer(15 * time.Second)
			defer timer.Stop()
			for {
				select {
				case <-timer.C:
					t.Error("timed out waiting for async launcher state")
					return
				case <-ticker.C:
					ok := make(chan bool, 1)
					goroutines.CallNonBlockMain(func() { ok <- cond() })
					select {
					case v := <-ok:
						if !v {
							continue
						}
						// Drain callbacks that were queued before the condition
						// became true so they cannot leak into a later test.
						drained := make(chan struct{})
						goroutines.CallNonBlockMain(func() { close(drained) })
						select {
						case <-drained:
						case <-timer.C:
							t.Error("timed out waiting for queued main-thread callbacks to drain")
						}
						return
					case <-timer.C:
						t.Error("timed out waiting for async launcher state")
						return
					}
				}
			}
		}()
		<-done
	})
}

func TestSwitchBeatmapSourceAsyncFailureLazyLoadsStable(t *testing.T) {
	isolateLauncherConfig(t)

	badDir := t.TempDir()
	badRealm := filepath.Join(badDir, "broken.realm")
	if err := os.WriteFile(badRealm, []byte("corrupt realm"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(badDir, "files"), 0755); err != nil {
		t.Fatal(err)
	}

	cfg := settings.NewConfigFile()
	cfg.General.OsuLazerRealmPath = badRealm
	seedPersistedShowLazerMaps(t, true)

	songsDir := t.TempDir()
	origSongs := settings.General.OsuSongsDir
	origUnpack := settings.General.UnpackOszFiles
	settings.General.OsuSongsDir = songsDir
	settings.General.UnpackOszFiles = false
	settings.General.ResetDirCaches()
	t.Cleanup(func() {
		database.Close()
		closeWatcher()
		settings.General.OsuSongsDir = origSongs
		settings.General.UnpackOszFiles = origUnpack
		settings.General.ResetDirCaches()
	})
	database.Close()

	l := &launcher{
		bld:           newBuilder(),
		currentConfig: cfg,
		mapsLoaded:    true,
	}
	l.lazerRealmPath = l.currentLazerRealmPath()

	runOnMainLoop(t, func() { l.switchBeatmapSource(true) }, func() bool {
		return l.stableMapsLoaded && !l.stableLoadPending && l.mapsLoaded
	})

	if !l.stableMapsLoaded {
		t.Fatal("Stable maps were not lazily loaded after async Lazer failure")
	}
	if l.activeLazerSource {
		t.Fatal("activeLazerSource should be false after Lazer load failure")
	}
	if l.bld.lazerRealm != "" {
		t.Fatalf("bld.lazerRealm = %q, want empty on Stable fallback", l.bld.lazerRealm)
	}
	if l.lazerMapsErr == nil {
		t.Error("lazerMapsErr should preserve the configured-realm load failure")
	}
	if !launcherConfig.ShowLazerMaps || !persistedShowLazerMaps(t) {
		t.Error("ShowLazerMaps toggle should remain enabled for a configured realm that failed to load")
	}
}

func seedSelectedMap(t *testing.T, l *launcher) (*beatmap.BeatMap, string) {
	t.Helper()

	selected := beatmap.NewBeatMap()
	selected.MD5 = "selected-md5"
	selected.Length = 1000
	l.bld.setMap(selected)

	osrPath := filepath.Join(t.TempDir(), "selected.osr")
	l.bld.replayPath = osrPath
	l.bld.knockoutReplays = []*knockoutReplay{{path: osrPath, included: true}}

	return selected, osrPath
}

func completeDeferredStableLoad(t *testing.T, l *launcher, selected *beatmap.BeatMap, osrPath string) {
	t.Helper()

	if l.bld.currentMap != selected {
		t.Fatal("selected map was cleared before Stable maps finished loading")
	}
	if l.bld.replayPath != osrPath {
		t.Fatalf("replayPath = %q before Stable load, want %q", l.bld.replayPath, osrPath)
	}
	if len(l.bld.knockoutReplays) != 1 {
		t.Fatalf("knockoutReplays = %d before Stable load, want 1", len(l.bld.knockoutReplays))
	}
	if len(l.stableLoadCallbacks) != 1 {
		t.Fatalf("stableLoadCallbacks = %d, want 1", len(l.stableLoadCallbacks))
	}

	reloaded := beatmap.NewBeatMap()
	reloaded.MD5 = selected.MD5
	reloaded.Length = selected.Length

	l.stableBeatmaps = []*beatmap.BeatMap{reloaded}
	l.stableMapsLoaded = true
	l.stableLoadPending = false
	l.mapsLoaded = false

	callbacks := l.stableLoadCallbacks
	l.stableLoadCallbacks = nil
	goroutines.RunMain(func() {
		goroutines.CallMain(func() {
			for _, cb := range callbacks {
				if cb != nil {
					cb()
				}
			}
		})
	})

	if l.bld.currentMap != reloaded {
		t.Fatal("selected map was not reconciled to the loaded Stable map")
	}
	if l.bld.replayPath != osrPath {
		t.Fatalf("replayPath = %q after Stable load, want %q", l.bld.replayPath, osrPath)
	}
	if len(l.bld.knockoutReplays) != 1 {
		t.Fatalf("knockoutReplays = %d after Stable load, want 1", len(l.bld.knockoutReplays))
	}
	if !l.mapsLoaded {
		t.Fatal("mapsLoaded should be true after deferred Stable load callback")
	}
	if l.activeLazerSource {
		t.Fatal("activeLazerSource should be false after falling back to Stable")
	}
	if l.bld.lazerRealm != "" {
		t.Fatalf("bld.lazerRealm = %q, want empty", l.bld.lazerRealm)
	}
	if len(l.beatmaps) != 1 || l.beatmaps[0] != reloaded {
		t.Fatalf("beatmaps = %v, want [%v]", l.beatmaps, reloaded)
	}
}

func TestLazerAsyncFailurePreservesSelectionUntilStableLoadCompletes(t *testing.T) {
	isolateLauncherConfig(t)

	badDir := t.TempDir()
	badRealm := filepath.Join(badDir, "broken.realm")
	if err := os.WriteFile(badRealm, []byte("corrupt realm"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(badDir, "files"), 0755); err != nil {
		t.Fatal(err)
	}

	cfg := settings.NewConfigFile()
	cfg.General.OsuLazerRealmPath = badRealm
	seedPersistedShowLazerMaps(t, true)

	l := &launcher{
		bld:               newBuilder(),
		currentConfig:     cfg,
		mapsLoaded:        true,
		stableMapsLoaded:  false,
		stableLoadPending: true, // hold the lazy Stable load so we can complete it manually
		stableBeatmaps:    []*beatmap.BeatMap{},
	}
	selected, osrPath := seedSelectedMap(t, l)
	l.lazerRealmPath = l.currentLazerRealmPath()

	runOnMainLoop(t, func() { l.switchBeatmapSource(true) }, func() bool {
		return l.lazerMapsErr != nil && len(l.stableLoadCallbacks) == 1
	})

	if l.lazerMapsErr == nil {
		t.Fatal("broken realm did not produce a Lazer load error")
	}
	completeDeferredStableLoad(t, l, selected, osrPath)

	if !launcherConfig.ShowLazerMaps || !persistedShowLazerMaps(t) {
		t.Error("configured realm failure should keep ShowLazerMaps enabled")
	}
}

func TestCommitBeatmapLoadResultDefersFallbackSelectionReset(t *testing.T) {
	isolateLauncherConfig(t)
	seedPersistedShowLazerMaps(t, true)

	cfg := settings.NewConfigFile()
	configured := filepath.Join(t.TempDir(), "broken.realm")
	cfg.General.OsuLazerRealmPath = configured

	l := &launcher{
		bld:               newBuilder(),
		currentConfig:     cfg,
		stableMapsLoaded:  false,
		stableLoadPending: true, // hold the lazy Stable load so we can complete it manually
	}
	selected, osrPath := seedSelectedMap(t, l)
	l.lazerRealmPath = configured

	l.commitBeatmapLoadResult(beatmapLoadResult{
		realmPath: configured,
		showLazer: true,
		lazerErr:  errors.New("invalid realm"),
	})

	completeDeferredStableLoad(t, l, selected, osrPath)
}

func TestLoadOSZsInPureLazerModeImportsStable(t *testing.T) {
	isolateLauncherConfig(t)

	songsDir := t.TempDir()
	srcDir := t.TempDir()
	origSongs := settings.General.OsuSongsDir
	origUnpack := settings.General.UnpackOszFiles
	settings.General.OsuSongsDir = songsDir
	settings.General.UnpackOszFiles = true
	settings.General.ResetDirCaches()
	t.Cleanup(func() {
		database.Close()
		closeWatcher()
		settings.General.OsuSongsDir = origSongs
		settings.General.UnpackOszFiles = origUnpack
		settings.General.ResetDirCaches()
	})
	database.Close()

	// Create a valid minimal .osz archive with a map inside a set folder.
	oszPath := filepath.Join(srcDir, "imported-set.osz")
	f, err := os.Create(oszPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, err := zw.Create("imported-set/map.osu")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write(minimalOSU("ImportedTrack", "Tester", "Normal", "audio.mp3", "bg.jpg"))
	_ = zw.Close()
	_ = f.Close()

	realmPath := buildTestTwoSetRealm(t)
	lazerIdx, err := buildLazerBeatmaps(realmPath, lazerCacheForTest(t))
	if err != nil {
		t.Fatal(err)
	}

	cfg := settings.NewConfigFile()
	cfg.General.OsuLazerRealmPath = realmPath
	l := &launcher{
		bld:               newBuilder(),
		currentConfig:     cfg,
		mapsLoaded:        true,
		stableMapsLoaded:  false,
		lazerBeatmaps:     lazerIdx.maps,
		lazerMapsRealm:    realmPath,
		lazerRealmPath:    realmPath,
		activeLazerSource: true,
	}
	launcherConfig.ShowLazerMaps = true
	launcherConfig.SkipMapUpdate = true
	l.beatmaps = l.lazerBeatmaps
	l.bld.lazerRealm = realmPath

	runOnMainLoop(t, func() { l.loadOSZs([]string{oszPath}) }, func() bool {
		return l.mapsLoaded && l.stableMapsLoaded && !l.stableLoadPending
	})

	if !l.stableMapsLoaded {
		t.Fatal("stableMapsLoaded is still false after explicit .osz drop")
	}
	found := false
	for _, b := range l.stableBeatmaps {
		if b.Name == "ImportedTrack" {
			found = true
		}
	}
	if !found {
		t.Fatalf("imported Stable map not found in stableBeatmaps (len=%d)", len(l.stableBeatmaps))
	}
	if _, err := os.Stat(oszPath); !os.IsNotExist(err) {
		t.Errorf("source .osz should have been moved into Songs: err=%v", err)
	}
	if watcher == nil {
		t.Error("watcher was not reinstalled after .osz import")
	}
	if !l.activeLazerSource || len(l.beatmaps) != len(lazerIdx.maps) || l.bld.lazerRealm != realmPath {
		t.Errorf("active Lazer source was not preserved after .osz import: active=%v maps=%d", l.activeLazerSource, len(l.beatmaps))
	}
}

func lazerCacheForTest(t *testing.T) string {
	t.Helper()
	sess := lazer.NewSessionCache(t.TempDir())
	t.Cleanup(func() { _ = sess.Cleanup() })
	return sess.Root()
}

func TestHandleRealmPathChangeClearsTemporaryLazerSource(t *testing.T) {
	isolateLauncherConfig(t)
	seedPersistedShowLazerMaps(t, false)

	oldRealm := filepath.Join(t.TempDir(), "old.realm")
	newRealm := filepath.Join(t.TempDir(), "new.realm")
	cfg := settings.NewConfigFile()
	cfg.General.OsuLazerRealmPath = oldRealm

	l, stable, lazerMap := newTestLauncherWithSources(oldRealm)
	l.currentConfig = cfg
	l.lazerRealmPath = oldRealm
	l.applyBeatmapSource(nil)
	l.activateBeatmapSource(true, false) // temporary Lazer source for replay
	l.bld.setMap(lazerMap)
	l.selectWindow = newSongSelectPopup(l.bld, l.beatmaps)
	l.mapsLoaded = true

	// Change realm path while ShowLazerMaps=false (temporary Lazer active).
	cfg.General.OsuLazerRealmPath = newRealm
	l.handleRealmPathChange()

	if l.activeLazerSource {
		t.Error("activeLazerSource still true after realm change with ShowLazerMaps=false")
	}
	if len(l.beatmaps) != 1 || l.beatmaps[0] != stable {
		t.Errorf("beatmaps = %v, want Stable source", l.beatmaps)
	}
	if l.bld.lazerRealm != "" {
		t.Errorf("bld.lazerRealm = %q, want empty", l.bld.lazerRealm)
	}
	if l.bld.currentMap != nil {
		t.Errorf("currentMap should have been reconciled/cleared, got %v", l.bld.currentMap)
	}
	if l.lazerBeatmaps != nil || l.lazerMapsRealm != "" {
		t.Error("stale Lazer index was not cleared")
	}
}

func TestLazerMatOrderSurvivesResetAndEvictsOldDirectories(t *testing.T) {
	sess := lazer.NewSessionCache(t.TempDir())
	t.Cleanup(func() { _ = sess.Cleanup() })

	l := &launcher{
		bld:          newBuilder(),
		lazerSession: sess,
	}
	setDir := filepath.Join(sess.Root(), "beatmap-sets")
	makeSet := func(name string) {
		if err := os.MkdirAll(filepath.Join(setDir, name), 0755); err != nil {
			t.Fatal(err)
		}
	}

	// Materialize 20 sets with index resets interleaved (e.g. realm/profile reloads).
	for i := 0; i < 20; i++ {
		name := "set-" + string(rune('a'+i))
		makeSet(name)
		l.lazerMatMu.Lock()
		if i%3 == 0 {
			l.resetLazerMatGenLocked()
		}
		l.noteLazerSetMaterializedLocked(name)
		l.lazerMatMu.Unlock()
		l.evictLazerSets()
	}

	// Rebuild the index (resets generation) without new materializations and
	// trigger eviction; directories from prior generations must still be capped.
	l.lazerMatMu.Lock()
	l.resetLazerMatGenLocked()
	l.lazerMatMu.Unlock()
	l.evictLazerSets()

	entries, err := os.ReadDir(setDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) > maxLauncherMaterializedSets {
		t.Fatalf("materialized cache dirs on disk = %d, want <= %d", len(entries), maxLauncherMaterializedSets)
	}
}

func TestTimePopupCloseListenerCancelsGraphLoadAndSavesOffset(t *testing.T) {
	// Construct a real popup and wire close listeners the same way drawControls does.
	l := &launcher{bld: newBuilder()}
	bMap := beatmap.NewBeatMap()
	bMap.MD5 = "offset-map"
	bMap.BaseDir = filepath.Join(t.TempDir(), "beatmap-sets", "offset")
	bMap.LocalOffset = 10
	l.bld.setMap(bMap)
	l.bld.offset.value = 42

	m := &timePopup{
		popup: newPopup("Time/Offset Menu", popMedium),
		bld:   l.bld,
	}
	var canceled atomic.Bool
	m.setCloseListener(func() {
		m.cancelGraphLoad()
		canceled.Store(true)
	})
	m.addCloseListener(func() {
		if l.bld.currentMap != nil && l.bld.currentMap.LocalOffset != int(l.bld.offset.value) {
			l.bld.currentMap.LocalOffset = int(l.bld.offset.value)
			if l.bld.currentMap.BaseDir == "" {
				database.UpdateLocalOffset(l.bld.currentMap)
			}
		}
	})

	started := make(chan struct{})
	done := make(chan struct{})
	m.ensureMaterialized = func(ctx stdctx.Context, _ *beatmap.BeatMap) error {
		close(started)
		<-ctx.Done()
		close(done)
		return ctx.Err()
	}
	m.timeCMap = bMap
	m.loadStrainGraphAsync(bMap)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("graph load did not start")
	}

	// Real popup close flow: open -> closed -> shouldClose triggers listener once.
	m.open()
	m.opened = false
	if !m.shouldClose() {
		t.Fatal("expected popup to close")
	}
	m.shouldClose()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("closing popup via shouldClose did not cancel graph load")
	}
	if !canceled.Load() || bMap.LocalOffset != 42 {
		t.Fatalf("close listeners incomplete: canceled=%v offset=%d", canceled.Load(), bMap.LocalOffset)
	}
	m.waitPendingLoads(time.Second)
}

func TestDisposeBeforeSessionCleanupCancelsGraphLoad(t *testing.T) {
	m := &timePopup{}
	_, cancel := stdctx.WithCancel(stdctx.Background())
	m.graphCancel = cancel
	m.beginLoad()
	go func() {
		time.Sleep(20 * time.Millisecond)
		m.endLoad()
	}()

	l := &launcher{timeMenu: m}
	l.disposeBeforeSessionCleanup()
	if m.graphCancel != nil {
		t.Error("disposeBeforeSessionCleanup did not clear graphCancel via cancelGraphLoad")
	}
}

func TestBuilderReplayModeLazerMD5Fallback(t *testing.T) {
	isolateLauncherConfig(t)
	launcherConfig.CurrentMode = Replay
	launcherConfig.CurrentPMode = Watch

	lazerMap := beatmap.NewBeatMap()
	lazerMap.BaseDir = filepath.Join(t.TempDir(), "beatmap-sets", "set")
	lazerMap.MD5 = "lazer-current-md5"
	lazerMap.Length = 1000

	bld := newBuilder()
	bld.setMap(lazerMap)
	bld.replayPath = "/tmp/score.osr"

	args := bld.getArguments()
	if !hasFlagValue(args, "-replay", bld.replayPath) || !hasFlagValue(args, "-md5", lazerMap.MD5) {
		t.Fatalf("Lazer replay args missing -replay/-md5: %v", args)
	}

	stableMap := beatmap.NewBeatMap()
	stableMap.MD5 = "stable-md5"
	stableMap.Length = 1000
	bld.setMap(stableMap)
	args = bld.getArguments()
	if hasFlagValue(args, "-md5", stableMap.MD5) {
		t.Fatalf("Stable replay args must not pass -md5: %v", args)
	}

	lazerMap.MD5 = ""
	bld.setMap(lazerMap)
	for i, a := range bld.getArguments() {
		if a == "-md5" {
			t.Fatalf("empty MD5 should not emit -md5 (args=%v)", bld.getArguments())
		}
		_ = i
	}

}

func TestChildSessionEnvPassesOwnershipToken(t *testing.T) {
	session := lazer.NewSessionCache(t.TempDir())
	t.Cleanup(func() { _ = session.Cleanup() })
	if session.Root() == "" || session.Token() == "" {
		t.Fatalf("invalid session: root=%q token=%q", session.Root(), session.Token())
	}

	env := withChildSessionEnv([]string{
		"PATH=/bin",
		lazer.EnvSessionCacheDir + "=/old/path",
		lazer.EnvSessionCacheToken + "=old-token",
	}, session)

	want := map[string]string{
		lazer.EnvSessionCacheDir:   session.Root(),
		lazer.EnvSessionCacheToken: session.Token(),
	}
	for key, value := range want {
		found := 0
		for _, entry := range env {
			if name, got, ok := strings.Cut(entry, "="); ok && name == key {
				found++
				if got != value {
					t.Errorf("%s = %q, want %q", key, got, value)
				}
			}
		}
		if found != 1 {
			t.Errorf("%s appears %d times in env, want exactly 1; env=%v", key, found, env)
		}
	}
}
