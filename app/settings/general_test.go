package settings

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/wieku/danser-go/framework/env"
)

func TestLoadConfigPreservesUserPaths(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	err := os.WriteFile(configPath, []byte(`{"General":{"OsuSongsDir":"/custom/songs","OsuSkinsDir":"/custom/skins","OsuReplaysDir":"/custom/replays"}}`), 0600)
	if err != nil {
		t.Fatal(err)
	}

	file, err := os.Open(configPath)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	cfg, err := LoadConfig(file)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}

	if cfg.General.OsuSongsDir != "/custom/songs" {
		t.Errorf("OsuSongsDir = %q, want user value", cfg.General.OsuSongsDir)
	}
	if cfg.General.OsuSkinsDir != "/custom/skins" {
		t.Errorf("OsuSkinsDir = %q, want user value", cfg.General.OsuSkinsDir)
	}
	if cfg.General.OsuReplaysDir != "/custom/replays" {
		t.Errorf("OsuReplaysDir = %q, want user value", cfg.General.OsuReplaysDir)
	}
}

func TestGetLazerRealmPath(t *testing.T) {
	env.Init("danser")

	dataDir := env.DataDir()
	absPath := filepath.Join(t.TempDir(), "client.realm")

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"empty", "", ""},
		{"whitespace", "   \t ", ""},
		{"relative", "lazer/client.realm", filepath.Join(dataDir, "lazer", "client.realm")},
		{"relative padded", "  lazer/client.realm\t ", filepath.Join(dataDir, "lazer", "client.realm")},
		{"bare filename", "client.realm", filepath.Join(dataDir, "client.realm")},
		{"absolute", absPath, absPath},
		{"absolute padded", "  " + absPath + " \t", absPath},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := &general{OsuLazerRealmPath: tc.raw}
			if got := g.GetLazerRealmPath(); got != tc.want {
				t.Errorf("GetLazerRealmPath() = %q, want %q", got, tc.want)
			}
		})
	}

	t.Run("reflects edits without stale cache", func(t *testing.T) {
		g := &general{OsuLazerRealmPath: "a.realm"}
		if got, want := g.GetLazerRealmPath(), filepath.Join(dataDir, "a.realm"); got != want {
			t.Fatalf("initial GetLazerRealmPath() = %q, want %q", got, want)
		}
		g.OsuLazerRealmPath = absPath
		if got := g.GetLazerRealmPath(); got != absPath {
			t.Errorf("edited GetLazerRealmPath() = %q, want %q", got, absPath)
		}
		g.OsuLazerRealmPath = ""
		if got := g.GetLazerRealmPath(); got != "" {
			t.Errorf("cleared GetLazerRealmPath() = %q, want empty", got)
		}
	})
}
