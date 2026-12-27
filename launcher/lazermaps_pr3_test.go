package launcher

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/wieku/danser-go/app/beatmap"
	"github.com/wieku/danser-go/app/database"
	"github.com/wieku/danser-go/app/lazer"
	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/framework/goroutines"
)

func TestSwitchBeatmapSourceLazyLoadsStableDB(t *testing.T) {
	isolateLauncherConfig(t)
	songsDir := t.TempDir()
	origSongs := settings.General.OsuSongsDir
	t.Cleanup(func() {
		database.Close()
		closeWatcher()
		settings.General.OsuSongsDir = origSongs
		settings.General.ResetDirCaches()
	})
	database.Close()

	cfg := settings.NewConfigFile()
	cfg.General.OsuSongsDir = songsDir
	settings.General.OsuSongsDir = songsDir
	settings.General.ResetDirCaches()
	seedPersistedShowLazerMaps(t, true)

	l := &launcher{
		bld:              newBuilder(),
		currentConfig:    cfg,
		mapsLoaded:       true,
		stableMapsLoaded: false,
	}
	l.activeLazerSource = true

	goroutines.RunMain(func() {
		doneCh := make(chan struct{})
		goroutines.CallMain(func() {
			l.switchBeatmapSource(false)
			// Observe completion of the lazy batch queued by switchBeatmapSource.
			l.stableLoadCallbacks = append(l.stableLoadCallbacks, func() { close(doneCh) })
		})
		select {
		case <-doneCh:
		case <-time.After(10 * time.Second):
			t.Error("lazy Stable DB load timed out")
		}
	})

	if !l.stableMapsLoaded || l.stableLoadPending || !l.mapsLoaded || l.activeLazerSource {
		t.Fatalf("lazy stable load state: loaded=%v pending=%v mapsLoaded=%v activeLazer=%v", l.stableMapsLoaded, l.stableLoadPending, l.mapsLoaded, l.activeLazerSource)
	}
	if launcherConfig.ShowLazerMaps || persistedShowLazerMaps(t) {
		t.Fatalf("switch to Stable did not persist preference: %v/%v", launcherConfig.ShowLazerMaps, persistedShowLazerMaps(t))
	}
}

