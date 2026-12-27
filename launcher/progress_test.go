package launcher

import (
	"math"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"
)

func TestParseRecordProgressLine(t *testing.T) {
	t.Run("valid lines", func(t *testing.T) {
		cases := []struct {
			name         string
			line         string
			wantStatus   string
			wantProgress float32
			wantSpeedTxt string
			wantSpeedVal float64
			wantETA      string
		}{
			{
				name:         "standard log with timestamp",
				line:         "2026/12/24 22:00:00 Progress: 45%, Speed: 2.34x, ETA: 0:15",
				wantStatus:   "45%",
				wantProgress: 0.45,
				wantSpeedTxt: "2.34x",
				wantSpeedVal: 2.34,
				wantETA:      "0:15",
			},
			{
				name:         "multi-hour ETA keeps all colons",
				line:         "Progress: 100%, Speed: 0.75x, ETA: 1:02:03",
				wantStatus:   "100%",
				wantProgress: 1.0,
				wantSpeedTxt: "0.75x",
				wantSpeedVal: 0.75,
				wantETA:      "1:02:03",
			},
			{
				name:         "zero percent",
				line:         "Progress: 0%, Speed: 1.00x, ETA: 0:00",
				wantStatus:   "0%",
				wantProgress: 0.0,
				wantSpeedTxt: "1.00x",
				wantSpeedVal: 1.0,
				wantETA:      "0:00",
			},
			{
				name:         "zero speed",
				line:         "Progress: 10%, Speed: 0.00x, ETA: 1:00",
				wantStatus:   "10%",
				wantProgress: 0.10,
				wantSpeedTxt: "0.00x",
				wantSpeedVal: 0.0,
				wantETA:      "1:00",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				status, progress, speedTxt, speedVal, eta, ok := parseRecordProgressLine(tc.line)
				if !ok {
					t.Fatalf("parseRecordProgressLine(%q) = ok=false, want true", tc.line)
				}
				if status != tc.wantStatus {
					t.Errorf("status = %q, want %q", status, tc.wantStatus)
				}
				if math.Abs(float64(progress-tc.wantProgress)) > 1e-6 {
					t.Errorf("progress = %v, want %v", progress, tc.wantProgress)
				}
				if speedTxt != tc.wantSpeedTxt {
					t.Errorf("speedTxt = %q, want %q", speedTxt, tc.wantSpeedTxt)
				}
				if math.Abs(speedVal-tc.wantSpeedVal) > 1e-9 {
					t.Errorf("speedVal = %v, want %v", speedVal, tc.wantSpeedVal)
				}
				if eta != tc.wantETA {
					t.Errorf("eta = %q, want %q", eta, tc.wantETA)
				}
			})
		}
	})

	t.Run("malformed or unrelated lines do not panic and return false", func(t *testing.T) {
		badLines := []string{
			"",
			"Progress",
			"Progress:",
			"Progress: 50%",
			"Progress: 50%, Speed: 2.00x",
			"Progress: 50%, Speed:, ETA: 0:10",
			"Progress: %, Speed: 2.00x, ETA: 0:10",
			"Progress: 50, Speed: 2.00x, ETA: 0:10",
			"Progress: 50%, Speed: 2.00, ETA: 0:10",
			"Progress: 50%, Speed: x, ETA: 0:10",
			"Progress: 50%, Speed: 2.00x, ETA:",
			"Progress: 50%, Speed: 2.00x, ETA",
			"Progress: abc%, Speed: 2.00x, ETA: 0:10",
			"Progress: 50%, Speed: abcx, ETA: 0:10",
			"Progress: 50%, Other: 2.00x, ETA: 0:10",
			"Progress: 50%, Speed: 2.00x, Other: 0:10",
			"[ffmpeg] Progress report without commas",
			"Downloading Progress: 100%, done, ok",
			"Progress: -1%, Speed: 1.00x, ETA: 0:10",
			"Progress: 101%, Speed: 1.00x, ETA: 0:10",
			"Progress: 50%, Speed: NaNx, ETA: 0:10",
			"Progress: 50%, Speed: +Infx, ETA: 0:10",
			"Progress: 50%, Speed: -Infx, ETA: 0:10",
			"Progress: 50%, Speed: -1.5x, ETA: 0:10",
		}

		for _, line := range badLines {
			if _, _, _, _, _, ok := parseRecordProgressLine(line); ok {
				t.Errorf("parseRecordProgressLine(%q) = ok=true, want false", line)
			}
		}
	})
}

