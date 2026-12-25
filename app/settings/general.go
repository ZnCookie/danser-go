package settings

import (
	"path/filepath"
	"strings"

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

type general struct {
	// Directory that contains osu! songs
	OsuSongsDir string `long:"true" label:"osu! Songs directory" path:"Select osu! Songs directory"`

	// Directory that contains osu! skins
	OsuSkinsDir string `long:"true" label:"osu! Skins directory" path:"Select osu! Skins directory"`

	// Directory that contains osu! replays
	OsuReplaysDir string `long:"true" label:"osu! Replays directory" path:"Select osu! Replays directory" tooltip:"Don't use replays directory inside danser's directory!"`

	// Path to osu!lazer's client.realm database file
	OsuLazerRealmPath string `long:"true" label:"osu!lazer database file" file:"Select osu!lazer database file" filter:"osu!lazer database (*.realm)|realm" tooltip:"Path to client.realm inside the osu!lazer data directory. Enables loading beatmaps, replays, and legacy skins from osu!lazer read-only without modifying Lazer files or Stable folders"`

	// Whether discord should show that danser is on
	DiscordPresenceOn bool `label:"Discord Rich Presence"`

	// Whether danser should unpack .osz files in Songs folder, osu! may complain about it
	UnpackOszFiles bool

	// Whether import details should be shown. If false, only failures will be logged.
	VerboseImportLogs bool

	songsDir   *string
	skinsDir   *string
	replaysDir *string
}

func (g *general) GetSongsDir() string {
	if g.songsDir == nil {
		dir := filepath.Join(env.DataDir(), g.OsuSongsDir)

		if filepath.IsAbs(g.OsuSongsDir) {
			dir = g.OsuSongsDir
		}

		g.songsDir = &dir
	}

	return *g.songsDir
}

func (g *general) GetSkinsDir() string {
	if g.skinsDir == nil {
		dir := filepath.Join(env.DataDir(), g.OsuSkinsDir)

		if filepath.IsAbs(g.OsuSkinsDir) {
			dir = g.OsuSkinsDir
		}

		g.skinsDir = &dir
	}

	return *g.skinsDir
}

func (g *general) GetReplaysDir() string {
	if g.replaysDir == nil {
		dir := filepath.Join(env.DataDir(), g.OsuReplaysDir)

		if filepath.IsAbs(g.OsuReplaysDir) {
			dir = g.OsuReplaysDir
		}

		g.replaysDir = &dir
	}

	return *g.replaysDir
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
	g.songsDir = nil
	g.skinsDir = nil
	g.replaysDir = nil
}