func TestCleanupLauncherSessionsSkipsHookAndRemoveOnLoopTimeout(t *testing.T) {
	launcherSessionMu.Lock()
	prevSess, prevSignal, prevHook := activeLauncherSession, activeLauncherSignal, activeLauncherHook
	launcherSessionMu.Unlock()
	origAudio := closeLauncherAudio
	t.Cleanup(func() {
		closeLauncherAudio = origAudio
		launcherSessionMu.Lock()
		activeLauncherSession, activeLauncherSignal, activeLauncherHook = prevSess, prevSignal, prevHook
		launcherSessionMu.Unlock()
	})

	dataDir := t.TempDir()
	sess := lazer.NewSessionCache(dataDir)
	if err := os.MkdirAll(sess.Root(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sess.Root(), "keep.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	signalCalls, hookCalls, audioCalls := 0, 0, 0
	setLauncherSession(sess)
	setLauncherSignalHook(func() { signalCalls++ })
	setLauncherCleanupHook(func() { hookCalls++ })
	closeLauncherAudio = func() { audioCalls++ }

	cleanupLauncherSessionsMode(false)

	if signalCalls != 1 || audioCalls != 1 || hookCalls != 0 {
		t.Fatalf("mainStopped=false calls: signal=%d audio=%d hook=%d, want 1/1/0", signalCalls, audioCalls, hookCalls)
	}
	if _, err := os.Stat(sess.Root()); err != nil {
		t.Fatalf("session dir must survive mainStopped=false cleanup: %v", err)
	}

	// A subsequent normal cleanup removes the remaining session directory.
	setLauncherSession(sess)
	setLauncherCleanupHook(func() { hookCalls++ })
	cleanupLauncherSessionsMode(true)
	if hookCalls != 1 {
		t.Fatalf("hookCalls after mainStopped=true = %d, want 1", hookCalls)
	}
	if _, err := os.Stat(sess.Root()); !os.IsNotExist(err) {
		t.Fatalf("session dir still present after mainStopped=true cleanup: err=%v", err)
	}
}

func TestWaitAndCleanupChildSkipsCleanupOnTimeout(t *testing.T) {
	sess := lazer.NewSessionCache(t.TempDir())
	if err := os.MkdirAll(sess.Root(), 0o755); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	if ok := waitAndCleanupChild(sess, done, 20*time.Millisecond); ok {
		t.Fatal("waitAndCleanupChild returned true on timeout")
	}
	if _, err := os.Stat(sess.Root()); err != nil {
		t.Fatalf("session dir removed while child still running: %v", err)
	}

	close(done)
	if ok := waitAndCleanupChild(sess, done, time.Second); !ok {
		t.Fatal("waitAndCleanupChild returned false after done closed")
	}
	if _, err := os.Stat(sess.Root()); !os.IsNotExist(err) {
		t.Fatalf("session dir still present after confirmed child exit: err=%v", err)
	}
}

func TestEvictLazerMaterializedSetsRespectsProtected(t *testing.T) {
	sess := lazer.NewSessionCache(t.TempDir())
	l := &launcher{
		bld:          newBuilder(),
		lazerSession: sess,
		timeMenu:     &timePopup{},
		selectWindow: &songSelectPopup{},
	}
	t.Cleanup(func() { _ = sess.Cleanup() })

	mkMap := func(dir string) {
		p := filepath.Join(sess.Root(), "beatmap-sets", dir)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// Build an order with old unprotected, protected, and newer unprotected entries.
	dirs := []string{"old-0", "prot-cur", "old-1", "prot-prev", "prot-pending", "prot-time", "prot-flight"}
	for i := 0; i < 20; i++ {
		dirs = append(dirs, "new-"+string(rune('a'+i)))
	}
	l.lazerMaterializedSets = make(map[string]bool)
	l.lazerMatMu.Lock()
	for _, d := range dirs {
		mkMap(d)
		l.noteLazerSetMaterializedLocked(d)
	}
	l.lazerMatMu.Unlock()

	cur := &beatmap.BeatMap{Dir: "prot-cur", BaseDir: filepath.Join(sess.Root(), "beatmap-sets", "prot-cur")}
	prev := &beatmap.BeatMap{Dir: "prot-prev", BaseDir: filepath.Join(sess.Root(), "beatmap-sets", "prot-prev")}
	pend := &beatmap.BeatMap{Dir: "prot-pending", BaseDir: filepath.Join(sess.Root(), "beatmap-sets", "prot-pending")}
	tm := &beatmap.BeatMap{Dir: "prot-time", BaseDir: filepath.Join(sess.Root(), "beatmap-sets", "prot-time")}
	l.bld.currentMap = cur
	l.selectWindow.prevMap = prev
	l.selectWindow.pendingPreviewMap = pend
	l.timeMenu.timeCMap = tm
	l.lazerMatInFlight = map[string][]func(error){"prot-flight": nil}

	l.evictLazerSets()

	protected := []string{"prot-cur", "prot-prev", "prot-pending", "prot-time", "prot-flight"}
	for _, d := range protected {
		if !l.lazerMaterializedSets[d] {
			t.Errorf("protected set %q was evicted from tracking", d)
		}
		if _, err := os.Stat(filepath.Join(sess.Root(), "beatmap-sets", d)); err != nil {
			t.Errorf("protected set dir %q removed from disk: %v", d, err)
		}
	}

	l.lazerMatMu.Lock()
	orderLen := len(l.lazerMatOrder)
	l.lazerMatMu.Unlock()
	if orderLen != maxLauncherMaterializedSets {
		t.Errorf("lazerMatOrder len = %d, want %d (all protected fit or unprotected available)", orderLen, maxLauncherMaterializedSets)
	}
	if l.lazerMaterializedSets["old-0"] || l.lazerMaterializedSets["old-1"] {
		t.Errorf("oldest unprotected sets were not evicted")
	}
	if _, err := os.Stat(filepath.Join(sess.Root(), "beatmap-sets", "old-0")); !os.IsNotExist(err) {
		t.Errorf("evicted set dir still on disk: err=%v", err)
	}
	if !l.lazerMaterializedSets["new-t"] {
		t.Errorf("newest unprotected set should be retained")
	}
}

func TestActivateBeatmapSourcePersistFlag(t *testing.T) {
	isolateLauncherConfig(t)
	seedPersistedShowLazerMaps(t, false)

	realmPath := filepath.Join(t.TempDir(), "client.realm")
	l, stable, lazerMap := newTestLauncherWithSources(realmPath)
	l.applyBeatmapSource(nil)
	// applyBeatmapSource above was called with ShowLazerMaps=false (fallback Stable).
	launcherConfig.ShowLazerMaps = false
	l.activeLazerSource = false
	l.beatmaps = l.stableBeatmaps
	l.bld.lazerRealm = ""

	l.activateBeatmapSource(true, false)
	if !l.activeLazerSource || l.bld.lazerRealm != realmPath || len(l.beatmaps) != 1 || l.beatmaps[0] != lazerMap {
		t.Fatalf("temporary Lazer activation did not switch session state: active=%v realm=%q maps=%v", l.activeLazerSource, l.bld.lazerRealm, l.beatmaps)
	}
	if launcherConfig.ShowLazerMaps || persistedShowLazerMaps(t) {
		t.Fatalf("persist=false overwrote ShowLazerMaps preference: cfg=%v disk=%v", launcherConfig.ShowLazerMaps, persistedShowLazerMaps(t))
	}

	// findMapByMD5 cross-source lookup is also a temporary switch.
	b, ok := l.findMapByMD5(stable.MD5)
	if !ok || b != stable {
		t.Fatalf("findMapByMD5(stable) = (%v, %v), want stable map", b, ok)
	}
	if l.activeLazerSource || launcherConfig.ShowLazerMaps {
		t.Fatalf("findMapByMD5 temporary switch set wrong active/pref source: %v/%v", l.activeLazerSource, launcherConfig.ShowLazerMaps)
	}

	l.activateBeatmapSource(true, true)
	if !l.activeLazerSource || !launcherConfig.ShowLazerMaps || !persistedShowLazerMaps(t) {
		t.Fatalf("persist=true did not persist ShowLazerMaps: active=%v cfg=%v", l.activeLazerSource, launcherConfig.ShowLazerMaps)
	}
}

func TestHandleDroppedFilesBufferedUntilSafe(t *testing.T) {
	l := &launcher{bld: newBuilder(), mapsLoaded: true}
	var batches [][]string
	l.droppedFilesHandler = func(names []string) {
		batches = append(batches, slices.Clone(names))
	}

	l.handleDropEventNames([]string{"a.osr"})
	if len(batches) != 1 {
		t.Fatalf("expected immediate dispatch when idle, got %d", len(batches))
	}

	pop := newLazerReplayPopup(l)
	l.lazerReplayPopup = pop
	l.popupStack = append(l.popupStack, pop)

	l.handleDropEventNames([]string{"b.osr", "c.osr"})
	if len(batches) != 1 || len(l.pendingDropNames) != 2 {
		t.Fatalf("drop while replay popup open was not buffered: batches=%d pending=%v", len(batches), l.pendingDropNames)
	}
	if l.flushPendingDrops() {
		t.Fatal("flushPendingDrops consumed while popup still open")
	}

	l.popupStack = nil
	if !l.flushPendingDrops() {
		t.Fatal("flushPendingDrops did not consume after popup closed")
	}
	if len(batches) != 2 || !slices.Equal(batches[1], []string{"b.osr", "c.osr"}) {
		t.Fatalf("unexpected replayed batches: %v", batches)
	}
	if l.flushPendingDrops() || len(batches) != 2 || len(l.pendingDropNames) != 0 {
		t.Fatalf("pending drops were consumed more than once: batches=%d pending=%v", len(batches), l.pendingDropNames)
	}

	l.mapsLoaded = false
	l.handleDropEventNames([]string{"d.osr"})
	if len(batches) != 2 || len(l.pendingDropNames) != 1 {
		t.Fatalf("drop while !mapsLoaded should be buffered: batches=%d pending=%v", len(batches), l.pendingDropNames)
	}
}

func TestCommitBeatmapLoadResultSkipsStableWhenNotLoaded(t *testing.T) {
	isolateLauncherConfig(t)
	stable := beatmap.NewBeatMap()
	stable.MD5 = "seed-stable"
	l := &launcher{
		bld:              newBuilder(),
		stableBeatmaps:   []*beatmap.BeatMap{stable},
		stableMapsLoaded: false,
	}

	res := l.loadBeatmaps("", "", false, true, false)
	if res.stableLoaded {
		t.Fatal("loadBeatmaps with loadStable=false reported stableLoaded=true")
	}

	l.commitBeatmapLoadResult(res)
	if len(l.stableBeatmaps) != 1 || l.stableBeatmaps[0] != stable {
		t.Fatalf("commitBeatmapLoadResult overwrote cached stableBeatmaps with %v", l.stableBeatmaps)
	}
	if l.stableMapsLoaded {
		t.Fatal("commitBeatmapLoadResult marked stableMapsLoaded=true for skipped stable load")
	}
}
