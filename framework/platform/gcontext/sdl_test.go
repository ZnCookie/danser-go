package gcontext

import (
	"errors"
	"testing"

	"github.com/Zyko0/go-sdl3/sdl"
)

func TestResolveFullscreenSize(t *testing.T) {
	t.Run("prefers exclusive fullscreen mode without querying fallbacks", func(t *testing.T) {
		pixelsCalled := false
		desktopCalled := false

		w, h, ok := resolveFullscreenSize(
			&sdl.DisplayMode{W: 1920, H: 1080},
			func() (int32, int32, error) {
				pixelsCalled = true
				return 1280, 720, nil
			},
			func() (*sdl.DisplayMode, error) {
				desktopCalled = true
				return &sdl.DisplayMode{W: 2560, H: 1440}, nil
			},
		)
		if !ok || w != 1920 || h != 1080 {
			t.Fatalf("got (%d, %d, %v), want (1920, 1080, true)", w, h, ok)
		}
		if pixelsCalled || desktopCalled {
			t.Fatalf("unexpected fallback calls: pixels=%v desktop=%v", pixelsCalled, desktopCalled)
		}
	})

	t.Run("uses SizeInPixels for borderless fullscreen", func(t *testing.T) {
		desktopCalled := false

		w, h, ok := resolveFullscreenSize(
			nil,
			func() (int32, int32, error) {
				return 1920, 1080, nil
			},
			func() (*sdl.DisplayMode, error) {
				desktopCalled = true
				return &sdl.DisplayMode{W: 2560, H: 1440}, nil
			},
		)
		if !ok || w != 1920 || h != 1080 {
			t.Fatalf("got (%d, %d, %v), want (1920, 1080, true)", w, h, ok)
		}
		if desktopCalled {
			t.Fatal("unexpected desktop fallback call")
		}
	})

	t.Run("skips non-positive mode and falls back to desktop when pixels fail", func(t *testing.T) {
		w, h, ok := resolveFullscreenSize(
			&sdl.DisplayMode{W: 0, H: 1080},
			func() (int32, int32, error) {
				return 0, 0, errors.New("size unavailable")
			},
			func() (*sdl.DisplayMode, error) {
				return &sdl.DisplayMode{W: 2560, H: 1440}, nil
			},
		)
		if !ok || w != 2560 || h != 1440 {
			t.Fatalf("got (%d, %d, %v), want (2560, 1440, true)", w, h, ok)
		}
	})

	t.Run("falls back to desktop when pixels are non-positive", func(t *testing.T) {
		w, h, ok := resolveFullscreenSize(
			nil,
			func() (int32, int32, error) {
				return 1920, 0, nil
			},
			func() (*sdl.DisplayMode, error) {
				return &sdl.DisplayMode{W: 1920, H: 1080}, nil
			},
		)
		if !ok || w != 1920 || h != 1080 {
			t.Fatalf("got (%d, %d, %v), want (1920, 1080, true)", w, h, ok)
		}
	})

	t.Run("returns false when no valid size exists", func(t *testing.T) {
		w, h, ok := resolveFullscreenSize(
			nil,
			func() (int32, int32, error) {
				return 0, 0, nil
			},
			func() (*sdl.DisplayMode, error) {
				return nil, errors.New("desktop unavailable")
			},
		)
		if ok || w != 0 || h != 0 {
			t.Fatalf("got (%d, %d, %v), want (0, 0, false)", w, h, ok)
		}
	})
}

func TestSelectStandardMode(t *testing.T) {
	t.Run("ignores nil and HiDPI modes", func(t *testing.T) {
		modes := []*sdl.DisplayMode{
			nil,
			{W: 3840, H: 2160, RefreshRate: 60, PixelDensity: 2},
		}

		got, ok := selectStandardMode(modes, 3840, 2160, 60, 2)
		if ok || got != nil {
			t.Fatalf("got (%v, %v), want (nil, false)", got, ok)
		}
	})

	t.Run("picks closest standard mode within tolerance and refresh rate", func(t *testing.T) {
		modes := []*sdl.DisplayMode{
			{W: 2562, H: 1440, RefreshRate: 144, PixelDensity: 1},
			{W: 2560, H: 1440, RefreshRate: 60, PixelDensity: 1},
			{W: 2560, H: 1440, RefreshRate: 120, PixelDensity: 1},
			{W: 2560, H: 1440, RefreshRate: 144, PixelDensity: 1.5},
		}

		got, ok := selectStandardMode(modes, 2560, 1440, 144, 1.5)
		if !ok || got == nil {
			t.Fatalf("expected match, got nil")
		}
		if got.W != 2560 || got.H != 1440 || got.RefreshRate != 120 {
			t.Fatalf("got %+v, want 2560x1440@120", *got)
		}
	})

	t.Run("prefers highest refresh rate when target refresh rate is zero", func(t *testing.T) {
		modes := []*sdl.DisplayMode{
			{W: 2560, H: 1440, RefreshRate: 60, PixelDensity: 1},
			{W: 2560, H: 1440, RefreshRate: 165, PixelDensity: 1},
		}

		got, ok := selectStandardMode(modes, 2560, 1440, 0, 1.5)
		if !ok || got == nil || got.RefreshRate != 165 {
			t.Fatalf("got (%v, %v), want 2560x1440@165", got, ok)
		}
	})

	t.Run("rejects modes outside tolerance", func(t *testing.T) {
		modes := []*sdl.DisplayMode{
			{W: 1920, H: 1080, RefreshRate: 60, PixelDensity: 1},
		}

		got, ok := selectStandardMode(modes, 2560, 1440, 60, 1.5)
		if ok || got != nil {
			t.Fatalf("got (%v, %v), want (nil, false)", got, ok)
		}
	})
}

func TestIsMainThreadBeforeInitDoesNotPanic(t *testing.T) {
	origLoaded := sdlLoaded.Swap(false)
	origClose := ShouldClose()
	t.Cleanup(func() {
		sdlLoaded.Store(origLoaded)
		SetShouldClose(origClose)
	})

	if IsMainThread() {
		t.Fatal("IsMainThread() = true before SDL library load, want false")
	}

	SetShouldClose(true)
	if !ShouldClose() {
		t.Fatal("ShouldClose() = false after SetShouldClose(true)")
	}
	SetShouldClose(false)
	if ShouldClose() {
		t.Fatal("ShouldClose() = true after SetShouldClose(false)")
	}
}
