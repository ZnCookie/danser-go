package launcher

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
	"unsafe"

	"github.com/Zyko0/go-sdl3/sdl"

	"github.com/wieku/danser-go/framework/goroutines"
)

func TestSDLFilters(t *testing.T) {
	got := sdlFilters([]dialogFilter{
		{name: "Replays", extensions: []string{"osr"}},
		{name: "Images", extensions: []string{"png", "jpg"}},
		{name: "Any"},
	})
	want := []sdl.DialogFileFilter{
		{Name: "Replays", Pattern: "osr"},
		{Name: "Images", Pattern: "png;jpg"},
		{Name: "Any", Pattern: "*"},
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sdlFilters() = %#v, want %#v", got, want)
	}

	if got := sdlFilters(nil); got != nil {
		t.Fatalf("sdlFilters(nil) = %#v, want nil", got)
	}
}

func TestSanitizeSDLString(t *testing.T) {
	cases := map[string]string{
		"":                "",
		"Replays":         "Replays",
		"\x00":            "",
		"Re\x00plays":     "Replays",
		"\x00Replays\x00": "Replays",
		"a\x00b\x00c":     "abc",
	}

	for in, want := range cases {
		if got := sanitizeSDLString(in); got != want {
			t.Errorf("sanitizeSDLString(%q) = %q, want %q", in, got, want)
		}

		buf := sdlCStringBuffer(in)
		if len(buf) != len(want)+1 || buf[len(want)] != 0 {
			t.Fatalf("sdlCStringBuffer(%q) = %q, want NUL-terminated %q", in, buf, want)
		}
		if got := string(buf[:len(want)]); got != want {
			t.Errorf("sdlCStringBuffer(%q) content = %q, want %q", in, got, want)
		}
	}

	legacy := sdlFilters([]dialogFilter{{name: "Re\x00plays", extensions: []string{"o\x00sr"}}})
	want := []sdl.DialogFileFilter{{Name: "Replays", Pattern: "osr"}}
	if !reflect.DeepEqual(legacy, want) {
		t.Fatalf("sdlFilters() with NUL bytes = %#v, want %#v", legacy, want)
	}
}

func TestSanitizeSDLStringInvalidUTF8(t *testing.T) {
	inputs := []string{
		"\xff",
		"\xfe",
		"Replays\xff\xfe",
		"\xe4\xb8",           // truncated 3-byte UTF-8 sequence
		"abc\xe4\xb8\x00def", // truncated UTF-8 with an embedded NUL
		"\x00\xff\x00",
	}
	for _, in := range inputs {
		got := sanitizeSDLString(in)
		if !utf8.ValidString(got) {
			t.Errorf("sanitizeSDLString(%q) = %q, which is not valid UTF-8", in, got)
		}
		if strings.Contains(got, "\x00") {
			t.Errorf("sanitizeSDLString(%q) = %q, still contains NUL", in, got)
		}
	}
}

func TestSDLFilterPatternEdgeCases(t *testing.T) {
	cases := []struct {
		name string
		ext  []string
		want string
	}{
		{"single extension", []string{"osr"}, "osr"},
		{"two extensions", []string{"ttf", "otf"}, "ttf;otf"},
		{"mixed whitespace prefixes and empty", []string{" ttf ", "*.otf", ".png", ""}, "ttf;otf;png"},
		{"all empty or blank", []string{"", " "}, "*"},
		{"star", []string{"*"}, "*"},
		{"star among others", []string{"osr", "*"}, "*"},
		{"bare dots", []string{"*.", "."}, "*"},
		{"double dots and dot prefixes", []string{"..", "..osr", "...", "..otf"}, "osr;otf"},
		{"space after wildcard dot", []string{"*. osr", "*..ttf"}, "osr;ttf"},
		{"NUL and invalid UTF-8 in extensions", []string{"\x00", "\x00osr", "*. o\x00sr"}, "osr;osr"},
		{"nil extensions", nil, "*"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := sdlFilterPattern(dialogFilter{name: "f", extensions: tc.ext}); got != tc.want {
				t.Errorf("sdlFilterPattern(%v) = %q, want %q", tc.ext, got, tc.want)
			}
		})
	}
}

func TestFileDialogRouterRunAsyncCallbackAfterShowReturns(t *testing.T) {
	var router fileDialogRouter
	loopDone := make(chan struct{})
	defer close(loopDone)

	dispatch := func(fn func(), done <-chan struct{}) bool {
		select {
		case <-done:
			return false
		default:
		}
		fn()
		return true
	}

	type result struct {
		files []string
		err   error
	}
	doneCh := make(chan result, 1)
	go func() {
		files, err := router.run(false, loopDone, dispatch, func(token uintptr, _ func(func())) {
			// Asynchronous SDL callback fires on another goroutine only after
			// show() has already returned.
			go func() {
				time.Sleep(20 * time.Millisecond)
				if !router.deliver(token, []string{"/tmp/async-after-show.osr"}, true) {
					t.Error("deliver() did not find the registered waiter")
				}
			}()
		})
		doneCh <- result{files: files, err: err}
	}()

	select {
	case got := <-doneCh:
		if got.err != nil {
			t.Fatalf("router.run() error = %v", got.err)
		}
		if len(got.files) != 1 || got.files[0] != "/tmp/async-after-show.osr" {
			t.Fatalf("router.run() files = %#v, want [/tmp/async-after-show.osr]", got.files)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("router.run() did not return after asynchronous deliver()")
	}

	router.mu.Lock()
	remaining := len(router.waiters)
	router.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("router.waiters still has %d entries after completed request, want 0", remaining)
	}
}