func TestRecordProgressStateTransitionsAndRaceSafety(t *testing.T) {
	l := &launcher{}
	cmd := &exec.Cmd{}
	staleCmd := &exec.Cmd{}

	// Failure via completeDanserState(cmd, false, true) after encodeStart must never leave recordDone true.
	l.recordMu.Lock()
	l.danserCmd = cmd
	l.danserRunning = true
	l.showProgressBar = true
	l.encodeInProgress = true
	l.encodeStart = time.Now().Add(-3 * time.Second)
	l.recordStatus = "50%"
	l.recordProgress = 0.5
	l.recordMu.Unlock()

	cleared, canceled := l.completeDanserState(cmd, false, true)
	if !cleared || canceled {
		t.Fatalf("completeDanserState(cmd, false, true) = (%v, %v), want (true, false)", cleared, canceled)
	}
	snap := l.snapshotRecordProgress()
	if snap.recordDone || snap.showProgressBar || snap.recordStatus != "" || snap.recordDoneDuration != "" || snap.recordProgress != 0 || snap.encodeInProgress {
		t.Fatalf("after failed clear: unexpected snapshot %+v", snap)
	}

	// Success with showProgressBar marks done cleanly and ignores stale cmd.
	l.recordMu.Lock()
	l.danserCmd = cmd
	l.danserRunning = true
	l.showProgressBar = true
	l.encodeInProgress = true
	l.encodeStart = time.Now().Add(-2 * time.Second)
	l.recordStatus = "90%"
	l.recordProgress = 0.9
	l.recordMu.Unlock()

	if cleared, canceled := l.completeDanserState(staleCmd, true, true); cleared || canceled {
		t.Fatalf("stale completeDanserState returned (%v, %v), want (false, false)", cleared, canceled)
	}
	if snap := l.snapshotRecordProgress(); snap.recordDone || snap.recordStatus != "90%" {
		t.Fatalf("stale completeDanserState modified active run: %+v", snap)
	}

	cleared, canceled = l.completeDanserState(cmd, true, true)
	if !cleared || canceled {
		t.Fatalf("completeDanserState(cmd, true, true) = (%v, %v), want (true, false)", cleared, canceled)
	}
	snap = l.snapshotRecordProgress()
	if !snap.recordDone || snap.recordProgress != 1 || snap.recordStatus != "Done in %s" || snap.recordDoneDuration == "" || snap.encodeInProgress {
		t.Fatalf("after successful finish: unexpected snapshot %+v", snap)
	}

	// Success without sawEncodeStart yields 0s instead of 292-year duration.
	l.recordMu.Lock()
	l.danserCmd = cmd
	l.danserRunning = true
	l.showProgressBar = true
	l.encodeStart = time.Time{}
	l.recordMu.Unlock()

	if cleared, canceled := l.completeDanserState(cmd, true, false); !cleared || canceled {
		t.Fatalf("completeDanserState(cmd, true, false) = (%v, %v), want (true, false)", cleared, canceled)
	}
	snap = l.snapshotRecordProgress()
	if snap.recordDoneDuration != "0s" {
		t.Fatalf("without sawEncodeStart: got duration %q, want 0s", snap.recordDoneDuration)
	}

	// Clearing resets recordDone and status completely.
	l.clearRecordProgress()
	snap = l.snapshotRecordProgress()
	if snap.recordDone || snap.showProgressBar || snap.recordStatus != "" || snap.recordDoneDuration != "" {
		t.Fatalf("after clear: unexpected snapshot %+v", snap)
	}

	// Cancel racing with exitOK=true must clear progress rather than reporting Done.
	l.recordMu.Lock()
	l.danserCmd = cmd
	l.danserRunning = true
	l.danserCanceled = true
	l.showProgressBar = true
	l.encodeInProgress = true
	l.encodeStart = time.Now().Add(-time.Second)
	l.recordStatus = "99%"
	l.recordProgress = 0.99
	l.recordMu.Unlock()

	cleared, canceled = l.completeDanserState(cmd, true, true)
	if !cleared || !canceled {
		t.Fatalf("canceled completeDanserState(cmd, true, true) = (%v, %v), want (true, true)", cleared, canceled)
	}
	snap = l.snapshotRecordProgress()
	if snap.recordDone || snap.showProgressBar || snap.recordStatus != "" || snap.recordDoneDuration != "" || snap.recordProgress != 0 || snap.encodeInProgress {
		t.Fatalf("after canceled exitOK=true: unexpected snapshot %+v", snap)
	}

	// Concurrent snapshot reads and updates must be race-free.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			cur := &exec.Cmd{}
			l.recordMu.Lock()
			l.danserCmd = cur
			l.showProgressBar = true
			l.encodeInProgress = true
			l.encodeStart = time.Now()
			l.recordStatus = "42%"
			l.recordStatusSpeed = "1.50x"
			l.recordStatusETA = "0:05"
			l.recordProgress = 0.42
			l.recordMu.Unlock()
			l.completeDanserState(cur, i%2 == 0, true)
			l.clearRecordProgress()
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 400; i++ {
			s := l.snapshotRecordProgress()
			_ = s.statusText()
		}
	}()
	wg.Wait()
}

