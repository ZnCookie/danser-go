package launcher

// Tests in this file call goroutines.RunMain multiple times. RunMain replaces
// the package-level call queue and leaves it in place (unconsumed) when it
// returns, which is existing framework behavior. Once any test in this package
// has called RunMain, a later test that calls goroutines.CallMain or
// goroutines.CallNonBlockMain directly must start its own RunMain first,
// otherwise the task is buffered into a queue nobody drains.

import (
	"errors"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/framework/goroutines"
	"github.com/wieku/danser-go/framework/platform/gcontext"
)

func TestQueueOpenSettingsFromOutputRunsOnMainLoop(t *testing.T) {
	l := &launcher{currentEditor: &settingsEditor{popup: &popup{opened: true}}}

	var restoreCalls, focusCalls atomic.Int32
	focusRan := make(chan struct{})

	goroutines.RunMain(func() {
		// Occupy the main loop first: a synchronous implementation would run
		// restore/focus on this goroutine before the blocker is released.
		blocked := make(chan struct{})
		release := make(chan struct{})
		goroutines.CallNonBlockMain(func() {
			close(blocked)
			<-release
		})
		<-blocked

		l.queueOpenSettingsFromOutput(
			func() { restoreCalls.Add(1) },
			func() {
				focusCalls.Add(1)
				close(focusRan)
			},
		)

		if restoreCalls.Load() != 0 || focusCalls.Load() != 0 {
			t.Error("callbacks ran synchronously on the caller goroutine")
		}

		close(release)

		select {
		case <-focusRan:
		case <-time.After(5 * time.Second):
			t.Error("timed out waiting for the queued settings focus callback")
		}
	})

	if restoreCalls.Load() != 1 || focusCalls.Load() != 1 {
		t.Fatalf("restore/focus calls = %d/%d, want 1/1", restoreCalls.Load(), focusCalls.Load())
	}
}

// The output scanner in startDanser must route the Ctrl+O marker through the
// main-loop queue. This drives readDanserOutput with the exact production line
// handler (handleDanserOutput), so moving the window calls back to the scanner
// goroutine breaks this test.
func TestReadDanserOutputQueuesSettingsRequestOnMainLoop(t *testing.T) {
	l := &launcher{currentEditor: &settingsEditor{popup: &popup{opened: true}}}

	var restoreCalls, focusCalls atomic.Int32
	focusRan := make(chan struct{})

	goroutines.RunMain(func() {
		// Occupy the main loop first: a synchronous implementation would run
		// restore/focus on the output-scanning goroutine before the blocker is
		// released.
		blocked := make(chan struct{})
		release := make(chan struct{})
		goroutines.CallNonBlockMain(func() {
			close(blocked)
			<-release
		})
		<-blocked

		cmd := &exec.Cmd{}
		state := &danserOutputState{panicOnce: &sync.Once{}, panicWait: &sync.WaitGroup{}}

		readDanserOutput(strings.NewReader("noise\nLauncher: Open settings\nmore noise\n"), func(line string) {
			l.handleDanserOutput(cmd, state, line,
				func() { restoreCalls.Add(1) },
				func() {
					focusCalls.Add(1)
					close(focusRan)
				},
			)
		})

		if restoreCalls.Load() != 0 || focusCalls.Load() != 0 {
			t.Error("settings request ran synchronously on the output scanner goroutine")
		}

		close(release)

		select {
		case <-focusRan:
		case <-time.After(5 * time.Second):
			t.Error("timed out waiting for the queued settings focus callback")
		}
	})

	if restoreCalls.Load() != 1 || focusCalls.Load() != 1 {
		t.Fatalf("restore/focus calls = %d/%d, want 1/1 (only the marker line may queue a request)", restoreCalls.Load(), focusCalls.Load())
	}
}

