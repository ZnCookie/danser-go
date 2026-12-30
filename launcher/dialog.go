package launcher

import (
	"errors"
	"log"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/Zyko0/go-sdl3/sdl"
)

// SDL3 file dialog property names (SDL_dialog.h, SDL 3.4.20). go-sdl3 v0.1.1
// does not export these constants.
const (
	sdlPropFileDialogFiltersPointer = "SDL.filedialog.filters"
	sdlPropFileDialogNFiltersNumber = "SDL.filedialog.nfilters"
	sdlPropFileDialogLocationString = "SDL.filedialog.location"
	sdlPropFileDialogManyBoolean    = "SDL.filedialog.many"
	sdlPropFileDialogTitleString    = "SDL.filedialog.title"
)

var (
	errDialogCancelled    = errors.New("dialog cancelled")
	errDialogFailed       = errors.New("dialog failed")
	errDialogUnavailable  = errors.New("dialog unavailable: SDL3 is not loaded or the launcher main loop is not running")
	errFileDialogNoResult = errors.New("file dialog did not return a result")
)

// isFileDialogError reports whether err should be shown to the user. User
// cancellation (and the non-darwin dialog library's ErrCancelled / "Cancelled"
// error) and pending asynchronous dialogs (errFileDialogNoResult) are not
// errors to display.
func isFileDialogError(err error) bool {
	if err == nil || errors.Is(err, errDialogCancelled) || errors.Is(err, errFileDialogNoResult) || isPlatformDialogCancelled(err) {
		return false
	}
	// sqweek/dialog returns ErrCancelled ("Cancelled") on user cancellation.
	return err.Error() != "Cancelled"
}

var (
	pendingDialogCallbackMu sync.Mutex
	pendingDialogCallbacks  []func()
)

func enqueuePendingDialogCallback(fn func()) {
	if fn == nil {
		return
	}
	pendingDialogCallbackMu.Lock()
	pendingDialogCallbacks = append(pendingDialogCallbacks, fn)
	pendingDialogCallbackMu.Unlock()
}

// drainPendingDialogCallbacks runs any queued asynchronous file dialog
// completion callbacks on the main thread.
func drainPendingDialogCallbacks() {
	pendingDialogCallbackMu.Lock()
	if len(pendingDialogCallbacks) == 0 {
		pendingDialogCallbackMu.Unlock()
		return
	}
	cbs := pendingDialogCallbacks
	pendingDialogCallbacks = nil
	pendingDialogCallbackMu.Unlock()
	for _, fn := range cbs {
		fn()
	}
}

// dispatchToMainThread runs fn synchronously on the main thread. Dispatch is
// rejected while closing (crash dialogs pass closing=false via
// allowWhileClosing=true so they can still run on the main thread).
// Cross-thread callers are also rejected when loopDone is nil or closed, so a
// concurrent main loop exit returns false instead of blocking forever.
func dispatchToMainThread(fn func(), sdlLoaded, onMainThread, closing bool, loopDone <-chan struct{}, callMain func(func(), <-chan struct{}) bool) bool {
	if !sdlLoaded || closing {
		return false
	}

	if onMainThread {
		fn()
		return true
	}

	if loopDone == nil {
		return false
	}

	select {
	case <-loopDone:
		return false
	default:
	}

	return callMain(fn, loopDone)
}

const defaultCrashDialogTimeout = 3 * time.Second

// crashDialogTimeout bounds how long crash shutdown waits for a main-loop
// dialog before forcing shutdown. It is a variable so tests can shorten it.
var crashDialogTimeout = defaultCrashDialogTimeout

// runCrashDialogSafely invokes show, recovering and logging any panic so a
// failing dialog can never prevent the crash handler from exiting the process.
func runCrashDialogSafely(logf func(format string, args ...any), show func()) {
	if show == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil && logf != nil {
			logf("Crash dialog panicked: %v", r)
		}
	}()
	show()
}

