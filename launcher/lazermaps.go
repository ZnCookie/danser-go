package launcher

import (
	"cmp"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wieku/danser-go/app/beatmap"
	"github.com/wieku/danser-go/app/beatmap/difficulty"
	"github.com/wieku/danser-go/app/i18n"
	"github.com/wieku/danser-go/app/lazer"
	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/framework/bass"
	"github.com/wieku/danser-go/framework/env"
	"github.com/wieku/danser-go/framework/goroutines"
)

// localizedError wraps an English i18n key so Error() always reflects the
// active UI language when cached across live language switches.
type localizedError struct {
	key string
}

func (e localizedError) Error() string {
	return i18n.T(e.key)
}

var (
	errLazerRealmNotConfigured = localizedError{key: "Set the osu!lazer database file in Settings -> General to enable"}
	errLazerNoLocalReplay      = localizedError{key: "No local replay file for this score"}
	errLazerBeatmapUnavailable = localizedError{key: "The beatmap for this Lazer replay is not available"}
)

var (
	launcherSessionMu     sync.Mutex
	activeLauncherSession *lazer.SessionCache
	activeLauncherHook    func()
)

func setLauncherSession(s *lazer.SessionCache) {
	launcherSessionMu.Lock()
	activeLauncherSession = s
	launcherSessionMu.Unlock()
}

func setLauncherCleanupHook(fn func()) {
	launcherSessionMu.Lock()
	activeLauncherHook = fn
	launcherSessionMu.Unlock()
}

var closeLauncherAudio = bass.Close

// cleanupLauncherSessions releases background readers, BASS audio handles, and
// removes only the launcher's own session cache. Running child danser processes
// clean up their own session caches on exit (and the launcher's Wait goroutine
// cleans up as a fallback after Wait returns).
func cleanupLauncherSessions() {
	launcherSessionMu.Lock()
	hook := activeLauncherHook
	activeLauncherHook = nil
	ls := activeLauncherSession
	activeLauncherSession = nil
	launcherSessionMu.Unlock()

	if hook != nil {
		hook()
	}

	if closeLauncherAudio != nil {
		closeLauncherAudio()
	}

	if ls != nil {
		if err := ls.Cleanup(); err != nil {
			log.Println("Failed to clean up launcher osu!lazer session cache:", err)
		}
	}
}

func withEnvOverride(environ []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(environ)+1)
	replaced := false
	for _, entry := range environ {
		isMatch := strings.HasPrefix(entry, prefix)
		if !isMatch && runtime.GOOS == "windows" {
			if eq := strings.IndexByte(entry, '='); eq >= 0 && strings.EqualFold(entry[:eq], key) {
				isMatch = true
			}
		}
		if isMatch {
			if !replaced {
				out = append(out, prefix+value)
				replaced = true
			}
			continue
		}
		out = append(out, entry)
	}
	if !replaced {
		out = append(out, prefix+value)
	}
	return out
}

type lazerSetSource struct {
	realmPath string
	setID     string
	setHash   string
}

type lazerBeatmapIndex struct {
	maps    []*beatmap.BeatMap
	sets    map[string]lazerSetSource // keyed by bMap.Dir (set key)
	bgPaths map[string]string         // keyed by lazerBeatmapKey(bMap) -> read-only source path in <lazer>/files/...
}

func lazerBeatmapKey(bMap *beatmap.BeatMap) string {
	return bMap.Dir + "\x00" + bMap.File
}

// lazerCacheRoot returns the fallback shared cache root for materialized
// osu!lazer beatmap sets when no session cache is attached.
func lazerCacheRoot() string {
	return lazer.CacheRoot(env.DataDir())
}

func (l *launcher) lazerCacheRoot() string {
	if l != nil && l.lazerSession != nil {
		return l.lazerSession.Root()
	}
	return lazer.CacheRoot(env.DataDir())
}

func getLazerRealmPath(cfg *settings.Config) string {
	if cfg == nil || cfg.General == nil {
		return ""
	}

	return cfg.General.GetLazerRealmPath()
}