func TestQueueOpenSettingsFromOutputOpensEditor(t *testing.T) {
	cases := []struct {
		name  string
		build func() *launcher
	}{
		{
			name: "missing editor",
			build: func() *launcher {
				return &launcher{currentConfig: settings.NewConfigFile()}
			},
		},
		{
			name: "closed editor",
			build: func() *launcher {
				return &launcher{
					currentConfig: settings.NewConfigFile(),
					currentEditor: &settingsEditor{popup: &popup{opened: false}},
				}
			},
		},
		{
			name: "existing editor with the current config",
			build: func() *launcher {
				cfg := settings.NewConfigFile()
				return &launcher{
					currentConfig: cfg,
					currentEditor: &settingsEditor{popup: &popup{opened: false}, current: cfg},
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l := tc.build()

			goroutines.RunMain(func() {
				focusRan := make(chan struct{})
				l.queueOpenSettingsFromOutput(func() {}, func() { close(focusRan) })

				select {
				case <-focusRan:
				case <-time.After(5 * time.Second):
					t.Error("timed out waiting for the queued settings callback")
				}
			})

			if l.currentEditor == nil || !l.currentEditor.opened {
				t.Fatal("settings editor was not opened on the main loop")
			}
		})
	}
}

func TestQueueOpenSettingsFromOutputRespectsShutdownGuards(t *testing.T) {
	cases := []struct {
		name  string
		apply func(t *testing.T, l *launcher)
	}{
		{
			name: "shutting down",
			apply: func(_ *testing.T, l *launcher) {
				l.shuttingDown.Store(true)
			},
		},
		{
			name: "window close requested",
			apply: func(t *testing.T, _ *launcher) {
				orig := gcontext.ShouldClose()
				gcontext.SetShouldClose(true)
				t.Cleanup(func() { gcontext.SetShouldClose(orig) })
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l := &launcher{currentEditor: &settingsEditor{popup: &popup{opened: true}}}
			tc.apply(t, l)

			var restoreCalls, focusCalls atomic.Int32
			processed := make(chan struct{})

			goroutines.RunMain(func() {
				l.queueOpenSettingsFromOutput(
					func() { restoreCalls.Add(1) },
					func() { focusCalls.Add(1) },
				)
				goroutines.CallNonBlockMain(func() { close(processed) })

				select {
				case <-processed:
				case <-time.After(5 * time.Second):
					t.Error("timed out waiting for the queued settings callback")
				}
			})

			if restoreCalls.Load() != 0 || focusCalls.Load() != 0 {
				t.Fatalf("restore/focus calls = %d/%d, want 0/0", restoreCalls.Load(), focusCalls.Load())
			}
		})
	}
}

func TestQueueOpenSettingsFromOutputSkipsWhenShutdownAlreadyRequested(t *testing.T) {
	origShouldClose := gcontext.ShouldClose()
	gcontext.SetShouldClose(false)
	t.Cleanup(func() { gcontext.SetShouldClose(origShouldClose) })

	cases := []struct {
		name  string
		apply func(*launcher)
	}{
		{
			name:  "shutting down",
			apply: func(l *launcher) { l.shuttingDown.Store(true) },
		},
		{
			name:  "window close requested",
			apply: func(*launcher) { gcontext.SetShouldClose(true) },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gcontext.SetShouldClose(false)
			goroutines.RunMain(func() {})
			l := &launcher{}
			tc.apply(l)

			l.queueOpenSettingsFromOutput(func() {}, func() {})

			if l.openSettingsQueued.Load() {
				t.Fatal("openSettingsQueued was set for a request that was already shutting down")
			}
		})
	}
}

