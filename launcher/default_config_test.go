package launcher

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/framework/env"
)

// Creating the missing default profile must not select it or rewrite the
// profile already loaded from launcher.json; startContext's fallback logic needs
// to see the originally selected profile and decide whether to fall back.
func TestTryCreateDefaultConfigPreservesSelectedProfile(t *testing.T) {
	initTempConfigDir(t)

	origProfile := launcherConfig.Profile
	selected := "custom"
	launcherConfig.Profile = &selected

	origVideoSize, origLogicalSize := primaryVideoSize, primaryLogicalSize
	primaryVideoSize = func() (int64, int64) { return 1920, 1080 }
	primaryLogicalSize = func() (int64, int64) { return 1280, 720 }

	path := filepath.Join(env.ConfigDir(), "default.json")
	origData, readErr := os.ReadFile(path)
	existed := readErr == nil
	if readErr != nil && !os.IsNotExist(readErr) {
		t.Fatal(readErr)
	}
	if existed {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}

	t.Cleanup(func() {
		launcherConfig.Profile = origProfile
		primaryVideoSize = origVideoSize
		primaryLogicalSize = origLogicalSize
		if existed {
			_ = os.WriteFile(path, origData, 0644)
		} else {
			_ = os.Remove(path)
		}
	})

	l := &launcher{bld: newBuilder()}
	l.bld.config = selected
	l.tryCreateDefaultConfig()

	if launcherConfig.Profile == nil || *launcherConfig.Profile != selected {
		t.Fatalf("launcherConfig.Profile = %v, want selected profile %q", launcherConfig.Profile, selected)
	}
	if l.bld.config != selected {
		t.Fatalf("bld.config = %q, want selected profile %q", l.bld.config, selected)
	}

	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("default.json was not created: %v", err)
	}
	defer file.Close()

	cfg, err := settings.LoadConfig(file)
	if err != nil {
		t.Fatalf("created default.json is invalid: %v", err)
	}
	if cfg.Graphics.Width != 1920 || cfg.Graphics.Height != 1080 ||
		cfg.Graphics.WindowWidth != 960 || cfg.Graphics.WindowHeight != 540 {
		t.Fatalf("created graphics defaults = %dx%d window %dx%d, want 1920x1080 window 960x540",
			cfg.Graphics.Width, cfg.Graphics.Height, cfg.Graphics.WindowWidth, cfg.Graphics.WindowHeight)
	}
}
