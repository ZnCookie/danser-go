package gcontext

import (
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/Zyko0/go-sdl3/sdl"

	"github.com/wieku/danser-go/framework/assets"
	"github.com/wieku/danser-go/framework/env"
	"github.com/wieku/danser-go/framework/graphics/texture"
	"github.com/wieku/danser-go/framework/math/vector"
)

type OptionalProps struct {
	IconName       string
	BuiltinMSAA    bool
	Resizable      bool
	ScaleToMonitor bool
	Hidden         bool
	Fullscreen     bool
}

var (
	sdlWindow         *sdl.Window
	sdlLoaded         atomic.Bool
	sdlShouldClose    atomic.Bool
	offscreenCtx      bool
	hovered           bool
	keyMap            = make(map[sdl.Keycode]bool)
	kMutex            sync.RWMutex
	fullscreen        bool
	startProgressWarn sync.Once
	stopProgressWarn  sync.Once
	errorProgressWarn sync.Once
	setProgressWarn   sync.Once
)

func Initialize(offscreen bool) error {
	libDir := env.LibDir()

	configureGraphicsRuntime(libDir, offscreen)

	if err := sdl.LoadLibrary(resolveSDLLibraryPath(libDir, runtime.GOOS, os.Stat)); err != nil {
		return fmt.Errorf("sdl: couldn't load library: %w", err)
	}
	sdlLoaded.Store(true)

	_ = sdl.SetHint(sdl.HINT_MOUSE_FOCUS_CLICKTHROUGH, "1")

	if runtime.GOOS == "windows" {
		if err := sdl.SetHint("SDL_WINDOWS_DPI_AWARENESS", "derptest"); err != nil {
			return fmt.Errorf(`sdl: couldn't set hint "SDL_WINDOWS_DPI_AWARENESS": %w`, err)
		} // we set garbage value here so we can set proper one just before creating the window
	}

	if offscreen && runtime.GOOS != "windows" {
		if err := sdl.SetHint(sdl.HINT_VIDEO_DRIVER, "offscreen"); err != nil {
			return fmt.Errorf(`sdl: couldn't set hint "%s": %w`, sdl.HINT_VIDEO_DRIVER, err)
		}

		offscreenCtx = true
	}

	return sdl.Init(sdl.INIT_VIDEO) // preinitialize to get access to display info - it will be reinitialized during window creation
}

// resolveSDLLibraryPath selects the SDL3 shared library passed to
// sdl.LoadLibrary. Release bundles keep it in libDir; macOS Dev builds fall
// back to libDir/native/darwin-arm64. When no candidate exists, the standard
// libDir path is returned so the loader reports the usual location.
func resolveSDLLibraryPath(libDir, goos string, stat func(string) (os.FileInfo, error)) string {
	for _, dir := range graphicsCandidateDirs(libDir, goos, stat) {
		path := filepath.Join(dir, sdlLibraryName(goos))
		if isRegularFile(path, stat) {
			return path
		}
	}
	return filepath.Join(libDir, sdlLibraryName(goos))
}

const (
	sdlPropWindowCreateTitle                   = "SDL.window.create.title"
	sdlPropWindowCreateWidth                   = "SDL.window.create.width"
	sdlPropWindowCreateHeight                  = "SDL.window.create.height"
	sdlPropWindowCreateFlags                   = "SDL.window.create.flags"
	sdlPropWindowCreateExternalGraphicsContext = "SDL.window.create.external_graphics_context"
)

type windowPropertySetter interface {
	SetStringProperty(name, value string) error
	SetNumberProperty(name string, value int64) error
	SetBooleanProperty(name string, value bool) error
}

var _ windowPropertySetter = sdl.PropertiesID(0)

