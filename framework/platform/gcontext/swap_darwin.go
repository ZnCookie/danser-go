//go:build darwin

package gcontext

/*
#include "metal_present_darwin.h"
*/
import "C"

import (
	"errors"
	"log"

	"github.com/Zyko0/go-sdl3/sdl"
)

var darwinPresent presentBridgeState

// platformInvalidateSwapInterval forces the display refresh rate to be
// re-queried when the window moves to another display or the display mode
// changes. If an interval was already applied (for example in the game loop,
// which only calls SetSwapInterval when the VSync setting changes), it is
// re-applied immediately with the new display's refresh rate.
func platformInvalidateSwapInterval() {
	if !darwinPresent.swapIntervalSet {
		return
	}
	interval := darwinPresent.lastSwapInterval
	darwinPresent.swapIntervalSet = false
	SetSwapInterval(interval)
}

func SetSwapInterval(interval int) {
	requireMainThread("SetSwapInterval")
	if offscreenCtx {
		return
	}

	// The launcher calls SetSwapInterval every frame; skip redundant SDL/C
	// calls and the display mode query when the interval did not change.
	// platformInvalidateSwapInterval clears the cache when the window display
	// or display mode changes, so the refresh rate is re-queried then.
	if shouldSkipSwapInterval(darwinPresent.swapIntervalSet, darwinPresent.lastSwapInterval, interval) {
		return
	}

	var windowDisplay uint32
	if sdlWindow != nil {
		windowDisplay = uint32(sdl.GetDisplayForWindow(sdlWindow))
	}
	var primaryDisplay uint32
	if windowDisplay == 0 {
		primaryDisplay = uint32(sdl.GetPrimaryDisplay())
	}
	refreshRate := 60.0
	display := sdl.DisplayID(resolvePresentDisplay(windowDisplay, primaryDisplay))
	if data, err := display.CurrentDisplayMode(); err == nil && data != nil && data.RefreshRate > 0 {
		refreshRate = float64(data.RefreshRate)
	}

	C.darwinMetalPresentSetSwapInterval(C.int(interval), C.double(refreshRate))
	darwinPresent.lastSwapInterval = interval
	darwinPresent.swapIntervalSet = true
}

func darwinWindowSize() (int, int, bool) {
	if sdlWindow == nil {
		return 0, 0, false
	}
	w, h, err := sdlWindow.Size()
	if err != nil || w <= 0 || h <= 0 {
		return 0, 0, false
	}
	return int(w), int(h), true
}

func darwinResizeEGL(width, height int) error {
	if C.darwinEGLResize(C.int(width), C.int(height)) != 0 {
		return errors.New(C.GoString(C.darwinEGLLastError()))
	}
	return nil
}

func darwinResizeMetal(width, height int) error {
	if C.darwinMetalPresentResize(C.int(width), C.int(height)) != 0 {
		return errors.New(C.GoString(C.darwinMetalPresentLastError()))
	}
	return nil
}

func darwinWaitIdle() {
	if C.darwinMetalPresentWaitIdle() != 0 {
		log.Println("macOS Metal present wait timed out before resize; continuing")
	}
}

// resizeDarwinPresent resizes the EGL Pbuffer and the Metal present textures.
// It must run before the next frame is rendered, never before presenting the
// frame that was rendered into the current Pbuffer.
func resizeDarwinPresent(width, height int) bool {
	return darwinPresent.resize(
		width,
		height,
		darwinWaitIdle,
		darwinResizeEGL,
		darwinResizeMetal,
		log.Printf,
	)
}

// platformSyncWindowSize resizes the Pbuffer when a window resize event is
// received, so the next frame renders at the new size.
func platformSyncWindowSize() {
	requireMainThread("platformSyncWindowSize")
	darwinPresent.syncWindowSize(
		offscreenCtx,
		darwinWindowSize,
		darwinWaitIdle,
		darwinResizeEGL,
		darwinResizeMetal,
		log.Printf,
	)
}

func SwapBuffers() {
	requireMainThread("SwapBuffers")
	if offscreenCtx {
		// Offscreen recording and screenshots read pixels from the EGL Pbuffer
		// directly, so there is nothing to present.
		return
	}

	w, h, sizeOK := darwinWindowSize()
	var flags sdl.WindowFlags
	if sdlWindow != nil {
		flags = sdlWindow.Flags()
	}

	// Minimized, hidden, or zero-sized windows have no drawable; skip the
	// present instead of reading an empty framebuffer or resizing the Pbuffer.
	// Throttle anyway so a skipped present cannot spin the main loop or break
	// the launcher's reduced refresh rate.
	if shouldSkipDarwinPresent(
		offscreenCtx,
		sdlWindow != nil,
		flags&sdl.WINDOW_MINIMIZED != 0,
		flags&sdl.WINDOW_HIDDEN != 0,
		sizeOK,
	) {
		C.darwinMetalPresentThrottle()
		return
	}

	// Present the frame that was rendered into the current Pbuffer before
	// resizing it. Resizing first would destroy the just-rendered frame and
	// present an empty Pbuffer.
	switch res := C.darwinMetalPresentSwap(); {
	case res < 0:
		darwinPresent.logSwapError(C.GoString(C.darwinMetalPresentLastError()), func(errText string) {
			log.Println("macOS Metal present failed:", errText)
		})
	case res == 0:
		darwinPresent.markSwapSuccess()
	default:
		// Skipped frame (hidden/minimized/occluded window): neither an error nor
		// a success, so keep lastSwapError to avoid alternating log spam.
	}

	// Resize the Pbuffer and Metal textures for the next frame.
	resizeDarwinPresent(w, h)
}
