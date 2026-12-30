package ffmpeg

import (
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestVideoWriterErrorUnblocksScannerAndReportsError(t *testing.T) {
	saveFFmpegStopState(t)
	ffmpegWriteTimeout = 0 // Isolate the error path from the stall watchdog.
	ffmpegVideoErrorWaitTimeout = time.Second

	rFile, oFile, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}

	wg := &sync.WaitGroup{}
	wg.Add(1)
	abort := newAbortSignal()
	setVideoError("h264_nvenc: out of memory")

	procMu.Lock()
	videoCaptureRead, videoCaptureWrite = rFile, oFile
	videoCaptureScannerStarted = true
	videoErrorWait = wg
	videoAbort = abort
	procMu.Unlock()

	// Keep oFile open like startVideo does: without closing capture pipes on
	// write error, this scanner cannot observe EOF on rFile.
	scannerDone := make(chan struct{})
	go func() {
		defer close(scannerDone)
		defer wg.Done()
		defer finishVideoCaptureScanner(rFile, oFile)
		sc := newVideoLogScanner(rFile)
		for sc.Scan() {
		}
	}()

	queue := make(chan *PBO, 1)
	queue <- &PBO{data: []byte("frame")}

	type writerResult struct {
		messages []string
	}
	resultCh := make(chan writerResult, 1)
	go func() {
		var res writerResult
		runVideoWriter(failWriter{err: errors.New("broken pipe")}, queue, make(chan *PBO, 1), abort, func(msg string) {
			res.messages = append(res.messages, msg)
		})
		resultCh <- res
	}()

	select {
	case res := <-resultCh:
		if len(res.messages) != 1 {
			t.Fatalf("panicFn calls = %d (%v), want 1", len(res.messages), res.messages)
		}
		if !strings.Contains(res.messages[0], "h264_nvenc: out of memory") {
			t.Errorf("panic message = %q, want captured encoder error", res.messages[0])
		}
	case <-time.After(5 * time.Second):
		t.Fatal("runVideoWriter blocked on a pipe write error instead of closing capture pipes and returning")
	}

	select {
	case <-scannerDone:
	case <-time.After(3 * time.Second):
		t.Fatal("log scanner did not exit after video writer pipe error")
	}

	if !abort.isAborted() || !isFFmpegAborted() {
		t.Error("non-abort video pipe error did not abort producers and recording state")
	}
}

func TestVideoWriterErrorBoundedWaitAndVideoErrorSync(t *testing.T) {
	saveFFmpegStopState(t)
	ffmpegWriteTimeout = 0
	ffmpegVideoErrorWaitTimeout = 50 * time.Millisecond

	// Simulate a scanner that never reaches EOF on its own. Done is called in
	// cleanup after the writer has returned so no goroutine is left behind.
	wg := &sync.WaitGroup{}
	wg.Add(1)
	t.Cleanup(wg.Done)

	procMu.Lock()
	videoErrorWait = wg
	procMu.Unlock()

	stopWriter := make(chan struct{})
	updaterDone := make(chan struct{})
	go func() {
		defer close(updaterDone)
		for i := 0; ; i++ {
			select {
			case <-stopWriter:
				return
			default:
			}
			if i%2 == 0 {
				setVideoError("encoder-err-A")
			} else {
				setVideoError("encoder-err-B")
			}
		}
	}()

	queue := make(chan *PBO, 1)
	queue <- &PBO{data: []byte("frame")}
	abort := newAbortSignal()

	messages := 0
	var gotMsg string
	runVideoWriter(failWriter{err: errors.New("broken pipe")}, queue, make(chan *PBO, 1), abort, func(msg string) {
		messages++
		gotMsg = msg
	})
	close(stopWriter)
	<-updaterDone

	if messages != 1 {
		t.Fatalf("panicFn calls = %d, want 1", messages)
	}
	if !strings.Contains(gotMsg, "encoder-err-A") && !strings.Contains(gotMsg, "encoder-err-B") {
		t.Errorf("panic message = %q, want synchronized videoError value", gotMsg)
	}
}

func TestVideoLogScannerAcceptsLongLines(t *testing.T) {
	line := strings.Repeat("x", 256*1024)
	sc := newVideoLogScanner(strings.NewReader(line + "\nshort\n"))

	if !sc.Scan() || sc.Text() != line {
		t.Fatalf("scanner failed on 256 KiB line (err=%v)", sc.Err())
	}
	if !sc.Scan() || sc.Text() != "short" {
		t.Fatalf("scanner failed on line after long line (err=%v)", sc.Err())
	}
	if sc.Scan() || sc.Err() != nil {
		t.Errorf("scanner unexpected trailing scan state (scan=%v err=%v)", sc.Scan(), sc.Err())
	}
}

