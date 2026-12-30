package gcontext

import (
	"errors"
	"testing"

	"github.com/Zyko0/go-sdl3/sdl"
)

func TestCanSkipPresentResize(t *testing.T) {
	tests := []struct {
		name             string
		cachedW, cachedH int
		targetW, targetH int
		wantSkip         bool
	}{
		{"uninitialized cache", 0, 0, 800, 600, false},
		{"invalidated cache", 0, 0, 800, 600, false},
		{"different size", 800, 600, 1024, 768, false},
		{"matching ready size", 800, 600, 800, 600, true},
		{"matching size with zero target", 800, 600, 0, 600, false},
		{"negative target", 800, 600, -1, 600, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := canSkipPresentResize(tt.cachedW, tt.cachedH, tt.targetW, tt.targetH); got != tt.wantSkip {
				t.Fatalf("canSkipPresentResize(%d,%d,%d,%d) = %v, want %v",
					tt.cachedW, tt.cachedH, tt.targetW, tt.targetH, got, tt.wantSkip)
			}
		})
	}
}

func TestPresentResizeCacheAfterAttempt(t *testing.T) {
	tests := []struct {
		name           string
		w, h           int
		eglOK, metalOK bool
		wantW, wantH   int
	}{
		{"both succeed", 1024, 768, true, true, 1024, 768},
		{"EGL failed", 1024, 768, false, false, 0, 0},
		{"Metal failed after EGL succeeded", 1024, 768, true, false, 0, 0},
		{"invalid size", 0, 768, true, true, 0, 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, h := presentResizeCacheAfterAttempt(tt.w, tt.h, tt.eglOK, tt.metalOK)
			if w != tt.wantW || h != tt.wantH {
				t.Fatalf("presentResizeCacheAfterAttempt(%d,%d,%v,%v) = (%d,%d), want (%d,%d)",
					tt.w, tt.h, tt.eglOK, tt.metalOK, w, h, tt.wantW, tt.wantH)
			}
		})
	}
}

// presentResizeSim exercises the real presentBridgeState production methods
// with injected EGL/Metal/waitIdle callbacks so the resize cache and error
// state machine can be tested without compiling the darwin-only bridge.
type presentResizeSim struct {
	state              presentBridgeState
	eglW, eglH         int
	metalW, metalH     int // zero means C-side surfaces were destroyed
	metalReady         bool
	waitIdleCalls      int
	eglFail, metalFail bool
}

func (s *presentResizeSim) init(w, h int) {
	s.eglW, s.eglH = w, h
	s.metalW, s.metalH = w, h
	s.metalReady = true
	s.state.reset()
	s.state.markInitialized(w, h)
}

func (s *presentResizeSim) canSkipResize(w, h int) bool {
	if !canSkipPresentResize(s.state.width, s.state.height, w, h) {
		return false
	}
	// Mirror darwinMetalPresentResize's surfacesReady short-circuit.
	return s.metalReady && s.metalW == w && s.metalH == h
}

func (s *presentResizeSim) resizeEGL(w, h int) error {
	if s.eglFail {
		return errors.New("egl resize failed")
	}
	s.eglW, s.eglH = w, h
	return nil
}

func (s *presentResizeSim) resizeMetal(w, h int) error {
	if s.metalFail {
		// destroySurfaces clears both surfaces and gPresentWidth/Height.
		s.metalW, s.metalH = 0, 0
		s.metalReady = false
		return errors.New("metal resize failed")
	}
	s.metalW, s.metalH = w, h
	s.metalReady = true
	return nil
}

func (s *presentResizeSim) resize(w, h int) bool {
	return s.state.resize(w, h, func() { s.waitIdleCalls++ }, s.resizeEGL, s.resizeMetal, nil)
}

