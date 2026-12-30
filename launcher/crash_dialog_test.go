package launcher

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

// timedOutCrashDialogCallbacks returns the callbacks handed to a crash dialog
// task that was still queued when runCrashDialogWithTimeout timed out. The
// returned callbacks model a task the main thread dequeues only after the crash
// shutdown already gave up on it.
func timedOutCrashDialogCallbacks(t *testing.T) crashDialogCallbacks {
	t.Helper()

	queued := make(chan crashDialogCallbacks, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })

	var logsMu sync.Mutex
	var logs []string
	logf := func(format string, args ...any) {
		logsMu.Lock()
		logs = append(logs, fmt.Sprintf(format, args...))
		logsMu.Unlock()
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		runCrashDialogWithTimeout(20*time.Millisecond, logf, func(cb crashDialogCallbacks) {
			// The main thread is busy: the task stays queued until release.
			queued <- cb
			<-release
		})
	}()

	cb := <-queued
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("runCrashDialogWithTimeout did not time out")
	}

	logsMu.Lock()
	defer logsMu.Unlock()
	if len(logs) == 0 {
		t.Fatal("runCrashDialogWithTimeout did not log the timeout")
	}

	return cb
}

func TestRunCrashDialogWithTimeoutCancelsQueuedDialog(t *testing.T) {
	cb := timedOutCrashDialogCallbacks(t)

	showCalls := 0
	ran := runCrashDialogTask(cb, func() { showCalls++ })
	if ran {
		t.Fatal("runCrashDialogTask() = true for a dialog canceled by the timeout")
	}
	if showCalls != 0 {
		t.Fatalf("canceled dialog reached the display function %d times, want 0", showCalls)
	}

	// allowDisplay is the single place that would invoke the displayed hook
	// (and close the started channel); it must keep rejecting late tasks.
	if cb.allowDisplay() {
		t.Fatal("allowDisplay() = true after the crash dialog timeout")
	}
}

func TestRunCrashDialogWithTimeoutWaitsForDisplayedDialog(t *testing.T) {
	queued := make(chan crashDialogCallbacks, 1)
	dismiss := make(chan struct{})
	var dismissOnce sync.Once
	releaseDialog := func() { dismissOnce.Do(func() { close(dismiss) }) }
	t.Cleanup(releaseDialog)

	done := make(chan struct{})
	go func() {
		defer close(done)
		runCrashDialogWithTimeout(500*time.Millisecond, nil, func(cb crashDialogCallbacks) {
			queued <- cb
			<-dismiss
		})
	}()

	cb := <-queued
	displayed := make(chan struct{})
	taskDone := make(chan struct{})
	go func() {
		defer close(taskDone)
		// The main thread dequeues and displays the dialog before the timeout.
		if !runCrashDialogTask(cb, func() {
			close(displayed)
			<-dismiss
		}) {
			t.Error("runCrashDialogTask() canceled a dialog dequeued before the timeout")
		}
	}()

	select {
	case <-displayed:
	case <-time.After(time.Second):
		t.Fatal("dialog was not displayed")
	}

	// Once displayed, the timeout must not end crash shutdown while the user
	// still has the modal open.
	select {
	case <-done:
		t.Fatal("runCrashDialogWithTimeout returned after the dialog was already displayed")
	case <-time.After(800 * time.Millisecond):
	}

	releaseDialog()

	select {
	case <-taskDone:
	case <-time.After(time.Second):
		t.Fatal("dialog task did not finish after dismissal")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("runCrashDialogWithTimeout did not return after the dialog was dismissed")
	}
}

// TestRunCrashDialogWithTimeoutTimerSelectRespectsDisplayed exercises the case
// where both started and timer.C are ready when select runs and it picks timer.C.
// Timeouts and display delays overlap so both channels become ready together in
// a substantial fraction of iterations. Correct code never returns while a
// displayed dialog is still blocked on release (release is only closed after the
// assertion window), so correct code cannot flake on the early-return check.
func TestRunCrashDialogWithTimeoutTimerSelectRespectsDisplayed(t *testing.T) {
	for i := 0; i < 600; i++ {
		timeout := time.Duration(50+i%50) * time.Microsecond
		delay := time.Duration(40+i%40) * time.Microsecond
		entered := make(chan bool, 1)
		release := make(chan struct{})
		returned := make(chan struct{})

		go func() {
			defer close(returned)
			runCrashDialogWithTimeout(timeout, nil, func(cb crashDialogCallbacks) {
				time.Sleep(delay)
				ok := cb.allowDisplay()
				entered <- ok
				if ok {
					<-release
				}
			})
		}()

		var displayed bool
		select {
		case displayed = <-entered:
		case <-time.After(2 * time.Second):
			close(release)
			t.Fatalf("iteration %d: dialog never attempted display", i)
		}

		if displayed {
			// allowDisplay() succeeded, so show is now blocked on <-release and
			// done cannot close. Neither select branch may return before then.
			time.Sleep(200 * time.Microsecond)
			if isChannelClosed(returned) {
				close(release)
				t.Fatalf("iteration %d: runCrashDialogWithTimeout returned while displayed dialog was still open", i)
			}
			close(release)
		}

		select {
		case <-returned:
		case <-time.After(2 * time.Second):
			t.Fatalf("iteration %d: runCrashDialogWithTimeout did not return after dismissal", i)
		}
	}
}

func isChannelClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func TestCanceledCrashDialogDoesNotOpenURL(t *testing.T) {
	cb := timedOutCrashDialogCallbacks(t)

	openCalls := 0
	yesNoCalls := 0
	showErrCalls := 0

	result := handleErrorMessage(
		"Launcher crashed with message:\n see https://example.com/help",
		func(string) { showErrCalls++ },
		func(string) bool {
			yesNoCalls++
			// Mirror showCrashErrorYesNoDialog: a canceled dialog returns "No"
			// without showing the modal, so the URL must never be opened.
			confirmed := false
			runCrashDialogTask(cb, func() { confirmed = true })
			return confirmed
		},
		func(string) { openCalls++ },
	)

	if result {
		t.Fatal("handleErrorMessage() = true for a canceled crash dialog")
	}
	if yesNoCalls != 1 || showErrCalls != 0 {
		t.Fatalf("yesNoCalls=%d showErrCalls=%d, want 1/0", yesNoCalls, showErrCalls)
	}
	if openCalls != 0 {
		t.Fatalf("openURL called %d times after the crash dialog was canceled, want 0", openCalls)
	}
}

func TestCrashDialogCallbacksNilSafe(t *testing.T) {
	// Zero-value callbacks (used when the dialog is shown after shutdown) never
	// cancel and have no display hook.
	ran := false
	if !runCrashDialogTask(crashDialogCallbacks{}, func() { ran = true }) {
		t.Fatal("runCrashDialogTask() = false for zero-value callbacks")
	}
	if !ran {
		t.Fatal("runCrashDialogTask() did not invoke show for zero-value callbacks")
	}
	if !(crashDialogCallbacks{}).allowDisplay() {
		t.Fatal("allowDisplay() = false for zero-value callbacks")
	}
}