// The guards must be checked when the main-loop callback runs, not when the
// output scanner queues it: the user can close the window while it is pending.
func TestQueueOpenSettingsFromOutputChecksGuardsWhenCallbackRuns(t *testing.T) {
	cases := []struct {
		name   string
		enable func(l *launcher)
	}{
		{
			name:   "shutting down",
			enable: func(l *launcher) { l.shuttingDown.Store(true) },
		},
		{
			name:   "window close requested",
			enable: func(*launcher) { gcontext.SetShouldClose(true) },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			origShouldClose := gcontext.ShouldClose()
			t.Cleanup(func() { gcontext.SetShouldClose(origShouldClose) })

			l := &launcher{currentConfig: settings.NewConfigFile()}

			var restoreCalls, focusCalls atomic.Int32

			goroutines.RunMain(func() {
				blocked := make(chan struct{})
				release := make(chan struct{})
				goroutines.CallNonBlockMain(func() {
					close(blocked)
					<-release
				})
				<-blocked

				l.queueOpenSettingsFromOutput(
					func() { restoreCalls.Add(1) },
					func() { focusCalls.Add(1) },
				)

				tc.enable(l)

				close(release)

				done := make(chan struct{})
				goroutines.CallNonBlockMain(func() { close(done) })

				select {
				case <-done:
				case <-time.After(5 * time.Second):
					t.Error("timed out waiting for the queued settings callback")
				}
			})

			if restoreCalls.Load() != 0 || focusCalls.Load() != 0 {
				t.Fatalf("restore/focus calls = %d/%d, want 0/0", restoreCalls.Load(), focusCalls.Load())
			}
			if l.currentEditor != nil {
				t.Fatal("settings editor was opened even though the shutdown guard was set before the callback ran")
			}
		})
	}
}

func TestIsOpenSettingsLineWithEmptyToken(t *testing.T) {
	cases := []struct {
		line string
		want bool
	}{
		{"Launcher: Open settings", true},
		{"Launcher: Open settings\r", true},
		{"  Launcher: Open settings  \n", true},
		{"2027/01/02 02:05:57 Launcher: Open settings", true},
		{"2027/01/02 02:05:57.123456 Launcher: Open settings\n", true},

		{"File: Launcher: Open settings.png does not exist!", false},
		{"File: Launcher: Open settings does not exist!", false},
		{"Ran using: [danser -replay foo-Launcher: Open settings.osr]", false},
		{"Launcher: Open settings extra", false},
		{"Launcher: Open settings.png", false},
		{"", false},
		{"noise Launcher: Open settings", false},
		{"2027/01/02 02:05:57 File: Launcher: Open settings.png does not exist!", false},
		{"2027/01/02 02:05:57 File: Launcher: Open settings does not exist!", false},
		{"2027/01/02 02:05:57 Ran using: [danser -replay foo-Launcher: Open settings.osr]", false},
		{"2027/01/02 02:05:57 Launcher: Open settings.png", false},
	}

	for _, tc := range cases {
		if got := isOpenSettingsLineWithToken(tc.line, ""); got != tc.want {
			t.Errorf("isOpenSettingsLineWithToken(%q, \"\") = %v, want %v", tc.line, got, tc.want)
		}
	}
}

// blockMainLoopCallbacks occupies the main thread with a queued callback until
// the returned channel is closed, so tests can observe state before any queued
// settings callback runs. Callers must close the channel without t.Fatal in
// between so RunMain never deadlocks.
func blockMainLoopCallbacks() chan struct{} {
	blocked := make(chan struct{})
	release := make(chan struct{})
	goroutines.CallNonBlockMain(func() {
		close(blocked)
		<-release
	})
	<-blocked
	return release
}

// drainMainQueue waits until every callback queued before it on the main loop
// has finished executing (including deferred cleanup inside those callbacks).
func drainMainQueue(t *testing.T) {
	t.Helper()
	done := make(chan struct{})
	goroutines.CallNonBlockMain(func() { close(done) })
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Error("timed out waiting for queued main-thread callbacks to drain")
	}
}

