package app

import (
	"testing"

	"github.com/wieku/danser-go/app/settings"
)

func TestFullscreenSizeCacheApply(t *testing.T) {
	var cache fullscreenSizeCache
	cache.Set(1707, 960)

	t.Run("overrides fullscreen non-record config", func(t *testing.T) {
		cfg := settings.NewConfigFile()
		cfg.Graphics.Fullscreen = true
		cfg.Graphics.Width = 2560
		cfg.Graphics.Height = 1440

		cache.Apply(cfg, false)

		if cfg.Graphics.Width != 1707 || cfg.Graphics.Height != 960 {
			t.Fatalf("got %dx%d, want 1707x960", cfg.Graphics.Width, cfg.Graphics.Height)
		}
	})

	t.Run("ignores windowed config", func(t *testing.T) {
		cfg := settings.NewConfigFile()
		cfg.Graphics.Fullscreen = false
		cfg.Graphics.Width = 2560
		cfg.Graphics.Height = 1440

		cache.Apply(cfg, false)

		if cfg.Graphics.Width != 2560 || cfg.Graphics.Height != 1440 {
			t.Fatalf("got %dx%d, want 2560x1440", cfg.Graphics.Width, cfg.Graphics.Height)
		}
	})

	t.Run("ignores record mode", func(t *testing.T) {
		cfg := settings.NewConfigFile()
		cfg.Graphics.Fullscreen = true
		cfg.Graphics.Width = 1920
		cfg.Graphics.Height = 1080

		cache.Apply(cfg, true)

		if cfg.Graphics.Width != 1920 || cfg.Graphics.Height != 1080 {
			t.Fatalf("got %dx%d, want 1920x1080", cfg.Graphics.Width, cfg.Graphics.Height)
		}
	})

	t.Run("ignores empty cache", func(t *testing.T) {
		var empty fullscreenSizeCache
		cfg := settings.NewConfigFile()
		cfg.Graphics.Fullscreen = true
		cfg.Graphics.Width = 2560
		cfg.Graphics.Height = 1440

		empty.Apply(cfg, false)

		if cfg.Graphics.Width != 2560 || cfg.Graphics.Height != 1440 {
			t.Fatalf("got %dx%d, want 2560x1440", cfg.Graphics.Width, cfg.Graphics.Height)
		}
	})
}
