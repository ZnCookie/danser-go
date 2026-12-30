package launcher

import (
	"cmp"
	stdctx "context"
	"errors"
	"fmt"
	"log"
	"os"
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

// localizedWrapError pairs a cause with a localized sentinel without baking
// the translated sentinel text into the string at construction time. It matches
// both sentinel (via Is) and the underlying cause (via Unwrap).
type localizedWrapError struct {
	sentinel localizedError
	cause    error
}

func (e *localizedWrapError) Error() string {
	return e.sentinel.Error() + ": " + e.cause.Error()
}

func (e *localizedWrapError) Unwrap() error { return e.cause }

func (e *localizedWrapError) Is(target error) bool {
	t, ok := target.(localizedError)
	return ok && t == e.sentinel
}

var (
	errLazerRealmNotConfigured = localizedError{key: "Set the osu!lazer database file in Settings -> General to enable"}
	errLazerNoLocalReplay      = localizedError{key: "No local replay file for this score"}
	errLazerBeatmapUnavailable = localizedError{key: "The beatmap for this Lazer replay is not available"}
	errLazerRealmChanged       = localizedError{key: "osu!lazer database changed while loading beatmaps; try again"}
)

var (
	launcherSessionMu     sync.Mutex
	activeLauncherSession *lazer.SessionCache
	activeLauncherSignal  func()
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

func setLauncherSignalHook(fn func()) {
	launcherSessionMu.Lock()
	activeLauncherSignal = fn
	launcherSessionMu.Unlock()
}

// signalLauncherShutdown only triggers atomic state and context cancellation,
// so it is safe to call from a crashing background goroutine.
func signalLauncherShutdown() {
	launcherClosing.Store(true)

	launcherSessionMu.Lock()
	signal := activeLauncherSignal
	launcherSessionMu.Unlock()

	if signal != nil {
		signal()
	}
}

var closeLauncherAudio = bass.Close

// cleanupLauncherSessions releases background readers, BASS audio handles, and
// removes only the launcher's own session cache. Running child danser processes
// clean up their own session caches on exit (and the launcher's Wait goroutine
// cleans up as a fallback after Wait returns).
func cleanupLauncherSessions() {
	cleanupLauncherSessionsMode(true)
}

func cleanupLauncherSessionsMode(mainStopped bool) {
	launcherSessionMu.Lock()
	signal := activeLauncherSignal
	hook := activeLauncherHook
	activeLauncherSignal = nil
	activeLauncherHook = nil
	ls := activeLauncherSession
	activeLauncherSession = nil
	launcherSessionMu.Unlock()

	if signal != nil {
		signal()
	}

	if !mainStopped {
		log.Println("Main loop did not exit before timeout; skipping background disposal and session cache removal")
		if closeLauncherAudio != nil {
			closeLauncherAudio()
		}
		return
	}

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

// withChildSessionEnv passes both the child's session cache root and the
// ownership token that lets the child adopt (and later clean up) that root.
func withChildSessionEnv(environ []string, session *lazer.SessionCache) []string {
	out := withEnvOverride(environ, lazer.EnvSessionCacheDir, session.Root())
	return withEnvOverride(out, lazer.EnvSessionCacheToken, session.Token())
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

	// stamped records that buildLazerBeatmaps verified stamp against stampRealm
	// before and after building this index. Indexes that did not come from the
	// builder leave stamped false so publishing falls back to a live stat.
	stamped    bool
	stamp      lazerRealmStamp
	stampRealm string
}

// lazerRealmStamp identifies a specific client.realm file version so cached
// beatmap indexes are rebuilt when the Realm file is replaced or modified. It
// only records mtime and size, so a same-size replacement that preserves the
// mtime is not detected.
type lazerRealmStamp struct {
	exists  bool
	modTime time.Time
	size    int64
}

func lazerRealmFileStamp(realmPath string) lazerRealmStamp {
	info, err := os.Stat(realmPath)
	if err != nil {
		return lazerRealmStamp{}
	}
	return lazerRealmStamp{exists: true, modTime: info.ModTime(), size: info.Size()}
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
//
// The Realm file stamp is sampled before and after each build attempt. If the
// file changes during the build, the index is discarded and rebuilt so callers
// never publish an index built from an older file version under a newer stamp.
// A file that keeps changing fails with errLazerRealmChanged instead of
// returning a stale index.
func buildLazerBeatmaps(realmPath, cacheRoot string) (lazerBeatmapIndex, error) {
	return buildLazerBeatmapsStable(realmPath, cacheRoot, lazerRealmFileStamp, lazerBeatmapIndexBuilder)
}

const maxLazerBeatmapBuildAttempts = 3

// lazerBeatmapBuildRetryBaseDelay is the linear backoff base between index build
// retries after client.realm changed during a build. Package-level so tests can
// set it to 0.
var lazerBeatmapBuildRetryBaseDelay = 200 * time.Millisecond

// lazerBeatmapIndexBuilder is the raw single-attempt index builder. It is a
// variable so tests can simulate realm rewrites overlapping a build.
var lazerBeatmapIndexBuilder = buildLazerBeatmapsOnce

func buildLazerBeatmapsOnce(realmPath, cacheRoot string) (lazerBeatmapIndex, error) {
	if strings.TrimSpace(realmPath) == "" {
		return lazerBeatmapIndex{}, errLazerRealmNotConfigured
	}

	store, err := lazer.Open(realmPath, "")
	if err != nil {
		return lazerBeatmapIndex{}, err
	}

	idx, _, err := buildLazerBeatmapsFromStore(store, realmPath, cacheRoot)
	return idx, err
}

func buildLazerBeatmapsStable(realmPath, cacheRoot string, stamp func(string) lazerRealmStamp, build func(string, string) (lazerBeatmapIndex, error)) (lazerBeatmapIndex, error) {
	var lastErr error
	for attempt := range maxLazerBeatmapBuildAttempts {
		before := stamp(realmPath)
		idx, err := build(realmPath, cacheRoot)
		after := stamp(realmPath)

		if before != after {
			if err != nil {
				lastErr = &localizedWrapError{sentinel: errLazerRealmChanged, cause: err}
			} else {
				lastErr = errLazerRealmChanged
			}
			if attempt+1 < maxLazerBeatmapBuildAttempts {
				if delay := lazerBeatmapBuildRetryBaseDelay * time.Duration(attempt+1); delay > 0 {
					time.Sleep(delay)
				}
			}
			continue
		}
		if err != nil {
			return lazerBeatmapIndex{}, err
		}

		idx.stamped = true
		idx.stamp = before
		idx.stampRealm = realmPath
		return idx, nil
	}
	return lazerBeatmapIndex{}, lastErr
}

// buildLazerBeatmapsFromStore builds the UI index and returns the exact slice of
// loadable lazer.Beatmap records backing it (non-hidden, non-deleted, mode 0,
// present and parseable .osu). Replay matching uses this same set so the replay
// list never offers maps that selection cannot load.
func buildLazerBeatmapsFromStore(store *lazer.Store, realmPath, cacheRoot string) (lazerBeatmapIndex, []lazer.Beatmap, error) {
	raw, err := store.BeatmapSummaries(true, false)
	if err != nil {
		return lazerBeatmapIndex{}, nil, err
	}

	maps := make([]*beatmap.BeatMap, 0, len(raw))
	loadable := make([]lazer.Beatmap, 0, len(raw))
	sets := make(map[string]lazerSetSource, len(raw))
	bgPaths := make(map[string]string, len(raw))
	for _, bm := range raw {
		if bm.Hidden {
			continue
		}
		bMap, err := lazer.LoadBeatmapSummary(cacheRoot, bm)
		if err != nil {
			log.Printf("Skipping osu!lazer beatmap %q (%s): %v", bm.DifficultyName, bm.OSU.Filename, err)
			continue
		}

		maps = append(maps, bMap)
		loadable = append(loadable, bm)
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
	}, loadable, nil
}

func materializeLazerSet(ctx stdctx.Context, src lazerSetSource, cacheRoot string) error {
	if ctx == nil {
		ctx = stdctx.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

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

	_, err = lazer.MaterializeBeatmapSetContext(ctx, cacheRoot, *set)
	return err
}

func (l *launcher) resetLazerMatGenLocked() {
	if l.lazerMatCancel != nil {
		l.lazerMatCancel()
	}
	l.lazerMatCtx, l.lazerMatCancel = stdctx.WithCancel(l.bgContext())
	l.lazerMaterializedSets = make(map[string]bool)
	l.lazerMatInFlight = nil
	// Keep lazerMatOrder so previously materialized cache directories are still
	// tracked for eviction above maxLauncherMaterializedSets.
	l.lazerMatGen++
}

func (l *launcher) lazerMatContextLocked() stdctx.Context {
	if l.lazerMatCtx != nil {
		return l.lazerMatCtx
	}
	return l.bgContext()
}

func (l *launcher) setLazerBeatmapIndex(realmPath string, idx lazerBeatmapIndex) {
	l.lazerBeatmaps = idx.maps
	l.lazerMapsRealm = realmPath
	if idx.stamped && idx.stampRealm == realmPath {
		// The builder already verified this stamp before and after parsing.
		// Re-stat'ing here could pair an old index with a newer file version.
		l.lazerMapsStamp = idx.stamp
	} else {
		l.lazerMapsStamp = lazerRealmFileStamp(realmPath)
	}
	l.lazerMapsErr = nil

	l.lazerMatMu.Lock()
	l.lazerSetSources = idx.sets
	l.lazerBgPaths = idx.bgPaths
	l.resetLazerMatGenLocked()
	l.lazerMatMu.Unlock()
	l.evictLazerSets()
}

func (l *launcher) clearLazerBeatmaps() {
	l.lazerBeatmaps = nil
	l.lazerMapsRealm = ""
	l.lazerMapsStamp = lazerRealmStamp{}

	l.lazerMatMu.Lock()
	l.lazerSetSources = nil
	l.lazerBgPaths = nil
	l.resetLazerMatGenLocked()
	l.lazerMatMu.Unlock()
	l.evictLazerSets()
}

// lazerMapsNeedRebuild reports whether the cached Lazer beatmap index is
// missing, belongs to another realm path, or was built from an older version
// of the current Realm file. It uses the same file stamp that
// buildLazerBeatmaps verifies before and after parsing.
func (l *launcher) lazerMapsNeedRebuild(realmPath string) bool {
	if l.lazerBeatmaps == nil || l.lazerMapsRealm != realmPath {
		return true
	}
	return l.lazerMapsStamp != lazerRealmFileStamp(realmPath)
}

// lazerReplaySelectionNeedsMaps reports whether replay selection needs to build
// a Lazer beatmap index first. Unlike lazerMapsNeedRebuild, it deliberately
// ignores Realm stamp changes when a non-nil index for the same realm path is
// already cached so clicking replays does not re-index the whole library after
// unrelated osu!lazer database writes.
func (l *launcher) lazerReplaySelectionNeedsMaps(realmPath string) bool {
	return l.lazerBeatmaps == nil || l.lazerMapsRealm != realmPath
}

const maxLauncherMaterializedSets = 16

func (l *launcher) noteLazerSetMaterializedLocked(setDir string) {
	if l.lazerMaterializedSets == nil {
		l.lazerMaterializedSets = make(map[string]bool)
	}
	for i, d := range l.lazerMatOrder {
		if d == setDir {
			l.lazerMatOrder = append(l.lazerMatOrder[:i], l.lazerMatOrder[i+1:]...)
			break
		}
	}
	l.lazerMatOrder = append(l.lazerMatOrder, setDir)
	l.lazerMaterializedSets[setDir] = true
}

func (l *launcher) protectedLazerSetDirs() map[string]bool {
	protected := make(map[string]bool)
	add := func(m *beatmap.BeatMap) {
		if m != nil && m.BaseDir != "" && m.Dir != "" {
			protected[m.Dir] = true
		}
	}
	if l.bld != nil {
		add(l.bld.currentMap)
	}
	if l.selectWindow != nil {
		add(l.selectWindow.prevMap)
		add(l.selectWindow.pendingPreviewMap)
	}
	if l.timeMenu != nil {
		add(l.timeMenu.timeCMap)
	}
	return protected
}

// evictLazerSets removes the oldest unprotected materialized sets above the
// retention limit. It runs on the main thread (or in tests on one goroutine) so
// reading current preview/map pointers is race-free; os.RemoveAll runs after
// releasing lazerMatMu.
func (l *launcher) evictLazerSets() {
	protected := l.protectedLazerSetDirs()

	l.lazerMatMu.Lock()
	for dir := range l.lazerMatInFlight {
		protected[dir] = true
	}

	var evicted []string
	for len(l.lazerMatOrder) > maxLauncherMaterializedSets {
		removed := false
		for i, dir := range l.lazerMatOrder {
			if protected[dir] {
				continue
			}
			l.lazerMatOrder = append(l.lazerMatOrder[:i], l.lazerMatOrder[i+1:]...)
			delete(l.lazerMaterializedSets, dir)
			evicted = append(evicted, dir)
			removed = true
			break
		}
		if !removed {
			break
		}
	}
	l.lazerMatMu.Unlock()

	if len(evicted) > 0 {
		cacheRoot := l.lazerCacheRoot()
		for _, dir := range evicted {
			if err := os.RemoveAll(filepath.Join(cacheRoot, "beatmap-sets", dir)); err != nil {
				log.Printf("Failed to evict Lazer materialized set %s: %v", dir, err)
			}
		}
	}
}

func (l *launcher) markLazerSetMaterialized(setDir string) {
	if setDir == "" {
		return
	}

	l.lazerMatMu.Lock()
	l.noteLazerSetMaterializedLocked(setDir)
	l.lazerMatMu.Unlock()
	l.evictLazerSets()
}

func (l *launcher) markLazerSetMaterializedIfGen(setDir string, gen uint64) {
	if setDir == "" {
		return
	}

	l.lazerMatMu.Lock()
	if l.lazerMatGen == gen {
		l.noteLazerSetMaterializedLocked(setDir)
	}
	l.lazerMatMu.Unlock()
	l.evictLazerSets()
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
	return l.ensureLazerBeatmapMaterializedContext(l.bgContext(), bMap)
}

func (l *launcher) ensureLazerBeatmapMaterializedContext(ctx stdctx.Context, bMap *beatmap.BeatMap) error {
	if bMap == nil || bMap.BaseDir == "" {
		return nil
	}
	if ctx == nil {
		ctx = stdctx.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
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

	if err := materializeLazerSet(ctx, src, l.lazerCacheRoot()); err != nil {
		return err
	}

	l.lazerMatMu.Lock()
	if l.lazerMatGen == gen {
		l.noteLazerSetMaterializedLocked(bMap.Dir)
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
	matCtx := l.lazerMatContextLocked()
	setDir := bMap.Dir
	l.lazerMatMu.Unlock()

	cacheRoot := l.lazerCacheRoot()

	goroutines.RunOS(func() {
		err := materializeLazerSet(matCtx, src, cacheRoot)

		l.lazerMatMu.Lock()
		var cbs []func(error)
		if l.lazerMatGen == gen {
			if err == nil {
				l.noteLazerSetMaterializedLocked(setDir)
			}
			cbs = l.lazerMatInFlight[setDir]
			delete(l.lazerMatInFlight, setDir)
		}
		l.lazerMatMu.Unlock()

		if len(cbs) == 0 {
			return
		}

		goroutines.CallNonBlockMain(func() {
			l.evictLazerSets()
			for _, cb := range cbs {
				cb(err)
			}
		})
	})
}

func (l *launcher) currentLazerRealmPath() string {
	return getLazerRealmPath(l.currentConfig)
}

// handleRealmPathChange detects an edited or profile-switched realm path and
// reloads or republishes the appropriate source on the main thread.
func (l *launcher) handleRealmPathChange() {
	realmPath := l.currentLazerRealmPath()
	if realmPath == l.lazerRealmPath {
		return
	}

	l.lazerRealmPath = realmPath
	l.clearLazerBeatmaps()
	l.lazerMapsErr = nil
	l.lazerLoadSeq++

	if launcherConfig.ShowLazerMaps {
		if strings.TrimSpace(realmPath) == "" {
			l.switchBeatmapSource(false)
		} else {
			l.switchBeatmapSource(true)
		}
		return
	}

	// ShowLazerMaps is off, but a temporary Lazer replay source may still be
	// active (and is now stale after clearLazerBeatmaps). Republish the Stable
	// source and reconcile/sync selection.
	l.applyBeatmapSource(nil)
	l.reconcileSelectedMap()
	l.syncSelectWindow()
}

// applyBeatmapSource publishes the active map list and builder realm. Callers
// on the main thread should follow it with reconcileSelectedMap so an existing
// selection is preserved by MD5 or cleared when unavailable.
func (l *launcher) applyBeatmapSource(loadErr error) {
	if launcherConfig.ShowLazerMaps && loadErr == nil && l.lazerBeatmaps != nil {
		l.activeLazerSource = true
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
			l.lazerMapsErr = nil
			saveLauncherConfig()
		} else if loadErr != nil {
			// Configured but this load failed: preserve the toggle and its
			// persisted state, and surface the error for the launcher UI.
			l.lazerMapsErr = loadErr
		}
		// When loadErr is nil, l.lazerBeatmaps is unexpectedly nil with no
		// reported error; keep any existing lazerMapsErr rather than fabricating
		// or clearing one, and still fall back to Stable below.
	}

	l.activeLazerSource = false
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

// activateBeatmapSource switches the active session source to an already-loaded
// list without rebuilding beatmap lists. When persist is false (temporary replay
// selection), launcherConfig.ShowLazerMaps and launcher.json are left untouched.
// Must be called on the main thread.
func (l *launcher) activateBeatmapSource(showLazer bool, persist bool) {
	if l.selectWindow != nil {
		l.selectWindow.stopPreview()
	}
	if l.mapsLoaded {
		l.lazerLoadSeq++
	}
	l.activeLazerSource = showLazer
	if showLazer {
		l.beatmaps = l.lazerBeatmaps
		l.bld.lazerRealm = l.lazerMapsRealm
	} else {
		l.beatmaps = l.stableBeatmaps
		l.bld.lazerRealm = ""
	}

	if persist {
		launcherConfig.ShowLazerMaps = showLazer
		saveLauncherConfig()
	}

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

	if l.activeLazerSource {
		for _, bMap := range l.stableBeatmaps {
			if strings.EqualFold(bMap.MD5, md5) {
				l.activateBeatmapSource(false, false)
				return bMap, true
			}
		}
		return nil, false
	}

	for _, bMap := range l.lazerBeatmaps {
		if strings.EqualFold(bMap.MD5, md5) {
			l.activateBeatmapSource(true, false)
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
		if !l.stableMapsLoaded {
			l.activeLazerSource = false
			l.ensureStableMapsLoaded(func() {
				l.applyBeatmapSource(nil)
				l.reconcileSelectedMap()
				l.syncSelectWindow()
			})
			return
		}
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

	if !l.lazerMapsNeedRebuild(realmPath) {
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
				if errors.Is(loadErr, errLazerRealmChanged) && l.lazerBeatmaps != nil && l.lazerMapsRealm == realmPath {
					// The Realm file kept changing during this refresh. Keep the
					// previously cached index for the same realm path on screen
					// and leave the current selection untouched; surface the
					// error via the non-destructive Lazer load error indicator.
					// Keep lazerMapsStamp unchanged so a later switch/retry still
					// sees the stamp mismatch and rebuilds.
					log.Printf("Keeping cached Lazer index after repeated realm changes for %s: %v", realmPath, loadErr)
					l.applyBeatmapSource(nil)
					l.syncSelectWindow()
					l.lazerMapsErr = loadErr
					l.mapsLoaded = true
					return
				}
				l.clearLazerBeatmaps()
				l.lazerMapsErr = loadErr
				if !l.stableMapsLoaded {
					// Lazer failed while Stable was never loaded: load Stable
					// first and publish the fallback list from the callback.
					// Publishing the empty list here would reconcile against no
					// maps and clear the selected map and replay.
					l.ensureStableMapsLoaded(func() {
						l.applyBeatmapSource(loadErr)
						l.reconcileSelectedMap()
						l.syncSelectWindow()
						l.mapsLoaded = true
					})
					return
				}
				l.applyBeatmapSource(loadErr)
				l.reconcileSelectedMap()
				l.syncSelectWindow()
				l.mapsLoaded = true
				return
			}
			l.setLazerBeatmapIndex(realmPath, idx)

			l.applyBeatmapSource(loadErr)
			l.reconcileSelectedMap()
			l.syncSelectWindow()
			l.mapsLoaded = true
		})
	})
}

func (l *launcher) signalShutdown() {
	launcherClosing.Store(true)
	l.shuttingDown.Store(true)
	l.cancelPendingWatchLaunch()
	l.cancelBg()
}

func (l *launcher) disposeBeforeSessionCleanup() {
	if l == nil {
		return
	}
	l.shuttingDown.Store(true)
	l.cancelPendingWatchLaunch()
	l.cancelBg()
	if l.selectWindow != nil {
		l.selectWindow.stopPreview()
	}
	if l.bg != nil {
		l.bg.DisposeWithTimeout(time.Second)
	}
	if l.timeMenu != nil {
		l.timeMenu.cancelGraphLoad()
		l.timeMenu.waitPendingLoads(time.Second)
	}
}