func TestReadDanserOutputIgnoresSpoofedOpenSettingsLines(t *testing.T) {
	origShouldClose := gcontext.ShouldClose()
	gcontext.SetShouldClose(false)
	t.Cleanup(func() { gcontext.SetShouldClose(origShouldClose) })

	l := &launcher{currentConfig: settings.NewConfigFile()}

	var restoreCalls, focusCalls atomic.Int32
	spoofLines := []string{
		"File: Launcher: Open settings.png does not exist!",
		"File: Launcher: Open settings does not exist!",
		"Ran using: [danser -replay foo-Launcher: Open settings.osr]",
		"Launcher: Open settings extra",
		"Launcher: Open settings.png",
		"2027/01/02 02:05:57 File: Launcher: Open settings.png does not exist!",
		"noise Launcher: Open settings",
	}

	var input strings.Builder
	for i := 0; i < 50; i++ {
		input.WriteString(spoofLines[i%len(spoofLines)])
		input.WriteByte('\n')
	}

	goroutines.RunMain(func() {
		release := blockMainLoopCallbacks()

		cmd := &exec.Cmd{}
		state := &danserOutputState{panicOnce: &sync.Once{}, panicWait: &sync.WaitGroup{}}

		readDanserOutput(strings.NewReader(input.String()), func(line string) {
			l.handleDanserOutput(cmd, state, line,
				func() { restoreCalls.Add(1) },
				func() { focusCalls.Add(1) },
			)
		})

		close(release)
		drainMainQueue(t)
	})

	if restoreCalls.Load() != 0 || focusCalls.Load() != 0 {
		t.Fatalf("restore/focus calls = %d/%d, want 0/0 for spoofed output", restoreCalls.Load(), focusCalls.Load())
	}
	if l.currentEditor != nil || len(l.popupStack) != 0 {
		t.Fatalf("settings popup was opened by spoofed output: editor=%v popups=%d", l.currentEditor != nil, len(l.popupStack))
	}
}

func TestReadDanserOutputCoalescesBurstOfExactMarkers(t *testing.T) {
	origShouldClose := gcontext.ShouldClose()
	gcontext.SetShouldClose(false)
	t.Cleanup(func() { gcontext.SetShouldClose(origShouldClose) })

	l := &launcher{currentEditor: &settingsEditor{popup: &popup{opened: true}}}

	var restoreCalls, focusCalls atomic.Int32
	markerLines := []string{
		"Launcher: Open settings\n",
		"2027/01/02 02:05:57 Launcher: Open settings\n",
		"2027/01/02 02:05:57.123456 Launcher: Open settings\r\n",
	}

	var input strings.Builder
	for i := 0; i < 20; i++ {
		input.WriteString(markerLines[i%len(markerLines)])
	}

	goroutines.RunMain(func() {
		// Keep the main loop busy while the output handler runs so queued
		// callbacks cannot start until we release it. A synchronous
		// implementation (direct restore/focus without CallNonBlockMain) fails here.
		release := blockMainLoopCallbacks()

		cmd := &exec.Cmd{}
		state := &danserOutputState{panicOnce: &sync.Once{}, panicWait: &sync.WaitGroup{}}

		readDanserOutput(strings.NewReader(input.String()), func(line string) {
			l.handleDanserOutput(cmd, state, line,
				func() { restoreCalls.Add(1) },
				func() { focusCalls.Add(1) },
			)
		})

		if restoreCalls.Load() != 0 || focusCalls.Load() != 0 {
			t.Error("settings request ran synchronously instead of being queued on the main loop")
		}

		close(release)
		drainMainQueue(t)

		if restoreCalls.Load() != 1 || focusCalls.Load() != 1 {
			t.Errorf("restore/focus calls after burst = %d/%d, want 1/1", restoreCalls.Load(), focusCalls.Load())
		}
	})

	if restoreCalls.Load() != 1 || focusCalls.Load() != 1 {
		t.Fatalf("restore/focus calls = %d/%d, want 1/1 for a burst of exact markers", restoreCalls.Load(), focusCalls.Load())
	}
}

func TestQueueOpenSettingsFromOutputRunsAgainAfterDrain(t *testing.T) {
	origShouldClose := gcontext.ShouldClose()
	gcontext.SetShouldClose(false)
	t.Cleanup(func() { gcontext.SetShouldClose(origShouldClose) })

	l := &launcher{currentEditor: &settingsEditor{popup: &popup{opened: true}}}

	var restoreCalls, focusCalls atomic.Int32
	restore := func() { restoreCalls.Add(1) }
	focus := func() { focusCalls.Add(1) }

	goroutines.RunMain(func() {
		release := blockMainLoopCallbacks()
		for i := 0; i < 10; i++ {
			l.queueOpenSettingsFromOutput(restore, focus)
		}
		close(release)
		drainMainQueue(t)

		if restoreCalls.Load() != 1 || focusCalls.Load() != 1 {
			t.Errorf("first batch restore/focus calls = %d/%d, want 1/1", restoreCalls.Load(), focusCalls.Load())
		}

		// A later request after the first callback finished must not be swallowed.
		l.handleDanserOutput(&exec.Cmd{}, &danserOutputState{panicOnce: &sync.Once{}, panicWait: &sync.WaitGroup{}},
			"2027/01/02 02:05:58 Launcher: Open settings", restore, focus)
		drainMainQueue(t)

		if restoreCalls.Load() != 2 || focusCalls.Load() != 2 {
			t.Errorf("restore/focus calls after second request = %d/%d, want 2/2", restoreCalls.Load(), focusCalls.Load())
		}
	})

	if restoreCalls.Load() != 2 || focusCalls.Load() != 2 {
		t.Fatalf("restore/focus calls = %d/%d, want 2/2", restoreCalls.Load(), focusCalls.Load())
	}
	if l.openSettingsQueued.Load() {
		t.Fatal("openSettingsQueued was not reset after the callback finished")
	}
}

