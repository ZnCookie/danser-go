package gcontext

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Zyko0/go-sdl3/sdl"
)

func TestResolveSDLLibraryPath(t *testing.T) {
	libDir := t.TempDir()
	wantRoot := filepath.Join(libDir, "libSDL3.dylib")
	if got := resolveSDLLibraryPath(libDir, "darwin", os.Stat); got != wantRoot {
		t.Fatalf("resolveSDLLibraryPath() with no files = %q, want %q", got, wantRoot)
	}

	nativeDir := filepath.Join(libDir, graphicsNativeDirName, graphicsNativeDarwinDirName)
	if err := os.MkdirAll(nativeDir, 0700); err != nil {
		t.Fatalf("failed to create native dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(nativeDir, "libSDL3.dylib"), []byte{}, 0600); err != nil {
		t.Fatalf("failed to create native libSDL3.dylib: %v", err)
	}

	if got := resolveSDLLibraryPath(libDir, "darwin", os.Stat); got != filepath.Join(nativeDir, "libSDL3.dylib") {
		t.Fatalf("resolveSDLLibraryPath() fallback = %q, want %q", got, filepath.Join(nativeDir, "libSDL3.dylib"))
	}
	if got := resolveSDLLibraryPath(libDir, "linux", os.Stat); got != filepath.Join(libDir, "libSDL3.so") {
		t.Fatalf("resolveSDLLibraryPath() on linux = %q, want %q", got, filepath.Join(libDir, "libSDL3.so"))
	}
	if got := resolveSDLLibraryPath(libDir, "windows", os.Stat); got != filepath.Join(libDir, "SDL3.dll") {
		t.Fatalf("resolveSDLLibraryPath() on windows = %q, want %q", got, filepath.Join(libDir, "SDL3.dll"))
	}

	if err := os.WriteFile(wantRoot, []byte{}, 0600); err != nil {
		t.Fatalf("failed to create root libSDL3.dylib: %v", err)
	}
	if got := resolveSDLLibraryPath(libDir, "darwin", os.Stat); got != wantRoot {
		t.Fatalf("resolveSDLLibraryPath() root priority = %q, want %q", got, wantRoot)
	}
}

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

	t.Run("uses window size fallback for borderless fullscreen", func(t *testing.T) {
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

func TestIsSDLLoaded(t *testing.T) {
	origLoaded := sdlLoaded.Swap(false)
	t.Cleanup(func() {
		sdlLoaded.Store(origLoaded)
	})

	if IsSDLLoaded() {
		t.Fatal("IsSDLLoaded() = true before SDL library load, want false")
	}

	sdlLoaded.Store(true)
	if !IsSDLLoaded() {
		t.Fatal("IsSDLLoaded() = false after SDL library load, want true")
	}
}

func TestClipboardBeforeInitDoesNotPanic(t *testing.T) {
	origLoaded := sdlLoaded.Swap(false)
	t.Cleanup(func() {
		sdlLoaded.Store(origLoaded)
	})

	if got := GetClipboardText(); got != "" {
		t.Fatalf("GetClipboardText() = %q before SDL library load, want empty string", got)
	}

	if err := SetClipboardText("test"); err == nil {
		t.Fatal("SetClipboardText() = nil before SDL library load, want error")
	}
}

type fakeWindowPropertySetter struct {
	strings map[string]string
	numbers map[string]int64
	bools   map[string]bool
	failOn  string
}

func newFakeWindowPropertySetter() *fakeWindowPropertySetter {
	return &fakeWindowPropertySetter{
		strings: make(map[string]string),
		numbers: make(map[string]int64),
		bools:   make(map[string]bool),
	}
}

func (f *fakeWindowPropertySetter) SetStringProperty(name, value string) error {
	if f.failOn == name {
		return errors.New("boom: " + name)
	}
	f.strings[name] = value
	return nil
}

func (f *fakeWindowPropertySetter) SetNumberProperty(name string, value int64) error {
	if f.failOn == name {
		return errors.New("boom: " + name)
	}
	f.numbers[name] = value
	return nil
}

func (f *fakeWindowPropertySetter) SetBooleanProperty(name string, value bool) error {
	if f.failOn == name {
		return errors.New("boom: " + name)
	}
	f.bools[name] = value
	return nil
}

func TestPopulateExternalGraphicsWindowProperties(t *testing.T) {
	t.Run("sets expected SDL3 properties without graphics backend flags", func(t *testing.T) {
		fake := newFakeWindowPropertySetter()
		flags := sdl.WINDOW_HIDDEN | sdl.WINDOW_RESIZABLE

		if err := populateExternalGraphicsWindowProperties(fake, "danser-go", 1920, 1080, flags); err != nil {
			t.Fatalf("populateExternalGraphicsWindowProperties() error = %v", err)
		}

		if got := fake.strings["SDL.window.create.title"]; got != "danser-go" {
			t.Errorf("title = %q, want %q", got, "danser-go")
		}
		if got := fake.numbers["SDL.window.create.width"]; got != 1920 {
			t.Errorf("width = %d, want 1920", got)
		}
		if got := fake.numbers["SDL.window.create.height"]; got != 1080 {
			t.Errorf("height = %d, want 1080", got)
		}
		gotFlags := sdl.WindowFlags(fake.numbers["SDL.window.create.flags"])
		if gotFlags != flags {
			t.Errorf("flags = %#x, want %#x", gotFlags, flags)
		}
		if gotFlags&sdl.WINDOW_OPENGL != 0 {
			t.Errorf("flags unexpectedly set WINDOW_OPENGL: %#x", gotFlags)
		}
		if gotFlags&sdl.WINDOW_METAL != 0 {
			t.Errorf("flags unexpectedly set WINDOW_METAL: %#x", gotFlags)
		}
		if got, ok := fake.bools["SDL.window.create.external_graphics_context"]; !ok || !got {
			t.Errorf("external_graphics_context = (%v, %v), want (true, true)", got, ok)
		}
	})

	for _, failKey := range []string{
		"SDL.window.create.title",
		"SDL.window.create.width",
		"SDL.window.create.height",
		"SDL.window.create.flags",
		"SDL.window.create.external_graphics_context",
	} {
		t.Run("propagates error from "+failKey, func(t *testing.T) {
			fake := newFakeWindowPropertySetter()
			fake.failOn = failKey

			err := populateExternalGraphicsWindowProperties(fake, "danser-go", 1920, 1080, sdl.WINDOW_HIDDEN)
			if err == nil {
				t.Fatalf("expected error for %s, got nil", failKey)
			}
		})
	}
}

func TestChooseWindowSize(t *testing.T) {
	logical := func() (int32, int32, error) { return 800, 600, nil }
	pixels := func() (int32, int32, error) { return 1600, 1200, nil }

	for _, tc := range []struct {
		goos  string
		wantW int32
		wantH int32
	}{
		{goos: "darwin", wantW: 800, wantH: 600},
		{goos: "linux", wantW: 1600, wantH: 1200},
		{goos: "windows", wantW: 1600, wantH: 1200},
	} {
		t.Run(tc.goos, func(t *testing.T) {
			w, h, err := chooseWindowSize(tc.goos, logical, pixels)
			if err != nil {
				t.Fatalf("chooseWindowSize() error = %v", err)
			}
			if w != tc.wantW || h != tc.wantH {
				t.Fatalf("chooseWindowSize(%q) = (%d, %d), want (%d, %d)", tc.goos, w, h, tc.wantW, tc.wantH)
			}
		})
	}
}

// TestGetFullscreenModeSizeUsesChooseWindowSize guards against the fallback
// passing sdlWindow.SizeInPixels directly, which would use physical pixels on
// macOS instead of the logical Size() that chooseWindowSize selects there.
func TestGetFullscreenModeSizeUsesChooseWindowSize(t *testing.T) {
	data, err := os.ReadFile("sdl.go")
	if err != nil {
		t.Fatalf("failed to read sdl.go: %v", err)
	}
	src := strings.ReplaceAll(string(data), "\r\n", "\n")

	start := strings.Index(src, "func GetFullscreenModeSize() (int, int, bool) {")
	if start < 0 {
		t.Fatal("GetFullscreenModeSize definition not found")
	}
	end := strings.Index(src[start:], "\n}\n")
	if end < 0 {
		t.Fatal("GetFullscreenModeSize closing brace not found")
	}
	body := src[start : start+end]
	compact := strings.Join(strings.Fields(body), "")

	viaChoose := strings.Contains(compact, "chooseWindowSize(runtime.GOOS,sdlWindow.Size,sdlWindow.SizeInPixels)")
	viaDrawable := strings.Contains(compact, "windowDrawableSize(sdlWindow,runtime.GOOS)")
	if !viaChoose && !viaDrawable {
		t.Errorf("GetFullscreenModeSize does not resolve the fallback size through chooseWindowSize/windowDrawableSize:\n%s", body)
	}
	if strings.Contains(body, "\n\t\tsdlWindow.SizeInPixels,\n") {
		t.Error("GetFullscreenModeSize passes sdlWindow.SizeInPixels directly instead of using chooseWindowSize")
	}
}