// runCrashDialogWithTimeout runs show once in a helper goroutine and waits at
// most timeout for it to start displaying (by calling the callbacks' display
// hook) or finish. On macOS, a background crash dialog dispatches to the main
// thread; if the main thread is deadlocked or already blocked inside another
// modal dialog, the hook is never called and waiting without a bound would
// deadlock crash shutdown (shutdown is what closes loopDone). Once the hook
// fires, the main thread is healthy and showing the crash modal, so wait for
// the user to dismiss it instead of exiting mid-read and skipping session
// cleanup. After a timeout the dialog task is canceled, so a task the main
// thread dequeues later returns without displaying; show is never retried.
// Once shutdown stops the main loop, CallMainOrDone also drops any task still
// queued on the main loop.
func runCrashDialogWithTimeout(timeout time.Duration, logf func(format string, args ...any), show func(crashDialogCallbacks)) {
	if show == nil {
		return
	}

	started := make(chan struct{})
	var startOnce sync.Once

	// stateMu serializes the timeout against the dialog's display hook so the
	// timeout either wins and cancels the queued task, or observes that the
	// modal is already being displayed and waits for it to be dismissed.
	var stateMu sync.Mutex
	canceled := false
	displayed := false
	beginDisplay := func() bool {
		stateMu.Lock()
		defer stateMu.Unlock()
		if canceled {
			return false
		}
		displayed = true
		startOnce.Do(func() { close(started) })
		return true
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		runCrashDialogSafely(logf, func() {
			show(crashDialogCallbacks{beginDisplay: beginDisplay})
		})
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case <-done:
		return
	case <-started:
		// Wait for the user to dismiss the displayed modal before shutting down
		// so os.Exit(1) does not cut off reading or skip session cleanup.
		<-done
		return
	case <-timer.C:
		stateMu.Lock()
		select {
		case <-done:
			// The show function already finished before displaying (or
			// failed fast); there is no timeout to report.
			stateMu.Unlock()
			return
		default:
		}
		if displayed {
			// The dialog started displaying just before the timer fired; keep
			// the original wait-for-dismissal behavior.
			stateMu.Unlock()
			<-done
			return
		}
		canceled = true
		stateMu.Unlock()
		if logf != nil {
			logf("Crash dialog timed out after %s before displaying; continuing crash shutdown", timeout)
		}
	}
}

// crashDialogCallbacks coordinates a crash dialog with
// runCrashDialogWithTimeout. beginDisplay atomically reports whether the dialog
// may still be displayed and, when it may, marks it displayed before the modal
// opens so the timeout stops bounding the wait. The zero value (nil
// beginDisplay) never cancels and has no display hook; dialogs shown after
// shutdown use it.
type crashDialogCallbacks struct {
	beginDisplay func() bool
}

// allowDisplay reports whether the crash dialog may be shown, marking it
// displayed when it proceeds.
func (c crashDialogCallbacks) allowDisplay() bool {
	if c.beginDisplay == nil {
		return true
	}
	return c.beginDisplay()
}

// runCrashDialogTask runs show for a crash dialog task and reports whether it
// ran. A canceled dialog (for example, the crash dialog timeout fired while the
// task was still queued on the main thread) returns false without invoking
// show. The cancellation check must run before the dialog is shown and before
// the displayed hook fires: that hook makes runCrashDialogWithTimeout wait
// without a bound for the user to dismiss the modal.
func runCrashDialogTask(cb crashDialogCallbacks, show func()) bool {
	if !cb.allowDisplay() {
		return false
	}
	show()
	return true
}

// runCrashShutdown orders crash dialog presentation relative to launcher
// shutdown. When the platform dialog requires the main loop (SDL/Cocoa on
// macOS) and the panic happened on a background goroutine, show the dialog
// (start bounded by crashDialogTimeout) before signaling shutdown so the main
// loop can still display it. Otherwise, shut down and clean up before showing
// the dialog. When non-nil, finishMainLoop runs before signalShutdown and
// waitMainLoop so a panicking RunMain worker goroutine (whose own deferred loop
// teardown never runs before os.Exit) cannot wait on its own loopDone channel.
// Callers on other background goroutines pass nil so waitMainLoop waits for the
// main loop to exit naturally.
func runCrashShutdown(dialogNeedsMainLoop, onMainThread bool, showCrashDialog func(crashDialogCallbacks), finishMainLoop, signalShutdown, setShouldClose func(), waitMainLoop func() bool, cleanup func(mainStopped bool)) {
	if dialogNeedsMainLoop && !onMainThread {
		runCrashDialogWithTimeout(crashDialogTimeout, log.Printf, showCrashDialog)
	}

	if finishMainLoop != nil {
		finishMainLoop()
	}
	if signalShutdown != nil {
		signalShutdown()
	}
	if setShouldClose != nil {
		setShouldClose()
	}

	mainStopped := true
	if !onMainThread && waitMainLoop != nil {
		mainStopped = waitMainLoop()
	}

	if cleanup != nil {
		cleanup(mainStopped)
	}

	if (!dialogNeedsMainLoop || onMainThread) && showCrashDialog != nil {
		runCrashDialogSafely(log.Printf, func() { showCrashDialog(crashDialogCallbacks{}) })
	}
}

