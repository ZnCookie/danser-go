package video

import (
	"sync"
	"testing"
	"time"
)

func TestVideoDecoderDisposeUnblocksGetFrameAndPreventsRestart(t *testing.T) {
	dec := &VideoDecoder{
		Metadata:      &Metadata{Width: 2, Height: 2, FPS: 30},
		decodingQueue: make(chan Frame, BufferSize),
		readyQueue:    make(chan Frame, BufferSize),
		stopCh:        make(chan struct{}),
		running:       true,
		wg:            &sync.WaitGroup{},
	}

	gotCh := make(chan Frame, 1)
	go func() {
		gotCh <- dec.GetFrame()
	}()

	time.Sleep(10 * time.Millisecond)
	dec.Dispose()

	select {
	case frame := <-gotCh:
		if frame != nil {
			t.Fatalf("GetFrame() = %v, want nil after Dispose", frame)
		}
	case <-time.After(time.Second):
		t.Fatal("GetFrame() remained blocked after Dispose")
	}

	if !dec.HasFinished() {
		t.Error("HasFinished() = false after Dispose, want true")
	}

	// Idempotent Stop/Dispose, nil Free, and StartFFmpeg after Dispose must be no-ops.
	dec.Stop()
	dec.Dispose()
	dec.Free(nil)
	dec.Free(make(Frame, 1))
	dec.StartFFmpeg(0)
	if !dec.HasFinished() {
		t.Error("StartFFmpeg after Dispose reset HasFinished()")
	}
}
