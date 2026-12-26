package video

import (
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"

	"github.com/wieku/danser-go/framework/util/pixconv"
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

func TestVideoDecoderRepeatedStopWhileReaderAliveReturnsFalse(t *testing.T) {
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

	if ok := dec.DisposeWithTimeout(20 * time.Millisecond); ok {
		t.Fatal("first DisposeWithTimeout returned true while reader still running")
	}
	if ok := dec.StopWithTimeout(20 * time.Millisecond); ok {
		t.Fatal("second StopWithTimeout lost readerDone and reported false-positive success")
	}

	// Concurrent retries must also keep observing the still-running reader.
	results := make(chan bool, 8)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- dec.DisposeWithTimeout(20 * time.Millisecond)
		}()
	}
	wg.Wait()
	close(results)
	for ok := range results {
		if ok {
			t.Fatal("concurrent DisposeWithTimeout returned true before readerDone closed")
		}
	}

	dec.mu.Lock()
	retained := dec.readerDone == readerDone
	dec.mu.Unlock()
	if !retained {
		t.Fatal("readerDone reference was cleared before reader exited")
	}

	close(readerDone)
	if ok := dec.StopWithTimeout(time.Second); !ok {
		t.Fatal("StopWithTimeout returned false after readerDone closed")
	}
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

func TestVideoDecoderRealChildLifecycleAndRestartSerialization(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping real child process test in short mode")
	}
	origPrep := prepareFFmpegCmd
	t.Setenv("DANSER_DECODER_TEST_CHILD", "1")
	prepareFFmpegCmd = func(name string, args ...string) (*exec.Cmd, error) {
		return exec.Command(os.Args[0], "-test.run=^TestVideoDecoderStubFFmpegChild$"), nil
	}
	t.Cleanup(func() { prepareFFmpegCmd = origPrep })

	dec := &VideoDecoder{
		Metadata: &Metadata{Width: 2, Height: 2, FPS: 30, PixFmt: "rgb24"},
		filePath: "fake.mp4",
		format:   pixconv.RGB,
	}

	dec.StartFFmpeg(0)
	dec.mu.Lock()
	firstCmd, firstDone := dec.command, dec.readerDone
	dec.mu.Unlock()
	if firstCmd == nil || firstDone == nil {
		t.Fatal("StartFFmpeg did not start a child command with readerDone")
	}

	// A second StartFFmpeg must not return before the first reader and its
	// process have exited (so old reader defers cannot touch new session state).
	dec.StartFFmpeg(100)
	select {
	case <-firstDone:
	default:
		t.Fatal("second StartFFmpeg returned before first readerDone closed")
	}
	dec.mu.Lock()
	secondCmd, secondDone := dec.command, dec.readerDone
	dec.mu.Unlock()
	if secondCmd == nil || secondDone == nil || secondCmd == firstCmd {
		t.Fatal("second StartFFmpeg did not install a fresh child command")
	}

	if ok := dec.DisposeWithTimeout(2 * time.Second); !ok {
		t.Fatal("DisposeWithTimeout = false after killing real child process")
	}
	select {
	case <-secondDone:
	default:
		t.Fatal("DisposeWithTimeout returned true but second readerDone not closed")
	}
	if !dec.HasFinished() {
		t.Fatal("HasFinished() = false after DisposeWithTimeout")
	}

	dec.StartFFmpeg(0)
	dec.mu.Lock()
	cmdAfterDispose := dec.command
	dec.mu.Unlock()
	if cmdAfterDispose != nil {
		t.Fatal("StartFFmpeg respawned a process after Dispose")
	}
}

func TestVideoDecoderStubFFmpegChild(t *testing.T) {
	if os.Getenv("DANSER_DECODER_TEST_CHILD") != "1" {
		return
	}
	// Block without writing stdout until killed; parent closing/killing pipe
	// unblocks the reader's io.ReadFull and cmd.Wait reaps this child.
	time.Sleep(30 * time.Second)
	os.Exit(0)
}

func TestVideoDecoderConcurrentStartFFmpegSerialized(t *testing.T) {
	t.Setenv("DANSER_DECODER_TEST_CHILD", "1")
	origPrep := prepareFFmpegCmd
	var mu sync.Mutex
	var spawned []*exec.Cmd
	prepareFFmpegCmd = func(name string, args ...string) (*exec.Cmd, error) {
		cmd := exec.Command(os.Args[0], "-test.run=^TestVideoDecoderStubFFmpegChild$")
		mu.Lock()
		spawned = append(spawned, cmd)
		mu.Unlock()
		return cmd, nil
	}
	t.Cleanup(func() { prepareFFmpegCmd = origPrep })

	dec := &VideoDecoder{
		Metadata: &Metadata{Width: 2, Height: 2, FPS: 30, PixFmt: "rgb24"},
		filePath: "fake.mp4",
		format:   pixconv.RGB,
	}

	const n = 6
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			dec.StartFFmpeg(int64(i * 50))
		}(i)
	}
	wg.Wait()

	if ok := dec.DisposeWithTimeout(5 * time.Second); !ok {
		t.Fatal("DisposeWithTimeout after concurrent StartFFmpeg returned false")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(spawned) != n {
		t.Fatalf("spawned %d processes, want %d", len(spawned), n)
	}
	for i, cmd := range spawned {
		if cmd.ProcessState == nil {
			t.Fatalf("child process %d was not reaped (startMu failed to serialize stop-wait-spawn)", i)
		}
	}
}
