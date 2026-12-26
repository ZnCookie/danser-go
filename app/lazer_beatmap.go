package app

import (
	"errors"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/wieku/danser-go/app/beatmap"
	"github.com/wieku/danser-go/app/i18n"
	"github.com/wieku/danser-go/app/lazer"
	"github.com/wieku/danser-go/app/skin"
	"github.com/wieku/danser-go/framework/env"
)

var (
	lazerSessionMu       sync.Mutex
	appLazerSession      *lazer.SessionCache
	lazerOrphanCleanOnce sync.Once
)

// initLazerSession initializes the process-scoped lazy session cache for
// osu!lazer materialization. If DANSER_LAZER_CACHE_DIR is set (e.g. passed by
// the launcher), it is validated and reused; invalid paths fall back to a new
// session under lazer.CacheRoot(env.DataDir()).
func initLazerSession() *lazer.SessionCache {
	lazerSessionMu.Lock()
	if appLazerSession == nil {
		if envDir := strings.TrimSpace(os.Getenv(lazer.EnvSessionCacheDir)); envDir != "" {
			token := strings.TrimSpace(os.Getenv(lazer.EnvSessionCacheToken))
			appLazerSession = lazer.NewSessionCacheAt(env.DataDir(), envDir, token)
		} else {
			appLazerSession = lazer.NewSessionCache(env.DataDir())
		}
	}
	s := appLazerSession
	lazerSessionMu.Unlock()
	lazerOrphanCleanOnce.Do(func() {
		lazer.CleanupOrphanCaches(env.DataDir(), 24*time.Hour)
	})
	skin.SetLazerSkinsDir(s.SkinsDir())
	return s
}

// cleanupLazerSession removes the active session cache directory (and the
// parent lazer-cache directory if empty) and resets skin resolution.
func cleanupLazerSession() {
	lazerSessionMu.Lock()
	s := appLazerSession
	appLazerSession = nil
	lazerSessionMu.Unlock()
	skin.SetLazerSkinsDir("")
	if s != nil {
		if err := s.Cleanup(); err != nil {
			log.Println("Failed to clean up osu!lazer session cache:", err)
		}
	}
}

// lazerCacheRoot returns the active session cache root for materialized
// osu!lazer beatmap sets and skins, falling back to the shared cache root when
// no session has been initialized (e.g. in unit tests).
func lazerCacheRoot() string {
	lazerSessionMu.Lock()
	s := appLazerSession
	lazerSessionMu.Unlock()
	if s != nil {
		return s.Root()
	}
	return lazer.CacheRoot(env.DataDir())
}

// loadLazerBeatmap finds an osu!standard beatmap by MD5 or online ID inside the
// read-only osu!lazer realm and materializes it for playback. It never touches
// the stable SQLite database or the lazer installation.
func loadLazerBeatmap(realmPath, md5 string, id int64) (*beatmap.BeatMap, error) {
	bMap, _, err := loadLazerBeatmapWithStore(realmPath, md5, id)
	return bMap, err
}

// loadLazerBeatmapWithStore is like loadLazerBeatmap, and also returns the
// opened read-only *lazer.Store so startup can reuse it for skin resolution.
func loadLazerBeatmapWithStore(realmPath, md5 string, id int64) (*beatmap.BeatMap, *lazer.Store, error) {
	realmPath = strings.TrimSpace(realmPath)
	md5 = strings.TrimSpace(md5)
	if realmPath == "" {
		return nil, nil, errors.New(i18n.T("osu!lazer realm path is empty"))
	}
	if id <= 0 && md5 == "" {
		return nil, nil, errors.New(i18n.T("Specify -md5 or -id when using -lazerRealm"))
	}

	store, err := lazer.Open(realmPath, "")
	if err != nil {
		return nil, nil, errors.New(i18n.Tf("Failed to open osu!lazer database: %s", err))
	}

	found, err := store.FindBeatmap(true, md5, id)
	if err != nil {
		return nil, nil, errors.New(i18n.Tf("Failed to read osu!lazer beatmaps: %s", err))
	}

	if found == nil {
		return nil, nil, errors.New(i18n.Tf("Beatmap not found in osu!lazer database (md5=%q, id=%d)", md5, id))
	}

	bMap, err := lazer.LoadBeatmap(lazerCacheRoot(), *found)
	if err != nil {
		return nil, nil, errors.New(i18n.Tf("Failed to materialize osu!lazer beatmap: %s", err))
	}

	return bMap, store, nil
}