func TestDanserRunStateHelpersRaceSafety(t *testing.T) {
	l := &launcher{}

	if l.isDanserRunning() || l.hasDanserCmd() || l.killDanser(nil) {
		t.Fatalf("zero launcher should not report running/cmd/killed")
	}

	// tryBeginDanserStart prevents duplicate launches until state is completed.
	if !l.tryBeginDanserStart() {
		t.Fatalf("first tryBeginDanserStart() = false, want true")
	}
	if l.tryBeginDanserStart() {
		t.Fatalf("second tryBeginDanserStart() while running = true, want false")
	}
	if !l.isDanserRunning() {
		t.Fatalf("expected isDanserRunning() = true after tryBeginDanserStart")
	}
	l.completeDanserState(nil, false, false)
	if l.isDanserRunning() {
		t.Fatalf("expected isDanserRunning() = false after completeDanserState(nil, false, false)")
	}

	// Stale cmd cleanup and stale killDanser must leave the active run untouched.
	oldCmd := &exec.Cmd{Process: &os.Process{}}
	newCmd := &exec.Cmd{Process: &os.Process{}}
	l.recordMu.Lock()
	l.danserRunning = true
	l.danserCmd = newCmd
	l.showProgressBar = true
	l.recordStatus = "Preparing..."
	l.recordMu.Unlock()

	if l.killDanser(oldCmd) {
		t.Fatalf("stale killDanser(oldCmd) returned true, want false")
	}
	if l.danserCanceled {
		t.Fatalf("stale killDanser(oldCmd) must not set danserCanceled")
	}
	if cleared, canceled := l.completeDanserState(oldCmd, false, false); cleared || canceled {
		t.Fatalf("stale completeDanserState(oldCmd, false, false) = (%v, %v), want (false, false)", cleared, canceled)
	}
	if !l.isDanserRunning() || l.currentDanserCmd() != newCmd || l.snapshotRecordProgress().recordStatus != "Preparing..." {
		t.Fatalf("stale cleanup corrupted active run state")
	}

	// Canceled flag is returned once and cleared.
	l.recordMu.Lock()
	l.danserCanceled = true
	l.recordMu.Unlock()
	cleared, canceled := l.completeDanserState(newCmd, false, false)
	if !cleared || !canceled {
		t.Fatalf("completeDanserState(newCmd, false, false) with canceled=true returned (%v, %v), want (true, true)", cleared, canceled)
	}
	if l.danserCanceled {
		t.Fatalf("expected danserCanceled to be reset after completeDanserState")
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			cur := &exec.Cmd{}
			l.recordMu.Lock()
			l.danserRunning = true
			l.danserCmd = cur
			l.showProgressBar = true
			l.recordStatus = "Preparing..."
			l.recordMu.Unlock()
			l.completeDanserState(cur, i%2 == 0, i%2 == 0)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 400; i++ {
			_ = l.isDanserRunning()
			cur := l.currentDanserCmd()
			_ = l.hasDanserCmd()
			_ = l.killDanser(cur)
			if l.tryBeginDanserStart() {
				l.completeDanserState(nil, false, false)
			}
		}
	}()
	wg.Wait()

	l.completeDanserState(nil, false, false)
	if l.isDanserRunning() || l.hasDanserCmd() {
		t.Fatalf("after completeDanserState(nil, false, false), running=%v hasCmd=%v, want false/false", l.isDanserRunning(), l.hasDanserCmd())
	}
}