// buildLazerBeatmaps opens the osu!lazer realm at realmPath and parses each
// osu!standard beatmap summary directly from read-only source files without
// creating any files or directories under cacheRoot. Individual failures are
// logged and skipped so one broken map does not hide the rest of the library.
func buildLazerBeatmaps(realmPath, cacheRoot string) (lazerBeatmapIndex, error) {
	if strings.TrimSpace(realmPath) == "" {
		return lazerBeatmapIndex{}, errLazerRealmNotConfigured
	}

	store, err := lazer.Open(realmPath, "")
	if err != nil {
		return lazerBeatmapIndex{}, err
	}

	raw, err := store.BeatmapSummaries(true, false)
	if err != nil {
		return lazerBeatmapIndex{}, err
	}

	maps := make([]*beatmap.BeatMap, 0, len(raw))
	sets := make(map[string]lazerSetSource, len(raw))
	bgPaths := make(map[string]string, len(raw))
	for _, bm := range raw {
		bMap, err := lazer.LoadBeatmapSummary(cacheRoot, bm)
		if err != nil {
			log.Printf("Skipping osu!lazer beatmap %q (%s): %v", bm.DifficultyName, bm.OSU.Filename, err)
			continue
		}

		maps = append(maps, bMap)
		if _, exists := sets[bMap.Dir]; !exists {
			sets[bMap.Dir] = lazerSetSource{
				realmPath: realmPath,
				setID:     bm.SetID,
				setHash:   bm.SetHash,
			}
		}
		if bm.Background.Path != "" {
			bgPaths[lazerBeatmapKey(bMap)] = bm.Background.Path
		}
	}

	slices.SortFunc(maps, func(a, b *beatmap.BeatMap) int {
		return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})

	return lazerBeatmapIndex{
		maps:    maps,
		sets:    sets,
		bgPaths: bgPaths,
	}, nil
}

func materializeLazerSet(src lazerSetSource, cacheRoot string) error {
	store, err := lazer.Open(src.realmPath, "")
	if err != nil {
		return err
	}

	set, err := store.FindBeatmapSet(src.setID, src.setHash)
	if err != nil {
		return err
	}
	if set == nil {
		return fmt.Errorf("osu!lazer beatmap set %q not found", src.setID)
	}

	_, err = lazer.MaterializeBeatmapSet(cacheRoot, *set)
	return err
}

func (l *launcher) setLazerBeatmapIndex(realmPath string, idx lazerBeatmapIndex) {
	l.lazerBeatmaps = idx.maps
	l.lazerMapsRealm = realmPath
	l.lazerMapsErr = nil

	l.lazerMatMu.Lock()
	l.lazerSetSources = idx.sets
	l.lazerBgPaths = idx.bgPaths
	l.lazerMaterializedSets = make(map[string]bool)
	l.lazerMatInFlight = nil
	l.lazerMatGen++
	l.lazerMatMu.Unlock()
}

func (l *launcher) clearLazerBeatmaps() {
	l.lazerBeatmaps = nil
	l.lazerMapsRealm = ""

	l.lazerMatMu.Lock()
	l.lazerSetSources = nil
	l.lazerBgPaths = nil
	l.lazerMaterializedSets = nil
	l.lazerMatInFlight = nil
	l.lazerMatGen++
	l.lazerMatMu.Unlock()
}

func (l *launcher) markLazerSetMaterialized(setDir string) {
	if setDir == "" {
		return
	}

	l.lazerMatMu.Lock()
	if l.lazerMaterializedSets == nil {
		l.lazerMaterializedSets = make(map[string]bool)
	}
	l.lazerMaterializedSets[setDir] = true
	l.lazerMatMu.Unlock()
}

func (l *launcher) markLazerSetMaterializedIfGen(setDir string, gen uint64) {
	if setDir == "" {
		return
	}

	l.lazerMatMu.Lock()
	if l.lazerMatGen == gen {
		if l.lazerMaterializedSets == nil {
			l.lazerMaterializedSets = make(map[string]bool)
		}
		l.lazerMaterializedSets[setDir] = true
	}
	l.lazerMatMu.Unlock()
}

// resolveBeatmapBgPath resolves bMap.Bg safely within bMap's directory via
// GetRelatedFile (case-insensitive) with a containment-checked fallback.
func resolveBeatmapBgPath(bMap *beatmap.BeatMap) string {
	if bMap == nil || strings.TrimSpace(bMap.Bg) == "" {
		return ""
	}
	if resolved, err := bMap.GetRelatedFile(bMap.Bg); err == nil {
		return resolved
	}
	candidate := bMap.GetPath(bMap.Bg)
	if rel, err := filepath.Rel(bMap.GetPath(""), candidate); err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return candidate
	}
	return ""
}