type fileDialogOutcome struct {
	files []string
	ok    bool
}

type fileDialogWaiter struct {
	token     uintptr
	ch        chan fileDialogOutcome
	done      chan struct{}
	cleanupMu sync.Mutex
	cleanup   func()
	released  bool
}

func (w *fileDialogWaiter) setCleanup(fn func()) {
	if fn == nil {
		return
	}
	w.cleanupMu.Lock()
	if w.released {
		w.cleanupMu.Unlock()
		fn()
		return
	}
	prev := w.cleanup
	w.cleanup = func() {
		if prev != nil {
			prev()
		}
		fn()
	}
	w.cleanupMu.Unlock()
}

func (w *fileDialogWaiter) release() {
	w.cleanupMu.Lock()
	if w.released {
		w.cleanupMu.Unlock()
		return
	}
	w.released = true
	fn := w.cleanup
	w.cleanup = nil
	done := w.done
	w.cleanupMu.Unlock()
	if done != nil {
		close(done)
	}
	if fn != nil {
		fn()
	}
}

// acquireBackgroundFileDialogSlot serializes background file dialog requests
// without ever blocking the main thread. Holding a shared mutex across
// CallMainOrDone would AB-BA deadlock if a background caller held it while the
// main thread opened a file dialog.
func acquireBackgroundFileDialogSlot(sem chan struct{}, onMainThread bool, loopDone <-chan struct{}) (release func(), ok bool) {
	if onMainThread {
		return func() {}, true
	}
	if loopDone == nil {
		sem <- struct{}{}
		return func() { <-sem }, true
	}
	select {
	case <-loopDone:
		return nil, false
	default:
	}
	select {
	case sem <- struct{}{}:
		return func() { <-sem }, true
	case <-loopDone:
		return nil, false
	}
}

// fileDialogRouter routes SDL file dialog callback results by request identity
// (the per-dialog token passed to SDL as userdata) without holding a mutex
// across cross-thread main-loop dispatch, avoiding deadlocks if a background
// caller and the main thread invoke file dialogs concurrently. Each request
// owns a unique token, so a late or asynchronous callback is delivered to the
// request that actually opened the dialog, never to whichever request happens
// to be newest on this router. Optional per-request cleanup callbacks (such as
// unpinning SDL filter tables) run exactly once, when the callback delivers or
// when no callback can arrive anymore.
type fileDialogRouter struct {
	mu      sync.Mutex
	nextID  uintptr
	waiters []*fileDialogWaiter
}

func (w *fileDialogWaiter) deliver(files []string, ok bool) {
	copied := append([]string(nil), files...)
	select {
	case w.ch <- fileDialogOutcome{files: copied, ok: ok}:
	default:
	}
	w.release()
}

// abandon drops a waiter (if still registered) and releases its cleanup. It is
// safe to call after the waiter was already delivered, since release is idempotent.
func (r *fileDialogRouter) abandon(waiter *fileDialogWaiter) {
	r.mu.Lock()
	remaining := make([]*fileDialogWaiter, 0, len(r.waiters))
	for _, w := range r.waiters {
		if w != waiter {
			remaining = append(remaining, w)
		}
	}
	r.waiters = remaining
	r.mu.Unlock()

	waiter.release()
}

// deliver atomically locates, removes, and delivers a callback result to the
// waiter registered under token. It returns false when no waiter with that
// token is registered. Token 0 is only used by the legacy SDL fallback (which
// cannot pass userdata) and is routed to the most recent waiter.
func (r *fileDialogRouter) deliver(token uintptr, files []string, ok bool) bool {
	r.mu.Lock()
	idx := -1
	for i, w := range r.waiters {
		if w.token == token {
			idx = i
			break
		}
	}
	if idx < 0 && token == 0 && len(r.waiters) > 0 {
		idx = len(r.waiters) - 1
	}
	var waiter *fileDialogWaiter
	if idx >= 0 {
		waiter = r.waiters[idx]
		r.waiters = append(r.waiters[:idx], r.waiters[idx+1:]...)
	}
	r.mu.Unlock()

	if waiter == nil {
		return false
	}

	waiter.deliver(files, ok)
	return true
}

func (r *fileDialogRouter) run(onMainThread bool, loopDone <-chan struct{}, dispatch func(func(), <-chan struct{}) bool, show func(token uintptr, registerCleanup func(func()))) ([]string, error) {
	return r.runWithCallback(onMainThread, loopDone, dispatch, show, nil)
}