func populateExternalGraphicsWindowProperties(props windowPropertySetter, title string, width, height int, flags sdl.WindowFlags) error {
	if err := props.SetStringProperty(sdlPropWindowCreateTitle, title); err != nil {
		return err
	}
	if err := props.SetNumberProperty(sdlPropWindowCreateWidth, int64(width)); err != nil {
		return err
	}
	if err := props.SetNumberProperty(sdlPropWindowCreateHeight, int64(height)); err != nil {
		return err
	}
	if err := props.SetNumberProperty(sdlPropWindowCreateFlags, int64(flags)); err != nil {
		return err
	}
	return props.SetBooleanProperty(sdlPropWindowCreateExternalGraphicsContext, true)
}

func SDLCreateWindow(width, height int, title string, props OptionalProps) {

	// Release window-owned graphics resources before SDL destroys the old
	// window; otherwise the macOS Metal view can keep using a stale SDL window.
	platformDestroyWindowGraphics()

	sdl.QuitSubSystem(sdl.INIT_VIDEO)

	if runtime.GOOS == "windows" {
		if props.ScaleToMonitor {
			// We want the window to be rescaled
			if err := sdl.SetHint("SDL_WINDOWS_DPI_AWARENESS", "unaware"); err != nil {
				return
			}
		} else {
			if err := sdl.SetHint("SDL_WINDOWS_DPI_AWARENESS", ""); err != nil {
				return
			}
		}
	}

	err2 := sdl.InitSubSystem(sdl.INIT_VIDEO)
	if err2 != nil {
		log.Fatal(err2)
	}

	platformConfigureWindowGraphics(props)

	var flags sdl.WindowFlags

	if props.Resizable {
		flags |= sdl.WINDOW_RESIZABLE
	}

	var err error
	sdlWindow, err = platformCreateWindow(title, width, height, sdl.WINDOW_HIDDEN|flags)

	if err != nil {
		panic(err)
	}

	fullscreen = false

	if props.Fullscreen {
		display := sdl.GetPrimaryDisplay()

		var refreshRate float32
		if cur, err := display.CurrentDisplayMode(); err == nil && cur != nil {
			refreshRate = cur.RefreshRate
		} else if err != nil {
			log.Println("Failed to query current display mode:", err)
		}

		mode, err := display.ClosestFullscreenDisplayMode(int32(width), int32(height), refreshRate, false)

		if err != nil || mode == nil {
			log.Printf("No matching fullscreen display mode for %dx%d (%v), falling back to borderless fullscreen", width, height, err)
			if err = sdlWindow.SetFullscreenMode(nil); err != nil {
				panic(err)
			}
		} else {
			if int(mode.W) != width || int(mode.H) != height {
				log.Printf("Requested fullscreen resolution %dx%d unavailable, using closest mode %dx%d", width, height, mode.W, mode.H)
			}

			if err = sdlWindow.SetFullscreenMode(mode); err != nil {
				log.Printf("Failed to set fullscreen display mode %dx%d (%v), falling back to borderless fullscreen", mode.W, mode.H, err)
				if err = sdlWindow.SetFullscreenMode(nil); err != nil {
					panic(err)
				}
			}
		}

		if err = sdlWindow.SetFullscreen(true); err != nil {
			panic(err)
		}

		fullscreen = true
	}

	if !props.Hidden {
		if err = sdlWindow.Show(); err != nil {
			return
		}
	}

	if props.Fullscreen && !props.Hidden {
		if err = sdlWindow.Sync(); err != nil {
			log.Println("Failed to sync fullscreen window:", err)
		}
	}

	if !offscreenCtx {
		if err = sdlWindow.StartTextInput(); err != nil {
			panic(err)
		}
	}

	if props.IconName != "" && !offscreenCtx {
		loadIconsSDL(props.IconName)
	}

	platformCreateGLContext(sdlWindow, width, height, props)
}

// chooseWindowSize selects the window size query used for drawable/framebuffer
// dimensions (windowDrawableSize, which backs GetFramebufferSize). macOS does
// not request SDL_WINDOW_HIGH_PIXEL_DENSITY, so its logical and drawable sizes
// match 1:1 and Size() is used; other platforms use the physical
// SizeInPixels() size for the GL viewport and screenshots.
// Cursor coordinates use the logical window size instead (GetCursorPosition,
// GetLogicalSize, and windowLogicalSize).
func chooseWindowSize(goos string, logical, pixels func() (int32, int32, error)) (int32, int32, error) {
	if goos == "darwin" {
		return logical()
	}
	return pixels()
}