func (l *launcher) resolveLazerThumbnailPath(bMap *beatmap.BeatMap) string {
	if bMap == nil {
		return ""
	}

	if bMap.BaseDir != "" {
		l.lazerMatMu.Lock()
		bgPath := l.lazerBgPaths[lazerBeatmapKey(bMap)]
		l.lazerMatMu.Unlock()
		if bgPath != "" {
			return bgPath
		}
	}

	return resolveBeatmapBgPath(bMap)
}

func (l *launcher) isLazerSetMaterialized(bMap *beatmap.BeatMap) bool {
	if bMap == nil || bMap.BaseDir == "" {
		return true
	}

	l.lazerMatMu.Lock()
	defer l.lazerMatMu.Unlock()
	if l.lazerMaterializedSets[bMap.Dir] {
		return true
	}
	_, ok := l.lazerSetSources[bMap.Dir]
	return !ok
}

func (l *launcher) ensureLazerBeatmapMaterialized(bMap *beatmap.BeatMap) error {
	if bMap == nil || bMap.BaseDir == "" {
		return nil
	}

	l.lazerMatMu.Lock()
	if l.lazerMaterializedSets[bMap.Dir] {
		l.lazerMatMu.Unlock()
		return nil
	}
	src, ok := l.lazerSetSources[bMap.Dir]
	gen := l.lazerMatGen
	l.lazerMatMu.Unlock()

	if !ok {
		return nil
	}

	if err := materializeLazerSet(src, l.lazerCacheRoot()); err != nil {
		return err
	}

	l.lazerMatMu.Lock()
	if l.lazerMatGen == gen {
		if l.lazerMaterializedSets == nil {
			l.lazerMaterializedSets = make(map[string]bool)
		}
		l.lazerMaterializedSets[bMap.Dir] = true
	}
	l.lazerMatMu.Unlock()
	return nil
}

// ensureLazerBeatmapMaterializedAsync materializes bMap's set off the main
// thread and delivers onReady back on the main thread via CallNonBlockMain.
// Already-materialized or non-Lazer maps invoke onReady(nil) synchronously.
// Concurrent requests for the same set are coalesced into a single job.
func (l *launcher) ensureLazerBeatmapMaterializedAsync(bMap *beatmap.BeatMap, onReady func(error)) {
	if bMap == nil || bMap.BaseDir == "" {
		if onReady != nil {
			onReady(nil)
		}
		return
	}

	l.lazerMatMu.Lock()
	if l.lazerMaterializedSets[bMap.Dir] {
		l.lazerMatMu.Unlock()
		if onReady != nil {
			onReady(nil)
		}
		return
	}
	src, ok := l.lazerSetSources[bMap.Dir]
	if !ok {
		l.lazerMatMu.Unlock()
		if onReady != nil {
			onReady(nil)
		}
		return
	}

	if l.lazerMatInFlight == nil {
		l.lazerMatInFlight = make(map[string][]func(error))
	}
	if callbacks, inFlight := l.lazerMatInFlight[bMap.Dir]; inFlight {
		if onReady != nil {
			l.lazerMatInFlight[bMap.Dir] = append(callbacks, onReady)
		}
		l.lazerMatMu.Unlock()
		return
	}

	var callbacks []func(error)
	if onReady != nil {
		callbacks = []func(error){onReady}
	}
	l.lazerMatInFlight[bMap.Dir] = callbacks
	gen := l.lazerMatGen
	setDir := bMap.Dir
	l.lazerMatMu.Unlock()

	cacheRoot := l.lazerCacheRoot()

	goroutines.RunOS(func() {
		err := materializeLazerSet(src, cacheRoot)

		l.lazerMatMu.Lock()
		var cbs []func(error)
		if l.lazerMatGen == gen {
			if err == nil {
				if l.lazerMaterializedSets == nil {
					l.lazerMaterializedSets = make(map[string]bool)
				}
				l.lazerMaterializedSets[setDir] = true
			}
			cbs = l.lazerMatInFlight[setDir]
			delete(l.lazerMatInFlight, setDir)
		}
		l.lazerMatMu.Unlock()

		if len(cbs) == 0 {
			return
		}

		goroutines.CallNonBlockMain(func() {
			for _, cb := range cbs {
				cb(err)
			}
		})
	})
}