func TestPresentResizeMetalFailureThenShrinkBackToOriginalSize(t *testing.T) {
	const (
		origW, origH     = 800, 600
		targetW, targetH = 1024, 768
	)

	sim := &presentResizeSim{}
	sim.init(origW, origH)
	sim.metalFail = true

	// A -> B: EGL succeeds, Metal recreateSurfaces fails.
	if sim.resize(targetW, targetH) {
		t.Fatal("resize to target size unexpectedly succeeded with Metal failure injected")
	}
	if sim.canSkipResize(targetW, targetH) {
		t.Fatal("failed target size must not be skipped")
	}
	if sim.canSkipResize(origW, origH) {
		t.Fatal("original size must not be skipped after Metal surfaces were destroyed")
	}
	if sim.metalW != 0 || sim.metalH != 0 || sim.metalReady {
		t.Fatalf("C-side size cache must be invalidated on failure, got %dx%d ready=%v",
			sim.metalW, sim.metalH, sim.metalReady)
	}
	if sim.state.width != 0 || sim.state.height != 0 {
		t.Fatalf("Go-side size cache must be invalidated on failure, got %dx%d", sim.state.width, sim.state.height)
	}

	// Shrink back to A: both sides must be rebuilt instead of short-circuiting.
	sim.metalFail = false
	if !sim.resize(origW, origH) {
		t.Fatal("resize back to original size failed after Metal recovered")
	}
	if sim.eglW != origW || sim.eglH != origH || sim.metalW != origW || sim.metalH != origH {
		t.Fatalf("EGL and Metal sizes diverged: EGL %dx%d, Metal %dx%d",
			sim.eglW, sim.eglH, sim.metalW, sim.metalH)
	}
	if !sim.canSkipResize(origW, origH) {
		t.Fatal("successful resize should make the matching size skippable")
	}
	if sim.waitIdleCalls != 2 {
		t.Fatalf("waitIdleCalls = %d, want 2", sim.waitIdleCalls)
	}
}

func TestPresentResizeRetrySameTargetAfterMetalFailure(t *testing.T) {
	sim := &presentResizeSim{}
	sim.init(800, 600)
	sim.metalFail = true

	if sim.resize(1024, 768) {
		t.Fatal("first resize unexpectedly succeeded")
	}
	if sim.canSkipResize(1024, 768) {
		t.Fatal("failed target size must not be skipped on retry")
	}

	// Subsequent SwapBuffers at the same window size retries EGL (already at
	// target) and Metal recreation.
	sim.metalFail = false
	if !sim.resize(1024, 768) {
		t.Fatal("retry at the same target size failed")
	}
	if !sim.canSkipResize(1024, 768) {
		t.Fatal("cache should be valid after retry succeeds")
	}
}

func TestPresentResizeEGLErrorDoesNotDesyncMetal(t *testing.T) {
	sim := &presentResizeSim{}
	sim.init(800, 600)
	sim.eglFail = true

	if sim.resize(1024, 768) {
		t.Fatal("resize unexpectedly succeeded with EGL failure injected")
	}
	if sim.state.width != 0 || sim.state.height != 0 {
		t.Fatalf("Go-side cache must be invalidated on EGL failure, got %dx%d", sim.state.width, sim.state.height)
	}
	// Metal surfaces were never resized to the target size.
	if sim.metalW != 800 || sim.metalH != 600 || !sim.metalReady {
		t.Fatalf("Metal surfaces should stay at the previous size, got %dx%d ready=%v",
			sim.metalW, sim.metalH, sim.metalReady)
	}

	sim.eglFail = false
	if !sim.resize(800, 600) {
		t.Fatal("resize back to original size failed after EGL recovered")
	}
	if !sim.canSkipResize(800, 600) {
		t.Fatal("cache should be valid after recovery")
	}
}

func TestShouldInvalidateSwapInterval(t *testing.T) {
	if !shouldInvalidateSwapInterval(sdl.EVENT_WINDOW_DISPLAY_CHANGED) {
		t.Error("WINDOW_DISPLAY_CHANGED must invalidate swap interval cache")
	}
	if !shouldInvalidateSwapInterval(sdl.EVENT_DISPLAY_CURRENT_MODE_CHANGED) {
		t.Error("DISPLAY_CURRENT_MODE_CHANGED must invalidate swap interval cache")
	}
	if shouldInvalidateSwapInterval(sdl.EVENT_WINDOW_RESIZED) {
		t.Error("WINDOW_RESIZED must not invalidate swap interval cache")
	}
}