// windowDrawableSize returns the size of the window's drawable/framebuffer.
func windowDrawableSize(window *sdl.Window, goos string) (int, int, error) {
	w, h, err := chooseWindowSize(goos, window.Size, window.SizeInPixels)
	return int(w), int(h), err
}

// windowLogicalSize returns the window size in the coordinate space used by
// SDL window Position() and global cursor positions (used by getWindowBounds
// for cursor clamping). Unlike GetFramebufferSize, this stays in logical/window
// coordinates on non-macOS platforms too.
func windowLogicalSize(window *sdl.Window) (int32, int32, error) {
	return window.Size()
}

func GetFramebufferSize() (int, int) {
	w, h, err := windowDrawableSize(sdlWindow, runtime.GOOS)
	if err != nil {
		panic(err)
	}

	return int(w), int(h)
}

// GetLogicalSize returns the window size in logical coordinates, matching
// GetCursorPosition().
func GetLogicalSize() (int, int) {
	w, h, err := windowLogicalSize(sdlWindow)
	if err != nil {
		panic(err)
	}

	return int(w), int(h)
}

func resolveFullscreenSize(mode *sdl.DisplayMode, fallbackSize func() (int32, int32, error), desktopMode func() (*sdl.DisplayMode, error)) (int, int, bool) {
	if mode != nil && mode.W > 0 && mode.H > 0 {
		return int(mode.W), int(mode.H), true
	}

	if fallbackSize != nil {
		if w, h, err := fallbackSize(); err == nil && w > 0 && h > 0 {
			return int(w), int(h), true
		}
	}

	if desktopMode != nil {
		if dm, err := desktopMode(); err == nil && dm != nil && dm.W > 0 && dm.H > 0 {
			return int(dm.W), int(dm.H), true
		}
	}

	return 0, 0, false
}

func GetFullscreenModeSize() (int, int, bool) {
	if sdlWindow == nil || !fullscreen {
		return 0, 0, false
	}

	return resolveFullscreenSize(
		sdlWindow.FullscreenMode(),
		func() (int32, int32, error) {
			return chooseWindowSize(runtime.GOOS, sdlWindow.Size, sdlWindow.SizeInPixels)
		},
		func() (*sdl.DisplayMode, error) {
			display := sdl.GetDisplayForWindow(sdlWindow)
			if display == 0 {
				display = sdl.GetPrimaryDisplay()
			}
			return display.DesktopDisplayMode()
		},
	)
}

func IsHovered() bool {
	return hovered
}

func IsFocused() bool {
	return sdlWindow.Flags()&sdl.WINDOW_INPUT_FOCUS > 0
}

func Focus() {
	if err := sdlWindow.Raise(); err != nil {
		panic(err)
	}
}

func IsMinimized() bool {
	return sdlWindow.Flags()&sdl.WINDOW_MINIMIZED > 0
}

func GetCursorPosition() (float32, float32) {
	if sdlWindow.RelativeMouseMode() {
		_, x, y := sdl.GetMouseState()

		return x, y
	}

	xW, yW, _ := sdlWindow.Position()
	_, xG, yG := sdl.GetGlobalMouseState()

	return xG - float32(xW), yG - float32(yW)
}

func GetRelativePosition() (float32, float32) {
	_, xG, yG := sdl.GetRelativeMouseState()

	return xG, yG
}

func getWindowBounds() (tl, br vector.Vector2f) {
	xW, yW, _ := sdlWindow.Position()
	w, h, _ := windowLogicalSize(sdlWindow)

	return vector.NewVec2f(float32(xW), float32(yW)), vector.NewVec2f(float32(xW)+float32(w), float32(yW)+float32(h))
}

func SetCursorPosition(x, y float32) {
	tl, br := getWindowBounds()

	if x < 0 || x > br.X-tl.X || y < 0 || y > br.Y-tl.Y {
		hovered = false
	} else {
		hovered = true
	}

	err := sdl.WarpMouseGlobal(x+tl.X, y+tl.Y)
	if err != nil {
		panic(err)
	}
}

