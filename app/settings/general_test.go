package settings

import (
	"path/filepath"
	"testing"

	"github.com/wieku/danser-go/framework/env"
)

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