func (r *fileDialogRouter) runWithCallback(onMainThread bool, loopDone <-chan struct{}, dispatch func(func(), <-chan struct{}) bool, show func(token uintptr, registerCleanup func(func())), onAsync func([]string, error)) ([]string, error) {
	waiter := &fileDialogWaiter{
		ch:   make(chan fileDialogOutcome, 1),
		done: make(chan struct{}),
	}

	// Remove the waiter and release its cleanup on panic or on every return
	// path except a main-thread async dialog whose callback has not fired yet.
	keepRegistered := false
	defer func() {
		if !keepRegistered {
			r.abandon(waiter)
		}
	}()

	if onMainThread && loopDone == nil {
		return nil, errDialogUnavailable
	}

	r.mu.Lock()
	r.nextID++
	waiter.token = r.nextID
	r.mu.Unlock()

	// Register the request on the main thread just before showing the dialog so
	// a callback can always find it. Keep the request registered after show()
	// returns: an asynchronous callback may fire later, after run() has started
	// waiting for it.
	if !dispatch(func() {
		r.mu.Lock()
		r.waiters = append(r.waiters, waiter)
		r.mu.Unlock()

		show(waiter.token, waiter.setCleanup)
	}, loopDone) {
		return nil, errDialogUnavailable
	}

	files, err := waitForFileDialogResult(waiter.ch, onMainThread, loopDone)
	if errors.Is(err, errFileDialogNoResult) && loopDone != nil {
		keepRegistered = true
		// Main thread: the dialog was shown but its callback has not fired yet.
		// Keep the waiter (and any pinned filter memory) alive so a late async
		// callback can still deliver and release it, exit promptly when the
		// callback releases the waiter, and drop both once the main loop exits
		// because no callback can arrive after that.
		go func() {
			select {
			case <-loopDone:
				r.abandon(waiter)
			case <-waiter.done:
				if onAsync == nil {
					return
				}
				select {
				case outcome := <-waiter.ch:
					var asyncFiles []string
					var asyncErr error
					if !outcome.ok {
						asyncErr = errDialogFailed
					} else {
						asyncFiles, asyncErr = normalizeFileDialogResult(outcome.files)
					}
					enqueuePendingDialogCallback(func() {
						onAsync(asyncFiles, asyncErr)
					})
				default:
				}
			}
		}()
		return files, err
	}

	return files, err
}

type dialogFilter struct {
	name       string
	extensions []string
}

func sdlFilterPattern(f dialogFilter) string {
	parts := make([]string, 0, len(f.extensions))
	for _, ext := range f.extensions {
		ext = strings.TrimSpace(sanitizeSDLString(ext))
		if ext == "*" {
			return "*"
		}
		ext = strings.TrimPrefix(ext, "*.")
		ext = strings.TrimLeft(ext, ".")
		ext = strings.TrimSpace(ext)
		if ext == "" {
			continue
		}
		if ext == "*" {
			return "*"
		}
		parts = append(parts, ext)
	}
	if len(parts) == 0 {
		return "*"
	}

	return strings.Join(parts, ";")
}

// sdlFilters converts launcher dialog filters to SDL3 dialog filters.
func sdlFilters(filters []dialogFilter) []sdl.DialogFileFilter {
	if len(filters) == 0 {
		return nil
	}

	out := make([]sdl.DialogFileFilter, 0, len(filters))
	for _, f := range filters {
		out = append(out, sdl.DialogFileFilter{
			Name:    sanitizeSDLString(f.name),
			Pattern: sanitizeSDLString(sdlFilterPattern(f)),
		})
	}

	return out
}

// sdlDialogFileFilter mirrors SDL_DialogFileFilter: two NUL-terminated C strings.
type sdlDialogFileFilter struct {
	name    *byte
	pattern *byte
}

// sdlDialogFilterTable owns the C-compatible filter array and its string
// buffers for SDL_ShowFileDialogWithProperties. SDL requires the array and
// strings to stay valid until the dialog callback has been invoked.
type sdlDialogFilterTable struct {
	entries []sdlDialogFileFilter
	buffers [][]byte
}

// pin pins the filter array and every string buffer backing it with pinner,
// returning the address of the C filter array (or 0 when there are no filters).
// The caller must keep pinner pinned until the SDL dialog callback has run.
func (t sdlDialogFilterTable) pin(pinner *runtime.Pinner) uintptr {
	if len(t.entries) == 0 {
		return 0
	}

	for _, buf := range t.buffers {
		if len(buf) > 0 {
			pinner.Pin(unsafe.SliceData(buf))
		}
	}

	entries := unsafe.SliceData(t.entries)
	if entries != nil {
		pinner.Pin(entries)
	}

	return uintptr(unsafe.Pointer(entries))
}

