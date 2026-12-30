package ffmpeg

import (
	"os"
	"sync"
	"testing"
	"time"
)

func TestAbortFFmpegClearsFrameReadQueue(t *testing.T) {
	saveFFmpegStopState(t)

	procMu.Lock()
	frameReadQueue = []*PBO{{handle: 1, sync: 2}, {handle: 3, sync: 4}}
	procMu.Unlock()

	AbortFFmpeg()

	procMu.Lock()
	got := len(frameReadQueue)
	procMu.Unlock()
	if got != 0 {
		t.Errorf("AbortFFmpeg left %d queued PBO(s), want 0", got)
	}
}

func TestResetVideoStateClearsPreviousVideoError(t *testing.T) {
	saveFFmpegStopState(t)

	setVideoError("previous recording warning")
	resetVideoState()
	if got := getVideoError(); got != "" {
		t.Fatalf("getVideoError() after resetVideoState() = %q, want empty", got)
	}

	setVideoError("new recording error")
	if got := getVideoError(); got != "new recording error" {
		t.Fatalf("getVideoError() = %q, want new recording error", got)
	}
}

func TestResetVideoStateReleasesPreviousPBOs(t *testing.T) {
	saveFFmpegStopState(t)

	var (
		releasedMu sync.Mutex
		released   []*PBO
	)
	releaseVideoPBO = func(pbo *PBO) {
		releasedMu.Lock()
		released = append(released, pbo)
		releasedMu.Unlock()
	}

	first := &PBO{handle: 1}
	second := &PBO{handle: 2}
	pool := make(chan *PBO, 1)
	pool <- second

	procMu.Lock()
	videoPBOs = []*PBO{first, second}
	frameReadQueue = []*PBO{first}
	freePBOPool = pool
	videoWriteQueue = make(chan *PBO, 1)
	endSyncVideo = &sync.WaitGroup{}
	procMu.Unlock()

	resetVideoState()

	procMu.Lock()
	gotPBOs := videoPBOs
	gotFrameQueue := frameReadQueue
	gotFreePool := freePBOPool
	gotWriteQueue := videoWriteQueue
	gotEndSync := endSyncVideo
	procMu.Unlock()

	if len(gotPBOs) != 0 {
		t.Errorf("resetVideoState left %d tracked PBO(s), want 0", len(gotPBOs))
	}
	if len(gotFrameQueue) != 0 {
		t.Errorf("resetVideoState left %d queued PBO(s), want 0", len(gotFrameQueue))
	}
	if gotFreePool != nil {
		t.Error("resetVideoState did not clear the free PBO pool")
	}
	if gotWriteQueue != nil {
		t.Error("resetVideoState did not clear the video write queue")
	}
	if gotEndSync != nil {
		t.Error("resetVideoState did not clear the video wait group")
	}

	releasedMu.Lock()
	defer releasedMu.Unlock()
	if len(released) != 2 {
		t.Fatalf("resetVideoState released %d PBO(s), want 2", len(released))
	}
	seen := make(map[*PBO]bool, len(released))
	for _, pbo := range released {
		seen[pbo] = true
	}
	if !seen[first] || !seen[second] {
		t.Error("resetVideoState did not release both previous PBOs")
	}
}

func TestResetVideoStateSkipsReleaseWhenWriterStillRunning(t *testing.T) {
	saveFFmpegStopState(t)
	ffmpegStopWriterTimeout = 20 * time.Millisecond

	released := 0
	releaseVideoPBO = func(*PBO) {
		released++
	}

	wg := &sync.WaitGroup{}
	wg.Add(1)

	rFile, oFile, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	t.Cleanup(func() {
		_ = rFile.Close()
		_ = oFile.Close()
	})

	procMu.Lock()
	videoPBOs = []*PBO{{handle: 1}}
	frameReadQueue = []*PBO{{handle: 1}}
	endSyncVideo = wg
	videoCaptureRead = rFile
	videoCaptureWrite = oFile
	procMu.Unlock()

	resetVideoState()

	if released != 0 {
		t.Errorf("resetVideoState released %d PBO(s) while the writer was still running, want 0", released)
	}

	procMu.Lock()
	gotPBOs := videoPBOs
	gotCapR, gotCapW := videoCaptureRead, videoCaptureWrite
	procMu.Unlock()
	if len(gotPBOs) != 0 {
		t.Errorf("resetVideoState kept %d unreleasable PBO(s) referenced, want them dropped", len(gotPBOs))
	}
	if gotCapR != nil || gotCapW != nil {
		t.Errorf("resetVideoState left capture files attached: read=%v write=%v", gotCapR, gotCapW)
	}
	if _, err := oFile.Write([]byte("x")); err == nil {
		t.Error("resetVideoState did not close videoCaptureWrite")
	}

	wg.Done()
}

func TestResetVideoStateIgnoresLateErrorFromPreviousScanner(t *testing.T) {
	saveFFmpegStopState(t)
	ffmpegVideoErrorWaitTimeout = 20 * time.Millisecond

	oldGen := nextVideoErrorGen()
	oldWG := &sync.WaitGroup{}
	oldWG.Add(1)
	procMu.Lock()
	videoErrorWait = oldWG
	procMu.Unlock()

	resetVideoState()

	// Simulate the previous recording's scanner writing after the reset.
	setVideoErrorIfGen(oldGen, "old encoder: late failure")
	if got := getVideoError(); got != "" {
		t.Fatalf("getVideoError() after late previous-generation write = %q, want empty", got)
	}
	procMu.Lock()
	detached := videoErrorWait
	procMu.Unlock()
	if detached != nil {
		t.Fatal("resetVideoState did not detach the previous scanner wait group")
	}

	oldWG.Done()

	newGen := nextVideoErrorGen()
	setVideoErrorIfGen(newGen, "new encoder: failure")
	if got := getVideoError(); got != "new encoder: failure" {
		t.Fatalf("getVideoError() = %q, want new encoder failure", got)
	}
	// Second write in the same generation is ignored.
	setVideoErrorIfGen(newGen, "new encoder: second failure")
	if got := getVideoError(); got != "new encoder: failure" {
		t.Fatalf("getVideoError() after second write = %q, want first error kept", got)
	}
}

func TestResetVideoStateWaitsForPreviousScanner(t *testing.T) {
	saveFFmpegStopState(t)
	ffmpegVideoErrorWaitTimeout = time.Second

	scannerWG := &sync.WaitGroup{}
	scannerWG.Add(1)
	procMu.Lock()
	videoErrorWait = scannerWG
	procMu.Unlock()

	go func() {
		time.Sleep(30 * time.Millisecond)
		scannerWG.Done()
	}()

	start := time.Now()
	resetVideoState()
	if elapsed := time.Since(start); elapsed < 20*time.Millisecond {
		t.Errorf("resetVideoState returned after %s, want it to wait for the previous scanner", elapsed)
	}
}

func TestResetVideoStateScannerWaitTimeoutDoesNotBlock(t *testing.T) {
	saveFFmpegStopState(t)
	ffmpegVideoErrorWaitTimeout = 20 * time.Millisecond

	stuckWG := &sync.WaitGroup{}
	stuckWG.Add(1)
	t.Cleanup(stuckWG.Done)
	procMu.Lock()
	videoErrorWait = stuckWG
	procMu.Unlock()

	start := time.Now()
	resetVideoState()
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("resetVideoState blocked for %s with a stuck scanner, want bounded wait", elapsed)
	}
	if got := getVideoError(); got != "" {
		t.Fatalf("getVideoError() = %q, want empty after reset", got)
	}
}