func TestCompleteDanserStateUnscopedPreservesActiveChild(t *testing.T) {
	l := &launcher{}
	cmd := &exec.Cmd{}
	done := make(chan struct{})

	l.recordMu.Lock()
	l.danserRunning = true
	l.danserCmd = cmd
	l.activeChildCmd = cmd
	l.activeChildDone = done
	l.showProgressBar = true
	l.encodeInProgress = true
	l.encodeStart = time.Now().Add(-time.Second)
	l.recordStatus = "50%"
	l.recordProgress = 0.5
	l.recordMu.Unlock()

	cleared, canceled := l.completeDanserState(nil, false, false)
	if cleared || canceled {
		t.Fatalf("unscoped completeDanserState with active child = (%v, %v), want (false, false)", cleared, canceled)
	}
	if !l.isDanserRunning() || l.currentDanserCmd() != cmd {
		t.Fatal("unscoped completion cleared the active run state")
	}
	activeCmd, _, activeDone := l.getActiveChild()
	if activeCmd != cmd || activeDone != done {
		t.Fatalf("unscoped completion cleared active child: cmd=%p done=%v", activeCmd, activeDone)
	}
	snap := l.snapshotRecordProgress()
	if snap.recordStatus != "50%" || snap.recordProgress != 0.5 || !snap.encodeInProgress || snap.recordDone {
		t.Fatalf("unscoped completion modified active progress: %+v", snap)
	}

	cleared, canceled = l.completeDanserState(cmd, true, true)
	if !cleared || canceled {
		t.Fatalf("scoped completeDanserState(cmd, true, true) = (%v, %v), want (true, false)", cleared, canceled)
	}
	activeCmd, _, activeDone = l.getActiveChild()
	if activeCmd != nil || activeDone != nil {
		t.Fatalf("scoped completion left active child: cmd=%p done=%v", activeCmd, activeDone)
	}
	if l.currentDanserCmd() != nil || l.isDanserRunning() {
		t.Fatal("scoped completion left launcher running")
	}
}

func TestPendingWatchLaunchOwnership(t *testing.T) {
	l := &launcher{}

	if !l.tryBeginDanserStart() {
		t.Fatal("first tryBeginDanserStart() = false, want true")
	}
	oldCancel := l.beginPendingWatchLaunch()
	l.cancelPendingWatchLaunch()
	if l.isDanserRunning() {
		t.Fatal("canceling an idle pending launch should reset running state")
	}

	if !l.tryBeginDanserStart() {
		t.Fatal("second tryBeginDanserStart() = false, want true")
	}
	newCancel := l.beginPendingWatchLaunch()
	if l.waitPendingWatchLaunch(oldCancel, 50*time.Millisecond) {
		t.Fatal("stale pending launch claimed a newer pending launch")
	}
	if !l.isDanserRunning() {
		t.Fatal("stale pending launch cleared a newer running state")
	}
	if !l.consumePendingWatchLaunch(newCancel) {
		t.Fatal("stale pending launch consumed the newer cancel channel")
	}
	l.completeDanserState(nil, false, false)

	if !l.tryBeginDanserStart() {
		t.Fatal("third tryBeginDanserStart() = false, want true")
	}
	cancelCh := l.beginPendingWatchLaunch()
	if !l.waitPendingWatchLaunch(cancelCh, time.Millisecond) {
		t.Fatal("uncanceled pending launch was not claimed")
	}
	if !l.isDanserRunning() {
		t.Fatal("claiming a pending launch should keep running state")
	}
	if l.consumePendingWatchLaunch(cancelCh) {
		t.Fatal("waitPendingWatchLaunch did not consume the matching pending launch")
	}
	l.completeDanserState(nil, false, false)
	if l.isDanserRunning() {
		t.Fatal("idle launcher should reset after completing a pending launch")
	}
}
