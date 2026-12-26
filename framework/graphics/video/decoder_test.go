package video

import (
	"testing"
	"time"
)

func TestVideoDecoderDisposeUnblocksGetFrameAndPreventsRestart(t *testing.T) {
	dec := &VideoDecoder{
		Metadata:      &Metadata{Width: 2, Height: 2, FPS: 30},
		decodingQueue: make(chan Frame, BufferSize),
		readyQueue:    make(chan Frame, BufferSize),
		stopCh:        make(chan struct{}),
		eofCh:         make(chan struct{}),
		running:       true,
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

func TestVideoDecoderEOFAndDisposeTimeout(t *testing.T) {
	t.Run("EOF returns nil without corrupt frame", func(t *testing.T) {
		eofCh := make(chan struct{})
		dec := &VideoDecoder{
			Metadata:      &Metadata{Width: 2, Height: 2, FPS: 30},
			decodingQueue: make(chan Frame, BufferSize),
			readyQueue:    make(chan Frame, BufferSize),
			stopCh:        make(chan struct{}),
			eofCh:         eofCh,
			running:       true,
		}
		gotCh := make(chan Frame, 1)
		go func() {
			gotCh <- dec.GetFrame()
		}()

		close(eofCh)
		select {
		case frame := <-gotCh:
			if frame != nil {
				t.Fatalf("GetFrame() on EOF = %v, want nil", frame)
			}
		case <-time.After(time.Second):
			t.Fatal("GetFrame() remained blocked after EOF")
		}
	})

	t.Run("DisposeWithTimeout respects deadline when reader hangs", func(t *testing.T) {
		readerDone := make(chan struct{})
		dec := &VideoDecoder{
			Metadata:      &Metadata{Width: 2, Height: 2, FPS: 30},
			decodingQueue: make(chan Frame, BufferSize),
			readyQueue:    make(chan Frame, BufferSize),
			stopCh:        make(chan struct{}),
			eofCh:         make(chan struct{}),
			readerDone:    readerDone,
			running:       true,
		}
		start := time.Now()
		if ok := dec.DisposeWithTimeout(30 * time.Millisecond); ok {
			t.Fatal("DisposeWithTimeout() = true while readerDone is blocked, want false")
		}
		if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
			t.Fatalf("DisposeWithTimeout took %v, want bounded near 30ms", elapsed)
		}
		close(readerDone)
		if ok := dec.StopWithTimeout(50 * time.Millisecond); !ok {
			t.Fatal("StopWithTimeout() = false after readerDone closed, want true")
		}
	})
}

func TestVideoDecoderStopAndDisposeWithTimeoutResults(t *testing.T) {
	if !waitReaderDone(nil, 10*time.Millisecond) {
		t.Error("waitReaderDone(nil, ...) = false, want true")
	}

	done := make(chan struct{})
	go func() {
		time.Sleep(10 * time.Millisecond)
		close(done)
	}()
	if !waitReaderDone(done, time.Second) {
		t.Error("waitReaderDone on completed channel = false, want true")
	}

	dec := &VideoDecoder{Metadata: &Metadata{Width: 2, Height: 2, FPS: 30}}
	if !dec.StopWithTimeout(10 * time.Millisecond) {
		t.Error("StopWithTimeout without readerDone = false, want true")
	}
	if !dec.DisposeWithTimeout(10 * time.Millisecond) {
		t.Error("DisposeWithTimeout without readerDone = false, want true")
	}
	var nilVideo *Video
	if !nilVideo.DisposeWithTimeout(10 * time.Millisecond) {
		t.Error("nil Video DisposeWithTimeout = false, want true")
	}
	if !(&Video{}).DisposeWithTimeout(10 * time.Millisecond) {
		t.Error("Video without decoder DisposeWithTimeout = false, want true")
	}
}