func TestShouldSyncPresentWindowSize(t *testing.T) {
	tests := []struct {
		name        string
		offscreen   bool
		initialized bool
		want        bool
	}{
		{"not initialized", false, false, false},
		{"offscreen", true, true, false},
		{"initialized windowed", false, true, true},
		{"offscreen uninitialized", true, false, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := shouldSyncPresentWindowSize(tt.offscreen, tt.initialized); got != tt.want {
				t.Fatalf("shouldSyncPresentWindowSize(%v, %v) = %v, want %v",
					tt.offscreen, tt.initialized, got, tt.want)
			}
		})
	}
}

func TestShouldSkipSwapInterval(t *testing.T) {
	if shouldSkipSwapInterval(false, 0, -1) {
		t.Fatal("first swap interval -1 (adaptive vsync) must not be skipped")
	}
	if shouldSkipSwapInterval(false, -1, 0) {
		t.Fatal("first swap interval 0 must not be skipped")
	}
	if shouldSkipSwapInterval(false, 0, 1) {
		t.Fatal("first swap interval 1 must not be skipped")
	}
	if !shouldSkipSwapInterval(true, -1, -1) {
		t.Fatal("repeated swap interval -1 should be skipped once set")
	}
	if !shouldSkipSwapInterval(true, 1, 1) {
		t.Fatal("repeated swap interval 1 should be skipped once set")
	}
	if shouldSkipSwapInterval(true, 1, 2) {
		t.Fatal("changed swap interval must not be skipped")
	}
}

func (s *presentResizeSim) syncWindowSize(w, h int) bool {
	return s.state.syncWindowSize(
		false,
		func() (int, int, bool) { return w, h, true },
		func() { s.waitIdleCalls++ },
		s.resizeEGL,
		s.resizeMetal,
		nil,
	)
}

func TestPresentWindowResizeEventRetriesAfterFailure(t *testing.T) {
	sim := &presentResizeSim{}
	sim.init(800, 600)
	sim.metalFail = true

	if sim.syncWindowSize(1024, 768) {
		t.Fatal("window resize event unexpectedly succeeded with Metal failure injected")
	}
	if sim.state.width != 0 || sim.state.height != 0 {
		t.Fatalf("failed resize must clear cached size, got %dx%d", sim.state.width, sim.state.height)
	}

	// The next window resize event must retry even though cached width/height
	// are zero, without waiting for a SwapBuffers call to fail first.
	sim.metalFail = false
	if !sim.syncWindowSize(1024, 768) {
		t.Fatal("next window resize event did not retry after failed resize")
	}
	if sim.state.width != 1024 || sim.state.height != 768 {
		t.Fatalf("cached size = %dx%d after recovery, want 1024x768", sim.state.width, sim.state.height)
	}

	sim.state.initialized = false
	if sim.syncWindowSize(1280, 720) {
		t.Fatal("uninitialized bridge must not sync window size")
	}
}

func TestPresentBridgeStateResetsSwapErrorOnce(t *testing.T) {
	var state presentBridgeState
	state.markInitialized(800, 600)

	var logged []string
	logErr := func(errText string) { logged = append(logged, errText) }

	state.logSwapError("first error", logErr)
	state.logSwapError("first error", logErr)
	if len(logged) != 1 || logged[0] != "first error" {
		t.Fatalf("logSwapError calls before reset = %q, want [first error]", logged)
	}

	state.reset()
	state.markInitialized(800, 600)
	state.logSwapError("first error", logErr)
	state.logSwapError("first error", logErr)
	if len(logged) != 2 {
		t.Fatalf("logSwapError calls after reset = %d, want 2", len(logged))
	}
}

func TestPresentBridgeStateLogsDistinctSwapErrors(t *testing.T) {
	var state presentBridgeState
	state.markInitialized(800, 600)

	var logged []string
	logErr := func(errText string) { logged = append(logged, errText) }

	state.logSwapError("error A", logErr)
	state.logSwapError("error A", logErr)
	state.logSwapError("error B", logErr)
	state.logSwapError("error A", logErr)

	want := []string{"error A", "error B", "error A"}
	if len(logged) != len(want) {
		t.Fatalf("logged = %q, want %q", logged, want)
	}
	for i := range want {
		if logged[i] != want[i] {
			t.Fatalf("logged[%d] = %q, want %q", i, logged[i], want[i])
		}
	}
}