func TestStopProcessesNonZeroExitMarksAbortedAndSkipsMux(t *testing.T) {
	t.Run("video", func(t *testing.T) {
		saveFFmpegStopState(t)
		ffmpegStopProcessTimeout = 5 * time.Second

		cmd := failingHelperCommand(t)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}

		procMu.Lock()
		videoWriteQueue = make(chan *PBO, 1)
		endSyncVideo = &sync.WaitGroup{}
		videoAbort = newAbortSignal()
		videoPipe = &fakeWriteCloser{}
		cmdVideo = cmd
		procMu.Unlock()

		calls := 0
		origCombine := combineFFmpegOutput
		combineFFmpegOutput = func() { calls++ }
		t.Cleanup(func() { combineFFmpegOutput = origCombine })

		StopFFmpeg()

		if calls != 0 {
			t.Errorf("StopFFmpeg ran combine %d times after video ffmpeg non-zero exit, want 0", calls)
		}
		if reason := currentFFmpegAbortReason(); !strings.Contains(reason, "video ffmpeg process exited with error") {
			t.Errorf("abort reason = %q, want video exit error reason", reason)
		}
	})

	t.Run("audio", func(t *testing.T) {
		saveFFmpegStopState(t)
		ffmpegStopProcessTimeout = 5 * time.Second

		cmd := failingHelperCommand(t)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}

		procMu.Lock()
		audioWriteQueue = make(chan []byte, 1)
		endSyncAudio = &sync.WaitGroup{}
		audioAbort = newAbortSignal()
		audioPipe = &fakeWriteCloser{}
		cmdAudio = cmd
		procMu.Unlock()

		calls := 0
		origCombine := combineFFmpegOutput
		combineFFmpegOutput = func() { calls++ }
		t.Cleanup(func() { combineFFmpegOutput = origCombine })

		StopFFmpeg()

		if calls != 0 {
			t.Errorf("StopFFmpeg ran combine %d times after audio ffmpeg non-zero exit, want 0", calls)
		}
		if reason := currentFFmpegAbortReason(); !strings.Contains(reason, "audio ffmpeg process exited with error") {
			t.Errorf("abort reason = %q, want audio exit error reason", reason)
		}
	})

	t.Run("prior abort reason is preserved", func(t *testing.T) {
		saveFFmpegStopState(t)
		ffmpegStopProcessTimeout = 5 * time.Second

		cmd := failingHelperCommand(t)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}

		procMu.Lock()
		audioWriteQueue = make(chan []byte, 1)
		endSyncAudio = &sync.WaitGroup{}
		audioAbort = newAbortSignal()
		audioPipe = &fakeWriteCloser{}
		cmdAudio = cmd
		ffmpegAborted = true
		ffmpegAbortReason = "user cancelled recording"
		procMu.Unlock()

		stopAudio()

		if reason := currentFFmpegAbortReason(); reason != "user cancelled recording" {
			t.Errorf("abort reason = %q, want prior abort reason preserved", reason)
		}
	})
}

func TestStopFFmpegPropagatesCombinePanic(t *testing.T) {
	saveFFmpegStopState(t)

	origCombine := combineFFmpegOutput
	combineFFmpegOutput = func() { panic("mux failed") }
	t.Cleanup(func() { combineFFmpegOutput = origCombine })

	if msg := requireCombinePanic(t, StopFFmpeg); msg != "mux failed" {
		t.Errorf("StopFFmpeg panic = %q, want %q", msg, "mux failed")
	}
}

func TestConcurrentStopAudioClosesQueueOnce(t *testing.T) {
	saveFFmpegStopState(t)

	for iter := 0; iter < 20; iter++ {
		q := make(chan []byte, 1)
		pipe := &fakeWriteCloser{}

		procMu.Lock()
		audioWriteQueue = q
		endSyncAudio = &sync.WaitGroup{}
		audioAbort = newAbortSignal()
		audioPipe = pipe
		cmdAudio = nil
		procMu.Unlock()

		const callers = 8
		start := make(chan struct{})
		done := make(chan struct{}, callers)
		for range callers {
			go func() {
				<-start
				stopAudio()
				done <- struct{}{}
			}()
		}
		close(start)
		for range callers {
			<-done
		}

		if got := pipe.closes.Load(); got != 1 {
			t.Fatalf("iteration %d: audio pipe close count = %d, want 1", iter, got)
		}
	}

	// After stopAudio detached the queue, PushAudio must return immediately.
	PushAudio()
}