func (l *launcher) currentLazerRealmPath() string {
	return getLazerRealmPath(l.currentConfig)
}

// applyBeatmapSource publishes the active map list and builder realm. Callers
// on the main thread should follow it with reconcileSelectedMap so an existing
// selection is preserved by MD5 or cleared when unavailable.
func (l *launcher) applyBeatmapSource(loadErr error) {
	if launcherConfig.ShowLazerMaps && loadErr == nil && l.lazerBeatmaps != nil {
		l.beatmaps = l.lazerBeatmaps
		l.bld.lazerRealm = l.lazerMapsRealm
		return
	}

	// Lazer is enabled but could not be presented. Every fallback shows the
	// Stable list for this session and clears the builder realm. Whether the
	// persisted toggle is also turned off depends on why Lazer is unavailable:
	// an empty/unconfigured realm path makes enabling Lazer meaningless, so the
	// choice is turned off and saved; a configured realm that only failed to
	// load this time (busy/locked realm, transient I/O, parse error, or a nil
	// result without an error) must keep the user's checked preference and
	// must not persist ShowLazerMaps=false, so a restart or a manual retry does
	// not silently disable Lazer maps.
	if launcherConfig.ShowLazerMaps {
		notConfigured := errors.Is(loadErr, errLazerRealmNotConfigured) ||
			strings.TrimSpace(l.currentLazerRealmPath()) == ""

		if notConfigured {
			launcherConfig.ShowLazerMaps = false
			saveLauncherConfig()
			if loadErr != nil {
				l.lazerMapsErr = loadErr
			}
		} else if loadErr != nil {
			// Configured but this load failed: preserve the toggle and its
			// persisted state, and surface the error for the launcher UI.
			l.lazerMapsErr = loadErr
		}
		// When loadErr is nil, l.lazerBeatmaps is unexpectedly nil with no
		// reported error; keep any existing lazerMapsErr rather than fabricating
		// or clearing one, and still fall back to Stable below.
	}

	l.beatmaps = l.stableBeatmaps
	l.bld.lazerRealm = ""
}

// reconcileSelectedMap keeps the current selection when its MD5 is present in
// the active list, updating the pointer in place, and clears it otherwise.
// Must be called on the main thread.
func (l *launcher) reconcileSelectedMap() {
	if l.bld.currentMap == nil {
		return
	}

	md5 := l.bld.currentMap.MD5
	for _, bMap := range l.beatmaps {
		if strings.EqualFold(bMap.MD5, md5) {
			if bMap != l.bld.currentMap {
				l.bld.currentMap = bMap
				l.prevMap = nil
				if l.selectWindow != nil && l.selectWindow.prevMap != bMap {
					l.selectWindow.stopPreview()
				}
			}
			if !l.isLazerSetMaterialized(bMap) {
				l.ensureLazerBeatmapMaterializedAsync(bMap, func(err error) {
					if err != nil {
						log.Printf("Failed to materialize selected beatmap: %v", err)
						return
					}
					if l.bld.currentMap == bMap {
						l.prevMap = nil
					}
				})
			}
			return
		}
	}

	l.resetSelectedMap()
}

func (l *launcher) resetSelectedMap() {
	if l.selectWindow != nil {
		l.selectWindow.stopPreview()
	}

	l.bld.removeReplay()
	l.bld.baseDiff.RemoveMod(^difficulty.None)
	l.bld.diff.RemoveMod(^difficulty.None)
	l.bld.currentMap = nil
	l.bld.replayPath = ""
	l.bld.knockoutReplays = nil
	l.knockoutManager = nil
	if l.bg != nil {
		l.bg.ClearBackground()
	}
	l.prevMap = nil
}