func TestQueueOpenSettingsFromOutputGuardEarlyReturnResetsQueued(t *testing.T) {
	origClosing := launcherClosing.Load()
	t.Cleanup(func() { launcherClosing.Store(origClosing) })

	cases := []struct {
		name   string
		enable func(l *launcher)
		clear  func(l *launcher)
	}{
		{
			name:   "shutting down",
			enable: func(l *launcher) { l.shuttingDown.Store(true) },
			clear:  func(l *launcher) { l.shuttingDown.Store(false) },
		},
		{
			name:   "window close requested",
			enable: func(*launcher) { gcontext.SetShouldClose(true) },
			clear:  func(*launcher) { gcontext.SetShouldClose(false) },
		},
		{
			name:   "launcher closing",
			enable: func(*launcher) { launcherClosing.Store(true) },
			clear:  func(*launcher) { launcherClosing.Store(false) },
		},
		{
			name:   "close confirmation open",
			enable: func(l *launcher) { l.closeConfirmOpen.Store(true) },
			clear:  func(l *launcher) { l.closeConfirmOpen.Store(false) },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			origShouldClose := gcontext.ShouldClose()
			gcontext.SetShouldClose(false)
			t.Cleanup(func() { gcontext.SetShouldClose(origShouldClose) })

			l := &launcher{currentEditor: &settingsEditor{popup: &popup{opened: true}}}
			var restoreCalls, focusCalls atomic.Int32
			restore := func() { restoreCalls.Add(1) }
			focus := func() { focusCalls.Add(1) }

			goroutines.RunMain(func() {
				tc.enable(l)
				l.queueOpenSettingsFromOutput(restore, focus)
				drainMainQueue(t)

				if restoreCalls.Load() != 0 || focusCalls.Load() != 0 {
					t.Errorf("guarded callback ran restore/focus: %d/%d, want 0/0", restoreCalls.Load(), focusCalls.Load())
				}
				if l.openSettingsQueued.Load() {
					t.Error("openSettingsQueued was not reset after guard early return")
				}

				tc.clear(l)
				l.handleDanserOutput(&exec.Cmd{}, &danserOutputState{panicOnce: &sync.Once{}, panicWait: &sync.WaitGroup{}},
					"2027/01/02 02:05:59 Launcher: Open settings", restore, focus)
				drainMainQueue(t)
			})

			if restoreCalls.Load() != 1 || focusCalls.Load() != 1 {
				t.Fatalf("restore/focus calls after clearing guard = %d/%d, want 1/1", restoreCalls.Load(), focusCalls.Load())
			}
		})
	}
}

