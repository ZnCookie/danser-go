package settings

import (
	"path/filepath"
	"strings"
	"sync"

	"github.com/wieku/danser-go/framework/env"
)

var General = initGeneral()

func initGeneral() *general {
	osuBaseDir := getOsuInstallation()

	return &general{
		OsuSongsDir:       filepath.Join(osuBaseDir, "Songs"),
		OsuSkinsDir:       filepath.Join(osuBaseDir, "Skins"),
		OsuReplaysDir:     filepath.Join(osuBaseDir, "Replays"),
		DiscordPresenceOn: true,
		UnpackOszFiles:    true,
		VerboseImportLogs: false,
	}
}

type cachedDir struct {
	raw      string
	dataDir  string
	resolved string
}

type general struct {
	// Directory that contains osu! songs
	OsuSongsDir string `long:"true" label:"osu! Songs directory" path:"Select osu! Songs directory"`

	// Directory that contains osu! skins
	OsuSkinsDir string `long:"true" label:"osu! Skins directory" path:"Select osu! Skins directory"`

	// Directory that contains osu! replays
	OsuReplaysDir string `long:"true" label:"osu! Replays directory" path:"Select osu! Replays directory" tooltip:"Don't use replays directory inside danser's directory!"`

	// Path to osu!lazer's client.realm database file
	OsuLazerRealmPath string `long:"true" label:"osu!lazer database file" file:"Select osu!lazer database file" filter:"osu!lazer database (*.realm)|realm" tooltip:"Load beatmaps, replays, and legacy skins from osu!lazer (read-only)"`

	// Whether discord should show that danser is on
	DiscordPresenceOn bool `label:"Discord Rich Presence"`

	// Whether danser should unpack .osz files in Songs folder, osu! may complain about it
	UnpackOszFiles bool

	// Whether import details should be shown. If false, only failures will be logged.
	VerboseImportLogs bool

	dirMu      sync.RWMutex
	songsDir   *cachedDir
	skinsDir   *cachedDir
	replaysDir *cachedDir
}

func (g *general) resolveCachedDir(slot **cachedDir, raw *string) string {
	dataDir := env.DataDir()

	g.dirMu.RLock()
	r := *raw
	if cached := *slot; cached != nil && cached.raw == r && cached.dataDir == dataDir {
		resolved := cached.resolved
		g.dirMu.RUnlock()
		return resolved
	}
	g.dirMu.RUnlock()

	g.dirMu.Lock()
	defer g.dirMu.Unlock()

	r = *raw
	if cached := *slot; cached != nil && cached.raw == r && cached.dataDir == dataDir {
		return cached.resolved
	}

	dir := filepath.Join(dataDir, r)
	if filepath.IsAbs(r) {
		dir = r
	}

	*slot = &cachedDir{
		raw:      r,
		dataDir:  dataDir,
		resolved: dir,
	}
	return dir
}

func (g *general) GetSongsDir() string {
	return g.resolveCachedDir(&g.songsDir, &g.OsuSongsDir)
}

func (g *general) GetSkinsDir() string {
	return g.resolveCachedDir(&g.skinsDir, &g.OsuSkinsDir)
}

func (g *general) GetReplaysDir() string {
	return g.resolveCachedDir(&g.replaysDir, &g.OsuReplaysDir)
}

// SetSongsDir updates OsuSongsDir and invalidates the resolved songs directory
// cache atomically.
func (g *general) SetSongsDir(dir string) {
	g.dirMu.Lock()
	g.OsuSongsDir = dir
	g.songsDir = nil
	g.dirMu.Unlock()
}

// SetSkinsDir updates OsuSkinsDir and invalidates the resolved skins directory
// cache atomically so concurrent GetSkinsDir calls never race or store a stale
// resolved path.
func (g *general) SetSkinsDir(dir string) {
	g.dirMu.Lock()
	g.OsuSkinsDir = dir
	g.skinsDir = nil
	g.dirMu.Unlock()
}

// SetReplaysDir updates OsuReplaysDir and invalidates the resolved replays
// directory cache atomically.
func (g *general) SetReplaysDir(dir string) {
	g.dirMu.Lock()
	g.OsuReplaysDir = dir
	g.replaysDir = nil
	g.dirMu.Unlock()
}

// GetLazerRealmPath resolves OsuLazerRealmPath against env.DataDir() when
// relative, or returns it unchanged when absolute. Blank values return "".
// It is computed on each call so edits in the settings editor take effect
// immediately without a cache invalidation step.
func (g *general) GetLazerRealmPath() string {
	raw := strings.TrimSpace(g.OsuLazerRealmPath)
	if raw == "" {
		return ""
	}

	if filepath.IsAbs(raw) {
		return raw
	}

	return filepath.Join(env.DataDir(), raw)
}

// ResetDirCaches clears the cached resolved paths so subsequent Get*Dir calls
// pick up newly assigned relative fields.
func (g *general) ResetDirCaches() {
	g.dirMu.Lock()
	g.songsDir = nil
	g.skinsDir = nil
	g.replaysDir = nil
	g.dirMu.Unlock()
}

// ResetSkinsDirCache clears only the cached resolved skins path so subsequent
// GetSkinsDir calls pick up a newly assigned OsuSkinsDir without touching the
// unrelated songs/replays caches that other goroutines may be reading.
func (g *general) ResetSkinsDirCache() {
	g.dirMu.Lock()
	g.skinsDir = nil
	g.dirMu.Unlock()
}

// ResetReplaysDirCache clears only the cached resolved replays path so
// subsequent GetReplaysDir calls pick up a newly assigned OsuReplaysDir.
func (g *general) ResetReplaysDirCache() {
	g.dirMu.Lock()
	g.replaysDir = nil
	g.dirMu.Unlock()
}