// activateBeatmapSource switches to an already-loaded source without rebuilding
// any beatmap lists. It is used when a replay matches a map from the inactive
// source. Must be called on the main thread.
func (l *launcher) activateBeatmapSource(showLazer bool) {
	if l.selectWindow != nil {
		l.selectWindow.stopPreview()
	}
	if l.mapsLoaded {
		l.lazerLoadSeq++
	}
	if showLazer {
		launcherConfig.ShowLazerMaps = true
		l.beatmaps = l.lazerBeatmaps
		l.bld.lazerRealm = l.lazerMapsRealm
	} else {
		launcherConfig.ShowLazerMaps = false
		l.beatmaps = l.stableBeatmaps
		l.bld.lazerRealm = ""
	}

	saveLauncherConfig()

	l.syncSelectWindow()
}

// findMapByMD5 searches the active list first, then the other loaded source,
// activating the matching source when needed. It returns (nil, false) when the
// MD5 is not present in either loaded list.
func (l *launcher) findMapByMD5(md5 string) (*beatmap.BeatMap, bool) {
	if strings.TrimSpace(md5) == "" {
		return nil, false
	}

	for _, bMap := range l.beatmaps {
		if strings.EqualFold(bMap.MD5, md5) {
			return bMap, true
		}
	}

	if launcherConfig.ShowLazerMaps {
		for _, bMap := range l.stableBeatmaps {
			if strings.EqualFold(bMap.MD5, md5) {
				l.activateBeatmapSource(false)
				return bMap, true
			}
		}
		return nil, false
	}

	for _, bMap := range l.lazerBeatmaps {
		if strings.EqualFold(bMap.MD5, md5) {
			l.activateBeatmapSource(true)
			return bMap, true
		}
	}

	return nil, false
}

func (l *launcher) syncSelectWindow() {
	if l.selectWindow != nil {
		l.selectWindow.setBeatmaps(l.beatmaps)
	}
}

// switchBeatmapSource toggles between stable and Lazer beatmaps, persisting the
// choice in launcher.json. Lazer loading runs off the main thread with the
// splash screen shown while reading summaries from Realm.
func (l *launcher) switchBeatmapSource(showLazer bool) {
	if l.bld.currentMap == nil {
		l.resetSelectedMap()
	} else if l.selectWindow != nil {
		l.selectWindow.stopPreview()
	}

	l.lazerLoadSeq++
	launcherConfig.ShowLazerMaps = showLazer
	saveLauncherConfig()

	if !showLazer {
		l.lazerMapsErr = nil
		l.applyBeatmapSource(nil)
		l.reconcileSelectedMap()
		l.syncSelectWindow()
		return
	}

	realmPath := l.currentLazerRealmPath()
	if strings.TrimSpace(realmPath) == "" {
		l.clearLazerBeatmaps()
		l.applyBeatmapSource(errLazerRealmNotConfigured)
		l.reconcileSelectedMap()
		l.syncSelectWindow()
		return
	}

	if l.lazerBeatmaps != nil && l.lazerMapsRealm == realmPath {
		l.lazerMapsErr = nil
		l.applyBeatmapSource(nil)
		l.reconcileSelectedMap()
		l.syncSelectWindow()
		return
	}

	seq := l.lazerLoadSeq
	cacheRoot := l.lazerCacheRoot()
	l.lazerMapsErr = nil
	l.mapsLoaded = false
	l.setSplashText(i18n.T("Loading Lazer maps...\nThis may take a while..."))

	goroutines.RunOS(func() {
		idx, loadErr := buildLazerBeatmaps(realmPath, cacheRoot)

		goroutines.CallNonBlockMain(func() {
			if seq != l.lazerLoadSeq {
				return
			}

			if loadErr != nil {
				l.clearLazerBeatmaps()
				l.lazerMapsErr = loadErr
			} else {
				l.setLazerBeatmapIndex(realmPath, idx)
			}

			l.applyBeatmapSource(loadErr)
			l.reconcileSelectedMap()
			l.syncSelectWindow()
			l.mapsLoaded = true
		})
	})
}

func (l *launcher) disposeBeforeSessionCleanup() {
	if l == nil {
		return
	}
	l.shuttingDown.Store(true)
	l.cancelPendingWatchLaunch()
	if l.selectWindow != nil {
		l.selectWindow.stopPreview()
	}
	if l.bg != nil {
		l.bg.DisposeWithTimeout(time.Second)
	}
	if l.timeMenu != nil {
		l.timeMenu.waitPendingLoads(time.Second)
	}
}