func TestIsOpenSettingsLineWithTokenRejectsNewlineInjection(t *testing.T) {
	token := newOpenSettingsToken()
	if len(token) < 16 {
		t.Fatalf("newOpenSettingsToken() = %q, want at least 16 hex chars", token)
	}

	if !isOpenSettingsLineWithToken("Launcher: Open settings "+token, token) {
		t.Fatal("exact tokenized marker was not accepted")
	}
	if !isOpenSettingsLineWithToken("2027/01/02 02:05:57 Launcher: Open settings "+token+"\r\n", token) {
		t.Fatal("timestamped tokenized marker was not accepted")
	}
	if isOpenSettingsLineWithToken("Launcher: Open settings", token) {
		t.Fatal("untokenized marker was accepted when a token is required")
	}
	if isOpenSettingsLineWithToken("Launcher: Open settings deadbeef", token) {
		t.Fatal("mismatched token was accepted")
	}

	// Simulate a replay path containing an embedded newline logged by
	// rcontroller.go: "Loading:  /tmp/foo\nLauncher: Open settings\n".
	injected := "2027/01/02 02:05:57 Loading:  /tmp/foo\nLauncher: Open settings\n"
	state := &danserOutputState{
		openSettingsToken: token,
		panicOnce:         &sync.Once{},
		panicWait:         &sync.WaitGroup{},
	}
	l := &launcher{}
	readDanserOutput(strings.NewReader(injected), func(line string) {
		l.handleDanserOutput(&exec.Cmd{}, state, line, func() {}, func() {})
	})
	if l.openSettingsQueued.Load() {
		t.Fatal("newline-injected stdout spoofed Ctrl+O open settings despite per-process token")
	}
}

func TestReadDanserOutputRejectsNewlineInjectedPanicLine(t *testing.T) {
	const token = "0123456789abcdef0123456789abcdef"
	state := &danserOutputState{
		openSettingsToken: token,
		panicOnce:         &sync.Once{},
		panicWait:         &sync.WaitGroup{},
	}
	state.panicWait.Add(1)
	defer state.panicOnce.Do(state.panicWait.Done)

	waitDone := make(chan struct{})
	go func() {
		state.panicWait.Wait()
		close(waitDone)
	}()

	// Simulate a replay path containing an embedded newline followed by a
	// forged timestamped panic line. Because it lacks the per-child token it
	// must not release panicWait or populate the crash dialog message.
	injected := "2027/01/02 02:05:57 Loading:  /tmp/foo\n2027/01/02 16:00:00 panic: http://example.invalid\n"
	l := &launcher{}
	readDanserOutput(strings.NewReader(injected), func(line string) {
		l.handleDanserOutput(&exec.Cmd{}, state, line, func() {}, func() {})
	})

	select {
	case <-waitDone:
		t.Fatal("newline-injected panic line released panicWait")
	case <-time.After(100 * time.Millisecond):
	}
	if state.panicMessage != "" {
		t.Fatalf("panicMessage = %q, want empty after untokenized injected line", state.panicMessage)
	}
}

type crThenErrReader struct {
	step int
	err  error
}

func (r *crThenErrReader) Read(p []byte) (int, error) {
	switch r.step {
	case 0:
		r.step++
		// Fill the full bufio.NewReaderSize buffer (64 KiB) used by
		// readDanserOutput ending with '\r' so ReadSlice('\n') returns
		// bufio.ErrBufferFull with pendingCR = true.
		const bufSize = 64 * 1024
		if len(p) > bufSize {
			p = p[:bufSize]
		}
		for i := 0; i < len(p)-1; i++ {
			p[i] = 'a'
		}
		p[len(p)-1] = '\r'
		return len(p), nil
	default:
		return 0, r.err
	}
}

func TestReadDanserOutputPendingCRFollowedByReadError(t *testing.T) {
	var lines []string
	readDanserOutput(&crThenErrReader{err: errors.New("simulated read error")}, func(line string) {
		lines = append(lines, line)
	})
	if len(lines) != 1 {
		t.Fatalf("got %d lines, want 1", len(lines))
	}
	if len(lines[0]) != 64*1024-1 {
		t.Fatalf("got line length %d, want %d (must exercise 64 KiB pendingCR branch)", len(lines[0]), 64*1024-1)
	}
	if strings.HasSuffix(lines[0], "\r") {
		t.Fatalf("pending CR was appended to line end on non-EOF read error: suffix=%q", lines[0][len(lines[0])-4:])
	}
}