func SetWindowCursorPosition(x, y float32) {
	sdlWindow.WarpMouseIn(x, y)
}

func SetRawInput(on bool) {
	if err := sdlWindow.SetRelativeMouseMode(on); err != nil {
		panic(err)
	}
}

func SetCursorVisible(visible bool) {
	if visible {
		if err := sdl.ShowCursor(); err != nil {
			return
		}
	} else {
		if err := sdl.HideCursor(); err != nil {
			return
		}
	}
}

func GetLeftClick() bool {
	flags, _, _ := sdl.GetMouseState()

	return flags&(1<<(sdl.BUTTON_LEFT-1)) != 0
}

func GetRightClick() bool {
	flags, _, _ := sdl.GetMouseState()

	return flags&(1<<(sdl.BUTTON_RIGHT-1)) != 0
}

func GetKeyState(key sdl.Keycode) Action {
	kMutex.RLock()
	defer kMutex.RUnlock()

	if keyMap[key] {
		return Press
	}

	return Release
}

func Minimize() {
	if err := sdlWindow.Minimize(); err != nil {
		panic(err)
	}
}

func Restore() {
	if err := sdlWindow.Restore(); err != nil {
		panic(err)
	}
}

func ShouldClose() bool {
	return sdlShouldClose.Load()
}

func SetShouldClose(shouldClose bool) {
	sdlShouldClose.Store(shouldClose)
}

func SetTitle(title string) {
	if sdlWindow != nil {
		_ = sdlWindow.SetTitle(title)
	}
}

func StartProgress() {
	if err := sdlWindow.SetProgressState(sdl.PROGRESS_STATE_NORMAL); err != nil {
		startProgressWarn.Do(func() {
			log.Printf("Failed to set progress state (further errors suppressed): %v", err)
		})
	}
}

func StopProgress() {
	if err := sdlWindow.SetProgressState(sdl.PROGRESS_STATE_NONE); err != nil {
		stopProgressWarn.Do(func() {
			log.Printf("Failed to clear progress state (further errors suppressed): %v", err)
		})
	}
}

func ErrorProgress() {
	if err := sdlWindow.SetProgressState(sdl.PROGRESS_STATE_ERROR); err != nil {
		errorProgressWarn.Do(func() {
			log.Printf("Failed to set error progress state (further errors suppressed): %v", err)
		})
	}
}

func SetProgress(value float32) {
	if err := sdlWindow.SetProgressValue(value); err != nil {
		setProgressWarn.Do(func() {
			log.Printf("Failed to set progress value (further errors suppressed): %v", err)
		})
	}
}

func loadIconsSDL(name string) {
	var iconSizes = []int{128, 64, 48, 32, 24, 16}
	if runtime.GOOS == "windows" { // windows looks broken with higher res icons, so 32px one is the first
		iconSizes = []int{32, 128, 64, 48, 24, 16}
	}

	var mainIcon *sdl.Surface

	var toDispose []*texture.Pixmap

	for i, size := range iconSizes {
		pxMap, _ := assets.GetPixmap("assets/textures/" + strings.Replace(name, "*", strconv.Itoa(size), 1) + ".png")

		icon, err := sdl.CreateSurfaceFrom(size, size, sdl.PIXELFORMAT_RGBA32, pxMap.Data, size*4)

		if err != nil {
			panic(err)
		}

		if i == 0 {
			mainIcon = icon
		} else if err = mainIcon.AddAlternateImage(icon); err != nil {
			panic(err)
		}

		toDispose = append(toDispose, pxMap)
	}

	err := sdlWindow.SetIcon(mainIcon)
	if err != nil {
		log.Println("Failed to load window icons:", err.Error())
	}

	for _, pxMap := range toDispose {
		pxMap.Dispose()
	}
}

func GetPrimaryRefreshRate() float32 {
	if offscreenCtx {
		return 60
	}

	data, err := sdl.GetPrimaryDisplay().CurrentDisplayMode()
	if err != nil {
		panic(err)
	}

	return data.RefreshRate
}

