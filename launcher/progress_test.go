package launcher

import (
	"math"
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

	l.recordMu.Lock()
	l.showProgressBar = true
	l.encodeInProgress = true
	l.encodeStart = time.Now().Add(-3 * time.Second)
	l.recordStatus = "50%"
	l.recordProgress = 0.5
	l.recordMu.Unlock()

	// Failure after encodeStart must never leave recordDone true.
	l.finishRecordProgress(false, true)
	snap := l.snapshotRecordProgress()
	if snap.recordDone || snap.showProgressBar || snap.recordStatus != "" || snap.recordDoneDuration != "" || snap.recordProgress != 0 || snap.encodeInProgress {
		t.Fatalf("after failed finish: unexpected snapshot %+v", snap)
	}

	// Success with showProgressBar marks done cleanly.
	l.recordMu.Lock()
	l.showProgressBar = true
	l.encodeInProgress = true
	l.encodeStart = time.Now().Add(-2 * time.Second)
	l.recordMu.Unlock()

	l.finishRecordProgress(true, true)
	snap = l.snapshotRecordProgress()
	if !snap.recordDone || snap.recordProgress != 1 || snap.recordStatus != "Done in %s" || snap.recordDoneDuration == "" || snap.encodeInProgress {
		t.Fatalf("after successful finish: unexpected snapshot %+v", snap)
	}

	// Success without sawEncodeStart yields 0s instead of 292-year duration.
	l.finishRecordProgress(true, false)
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

	// Concurrent snapshot reads and updates must be race-free.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			l.recordMu.Lock()
			l.showProgressBar = true
			l.encodeInProgress = true
			l.encodeStart = time.Now()
			l.recordStatus = "42%"
			l.recordStatusSpeed = "1.50x"
			l.recordStatusETA = "0:05"
			l.recordProgress = 0.42
			l.recordMu.Unlock()
			l.finishRecordProgress(i%2 == 0, true)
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

	if l.isDanserRunning() || l.hasDanserCmd() || l.killDanser() {
		t.Fatalf("zero launcher should not report running/cmd/killed")
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			l.recordMu.Lock()
			l.danserRunning = true
			l.danserCmd = &exec.Cmd{}
			l.showProgressBar = true
			l.recordStatus = "Preparing..."
			l.recordMu.Unlock()
			l.clearDanserState(i%2 == 0)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 400; i++ {
			_ = l.isDanserRunning()
			_ = l.hasDanserCmd()
			_ = l.killDanser()
		}
	}()
	wg.Wait()

	l.clearDanserState(false)
	if l.isDanserRunning() || l.hasDanserCmd() {
		t.Fatalf("after clearDanserState(false), running=%v hasCmd=%v, want false/false", l.isDanserRunning(), l.hasDanserCmd())
	}
}