func TestPresentBridgeStateLogsSameErrorAgainAfterSuccess(t *testing.T) {
	var state presentBridgeState
	state.markInitialized(800, 600)

	var logged []string
	logErr := func(errText string) { logged = append(logged, errText) }

	state.logSwapError("transient error", logErr)
	state.logSwapError("transient error", logErr)
	if len(logged) != 1 {
		t.Fatalf("logged before success = %q, want one entry", logged)
	}

	// A successful present clears the suppression state, so a later recurrence
	// of the same error must be reported again.
	state.markSwapSuccess()
	state.logSwapError("transient error", logErr)
	if len(logged) != 2 {
		t.Fatalf("logged after success = %q, want two entries", logged)
	}

	// Empty error text and a nil logger must never record or panic.
	state.logSwapError("", nil)
	state.logSwapError("ignored", nil)
	if len(logged) != 2 {
		t.Fatalf("nil logger changed logged = %q", logged)
	}
	if state.lastSwapError != "transient error" {
		t.Fatalf("lastSwapError = %q, want %q", state.lastSwapError, "transient error")
	}
}

func TestShouldSkipDarwinPresent(t *testing.T) {
	tests := []struct {
		name        string
		offscreen   bool
		windowValid bool
		minimized   bool
		hidden      bool
		sizeOK      bool
		want        bool
	}{
		{"visible valid window presents", false, true, false, false, true, false},
		{"offscreen skips", true, true, false, false, true, true},
		{"missing window skips", false, false, false, false, true, true},
		{"minimized skips", false, true, true, false, true, true},
		{"hidden skips", false, true, false, true, true, true},
		{"zero size skips", false, true, false, false, false, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := shouldSkipDarwinPresent(tt.offscreen, tt.windowValid, tt.minimized, tt.hidden, tt.sizeOK)
			if got != tt.want {
				t.Fatalf("shouldSkipDarwinPresent(%v,%v,%v,%v,%v) = %v, want %v",
					tt.offscreen, tt.windowValid, tt.minimized, tt.hidden, tt.sizeOK, got, tt.want)
			}
		})
	}
}

func TestResolvePresentDisplay(t *testing.T) {
	if got := resolvePresentDisplay(7, 1); got != 7 {
		t.Fatalf("resolvePresentDisplay(7,1) = %d, want 7", got)
	}
	if got := resolvePresentDisplay(0, 1); got != 1 {
		t.Fatalf("resolvePresentDisplay(0,1) = %d, want 1", got)
	}
	if got := resolvePresentDisplay(0, 0); got != 0 {
		t.Fatalf("resolvePresentDisplay(0,0) = %d, want 0", got)
	}
}

func TestPresentBridgeStateDeduplicatesResizeErrors(t *testing.T) {
	var state presentBridgeState
	var logs []string
	logf := func(format string, args ...any) {
		logs = append(logs, format)
	}
	failMetal := func(w, h int) error {
		return errors.New("metal resize failed")
	}

	if state.resize(800, 600, nil, nil, failMetal, logf) {
		t.Fatal("expected resize failure")
	}
	if state.resize(800, 600, nil, nil, failMetal, logf) {
		t.Fatal("expected repeated resize failure")
	}
	if len(logs) != 1 {
		t.Fatalf("log count = %d, want 1 (repeated identical resize error should be deduplicated)", len(logs))
	}

	// Succeeding at a different size clears deduplication so a future identical
	// failure at the original size logs again.
	if !state.resize(1024, 768, nil, nil, nil, logf) {
		t.Fatal("expected resize success at new size")
	}
	if len(logs) != 1 {
		t.Fatalf("log count = %d, want 1 after successful resize", len(logs))
	}
	if state.resize(800, 600, nil, nil, failMetal, logf) {
		t.Fatal("expected resize failure back at the original size")
	}
	if len(logs) != 2 {
		t.Fatalf("log count = %d, want 2 after success cleared deduplication (logs: %q)", len(logs), logs)
	}
}