func TestFileDialogRouterInterleavedCallersLeaveNoStaleWaiters(t *testing.T) {
	t.Run("second caller finishes first and delivers to first afterwards", func(t *testing.T) {
		var router fileDialogRouter
		loopDone := make(chan struct{})
		defer close(loopDone)
		dispatch := func(fn func(), _ <-chan struct{}) bool {
			fn()
			return true
		}

		type result struct {
			files []string
			err   error
		}
		var b1Token atomic.Uintptr
		b1Shown := make(chan struct{})
		b1Done := make(chan result, 1)
		go func() {
			files, err := router.run(false, loopDone, dispatch, func(token uintptr, _ func(func())) {
				b1Token.Store(token)
				close(b1Shown)
			})
			b1Done <- result{files: files, err: err}
		}()
		<-b1Shown

		// B2 enters while B1 is still waiting on its asynchronous callback.
		files2, err := router.run(false, loopDone, dispatch, func(token uintptr, _ func(func())) {
			if !router.deliver(token, []string{"/tmp/b2.osr"}, true) {
				t.Error("B2 deliver() did not find its waiter")
			}
		})
		if err != nil || len(files2) != 1 || files2[0] != "/tmp/b2.osr" {
			t.Fatalf("B2 run() = (%#v, %v), want [/tmp/b2.osr]", files2, err)
		}

		// Delivering B1's own token must reach B1 even though it is no longer newest.
		if !router.deliver(b1Token.Load(), []string{"/tmp/b1.osr"}, true) {
			t.Fatal("deliver() did not find B1 waiter by token")
		}
		select {
		case got := <-b1Done:
			if got.err != nil || len(got.files) != 1 || got.files[0] != "/tmp/b1.osr" {
				t.Fatalf("B1 run() = (%#v, %v), want [/tmp/b1.osr]", got.files, got.err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("B1 run() did not receive its result after B2 finished")
		}

		router.mu.Lock()
		n := len(router.waiters)
		router.mu.Unlock()
		if n != 0 {
			t.Fatalf("router.waiters length = %d, want 0 (no stale outcomeCh)", n)
		}
	})

	t.Run("non-LIFO exit removes middle waiter without disturbing active caller", func(t *testing.T) {
		var router fileDialogRouter
		loopAll := make(chan struct{})
		defer close(loopAll)
		loopB1 := make(chan struct{})
		dispatch := func(fn func(), _ <-chan struct{}) bool {
			fn()
			return true
		}

		b1Shown := make(chan struct{})
		b1Done := make(chan error, 1)
		go func() {
			_, err := router.run(false, loopB1, dispatch, func(uintptr, func(func())) { close(b1Shown) })
			b1Done <- err
		}()
		<-b1Shown

		var b2Token atomic.Uintptr
		b2Shown := make(chan struct{})
		b2Done := make(chan []string, 1)
		go func() {
			files, err := router.run(false, loopAll, dispatch, func(token uintptr, _ func(func())) {
				b2Token.Store(token)
				close(b2Shown)
			})
			if err == nil {
				b2Done <- files
			}
		}()
		<-b2Shown

		// B1 (bottom of the stack) aborts before B2 (top of the stack).
		close(loopB1)
		select {
		case err := <-b1Done:
			if !errors.Is(err, errDialogUnavailable) {
				t.Fatalf("B1 aborted run() error = %v, want errDialogUnavailable", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("B1 did not abort after loopDone closed")
		}

		if !router.deliver(b2Token.Load(), []string{"/tmp/b2-still-active.osr"}, true) {
			t.Fatal("deliver() did not find B2 waiter by token")
		}
		select {
		case files := <-b2Done:
			if len(files) != 1 || files[0] != "/tmp/b2-still-active.osr" {
				t.Fatalf("B2 files = %#v", files)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("B2 did not receive its result")
		}

		router.mu.Lock()
		n := len(router.waiters)
		router.mu.Unlock()
		if n != 0 {
			t.Fatalf("router.waiters length = %d, want 0", n)
		}
	})
}

func TestFileDialogRouterDeliversByTokenNotStackOrder(t *testing.T) {
	var router fileDialogRouter
	loopDone := make(chan struct{})
	defer close(loopDone)
	dispatch := func(fn func(), _ <-chan struct{}) bool {
		fn()
		return true
	}

	b1Shown := make(chan uintptr, 1)
	b1Done := make(chan []string, 1)
	go func() {
		files, err := router.run(false, loopDone, dispatch, func(token uintptr, _ func(func())) {
			b1Shown <- token
		})
		if err != nil {
			t.Errorf("B1 run() error = %v", err)
		}
		b1Done <- files
	}()
	b1Token := <-b1Shown

	var b2Token uintptr
	b2Shown := make(chan struct{})
	b2Done := make(chan []string, 1)
	go func() {
		files, err := router.run(false, loopDone, dispatch, func(token uintptr, _ func(func())) {
			b2Token = token
			close(b2Shown)
		})
		if err != nil {
			t.Errorf("B2 run() error = %v", err)
		}
		b2Done <- files
	}()
	<-b2Shown

	if b1Token == b2Token {
		t.Fatalf("expected unique tokens, both were %d", b1Token)
	}

	// Deliver to the older waiter (B1) first: LIFO routing would have sent it
	// to B2 instead.
	if !router.deliver(b1Token, []string{"/tmp/oldest.osr"}, true) {
		t.Fatal("deliver() did not find B1 by token")
	}
	select {
	case files := <-b1Done:
		if len(files) != 1 || files[0] != "/tmp/oldest.osr" {
			t.Fatalf("B1 files = %#v, want [/tmp/oldest.osr]", files)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("B1 did not receive its own result")
	}

	select {
	case files := <-b2Done:
		t.Fatalf("B2 received B1's result: %#v", files)
	default:
	}

	if !router.deliver(b2Token, []string{"/tmp/newest.osr"}, true) {
		t.Fatal("deliver() did not find B2 by token")
	}
	select {
	case files := <-b2Done:
		if len(files) != 1 || files[0] != "/tmp/newest.osr" {
			t.Fatalf("B2 files = %#v, want [/tmp/newest.osr]", files)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("B2 did not receive its own result")
	}
}

func TestFileDialogRouterCleanupOnFailureAndLoopExit(t *testing.T) {
	t.Run("failure delivery releases cleanup and removes waiter", func(t *testing.T) {
		var router fileDialogRouter
		var cleaned atomic.Int32
		loopDone := make(chan struct{})
		defer close(loopDone)
		dispatch := func(fn func(), _ <-chan struct{}) bool {
			fn()
			return true
		}

		files, err := router.run(true, loopDone, dispatch, func(token uintptr, registerCleanup func(func())) {
			registerCleanup(func() { cleaned.Add(1) })
			if !router.deliver(token, nil, false) {
				t.Error("deliver() did not find waiter by token")
			}
		})
		if !errors.Is(err, errDialogFailed) || files != nil {
			t.Fatalf("router.run() = (%#v, %v), want (nil, errDialogFailed)", files, err)
		}
		if cleaned.Load() != 1 {
			t.Fatalf("cleanup ran %d times, want 1", cleaned.Load())
		}
		router.mu.Lock()
		n := len(router.waiters)
		router.mu.Unlock()
		if n != 0 {
			t.Fatalf("router.waiters length = %d, want 0", n)
		}
	})

	t.Run("main-thread no-result keeps cleanup until loopDone closes", func(t *testing.T) {
		var router fileDialogRouter
		var cleaned atomic.Int32
		loopDone := make(chan struct{})
		dispatch := func(fn func(), _ <-chan struct{}) bool {
			fn()
			return true
		}

		_, err := router.run(true, loopDone, dispatch, func(_ uintptr, registerCleanup func(func())) {
			registerCleanup(func() { cleaned.Add(1) })
		})
		if !errors.Is(err, errFileDialogNoResult) {
			t.Fatalf("router.run() error = %v, want errFileDialogNoResult", err)
		}
		if cleaned.Load() != 0 {
			t.Fatalf("cleanup ran prematurely (count=%d) before callback fired", cleaned.Load())
		}
		router.mu.Lock()
		n := len(router.waiters)
		router.mu.Unlock()
		if n != 1 {
			t.Fatalf("router.waiters length = %d, want 1", n)
		}

		close(loopDone)
		deadline := time.Now().Add(2 * time.Second)
		for cleaned.Load() == 0 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if cleaned.Load() != 1 {
			t.Fatalf("cleanup ran %d times after loopDone closed, want 1", cleaned.Load())
		}
		router.mu.Lock()
		n = len(router.waiters)
		router.mu.Unlock()
		if n != 0 {
			t.Fatalf("router.waiters length = %d after loopDone closed, want 0", n)
		}
	})
}

func TestFileDialogRouterReportsFailureInsteadOfCancel(t *testing.T) {
	var router fileDialogRouter
	loopDone := make(chan struct{})
	defer close(loopDone)
	dispatch := func(fn func(), _ <-chan struct{}) bool {
		fn()
		return true
	}

	files, err := router.run(true, loopDone, dispatch, func(token uintptr, _ func(func())) {
		if !router.deliver(token, nil, false) {
			t.Error("deliver() did not find waiter by token")
		}
	})
	if !errors.Is(err, errDialogFailed) {
		t.Fatalf("router.run() error = %v, want errDialogFailed", err)
	}
	if files != nil {
		t.Fatalf("router.run() files = %#v, want nil", files)
	}
}

func TestFinishLauncherMainLoopIdempotent(t *testing.T) {
	launcherMainLoopMu.Lock()
	old := launcherMainLoopDone
	ch := make(chan struct{})
	launcherMainLoopDone = ch
	launcherMainLoopMu.Unlock()

	t.Cleanup(func() {
		launcherMainLoopMu.Lock()
		launcherMainLoopDone = old
		launcherMainLoopMu.Unlock()
	})

	finishLauncherMainLoop()
	finishLauncherMainLoop() // second call must be a no-op, never close closed ch

	select {
	case <-ch:
	default:
		t.Fatal("finishLauncherMainLoop() did not close loopDone channel")
	}
	if got := launcherMainLoopDoneChan(); got != nil {
		t.Fatal("launcherMainLoopDone was not cleared")
	}
}

func TestRunCrashShutdownWorkerFinishesLoopBeforeWaiting(t *testing.T) {
	loopDone := make(chan struct{})
	var finished bool
	start := time.Now()
	cleanupMainStopped := false
	gotWaitCalled := false

	runCrashShutdown(
		true, // macOS-style dialog needs main loop
		false,
		func(_ crashDialogCallbacks) {
			// Dialog is shown while the main loop is still running.
			select {
			case <-loopDone:
				t.Error("loopDone was closed before crash dialog was shown")
			default:
			}
		},
		func() {
			finished = true
			close(loopDone)
		},
		func() {}, // signalShutdown
		func() {}, // setShouldClose
		func() bool {
			gotWaitCalled = true
			if !finished {
				t.Error("waitMainLoop called before finishMainLoop")
			}
			select {
			case <-loopDone:
				return true
			case <-time.After(500 * time.Millisecond):
				return false
			}
		},
		func(mainStopped bool) { cleanupMainStopped = mainStopped },
	)

	if !gotWaitCalled || !cleanupMainStopped {
		t.Fatalf("wait called=%v cleanup mainStopped=%v, want both true", gotWaitCalled, cleanupMainStopped)
	}
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("worker crash shutdown waited %v on its own loopDone channel", elapsed)
	}
}

func TestSignalShutdownSetsLauncherClosing(t *testing.T) {
	prev := launcherClosing.Load()
	t.Cleanup(func() { launcherClosing.Store(prev) })

	launcherClosing.Store(false)
	l := &launcher{}
	l.signalShutdown()
	if !launcherClosing.Load() {
		t.Fatal("signalShutdown() did not set launcherClosing")
	}
}

func TestCloseEventIgnoredAfterShutdown(t *testing.T) {
	l := &launcher{}
	if l.shouldIgnoreCloseEvent() {
		t.Fatal("close event ignored before shutdown started")
	}

	l.shuttingDown.Store(true)
	if !l.shouldIgnoreCloseEvent() {
		t.Fatal("close event not ignored after shutdown started")
	}

	var nilLauncher *launcher
	if nilLauncher.shouldIgnoreCloseEvent() {
		t.Fatal("close event ignored on a nil launcher")
	}

	// Verify the guard is wired into the actual CloseEvent listener ahead of
	// any SetShouldClose(false) reset.
	data, err := os.ReadFile("launcher.go")
	if err != nil {
		t.Fatalf("read launcher.go: %v", err)
	}
	src := strings.ReplaceAll(string(data), "\r\n", "\n")
	listenerStart := strings.Index(src, "gcontext.RegisterListener(func(_ gcontext.CloseEvent) {")
	if listenerStart < 0 {
		t.Fatal("CloseEvent listener registration not found")
	}
	listener := src[listenerStart:]
	guardIdx := strings.Index(listener, "shouldIgnoreCloseEvent()")
	resetIdx := strings.Index(listener, "gcontext.SetShouldClose(false)")
	if guardIdx < 0 || resetIdx < 0 || guardIdx > resetIdx {
		t.Fatal("CloseEvent listener must check shouldIgnoreCloseEvent() before SetShouldClose(false)")
	}
}

func TestSDLDialogPropertyNames(t *testing.T) {
	cases := map[string]string{
		sdlPropFileDialogFiltersPointer: "SDL.filedialog.filters",
		sdlPropFileDialogNFiltersNumber: "SDL.filedialog.nfilters",
		sdlPropFileDialogLocationString: "SDL.filedialog.location",
		sdlPropFileDialogManyBoolean:    "SDL.filedialog.many",
		sdlPropFileDialogTitleString:    "SDL.filedialog.title",
	}

	for got, want := range cases {
		if got != want {
			t.Errorf("SDL dialog property name = %q, want %q", got, want)
		}
	}
}

func TestFileDialogRouterCleanupLifetime(t *testing.T) {
	t.Run("cleanup runs on dispatch rejection", func(t *testing.T) {
		var router fileDialogRouter
		var cleaned atomic.Int32
		reject := func(func(), <-chan struct{}) bool { return false }

		_, err := router.run(false, make(chan struct{}), reject, func(_ uintptr, registerCleanup func(func())) {
			registerCleanup(func() { cleaned.Add(1) })
		})
		if !errors.Is(err, errDialogUnavailable) {
			t.Fatalf("router.run() error = %v, want errDialogUnavailable", err)
		}
		if cleaned.Load() != 0 {
			t.Fatalf("cleanup ran %d times when show was never called, want 0", cleaned.Load())
		}
	})

	t.Run("cleanup waits for async callback delivery and runs once", func(t *testing.T) {
		var router fileDialogRouter
		var cleaned atomic.Int32
		loopDone := make(chan struct{})
		defer close(loopDone)
		dispatch := func(fn func(), _ <-chan struct{}) bool {
			fn()
			return true
		}

		shown := make(chan struct{})
		done := make(chan error, 1)
		var token atomic.Uintptr
		go func() {
			_, err := router.run(false, loopDone, dispatch, func(tok uintptr, registerCleanup func(func())) {
				token.Store(tok)
				registerCleanup(func() { cleaned.Add(1) })
				close(shown)
			})
			done <- err
		}()
		<-shown

		if cleaned.Load() != 0 {
			t.Fatalf("cleanup ran before callback delivery (count=%d)", cleaned.Load())
		}
		if !router.deliver(token.Load(), []string{"/tmp/a.osr"}, true) {
			t.Fatal("deliver() did not find waiter by token")
		}
		if err := <-done; err != nil {
			t.Fatalf("router.run() error = %v", err)
		}
		if cleaned.Load() != 1 {
			t.Fatalf("cleanup ran %d times, want 1", cleaned.Load())
		}
	})

	t.Run("cleanup runs when main loop exits while waiting", func(t *testing.T) {
		var router fileDialogRouter
		var cleaned atomic.Int32
		loopDone := make(chan struct{})
		dispatch := func(fn func(), _ <-chan struct{}) bool {
			fn()
			return true
		}

		shown := make(chan struct{})
		type result struct{ err error }
		done := make(chan result, 1)
		go func() {
			_, err := router.run(false, loopDone, dispatch, func(_ uintptr, registerCleanup func(func())) {
				registerCleanup(func() { cleaned.Add(1) })
				close(shown)
			})
			done <- result{err: err}
		}()
		<-shown

		if cleaned.Load() != 0 {
			t.Fatalf("cleanup ran before terminal state (count=%d)", cleaned.Load())
		}
		close(loopDone)

		select {
		case res := <-done:
			if !errors.Is(res.err, errDialogUnavailable) {
				t.Fatalf("router.run() error = %v, want errDialogUnavailable", res.err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("router.run() did not return after loopDone closed")
		}
		if cleaned.Load() != 1 {
			t.Fatalf("cleanup ran %d times, want 1", cleaned.Load())
		}
		router.mu.Lock()
		n := len(router.waiters)
		router.mu.Unlock()
		if n != 0 {
			t.Fatalf("router.waiters length = %d, want 0", n)
		}
	})

	t.Run("cleanup does not run early when main-thread show returns without callback", func(t *testing.T) {
		var router fileDialogRouter
		var cleaned atomic.Int32
		dispatch := func(fn func(), _ <-chan struct{}) bool {
			fn()
			return true
		}

		loopDone := make(chan struct{})
		defer close(loopDone)
		_, err := router.run(true, loopDone, dispatch, func(_ uintptr, registerCleanup func(func())) {
			registerCleanup(func() { cleaned.Add(1) })
		})
		if !errors.Is(err, errFileDialogNoResult) {
			t.Fatalf("router.run() error = %v, want errFileDialogNoResult", err)
		}
		if cleaned.Load() != 0 {
			t.Fatalf("cleanup ran prematurely (count=%d) before callback fired", cleaned.Load())
		}
	})
}

func TestIsFileDialogError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"sdl cancel", errDialogCancelled, false},
		{"pending async", errFileDialogNoResult, false},
		{"sqweek cancel", errors.New("Cancelled"), false},
		{"sdl failure", errDialogFailed, true},
		{"wrapped failure", errors.New("wrap: " + errDialogFailed.Error()), true},
		{"wrapped non-cancelled failure", fmt.Errorf("wrap: %w", errors.New("disk error")), true},
		{"unavailable", errDialogUnavailable, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isFileDialogError(tc.err); got != tc.want {
				t.Fatalf("isFileDialogError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestFileDialogRouterRunWithCallbackDeliversAsyncResult(t *testing.T) {
	// Drain any leftovers from other tests and restore clean state.
	drainPendingDialogCallbacks()
	t.Cleanup(drainPendingDialogCallbacks)

	var router fileDialogRouter
	loopDone := make(chan struct{})
	defer close(loopDone)
	var token uintptr
	dispatch := func(fn func(), _ <-chan struct{}) bool {
		fn()
		return true
	}
	show := func(tok uintptr, _ func(func())) {
		token = tok
	}

	gotCh := make(chan []string, 1)
	errCh := make(chan error, 1)
	_, err := router.runWithCallback(true, loopDone, dispatch, show, func(files []string, err error) {
		gotCh <- files
		errCh <- err
	})
	if !errors.Is(err, errFileDialogNoResult) {
		t.Fatalf("runWithCallback() error = %v, want %v", err, errFileDialogNoResult)
	}
	if isFileDialogError(err) {
		t.Fatalf("isFileDialogError(%v) = true, want false", err)
	}

	want := []string{"/tmp/replay.osr"}
	if !router.deliver(token, want, true) {
		t.Fatal("router.deliver() returned false")
	}

	// Poll briefly for the watcher goroutine to enqueue the completion callback.
	deadline := time.Now().Add(2 * time.Second)
	for {
		drainPendingDialogCallbacks()
		select {
		case got := <-gotCh:
			cbErr := <-errCh
			if cbErr != nil {
				t.Fatalf("async callback error = %v, want nil", cbErr)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("async callback files = %v, want %v", got, want)
			}
			return
		default:
			if time.Now().After(deadline) {
				t.Fatal("timed out waiting for async dialog callback")
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
}

func TestFileDialogRouterRunCleansUpOnShowPanic(t *testing.T) {
	var router fileDialogRouter
	loopDone := make(chan struct{})
	defer close(loopDone)
	dispatch := func(fn func(), _ <-chan struct{}) bool {
		fn()
		return true
	}
	var cleaned atomic.Int32

	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("expected show panic to propagate")
			}
		}()
		_, _ = router.run(true, loopDone, dispatch, func(_ uintptr, registerCleanup func(func())) {
			registerCleanup(func() { cleaned.Add(1) })
			panic("show failure")
		})
	}()

	if cleaned.Load() != 1 {
		t.Fatalf("cleanup ran %d times after panic, want 1", cleaned.Load())
	}
	router.mu.Lock()
	n := len(router.waiters)
	router.mu.Unlock()
	if n != 0 {
		t.Fatalf("router still has %d registered waiters after panic, want 0", n)
	}
}

func TestParseSDLFileList(t *testing.T) {
	t.Run("nil fileList reports error", func(t *testing.T) {
		files, ok := parseSDLFileList(nil)
		if ok || files != nil {
			t.Fatalf("parseSDLFileList(nil) = (%#v, %v), want (nil, false)", files, ok)
		}
	})

	t.Run("empty null-terminated list reports cancellation", func(t *testing.T) {
		entries := []*byte{nil}
		files, ok := parseSDLFileList(unsafe.SliceData(entries))
		if !ok || len(files) != 0 {
			t.Fatalf("parseSDLFileList(empty) = (%#v, %v), want ([], true)", files, ok)
		}
	})

	t.Run("copies multiple entries until null terminator", func(t *testing.T) {
		a := sdlCStringBuffer("/tmp/first.osr")
		b := sdlCStringBuffer("/tmp/second.osr")
		entries := []*byte{unsafe.SliceData(a), unsafe.SliceData(b), nil}
		files, ok := parseSDLFileList(unsafe.SliceData(entries))
		runtime.KeepAlive(a)
		runtime.KeepAlive(b)
		runtime.KeepAlive(entries)
		if !ok || !reflect.DeepEqual(files, []string{"/tmp/first.osr", "/tmp/second.osr"}) {
			t.Fatalf("parseSDLFileList(entries) = (%#v, %v), want ([/tmp/first.osr /tmp/second.osr], true)", files, ok)
		}
	})
}

func TestPrepareSDLDialogFilters(t *testing.T) {
	var emptyPinner runtime.Pinner
	defer emptyPinner.Unpin()
	empty := prepareSDLDialogFilters(nil)
	if ptr := empty.pin(&emptyPinner); ptr != 0 || len(empty.entries) != 0 {
		t.Fatalf("prepareSDLDialogFilters(nil) = (ptr=%d, entries=%d), want (0, 0)", ptr, len(empty.entries))
	}

	var pinner runtime.Pinner
	defer pinner.Unpin()
	table := prepareSDLDialogFilters([]dialogFilter{
		{name: "Replays", extensions: []string{"osr"}},
		{name: "Images", extensions: []string{"png", "jpg"}},
		{name: "Any"},
		{name: "", extensions: []string{""}},
	})

	want := []sdl.DialogFileFilter{
		{Name: "Replays", Pattern: "osr"},
		{Name: "Images", Pattern: "png;jpg"},
		{Name: "Any", Pattern: "*"},
		{Name: "", Pattern: "*"},
	}

	if table.pin(&pinner) == 0 {
		t.Fatal("prepareSDLDialogFilters() returned a null filter array pointer")
	}
	if len(table.entries) != len(want) || len(table.buffers) != len(want)*2 {
		t.Fatalf("prepareSDLDialogFilters() = (%d entries, %d buffers), want (%d, %d)",
			len(table.entries), len(table.buffers), len(want), len(want)*2)
	}

	for i, f := range table.entries {
		if f.name == nil || f.pattern == nil {
			t.Fatalf("filter %d has a nil C string pointer", i)
		}
		if got := sdlCStringFromPtr(f.name); got != want[i].Name {
			t.Errorf("filter %d name = %q, want %q", i, got, want[i].Name)
		}
		if got := sdlCStringFromPtr(f.pattern); got != want[i].Pattern {
			t.Errorf("filter %d pattern = %q, want %q", i, got, want[i].Pattern)
		}
	}

	// An empty extension list produces the same patterns as sdlFilters.
	fromLegacy := sdlFilters([]dialogFilter{
		{name: "Replays", extensions: []string{"osr"}},
		{name: "Images", extensions: []string{"png", "jpg"}},
		{name: "Any"},
	})
	for i, f := range fromLegacy {
		if got := sdlCStringFromPtr(table.entries[i].name); got != f.Name {
			t.Errorf("filter %d name = %q, want %q", i, got, f.Name)
		}
		if got := sdlCStringFromPtr(table.entries[i].pattern); got != f.Pattern {
			t.Errorf("filter %d pattern = %q, want %q", i, got, f.Pattern)
		}
	}
}

func TestPrepareSDLDialogFiltersPin(t *testing.T) {
	empty := prepareSDLDialogFilters(nil)
	var emptyPinner runtime.Pinner
	if ptr := empty.pin(&emptyPinner); ptr != 0 {
		t.Fatalf("empty.pin() = %d, want 0", ptr)
	}
	emptyPinner.Unpin()

	table := prepareSDLDialogFilters([]dialogFilter{
		{name: "Re\x00plays", extensions: []string{"o\x00sr", "osu"}},
		{name: "Images\x00", extensions: []string{"png", "jpg"}},
	})
	want := []sdl.DialogFileFilter{
		{Name: "Replays", Pattern: "osr;osu"},
		{Name: "Images", Pattern: "png;jpg"},
	}

	var pinner runtime.Pinner
	defer pinner.Unpin()

	entriesPtr := uintptr(unsafe.Pointer(unsafe.SliceData(table.entries)))
	if ptr := table.pin(&pinner); ptr != entriesPtr {
		t.Fatalf("table.pin() = %d, want entries pointer %d", ptr, entriesPtr)
	}
	if len(table.buffers) != len(want)*2 {
		t.Fatalf("table.buffers = %d, want %d", len(table.buffers), len(want)*2)
	}

	before := make([]uintptr, len(table.buffers))
	for i, buf := range table.buffers {
		before[i] = uintptr(unsafe.Pointer(unsafe.SliceData(buf)))
	}
	runtime.GC()
	for i, buf := range table.buffers {
		if got := uintptr(unsafe.Pointer(unsafe.SliceData(buf))); got != before[i] {
			t.Fatalf("pinned buffer %d address changed after GC: %d, want %d", i, got, before[i])
		}
	}

	for i, f := range table.entries {
		if got := sdlCStringFromPtr(f.name); got != want[i].Name {
			t.Errorf("filter %d name = %q, want %q", i, got, want[i].Name)
		}
		if got := sdlCStringFromPtr(f.pattern); got != want[i].Pattern {
			t.Errorf("filter %d pattern = %q, want %q", i, got, want[i].Pattern)
		}
	}
}

func TestNormalizeFileDialogResult(t *testing.T) {
	t.Run("empty slice is cancelled", func(t *testing.T) {
		if got, err := normalizeFileDialogResult(nil); err != errDialogCancelled || got != nil {
			t.Fatalf("normalizeFileDialogResult(nil) = (%#v, %v), want (nil, errDialogCancelled)", got, err)
		}
	})

	t.Run("single empty string is cancelled", func(t *testing.T) {
		got, err := normalizeFileDialogResult([]string{""})
		if err != errDialogCancelled || got != nil {
			t.Fatalf("normalizeFileDialogResult([]string{\"\"}) = (%#v, %v), want (nil, errDialogCancelled)", got, err)
		}
	})

	t.Run("mixed empty and real path keeps real path", func(t *testing.T) {
		got, err := normalizeFileDialogResult([]string{"", "/tmp/a.osr"})
		if err != nil {
			t.Fatalf("normalizeFileDialogResult() error = %v", err)
		}
		if len(got) != 1 || got[0] != "/tmp/a.osr" {
			t.Fatalf("normalizeFileDialogResult() = %#v, want [/tmp/a.osr]", got)
		}
	})

	t.Run("all empty strings are cancelled", func(t *testing.T) {
		got, err := normalizeFileDialogResult([]string{"", ""})
		if err != errDialogCancelled || got != nil {
			t.Fatalf("normalizeFileDialogResult([\"\", \"\"]) = (%#v, %v), want (nil, errDialogCancelled)", got, err)
		}
	})
}

func TestSDLDefaultLocation(t *testing.T) {
	cases := map[string]string{
		"":                     "",
		"   ":                  "",
		"\t\n":                 "",
		"/Users/test/Replays":  "/Users/test/Replays/",
		"/Users/test/Replays/": "/Users/test/Replays/",
		"/Users/me/Songs ":     "/Users/me/Songs /",
		" /path ":              " /path /",
		"  /Users/test  ":      "  /Users/test  /",
	}

	for in, want := range cases {
		if got := sdlDefaultLocation(in); got != want {
			t.Errorf("sdlDefaultLocation(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWaitForFileDialogResult(t *testing.T) {
	t.Run("synchronous result", func(t *testing.T) {
		ch := make(chan fileDialogOutcome, 1)
		ch <- fileDialogOutcome{files: []string{"/tmp/replay.osr"}, ok: true}

		got, err := waitForFileDialogResult(ch, true, nil)
		if err != nil {
			t.Fatalf("waitForFileDialogResult() error = %v", err)
		}
		if len(got) != 1 || got[0] != "/tmp/replay.osr" {
			t.Fatalf("waitForFileDialogResult() = %#v, want [/tmp/replay.osr]", got)
		}
	})

	t.Run("asynchronous result on background caller", func(t *testing.T) {
		ch := make(chan fileDialogOutcome, 1)
		go func() {
			ch <- fileDialogOutcome{files: []string{"/tmp/async.osr"}, ok: true}
		}()

		got, err := waitForFileDialogResult(ch, false, nil)
		if err != nil {
			t.Fatalf("waitForFileDialogResult() error = %v", err)
		}
		if len(got) != 1 || got[0] != "/tmp/async.osr" {
			t.Fatalf("waitForFileDialogResult() = %#v, want [/tmp/async.osr]", got)
		}
	})

	t.Run("main thread does not block without a result", func(t *testing.T) {
		ch := make(chan fileDialogOutcome, 1)

		_, err := waitForFileDialogResult(ch, true, nil)
		if !errors.Is(err, errFileDialogNoResult) {
			t.Fatalf("waitForFileDialogResult() error = %v, want %v", err, errFileDialogNoResult)
		}
	})

	t.Run("failed outcome is not reported as cancellation", func(t *testing.T) {
		ch := make(chan fileDialogOutcome, 1)
		ch <- fileDialogOutcome{ok: false}

		got, err := waitForFileDialogResult(ch, false, nil)
		if !errors.Is(err, errDialogFailed) || got != nil {
			t.Fatalf("waitForFileDialogResult() = (%#v, %v), want (nil, errDialogFailed)", got, err)
		}
	})

	t.Run("empty result is cancellation", func(t *testing.T) {
		ch := make(chan fileDialogOutcome, 1)
		ch <- fileDialogOutcome{files: nil, ok: true}

		_, err := waitForFileDialogResult(ch, false, nil)
		if !errors.Is(err, errDialogCancelled) {
			t.Fatalf("waitForFileDialogResult() error = %v, want %v", err, errDialogCancelled)
		}
	})

	t.Run("done closes while waiting", func(t *testing.T) {
		ch := make(chan fileDialogOutcome, 1)
		done := make(chan struct{})
		go func() {
			time.Sleep(10 * time.Millisecond)
			close(done)
		}()

		_, err := waitForFileDialogResult(ch, false, done)
		if !errors.Is(err, errDialogUnavailable) {
			t.Fatalf("waitForFileDialogResult() error = %v, want %v", err, errDialogUnavailable)
		}
	})

	t.Run("result takes precedence over closed done", func(t *testing.T) {
		ch := make(chan fileDialogOutcome, 1)
		ch <- fileDialogOutcome{files: []string{"/tmp/replay.osr"}, ok: true}
		done := make(chan struct{})
		close(done)

		got, err := waitForFileDialogResult(ch, false, done)
		if err != nil {
			t.Fatalf("waitForFileDialogResult() error = %v", err)
		}
		if len(got) != 1 || got[0] != "/tmp/replay.osr" {
			t.Fatalf("waitForFileDialogResult() = %#v, want [/tmp/replay.osr]", got)
		}
	})

	t.Run("main thread result takes precedence over closed done", func(t *testing.T) {
		ch := make(chan fileDialogOutcome, 1)
		ch <- fileDialogOutcome{files: []string{"/tmp/replay.osr"}, ok: true}
		done := make(chan struct{})
		close(done)

		got, err := waitForFileDialogResult(ch, true, done)
		if err != nil {
			t.Fatalf("waitForFileDialogResult() error = %v", err)
		}
		if len(got) != 1 || got[0] != "/tmp/replay.osr" {
			t.Fatalf("waitForFileDialogResult() = %#v, want [/tmp/replay.osr]", got)
		}
	})
}

func TestDispatchToMainThread(t *testing.T) {
	t.Run("runs directly on the main thread when closing is false even if loopDone is closed", func(t *testing.T) {
		closed := make(chan struct{})
		close(closed)

		called := false
		got := dispatchToMainThread(func() { called = true }, true, true, false, closed, func(func(), <-chan struct{}) bool {
			t.Fatal("callMain must not be used on the main thread")
			return false
		})

		if !got || !called {
			t.Fatalf("dispatchToMainThread() = (%v, called=%v), want (true, true)", got, called)
		}
	})

	t.Run("rejects main-thread dispatch while closing", func(t *testing.T) {
		open := make(chan struct{})
		called := false
		got := dispatchToMainThread(func() { called = true }, true, true, true, open, func(func(), <-chan struct{}) bool {
			t.Fatal("callMain must not be used on the main thread")
			return false
		})

		if got || called {
			t.Fatalf("dispatchToMainThread() = (%v, called=%v), want (false, false)", got, called)
		}
	})

	t.Run("rejects dispatch when SDL is not loaded", func(t *testing.T) {
		called := false
		got := dispatchToMainThread(func() { called = true }, false, true, false, make(chan struct{}), func(func(), <-chan struct{}) bool {
			t.Fatal("callMain must not be used when SDL is not loaded")
			return false
		})

		if got || called {
			t.Fatalf("dispatchToMainThread() = (%v, called=%v), want (false, false)", got, called)
		}
	})

	t.Run("rejects cross-thread dispatch while closing", func(t *testing.T) {
		open := make(chan struct{})
		called := false
		got := dispatchToMainThread(func() { called = true }, true, false, true, open, func(func(), <-chan struct{}) bool {
			t.Fatal("callMain must not be used while closing")
			return false
		})

		if got || called {
			t.Fatalf("dispatchToMainThread() = (%v, called=%v), want (false, false)", got, called)
		}
	})

	t.Run("rejects cross-thread dispatch after the main loop stopped", func(t *testing.T) {
		closed := make(chan struct{})
		close(closed)

		called := false
		got := dispatchToMainThread(func() { called = true }, true, false, false, closed, func(func(), <-chan struct{}) bool {
			t.Fatal("callMain must not be used after the loop stopped")
			return false
		})

		if got || called {
			t.Fatalf("dispatchToMainThread() = (%v, called=%v), want (false, false)", got, called)
		}
	})

	t.Run("rejects cross-thread dispatch without a main loop", func(t *testing.T) {
		called := false
		got := dispatchToMainThread(func() { called = true }, true, false, false, nil, func(func(), <-chan struct{}) bool {
			t.Fatal("callMain must not be used without a main loop")
			return false
		})

		if got || called {
			t.Fatalf("dispatchToMainThread() = (%v, called=%v), want (false, false)", got, called)
		}
	})

	t.Run("forwards cross-thread dispatch and the loop done channel", func(t *testing.T) {
		open := make(chan struct{})
		called := false
		var gotDone <-chan struct{}
		got := dispatchToMainThread(func() { called = true }, true, false, false, open, func(fn func(), done <-chan struct{}) bool {
			gotDone = done
			fn()
			return true
		})

		if !got || !called {
			t.Fatalf("dispatchToMainThread() = (%v, called=%v), want (true, true)", got, called)
		}
		if gotDone != open {
			t.Fatal("dispatchToMainThread() did not forward the main loop done channel")
		}
	})
}

func TestDispatchToMainThreadConcurrentLoopExit(t *testing.T) {
	loopDone := make(chan struct{})
	mainEntered := make(chan struct{})
	dispatchEntered := make(chan struct{})
	releaseMain := make(chan struct{})
	helperDone := make(chan struct{})
	result := make(chan bool, 1)
	executed := make(chan struct{}, 1)

	go func() {
		defer close(helperDone)
		<-mainEntered

		go func() {
			result <- dispatchToMainThread(func() {
				executed <- struct{}{}
			}, true, false, false, loopDone, func(fn func(), done <-chan struct{}) bool {
				close(dispatchEntered)
				return goroutines.CallMainOrDone(fn, done)
			})
		}()

		<-dispatchEntered

		deadline := time.Now().Add(2 * time.Second)
		for goroutines.CallQueueLen() == 0 {
			if time.Now().After(deadline) {
				t.Error("timed out waiting for dispatchToMainThread() to queue its task")
				break
			}
			time.Sleep(time.Millisecond)
		}

		close(loopDone)
		close(releaseMain)
	}()

	goroutines.RunMain(func() {
		goroutines.CallMain(func() {
			close(mainEntered)
			<-releaseMain
		})
	})

	select {
	case got := <-result:
		if got {
			t.Fatal("dispatchToMainThread() = true after the main loop stopped, want false")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("dispatchToMainThread() blocked after the main loop stopped")
	}

	select {
	case <-executed:
		t.Fatal("dispatchToMainThread() executed the callback after the main loop stopped")
	default:
	}

	<-helperDone
}

func TestRunCrashShutdown(t *testing.T) {
	t.Run("main-loop dialog runs before shutdown on background panic", func(t *testing.T) {
		var order []string
		runCrashShutdown(
			true,
			false,
			func(_ crashDialogCallbacks) { order = append(order, "dialog") },
			func() { order = append(order, "finishLoop") },
			func() { order = append(order, "signal") },
			func() { order = append(order, "shouldClose") },
			func() bool {
				order = append(order, "wait")
				return false
			},
			func(mainStopped bool) {
				if mainStopped {
					t.Error("cleanup received mainStopped=true when wait returned false")
				}
				order = append(order, "cleanup")
			},
		)

		want := []string{"dialog", "finishLoop", "signal", "shouldClose", "wait", "cleanup"}
		if !reflect.DeepEqual(order, want) {
			t.Fatalf("order = %v, want %v", order, want)
		}
	})

	t.Run("main-thread panic shuts down before dialog and skips wait", func(t *testing.T) {
		var order []string
		runCrashShutdown(
			true,
			true,
			func(_ crashDialogCallbacks) { order = append(order, "dialog") },
			func() { order = append(order, "finishLoop") },
			func() { order = append(order, "signal") },
			func() { order = append(order, "shouldClose") },
			func() bool {
				t.Error("waitMainLoop must not be called on the main thread")
				return false
			},
			func(mainStopped bool) {
				if !mainStopped {
					t.Error("cleanup received mainStopped=false on the main thread")
				}
				order = append(order, "cleanup")
			},
		)

		want := []string{"finishLoop", "signal", "shouldClose", "cleanup", "dialog"}
		if !reflect.DeepEqual(order, want) {
			t.Fatalf("order = %v, want %v", order, want)
		}
	})

	t.Run("non-main-loop dialog shuts down before dialog on background panic", func(t *testing.T) {
		var order []string
		runCrashShutdown(
			false,
			false,
			func(_ crashDialogCallbacks) { order = append(order, "dialog") },
			func() { order = append(order, "finishLoop") },
			func() { order = append(order, "signal") },
			func() { order = append(order, "shouldClose") },
			func() bool {
				order = append(order, "wait")
				return true
			},
			func(mainStopped bool) {
				if !mainStopped {
					t.Error("cleanup received mainStopped=false when wait returned true")
				}
				order = append(order, "cleanup")
			},
		)

		want := []string{"finishLoop", "signal", "shouldClose", "wait", "cleanup", "dialog"}
		if !reflect.DeepEqual(order, want) {
			t.Fatalf("order = %v, want %v", order, want)
		}
	})
}

func TestDispatchToMainThreadCrashPolicy(t *testing.T) {
	t.Run("crash dialog dispatches while closing when main loop is active", func(t *testing.T) {
		open := make(chan struct{})
		launcherClosing := true
		allowWhileClosing := true
		closing := !allowWhileClosing && launcherClosing

		called := false
		got := dispatchToMainThread(func() { called = true }, true, false, closing, open, func(fn func(), done <-chan struct{}) bool {
			if done != open {
				t.Error("dispatchToMainThread() did not forward loopDone")
			}
			fn()
			return true
		})

		if !got || !called {
			t.Fatalf("dispatchToMainThread() = (%v, called=%v), want (true, true)", got, called)
		}
	})

	t.Run("crash dialog falls back when main loop already exited", func(t *testing.T) {
		closed := make(chan struct{})
		close(closed)
		launcherClosing := true
		allowWhileClosing := true
		closing := !allowWhileClosing && launcherClosing

		called := false
		got := dispatchToMainThread(func() { called = true }, true, false, closing, closed, func(func(), <-chan struct{}) bool {
			t.Fatal("callMain must not be used after loopDone is closed")
			return false
		})

		if got || called {
			t.Fatalf("dispatchToMainThread() = (%v, called=%v), want (false, false)", got, called)
		}
	})
}

func TestFileDialogRouterConcurrentMainAndBackground(t *testing.T) {
	var router fileDialogRouter
	loopDone := make(chan struct{})
	mainBusy := make(chan struct{})
	bgQueued := make(chan struct{})
	releaseMain := make(chan struct{})

	bgDone := make(chan struct {
		files []string
		err   error
	}, 1)
	mainDone := make(chan struct {
		files []string
		err   error
	}, 1)

	dispatchFor := func(onMain bool) func(func(), <-chan struct{}) bool {
		return func(fn func(), done <-chan struct{}) bool {
			return dispatchToMainThread(fn, true, onMain, false, done, goroutines.CallMainOrDone)
		}
	}

	helperDone := make(chan struct{})
	go func() {
		defer close(helperDone)
		<-mainBusy

		go func() {
			files, err := router.run(false, loopDone, func(fn func(), done <-chan struct{}) bool {
				close(bgQueued)
				return dispatchFor(false)(fn, done)
			}, func(token uintptr, _ func(func())) {
				if !router.deliver(token, []string{"/tmp/background.osr"}, true) {
					t.Error("background deliver() did not find its waiter")
				}
			})
			bgDone <- struct {
				files []string
				err   error
			}{files: files, err: err}
		}()

		<-bgQueued

		deadline := time.Now().Add(2 * time.Second)
		for goroutines.CallQueueLen() == 0 {
			if time.Now().After(deadline) {
				t.Error("timed out waiting for background file dialog task to be queued")
				break
			}
			time.Sleep(time.Millisecond)
		}

		close(releaseMain)
	}()

	goroutines.RunMain(func() {
		goroutines.CallMain(func() {
			close(mainBusy)
			<-releaseMain

			files, err := router.run(true, loopDone, dispatchFor(true), func(token uintptr, _ func(func())) {
				if !router.deliver(token, []string{"/tmp/main.osr"}, true) {
					t.Error("main deliver() did not find its waiter")
				}
			})
			mainDone <- struct {
				files []string
				err   error
			}{files: files, err: err}
		})

		// Wait for the background dialog task to finish on the main loop before
		// RunMain returns.
		bgRes := <-bgDone
		if bgRes.err != nil {
			t.Errorf("background router.run() error = %v", bgRes.err)
		} else if len(bgRes.files) != 1 || bgRes.files[0] != "/tmp/background.osr" {
			t.Errorf("background router.run() = %#v, want [/tmp/background.osr]", bgRes.files)
		}
	})

	<-helperDone
	mainRes := <-mainDone
	if mainRes.err != nil {
		t.Fatalf("main router.run() error = %v", mainRes.err)
	}
	if len(mainRes.files) != 1 || mainRes.files[0] != "/tmp/main.osr" {
		t.Fatalf("main router.run() = %#v, want [/tmp/main.osr]", mainRes.files)
	}
}

func TestRunCrashShutdownBackgroundWaitsForMainLoopWithoutFinishMainLoop(t *testing.T) {
	launcherMainLoopMu.Lock()
	prevLoopDone := launcherMainLoopDone
	loopDone := make(chan struct{})
	launcherMainLoopDone = loopDone
	launcherMainLoopMu.Unlock()
	t.Cleanup(func() {
		launcherMainLoopMu.Lock()
		launcherMainLoopDone = prevLoopDone
		launcherMainLoopMu.Unlock()
	})

	loopClosedBeforeSignal := false
	mainLoopRunning := true
	cleanupRan := false
	loopClosedAtCleanup := false
	var gotMainStopped bool

	// Non-RunMain background goroutine crash: finishMainLoop is nil, so main loop
	// is only stopped via signalShutdown + setShouldClose, then exits naturally
	// (running its defer finishLauncherMainLoop()) before cleanup runs.
	runCrashShutdown(
		false, // crashDialogNeedsMainLoop (Linux/Windows or main thread)
		false, // onMainThread = false (background goroutine)
		nil,   // showCrashDialog
		nil,   // finishMainLoop: MUST be nil for non-RunMain background callers
		nil,   // signalShutdown
		func() {
			loopClosedBeforeSignal = loopDoneClosed(loopDone)
			// Simulate main loop observing ShouldClose and exiting after a delay.
			go func() {
				time.Sleep(20 * time.Millisecond)
				mainLoopRunning = false
				finishLauncherMainLoop()
			}()
		},
		func() bool {
			launcherMainLoopMu.Lock()
			ch := launcherMainLoopDone
			launcherMainLoopMu.Unlock()
			if ch == nil {
				return true
			}
			select {
			case <-ch:
				return true
			case <-time.After(1500 * time.Millisecond):
				return false
			}
		},
		func(mainStopped bool) {
			cleanupRan = true
			gotMainStopped = mainStopped
			loopClosedAtCleanup = loopDoneClosed(loopDone)
		},
	)

	if !cleanupRan || !gotMainStopped {
		t.Fatalf("cleanupRan=%v mainStopped=%v, want true/true", cleanupRan, gotMainStopped)
	}
	if mainLoopRunning || !loopClosedAtCleanup {
		t.Fatalf("cleanup ran before main loop finished: running=%v closed=%v", mainLoopRunning, loopClosedAtCleanup)
	}
	if loopClosedBeforeSignal {
		t.Fatal("loopDone was closed before setShouldClose/signalShutdown")
	}
}

func loopDoneClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func TestCloseHandlerOnlyRunMainPassesFinishMainLoop(t *testing.T) {
	data, err := os.ReadFile("launcher.go")
	if err != nil {
		t.Fatalf("read launcher.go: %v", err)
	}
	// Git on Windows (core.autocrlf) checks out text files with CRLF.
	src := strings.ReplaceAll(string(data), "\r\n", "\n")

	closeStart := strings.Index(src, "func closeHandler(err any, stackTrace []string) {")
	if closeStart < 0 {
		t.Fatal("closeHandler not found")
	}
	closeEnd := strings.Index(src[closeStart:], "\n}\n")
	if closeEnd < 0 {
		t.Fatal("closeHandler closing brace not found")
	}
	body := src[closeStart : closeStart+closeEnd]
	if !strings.Contains(body, "closeHandlerWithFinish(err, stackTrace, gcontext.IsMainThread(), nil)") {
		t.Fatalf("closeHandler must delegate with gcontext.IsMainThread() and nil finishMainLoop, got:\n%s", body)
	}
	if strings.Contains(body, "finishLauncherMainLoop") {
		t.Fatalf("closeHandler must not pass finishLauncherMainLoop:\n%s", body)
	}

	if !strings.Contains(src, "closeHandlerWithFinish(err, stackTrace, gcontext.IsMainThread(), finishLauncherMainLoop)") {
		t.Fatal("RunMain worker recover must call closeHandlerWithFinish with finishLauncherMainLoop")
	}
	if !strings.Contains(src, "closeHandlerWithFinish(err, stackTrace, true, finishLauncherMainLoop)") {
		t.Fatal("StartLauncher outer defer must pass onMainThread=true and finishLauncherMainLoop to closeHandlerWithFinish")
	}
}

func TestRunCrashShutdownMainThreadSkipsWaitMainLoop(t *testing.T) {
	waitCalled := false
	gotMainStopped := false
	cleanupCalled := false
	runCrashShutdown(
		true,
		true,
		nil,
		nil,
		nil,
		nil,
		func() bool {
			waitCalled = true
			return false
		},
		func(mainStopped bool) {
			cleanupCalled = true
			gotMainStopped = mainStopped
		},
	)
	if waitCalled {
		t.Fatal("main-thread crash must not wait on waitMainLoop")
	}
	if !cleanupCalled || !gotMainStopped {
		t.Fatalf("cleanupCalled=%v mainStopped=%v, want (true, true)", cleanupCalled, gotMainStopped)
	}
}

func TestRunCrashShutdownBlocksDialogTimeout(t *testing.T) {
	oldTimeout := crashDialogTimeout
	crashDialogTimeout = 50 * time.Millisecond
	t.Cleanup(func() { crashDialogTimeout = oldTimeout })

	blockCh := make(chan struct{})
	var releaseOnce sync.Once
	releaseDialog := func() { releaseOnce.Do(func() { close(blockCh) }) }
	t.Cleanup(releaseDialog)

	var showCalls atomic.Int32
	var mu sync.Mutex
	var order []string
	appendOrder := func(s string) {
		mu.Lock()
		order = append(order, s)
		mu.Unlock()
	}

	doneCh := make(chan struct{})
	start := time.Now()
	go func() {
		defer close(doneCh)
		runCrashShutdown(
			true,  // macOS-style dialog needs main loop
			false, // background goroutine panic
			func(_ crashDialogCallbacks) {
				showCalls.Add(1)
				<-blockCh // simulate a deadlocked or modal-blocked main thread that never displays
				appendOrder("lateDialogReturned")
			},
			func() { appendOrder("finishLoop") },
			func() { appendOrder("signal") },
			func() { appendOrder("shouldClose") },
			func() bool {
				appendOrder("wait")
				return false
			},
			func(mainStopped bool) {
				appendOrder("cleanup")
			},
		)
	}()

	select {
	case <-doneCh:
	case <-time.After(2 * time.Second):
		t.Fatal("runCrashShutdown hung on a blocked crash dialog instead of timing out")
	}

	if elapsed := time.Since(start); elapsed < 40*time.Millisecond {
		t.Fatalf("runCrashShutdown returned after %v, before the 50ms dialog timeout", elapsed)
	}

	mu.Lock()
	gotOrder := append([]string(nil), order...)
	mu.Unlock()
	wantOrder := []string{"finishLoop", "signal", "shouldClose", "wait", "cleanup"}
	if !reflect.DeepEqual(gotOrder, wantOrder) {
		t.Fatalf("order after dialog timeout = %v, want %v", gotOrder, wantOrder)
	}

	// Release the stuck dialog afterwards; it must not trigger a second dialog
	// or alter shutdown state.
	releaseDialog()
	time.Sleep(20 * time.Millisecond)
	if got := showCalls.Load(); got != 1 {
		t.Fatalf("showCrashDialog ran %d times, want exactly 1", got)
	}
}

func TestRunCrashShutdownDialogPanicsStillShutDown(t *testing.T) {
	oldTimeout := crashDialogTimeout
	crashDialogTimeout = time.Second
	t.Cleanup(func() { crashDialogTimeout = oldTimeout })

	cases := []struct {
		name              string
		needsLoop, onMain bool
		wantOrder         []string
	}{
		{
			name:      "pre-shutdown main-loop dialog panic",
			needsLoop: true,
			onMain:    false,
			wantOrder: []string{"dialog", "finishLoop", "signal", "shouldClose", "wait", "cleanup"},
		},
		{
			name:      "post-shutdown non-main-loop dialog panic",
			needsLoop: false,
			onMain:    false,
			wantOrder: []string{"finishLoop", "signal", "shouldClose", "wait", "cleanup", "dialog"},
		},
		{
			name:      "post-shutdown main-thread dialog panic",
			needsLoop: true,
			onMain:    true,
			wantOrder: []string{"finishLoop", "signal", "shouldClose", "cleanup", "dialog"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var order []string
			// Must not panic out of runCrashShutdown.
			runCrashShutdown(
				tc.needsLoop,
				tc.onMain,
				func(_ crashDialogCallbacks) {
					order = append(order, "dialog")
					panic("dialog backend failure")
				},
				func() { order = append(order, "finishLoop") },
				func() { order = append(order, "signal") },
				func() { order = append(order, "shouldClose") },
				func() bool {
					order = append(order, "wait")
					return true
				},
				func(mainStopped bool) { order = append(order, "cleanup") },
			)
			if !reflect.DeepEqual(order, tc.wantOrder) {
				t.Fatalf("order = %v, want %v", order, tc.wantOrder)
			}
		})
	}
}

func TestRunCrashDialogWithTimeoutFastPath(t *testing.T) {
	var logs []string
	logf := func(format string, args ...any) {
		logs = append(logs, fmt.Sprintf(format, args...))
	}

	calls := 0
	start := time.Now()
	runCrashDialogWithTimeout(time.Second, logf, func(_ crashDialogCallbacks) { calls++ })
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("fast dialog took %v", elapsed)
	}
	if calls != 1 {
		t.Fatalf("dialog called %d times, want 1", calls)
	}
	if len(logs) != 0 {
		t.Fatalf("unexpected timeout/panic log for fast dialog: %v", logs)
	}

	// nil dialog is a no-op.
	runCrashDialogWithTimeout(time.Millisecond, logf, nil)
	if len(logs) != 0 {
		t.Fatalf("nil dialog produced logs: %v", logs)
	}
}

func TestRunCrashShutdownWaitsForDisplayedDialogPastTimeout(t *testing.T) {
	oldTimeout := crashDialogTimeout
	crashDialogTimeout = 30 * time.Millisecond
	t.Cleanup(func() { crashDialogTimeout = oldTimeout })

	displayed := make(chan struct{})
	dismiss := make(chan struct{})
	var dismissOnce sync.Once
	releaseDialog := func() { dismissOnce.Do(func() { close(dismiss) }) }
	t.Cleanup(releaseDialog)

	var mu sync.Mutex
	var order []string
	appendOrder := func(s string) {
		mu.Lock()
		order = append(order, s)
		mu.Unlock()
	}

	doneCh := make(chan struct{})
	go func() {
		defer close(doneCh)
		runCrashShutdown(
			true,
			false,
			func(cb crashDialogCallbacks) {
				if !cb.allowDisplay() {
					t.Error("crash dialog was canceled before it was displayed")
					return
				}
				close(displayed)
				<-dismiss
				appendOrder("dialogDismissed")
			},
			func() { appendOrder("finishLoop") },
			func() { appendOrder("signal") },
			func() { appendOrder("shouldClose") },
			func() bool {
				appendOrder("wait")
				return true
			},
			func(mainStopped bool) {
				if !mainStopped {
					t.Error("cleanup received mainStopped=false after waiting for dismissed dialog")
				}
				appendOrder("cleanup")
			},
		)
	}()

	select {
	case <-displayed:
	case <-time.After(time.Second):
		t.Fatal("dialog was not displayed")
	}

	select {
	case <-doneCh:
		t.Fatal("runCrashShutdown timed out after dialog was already displayed")
	case <-time.After(80 * time.Millisecond):
	}

	releaseDialog()

	select {
	case <-doneCh:
	case <-time.After(time.Second):
		t.Fatal("runCrashShutdown did not finish after dialog was dismissed")
	}

	mu.Lock()
	gotOrder := append([]string(nil), order...)
	mu.Unlock()
	wantOrder := []string{"dialogDismissed", "finishLoop", "signal", "shouldClose", "wait", "cleanup"}
	if !reflect.DeepEqual(gotOrder, wantOrder) {
		t.Fatalf("order = %v, want %v", gotOrder, wantOrder)
	}
}

func TestAcquireBackgroundFileDialogSlot(t *testing.T) {
	t.Run("main thread never blocks on busy background slot", func(t *testing.T) {
		sem := make(chan struct{}, 1)
		loopDone := make(chan struct{})
		defer close(loopDone)

		bgRelease, ok := acquireBackgroundFileDialogSlot(sem, false, loopDone)
		if !ok {
			t.Fatal("background caller failed to acquire empty slot")
		}
		defer bgRelease()

		mainRelease, ok := acquireBackgroundFileDialogSlot(sem, true, loopDone)
		if !ok {
			t.Fatal("main thread caller was rejected while background held slot")
		}
		mainRelease()
	})

	t.Run("concurrent background callers serialize and unblock on loopDone", func(t *testing.T) {
		sem := make(chan struct{}, 1)
		loopDone := make(chan struct{})

		bg1Release, ok := acquireBackgroundFileDialogSlot(sem, false, loopDone)
		if !ok {
			t.Fatal("first background caller failed to acquire slot")
		}

		bg2Done := make(chan bool, 1)
		go func() {
			rel, acquired := acquireBackgroundFileDialogSlot(sem, false, loopDone)
			if acquired {
				rel()
			}
			bg2Done <- acquired
		}()

		select {
		case got := <-bg2Done:
			t.Fatalf("second background caller finished early (acquired=%v)", got)
		case <-time.After(30 * time.Millisecond):
		}

		close(loopDone)
		select {
		case got := <-bg2Done:
			if got {
				t.Fatal("second background caller acquired slot after loopDone closed")
			}
		case <-time.After(time.Second):
			t.Fatal("second background caller did not unblock when loopDone closed")
		}
		bg1Release()
	})
}

func TestFileDialogRouterDeliverConcurrentTokenZeroRemovesAtomically(t *testing.T) {
	var router fileDialogRouter
	w1 := &fileDialogWaiter{token: 1, ch: make(chan fileDialogOutcome, 1), done: make(chan struct{})}
	w2 := &fileDialogWaiter{token: 2, ch: make(chan fileDialogOutcome, 1), done: make(chan struct{})}
	router.waiters = []*fileDialogWaiter{w1, w2}

	start := make(chan struct{})
	var wg sync.WaitGroup
	var delivered atomic.Int32
	for i := 0; i < 2; i++ {
		wg.Add(1)
		name := fmt.Sprintf("file-%d", i)
		go func() {
			defer wg.Done()
			<-start
			if router.deliver(0, []string{name}, true) {
				delivered.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()

	if got := delivered.Load(); got != 2 {
		t.Fatalf("delivered count = %d, want 2", got)
	}
	if len(w1.ch) != 1 || len(w2.ch) != 1 {
		t.Fatalf("waiter channel lengths = (%d, %d), want (1, 1)", len(w1.ch), len(w2.ch))
	}
	if len(router.waiters) != 0 {
		t.Fatalf("remaining waiters = %d, want 0", len(router.waiters))
	}
}

func TestFileDialogRouterAsyncWatcherExitsOnDelivery(t *testing.T) {
	var router fileDialogRouter
	loopDone := make(chan struct{})
	defer close(loopDone)

	before := runtime.NumGoroutine()
	var token uintptr
	dispatch := func(fn func(), _ <-chan struct{}) bool {
		fn()
		return true
	}
	_, err := router.run(true, loopDone, dispatch, func(tok uintptr, _ func(func())) {
		token = tok
	})
	if !errors.Is(err, errFileDialogNoResult) {
		t.Fatalf("router.run() error = %v, want errFileDialogNoResult", err)
	}
	if !router.deliver(token, []string{"picked.osr"}, true) {
		t.Fatal("late deliver() returned false")
	}

	deadline := time.Now().Add(time.Second)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := runtime.NumGoroutine(); got > before {
		t.Errorf("goroutine count stayed at %d (started at %d) after late delivery", got, before)
	}
}

func TestFileDialogRouterMainThreadRejectsNilLoopDone(t *testing.T) {
	var router fileDialogRouter
	called := false
	dispatch := func(fn func(), _ <-chan struct{}) bool {
		fn()
		return true
	}
	_, err := router.run(true, nil, dispatch, func(_ uintptr, _ func(func())) {
		called = true
	})
	if !errors.Is(err, errDialogUnavailable) {
		t.Fatalf("router.run(true, nil) error = %v, want errDialogUnavailable", err)
	}
	if called {
		t.Fatal("show callback ran even though loopDone was nil on main thread")
	}
}