func selectStandardMode(modes []*sdl.DisplayMode, physW, physH int32, refreshRate, pixelDensity float32) (*sdl.DisplayMode, bool) {
	tol := math.Max(2, math.Ceil(float64(pixelDensity)))

	var best *sdl.DisplayMode
	var bestDist float64
	var bestHzDiff float64

	for _, m := range modes {
		if m == nil || m.PixelDensity > 1 {
			continue
		}

		if math.Abs(float64(m.W-physW)) > tol || math.Abs(float64(m.H-physH)) > tol {
			continue
		}

		dw := float64(m.W - physW)
		dh := float64(m.H - physH)
		dist := dw*dw + dh*dh
		hzDiff := math.Abs(float64(m.RefreshRate - refreshRate))

		better := false
		if best == nil || dist < bestDist {
			better = true
		} else if dist == bestDist {
			if refreshRate > 0 {
				better = hzDiff < bestHzDiff
			} else {
				better = m.RefreshRate > best.RefreshRate
			}
		}

		if better {
			best = m
			bestDist = dist
			bestHzDiff = hzDiff
		}
	}

	return best, best != nil
}

func findNearestStandardMode(display sdl.DisplayID, physW, physH int32, refreshRate, pixelDensity float32) (*sdl.DisplayMode, bool) {
	tol := math.Max(2, math.Ceil(float64(pixelDensity)))

	if closest, err := display.ClosestFullscreenDisplayMode(physW, physH, refreshRate, false); err == nil && closest != nil &&
		closest.PixelDensity <= 1 &&
		math.Abs(float64(closest.W-physW)) <= tol && math.Abs(float64(closest.H-physH)) <= tol {
		return closest, true
	}

	modes, err := display.FullscreenDisplayModes()
	if err != nil {
		return nil, false
	}

	return selectStandardMode(modes, physW, physH, refreshRate, pixelDensity)
}

func GetPrimaryLogicalSize() (int, int) {
	if offscreenCtx {
		return 3840, 2160
	}

	data, err := sdl.GetPrimaryDisplay().CurrentDisplayMode()
	if err != nil {
		panic(err)
	}

	return int(data.W), int(data.H)
}

func GetPrimaryVideoMode() sdl.DisplayMode {
	if offscreenCtx {
		return sdl.DisplayMode{
			W:           3840,
			H:           2160,
			RefreshRate: 60,
		}
	}

	display := sdl.GetPrimaryDisplay()

	data, err := display.CurrentDisplayMode()
	if err != nil {
		panic(err)
	}

	mode := *data

	if mode.PixelDensity > 1 {
		physW := int32(math.Round(float64(mode.W) * float64(mode.PixelDensity)))
		physH := int32(math.Round(float64(mode.H) * float64(mode.PixelDensity)))

		if closest, ok := findNearestStandardMode(display, physW, physH, mode.RefreshRate, mode.PixelDensity); ok {
			return *closest
		}
	}

	return mode
}

func AddToClipboard(text string) {
	if err := sdl.SetClipboardText(text); err != nil {
		panic(err)
	}
}

// GetClipboardText returns the current system clipboard text, or an empty
// string when SDL isn't ready or the clipboard can't be read.
func GetClipboardText() string {
	if !sdlLoaded.Load() {
		return ""
	}

	text, err := sdl.GetClipboardText()
	if err != nil {
		log.Println("sdl: couldn't get clipboard text:", err)
		return ""
	}

	return text
}

// SetClipboardText replaces the system clipboard text.
func SetClipboardText(text string) error {
	if !sdlLoaded.Load() {
		return errors.New("sdl: library not loaded")
	}

	return sdl.SetClipboardText(text)
}

func IsMainThread() bool {
	if !sdlLoaded.Load() {
		return false
	}
	return sdl.IsMainThread()
}

// IsSDLLoaded reports whether the SDL3 shared library has been loaded.
func IsSDLLoaded() bool {
	return sdlLoaded.Load()
}