// A beatmap title can contain "panic:" inside an ordinary log line. Only a
// tokenized crash line emitted by app.go's closeHandler (after the optional
// standard log timestamp, at the start of the line) may release panicWait and
// populate panicMessage.
func TestHandleDanserOutputIgnoresPanicSubstringInOrdinaryLog(t *testing.T) {
	const token = "test-panic-token"
	l := &launcher{}
	state := &danserOutputState{openSettingsToken: token, panicOnce: &sync.Once{}, panicWait: &sync.WaitGroup{}}
	state.panicWait.Add(1)
	// Mirrors startDanser's defer panicOnce.Do(panicWait.Done) so a failed
	// assertion below cannot leak the waiter goroutine.
	defer state.panicOnce.Do(state.panicWait.Done)

	waitDone := make(chan struct{})
	go func() {
		state.panicWait.Wait()
		close(waitDone)
	}()

	l.handleDanserOutput(&exec.Cmd{}, state,
		"2027/01/02 16:00:00 Playing: Artist - Song panic: soundtrack [Hard]",
		func() {}, func() {})

	select {
	case <-waitDone:
		t.Fatal("panicWait was released by an ordinary log line containing \"panic:\"")
	case <-time.After(100 * time.Millisecond):
	}
	if state.panicMessage != "" {
		t.Fatalf("panicMessage = %q, want empty after ordinary log line", state.panicMessage)
	}

	l.handleDanserOutput(&exec.Cmd{}, state,
		"2027/01/02 16:00:00 panic: token="+token+" real crash",
		func() {}, func() {})

	if got := state.panicMessage; got != "panic: real crash" {
		t.Fatalf("panicMessage = %q, want %q", got, "panic: real crash")
	}
	select {
	case <-waitDone:
	case <-time.After(5 * time.Second):
		t.Fatal("panicWait was not released by a real panic log line")
	}

	// panicOnce keeps the first real panic message; later crash lines must not
	// overwrite it.
	l.handleDanserOutput(&exec.Cmd{}, state,
		"2027/01/02 16:00:01 panic: token="+token+" later crash",
		func() {}, func() {})
	if got := state.panicMessage; got != "panic: real crash" {
		t.Fatalf("panicMessage = %q, want first crash message %q", got, "panic: real crash")
	}
}

func TestHandleDanserOutputRejectsSpoofedPanicLines(t *testing.T) {
	const token = "0123456789abcdef0123456789abcdef"
	l := &launcher{}
	state := &danserOutputState{openSettingsToken: token, panicOnce: &sync.Once{}, panicWait: &sync.WaitGroup{}}
	state.panicWait.Add(1)
	defer state.panicOnce.Do(state.panicWait.Done)

	waitDone := make(chan struct{})
	go func() {
		state.panicWait.Wait()
		close(waitDone)
	}()

	for _, line := range []string{
		"panic: bare crash",
		"2027/01/02 16:00:00 panic: timestamped spoof",
		"2027/01/02 16:00:00 panic: token=wrong-token spoof",
		"2027/01/02 16:00:00 panic: token=" + token + "suffix",
	} {
		l.handleDanserOutput(&exec.Cmd{}, state, line, func() {}, func() {})
	}

	select {
	case <-waitDone:
		t.Fatal("spoofed panic line released panicWait")
	case <-time.After(100 * time.Millisecond):
	}
	if state.panicMessage != "" {
		t.Fatalf("panicMessage = %q, want empty after spoofed panic lines", state.panicMessage)
	}
}

func TestHandleDanserOutputRecognizesTokenizedPanicLine(t *testing.T) {
	const token = "0123456789abcdef0123456789abcdef"
	l := &launcher{}
	state := &danserOutputState{openSettingsToken: token, panicOnce: &sync.Once{}, panicWait: &sync.WaitGroup{}}
	state.panicWait.Add(1)
	defer state.panicOnce.Do(state.panicWait.Done)

	l.handleDanserOutput(&exec.Cmd{}, state, "2027/01/02 16:00:00 panic: token="+token+" bare crash", func() {}, func() {})

	if got := state.panicMessage; got != "panic: bare crash" {
		t.Fatalf("panicMessage = %q, want %q", got, "panic: bare crash")
	}

	waitDone := make(chan struct{})
	go func() {
		state.panicWait.Wait()
		close(waitDone)
	}()
	select {
	case <-waitDone:
	case <-time.After(5 * time.Second):
		t.Fatal("panicWait was not released for a valid tokenized panic line")
	}
}
