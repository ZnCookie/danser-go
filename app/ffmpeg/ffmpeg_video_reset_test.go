package ffmpeg

import (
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

	procMu.Lock()
	videoPBOs = []*PBO{{handle: 1}}
	frameReadQueue = []*PBO{{handle: 1}}
	endSyncVideo = wg
	procMu.Unlock()

	resetVideoState()

	if released != 0 {
		t.Errorf("resetVideoState released %d PBO(s) while the writer was still running, want 0", released)
	}

	procMu.Lock()
	gotPBOs := videoPBOs
	procMu.Unlock()
	if len(gotPBOs) != 0 {
		t.Errorf("resetVideoState kept %d unreleasable PBO(s) referenced, want them dropped", len(gotPBOs))
	}

	wg.Done()
}
