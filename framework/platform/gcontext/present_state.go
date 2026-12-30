package gcontext

import (
	"fmt"

	"github.com/Zyko0/go-sdl3/sdl"
)

// presentBridgeState holds the Go-side presentation cache and error-reporting
// state for the macOS EGL + Metal present bridge. Keeping the state and resize
// orchestration in platform-independent Go lets unit tests exercise the real
// production logic on every platform.
type presentBridgeState struct {
	width            int
	height           int
	initialized      bool
	lastSwapInterval int
	swapIntervalSet  bool
	lastSwapError    string
	lastResizeError  string
}

// reset clears cached present dimensions, swap interval state, and error
// suppression so a recreated context logs new errors.
func (s *presentBridgeState) reset() {
	s.width = 0
	s.height = 0
	s.initialized = false
	s.lastSwapInterval = 0
	s.swapIntervalSet = false
	s.lastSwapError = ""
	s.lastResizeError = ""
}

// markInitialized records the ready dimensions after initializing the Metal
// present bridge.
func (s *presentBridgeState) markInitialized(width, height int) {
	s.width = max(width, 1)
	s.height = max(height, 1)
	s.initialized = true
	s.swapIntervalSet = false
}

func (s *presentBridgeState) logResizeError(errText string, logf func(format string, args ...any)) {
	if errText == "" || logf == nil || errText == s.lastResizeError {
		return
	}
	s.lastResizeError = errText
	logf("%s", errText)
}

// resize resizes the paired EGL Pbuffer and Metal present textures. It must run
// before the next frame is rendered, never before presenting the frame that was
// rendered into the current Pbuffer.
func (s *presentBridgeState) resize(
	width, height int,
	waitIdle func(),
	resizeEGL, resizeMetal func(width, height int) error,
	logf func(format string, args ...any),
) bool {
	if width <= 0 || height <= 0 {
		return false
	}

	if canSkipPresentResize(s.width, s.height, width, height) {
		return true
	}

	if waitIdle != nil {
		waitIdle()
	}

	eglOK := true
	if resizeEGL != nil {
		if err := resizeEGL(width, height); err != nil {
			eglOK = false
			s.logResizeError(fmt.Sprintf("Failed to resize macOS EGL Pbuffer to %dx%d: %v", width, height, err), logf)
			s.width, s.height = presentResizeCacheAfterAttempt(width, height, false, false)
			return false
		}
	}

	metalOK := true
	if resizeMetal != nil {
		if err := resizeMetal(width, height); err != nil {
			metalOK = false
			s.logResizeError(fmt.Sprintf("Failed to resize macOS Metal present textures to %dx%d: %v", width, height, err), logf)
		}
	}

	// The EGL Pbuffer may already be at the target size while the Metal
	// textures are not, so only cache a ready size when both calls succeeded.
	s.width, s.height = presentResizeCacheAfterAttempt(width, height, eglOK, metalOK)
	if s.width > 0 {
		s.lastResizeError = ""
		return true
	}
	return false
}

// syncWindowSize resizes the paired present surfaces after a window resize
// event so the next frame renders at the new size.
func (s *presentBridgeState) syncWindowSize(
	offscreen bool,
	getSize func() (int, int, bool),
	waitIdle func(),
	resizeEGL, resizeMetal func(width, height int) error,
	logf func(format string, args ...any),
) bool {
	if !shouldSyncPresentWindowSize(offscreen, s.initialized) || getSize == nil {
		return false
	}

	w, h, ok := getSize()
	if !ok {
		return false
	}

	return s.resize(w, h, waitIdle, resizeEGL, resizeMetal, logf)
}

// logSwapError records the latest swap error text and reports it only when it
// differs from the previously reported error. A transient failure therefore
// cannot permanently silence a later, unrelated failure.
func (s *presentBridgeState) logSwapError(errText string, logFn func(errText string)) {
	if errText == "" || logFn == nil {
		return
	}
	if errText == s.lastSwapError {
		return
	}
	s.lastSwapError = errText
	logFn(errText)
}

// markSwapSuccess clears the last reported swap error so the same error is
// logged again if it reappears after a successful present.
func (s *presentBridgeState) markSwapSuccess() {
	s.lastSwapError = ""
}

// canSkipPresentResize reports whether the cached dimensions prove that both
// the EGL Pbuffer and the Metal present textures are ready for width x height.
// A zero (or negative) cached dimension means the surfaces are invalid or their
// state is unknown, so a resize must never be skipped in that case.
func canSkipPresentResize(cachedWidth, cachedHeight, width, height int) bool {
	return width > 0 && height > 0 && cachedWidth == width && cachedHeight == height
}

// presentResizeCacheAfterAttempt returns the dimensions that may be cached
// after a paired EGL + Metal resize attempt. Only when both sides succeed do
// the dimensions represent ready surfaces; any partial failure invalidates the
// cache so subsequent retries cannot short-circuit on a stale size.
func presentResizeCacheAfterAttempt(width, height int, eglOK, metalOK bool) (int, int) {
	if width <= 0 || height <= 0 || !eglOK || !metalOK {
		return 0, 0
	}
	return width, height
}

// shouldSkipSwapInterval reports whether the requested interval matches the
// last interval successfully passed to the Metal present bridge. The set flag
// distinguishes an uninitialized cache from valid intervals such as -1.
func shouldSkipSwapInterval(set bool, last, next int) bool {
	return set && last == next
}

// shouldInvalidateSwapInterval reports whether an SDL event means the window's
// target display or that display's current mode changed, requiring the refresh
// rate cached for Metal present throttling to be re-queried.
func shouldInvalidateSwapInterval(eventType sdl.EventType) bool {
	return eventType == sdl.EVENT_WINDOW_DISPLAY_CHANGED ||
		eventType == sdl.EVENT_DISPLAY_CURRENT_MODE_CHANGED
}

// shouldSyncPresentWindowSize reports whether a window resize event should
// resize the present surfaces. It depends on bridge initialization rather than
// cached dimensions so resize events still retry after a failed resize.
func shouldSyncPresentWindowSize(offscreen, initialized bool) bool {
	return !offscreen && initialized
}

// shouldSkipDarwinPresent reports whether a macOS windowed SwapBuffers call
// should skip the Metal present. Offscreen contexts have no window to present,
// and missing, minimized, hidden, or zero-sized windows have no drawable to
// read back.
func shouldSkipDarwinPresent(offscreen, windowValid, minimized, hidden, sizeOK bool) bool {
	return offscreen || !windowValid || minimized || hidden || !sizeOK
}

// resolvePresentDisplay prefers the display that owns the window and falls
// back to the primary display only when SDL cannot resolve one. The window
// display may run at a different refresh rate than the primary display, so
// frame-interval throttling must use it.
func resolvePresentDisplay(windowDisplay, primaryDisplay uint32) uint32 {
	if windowDisplay != 0 {
		return windowDisplay
	}
	return primaryDisplay
}
