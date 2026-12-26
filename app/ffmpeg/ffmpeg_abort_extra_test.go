package ffmpeg

import (
	"errors"
	"io"
	"os"
	"testing"
)

type failWriter struct{ err error }

func (w failWriter) Write(p []byte) (int, error) { return 0, w.err }

func TestStopFFmpegSkipsCombineWhenAborted(t *testing.T) {
	origCombine := combineFFmpegOutput
	procMu.Lock()
	savedAborted, savedEpoch := ffmpegAborted, ffmpegAbortEpoch
	savedVQ, savedAQ := videoWriteQueue, audioWriteQueue
	savedVWG, savedAWG := endSyncVideo, endSyncAudio
	videoWriteQueue, audioWriteQueue = nil, nil
	endSyncVideo, endSyncAudio = nil, nil
	procMu.Unlock()
	t.Cleanup(func() {
		combineFFmpegOutput = origCombine
		procMu.Lock()
		ffmpegAborted, ffmpegAbortEpoch = savedAborted, savedEpoch
		videoWriteQueue, audioWriteQueue = savedVQ, savedAQ
		endSyncVideo, endSyncAudio = savedVWG, savedAWG
		procMu.Unlock()
	})

	calls := 0
	combineFFmpegOutput = func() { calls++ }

	// Aborted recording: combine must not run.
	AbortFFmpeg()
	StopFFmpeg()
	if calls != 0 {
		t.Fatalf("StopFFmpeg ran combine after AbortFFmpeg (calls=%d), want 0", calls)
	}

	// Non-aborted recording with mocked combine runs combine once.
	resetFFmpegAbortState()
	StopFFmpeg()
	if calls != 1 {
		t.Fatalf("non-aborted StopFFmpeg combine calls = %d, want 1", calls)
	}
}

func TestRunVideoAndAudioWriterAbortExit(t *testing.T) {
	procMu.Lock()
	savedAborted := ffmpegAborted
	procMu.Unlock()
	t.Cleanup(func() {
		procMu.Lock()
		ffmpegAborted = savedAborted
		procMu.Unlock()
	})

	// Aborted write error: must return quietly without calling panicFn.
	procMu.Lock()
	ffmpegAborted = true
	procMu.Unlock()
	vq := make(chan *PBO, 3)
	vq <- &PBO{data: []byte("a")}
	vq <- &PBO{data: []byte("b")}
	panicCalls := 0
	runVideoWriter(failWriter{err: errors.New("broken pipe")}, vq, make(chan *PBO, 4), func(string) { panicCalls++ })
	if panicCalls != 0 {
		t.Fatalf("aborted runVideoWriter called panicFn %d times, want 0", panicCalls)
	}

	aq := make(chan []byte, 3)
	aq <- []byte("a")
	aq <- []byte("b")
	runAudioWriter(failWriter{err: errors.New("broken pipe")}, aq, make(chan []byte, 4), func(string) { panicCalls++ })
	if panicCalls != 0 {
		t.Fatalf("aborted runAudioWriter called panicFn %d times, want 0", panicCalls)
	}

	// Non-aborted write error reports via panicFn exactly once.
	procMu.Lock()
	ffmpegAborted = false
	procMu.Unlock()
	vq2 := make(chan *PBO, 2)
	vq2 <- &PBO{data: []byte("x")}
	vq2 <- &PBO{data: []byte("y")}
	vMessages := 0
	runVideoWriter(failWriter{err: errors.New("io error")}, vq2, make(chan *PBO, 4), func(string) { vMessages++ })
	if vMessages != 1 {
		t.Fatalf("non-aborted runVideoWriter panicFn calls = %d, want 1", vMessages)
	}

	aq2 := make(chan []byte, 2)
	aq2 <- []byte("x")
	runAudioWriter(failWriter{err: errors.New("io error")}, aq2, make(chan []byte, 4), func(string) { panicCalls++ })
	if panicCalls != 1 {
		t.Fatalf("non-aborted runAudioWriter panicFn total = %d, want 1", panicCalls)
	}

	// Normal drain recycles all items and stops on closed channel.
	vNormal := make(chan *PBO, 3)
	poolV := make(chan *PBO, 3)
	for range 3 {
		vNormal <- &PBO{data: make([]byte, 4)}
	}
	close(vNormal)
	runVideoWriter(io.Discard, vNormal, poolV, func(string) { t.Error("unexpected video panicFn") })
	if len(poolV) != 3 {
		t.Fatalf("video writer recycled %d buffers, want 3", len(poolV))
	}

	// Real pipe closed underneath writer simulating external abort close:
	// verify write loop terminates rather than blocking.
	r, w, err := openTestPipe()
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Close()
	_ = w.Close()
	pv := make(chan *PBO, 1)
	pv <- &PBO{data: make([]byte, 8)}
	close(pv)
	// os.ErrClosed is non-abort or aborted path: with aborted=true it must exit quietly.
	procMu.Lock()
	ffmpegAborted = true
	procMu.Unlock()
	wErrCalls := 0
	runVideoWriter(w, pv, make(chan *PBO, 1), func(string) { wErrCalls++ })
	if wErrCalls != 0 {
		t.Fatalf("closed real pipe under abort triggered panicFn %d times", wErrCalls)
	}
}

func openTestPipe() (io.ReadCloser, io.WriteCloser, error) {
	return os.Pipe()
}