// prepareSDLDialogFilters converts launcher filters into the layout expected by
// SDL_PROP_FILE_DIALOG_FILTERS_POINTER. Each string is copied into a
// NUL-terminated Go-owned byte slice; the caller must keep the returned table
// alive until the SDL dialog callback has run.
func prepareSDLDialogFilters(filters []dialogFilter) sdlDialogFilterTable {
	if len(filters) == 0 {
		return sdlDialogFilterTable{}
	}

	table := sdlDialogFilterTable{
		entries: make([]sdlDialogFileFilter, 0, len(filters)),
		buffers: make([][]byte, 0, len(filters)*2),
	}

	for _, f := range filters {
		nameBuf := sdlCStringBuffer(f.name)
		patternBuf := sdlCStringBuffer(sdlFilterPattern(f))
		table.buffers = append(table.buffers, nameBuf, patternBuf)
		table.entries = append(table.entries, sdlDialogFileFilter{
			name:    unsafe.SliceData(nameBuf),
			pattern: unsafe.SliceData(patternBuf),
		})
	}

	return table
}

func sdlCStringBuffer(s string) []byte {
	s = sanitizeSDLString(s)
	buf := make([]byte, len(s)+1)
	copy(buf, s)

	return buf
}

func sdlCStringFromPtr(p *byte) string {
	if p == nil {
		return ""
	}

	var out []byte
	for i := 0; ; i++ {
		c := *(*byte)(unsafe.Add(unsafe.Pointer(p), i))
		if c == 0 {
			return string(out)
		}
		out = append(out, c)
	}
}

// parseSDLFileList copies a NULL-terminated C string array from an SDL3 file
// dialog callback. A nil fileList reports an SDL/Cocoa dialog error (ok=false),
// whereas a non-nil empty list represents user cancellation (ok=true).
func parseSDLFileList(fileList **byte) ([]string, bool) {
	if fileList == nil {
		return nil, false
	}

	files := make([]string, 0)
	for i := 0; ; i++ {
		entry := *(**byte)(unsafe.Add(unsafe.Pointer(fileList), uintptr(i)*unsafe.Sizeof((*byte)(nil))))
		if entry == nil {
			break
		}
		files = append(files, sdlCStringFromPtr(entry))
	}

	return files, true
}

// sanitizeSDLString removes embedded NUL bytes that would truncate C strings
// passed to SDL and replaces invalid UTF-8 so Cocoa can consume the string.
func sanitizeSDLString(s string) string {
	return strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "\uFFFD")
}

// sdlDefaultLocation normalizes a start directory for SDL's file dialogs.
// SDL3's Cocoa backend treats a path without a trailing slash as a file name to
// prefill, so directories need one.
func sdlDefaultLocation(dir string) string {
	if strings.TrimSpace(dir) == "" {
		return ""
	}
	if strings.HasSuffix(dir, "/") {
		return dir
	}

	return dir + "/"
}

// normalizeFileDialogResult converts SDL's file list into a selection or a
// cancellation error. macOS reports a filter index of -1 for every file dialog
// result; only the file list distinguishes a selection from cancellation or
// failure.
func normalizeFileDialogResult(files []string) ([]string, error) {
	if len(files) == 0 {
		return nil, errDialogCancelled
	}

	result := make([]string, 0, len(files))
	for _, f := range files {
		if f == "" {
			continue
		}
		result = append(result, f)
	}
	if len(result) == 0 {
		return nil, errDialogCancelled
	}

	return result, nil
}

// waitForFileDialogResult waits for a file dialog callback. A synchronous SDL
// callback has already filled outcomeCh; background callers may wait for an
// asynchronous callback, while main-thread callers must not block because the
// callback would need the main loop to run. When done is non-nil, closing it
// (e.g. on launcher main loop exit) unblocks background waiters with
// errDialogUnavailable so they cannot hang forever on a missing callback.
func waitForFileDialogResult(outcomeCh <-chan fileDialogOutcome, onMainThread bool, done <-chan struct{}) ([]string, error) {
	normalize := func(outcome fileDialogOutcome) ([]string, error) {
		if !outcome.ok {
			return nil, errDialogFailed
		}
		return normalizeFileDialogResult(outcome.files)
	}

	select {
	case outcome := <-outcomeCh:
		return normalize(outcome)
	default:
	}

	if onMainThread {
		return nil, errFileDialogNoResult
	}

	if done == nil {
		return normalize(<-outcomeCh)
	}

	select {
	case outcome := <-outcomeCh:
		return normalize(outcome)
	case <-done:
		return nil, errDialogUnavailable
	}
}
