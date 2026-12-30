package ffmpeg

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wieku/danser-go/framework/files"
)

func TestVideoWriterWriteTimeoutAbortsRecording(t *testing.T) {
	saveFFmpegStopState(t)
	ffmpegWriteTimeout = 50 * time.Millisecond

	writer := newBlockingWriteCloser()
	abort := newAbortSignal()
	queue := make(chan *PBO, 1)
	queue <- &PBO{data: []byte("frame")}
	pool := make(chan *PBO)
	wg := &sync.WaitGroup{}
	wg.Add(1)

	procMu.Lock()
	videoWriteQueue = queue
	endSyncVideo = wg
	videoAbort = abort
	videoPipe = writer
	procMu.Unlock()

	var panicCalls atomic.Int32
	go func() {
		defer wg.Done()
		runVideoWriter(writer, queue, pool, abort, func(string) {
			panicCalls.Add(1)
		})
	}()

	select {
	case <-writer.started:
	case <-time.After(10 * time.Second):
		_ = writer.Close()
		t.Fatal("video writer did not start writing")
	}

	producer := make(chan bool, 1)
	go func() {
		_, ok := waitVideoPBO(pool, abort)
		producer <- ok
	}()

	select {
	case ok := <-producer:
		if ok {
			t.Error("waitVideoPBO reported a free PBO after the write timeout")
		}
	case <-time.After(5 * time.Second):
		_ = writer.Close()
		t.Fatal("producer stayed blocked after the video write timeout")
	}

	if !waitGroupWithTimeout(wg, 5*time.Second) {
		_ = writer.Close()
		t.Fatal("video writer did not exit after the write timeout")
	}

	if got := panicCalls.Load(); got != 1 {
		t.Errorf("write timeout called panicFn %d times, want 1", got)
	}
	if got := writer.closes.Load(); got != 1 {
		t.Errorf("video pipe close count = %d, want 1", got)
	}
	if !abort.isAborted() {
		t.Error("write timeout did not abort the producer signal")
	}
	if !isFFmpegAborted() {
		t.Error("write timeout did not mark ffmpeg aborted")
	}
	if reason := currentFFmpegAbortReason(); !strings.Contains(reason, "video pipe write stalled") {
		t.Errorf("video write timeout reason = %q, want it to mention the stalled video pipe", reason)
	}
}

func TestAudioWriterWriteTimeoutAbortsRecording(t *testing.T) {
	saveFFmpegStopState(t)
	ffmpegWriteTimeout = 50 * time.Millisecond

	writer := newBlockingWriteCloser()
	abort := newAbortSignal()
	queue := make(chan []byte, 1)
	queue <- []byte("audio")
	pool := make(chan []byte)
	wg := &sync.WaitGroup{}
	wg.Add(1)

	procMu.Lock()
	audioWriteQueue = queue
	endSyncAudio = wg
	audioAbort = abort
	audioPipe = writer
	procMu.Unlock()

	var panicCalls atomic.Int32
	var panicMsg atomic.Value
	go func() {
		defer wg.Done()
		runAudioWriter(writer, queue, pool, abort, func(msg string) {
			panicCalls.Add(1)
			panicMsg.Store(msg)
		})
	}()

	select {
	case <-writer.started:
	case <-time.After(10 * time.Second):
		_ = writer.Close()
		t.Fatal("audio writer did not start writing")
	}

	producer := make(chan bool, 1)
	go func() {
		_, ok := waitAudioBuffer(pool, abort)
		producer <- ok
	}()

	select {
	case ok := <-producer:
		if ok {
			t.Error("waitAudioBuffer reported free audio data after the write timeout")
		}
	case <-time.After(5 * time.Second):
		_ = writer.Close()
		t.Fatal("producer stayed blocked after the audio write timeout")
	}

	if !waitGroupWithTimeout(wg, 5*time.Second) {
		_ = writer.Close()
		t.Fatal("audio writer did not exit after the write timeout")
	}

	if got := panicCalls.Load(); got != 1 {
		t.Errorf("write timeout called panicFn %d times, want 1", got)
	}
	if msg, _ := panicMsg.Load().(string); !strings.Contains(msg, "audio pipe write timed out") {
		t.Errorf("audio write timeout panicFn message = %q, want it to mention the audio pipe write timeout", msg)
	}
	if got := writer.closes.Load(); got != 1 {
		t.Errorf("audio pipe close count = %d, want 1", got)
	}
	if !abort.isAborted() {
		t.Error("write timeout did not abort the producer signal")
	}
	if !isFFmpegAborted() {
		t.Error("write timeout did not mark ffmpeg aborted")
	}
	if reason := currentFFmpegAbortReason(); !strings.Contains(reason, "audio pipe write stalled") {
		t.Errorf("audio write timeout reason = %q, want it to mention the stalled audio pipe", reason)
	}
}

func TestAudioWriterExternalAbortDoesNotPanic(t *testing.T) {
	saveFFmpegStopState(t)
	ffmpegWriteTimeout = 5 * time.Second

	writer := newBlockingWriteCloser()
	abort := newAbortSignal()
	queue := make(chan []byte, 1)
	queue <- []byte("audio")
	pool := make(chan []byte)
	wg := &sync.WaitGroup{}
	wg.Add(1)

	procMu.Lock()
	audioWriteQueue = queue
	endSyncAudio = wg
	audioAbort = abort
	audioPipe = writer
	procMu.Unlock()

	var panicCalls atomic.Int32
	go func() {
		defer wg.Done()
		runAudioWriter(writer, queue, pool, abort, func(string) {
			panicCalls.Add(1)
		})
	}()

	select {
	case <-writer.started:
	case <-time.After(10 * time.Second):
		_ = writer.Close()
		t.Fatal("audio writer did not start writing")
	}

	// An external abort (window close or closeHandler) closes the pipe without
	// setting this writer's timeout flag, so the write error must return quietly.
	AbortFFmpeg()

	if !waitGroupWithTimeout(wg, 5*time.Second) {
		_ = writer.Close()
		t.Fatal("audio writer did not exit after AbortFFmpeg")
	}

	if got := panicCalls.Load(); got != 0 {
		t.Errorf("external abort called audio panicFn %d times, want 0", got)
	}
	if !abort.isAborted() {
		t.Error("external abort did not abort the audio producer signal")
	}
	if !IsAborted() {
		t.Error("external abort did not mark FFmpeg aborted")
	}
	if reason := AbortReason(); reason != "" {
		t.Errorf("external abort without reason recorded %q, want empty", reason)
	}
}

func TestExportedAbortState(t *testing.T) {
	saveFFmpegStopState(t)

	if IsAborted() {
		t.Fatal("IsAborted() = true before abort, want false")
	}
	if reason := AbortReason(); reason != "" {
		t.Fatalf("AbortReason() = %q before abort, want empty", reason)
	}

	abortFFmpeg("encoder crashed")

	if !IsAborted() {
		t.Fatal("IsAborted() = false after abortFFmpeg, want true")
	}
	if reason := AbortReason(); reason != "encoder crashed" {
		t.Fatalf("AbortReason() = %q, want %q", reason, "encoder crashed")
	}
}

func TestAbortFFmpegRetainsSignalsAndStopsIdleWriters(t *testing.T) {
	saveFFmpegStopState(t)

	videoSignal := newAbortSignal()
	audioSignal := newAbortSignal()
	videoQueue := make(chan *PBO)
	audioQueue := make(chan []byte)
	videoWG := &sync.WaitGroup{}
	audioWG := &sync.WaitGroup{}
	videoWG.Add(1)
	audioWG.Add(1)

	procMu.Lock()
	videoAbort, audioAbort = videoSignal, audioSignal
	videoWriteQueue, endSyncVideo = videoQueue, videoWG
	audioWriteQueue, endSyncAudio = audioQueue, audioWG
	procMu.Unlock()

	go func() {
		defer videoWG.Done()
		runVideoWriter(io.Discard, videoQueue, make(chan *PBO, 1), videoSignal, func(string) {})
	}()
	go func() {
		defer audioWG.Done()
		runAudioWriter(io.Discard, audioQueue, make(chan []byte, 1), audioSignal, func(string) {})
	}()

	AbortFFmpeg()

	if !waitGroupWithTimeout(videoWG, 5*time.Second) {
		t.Fatal("idle video writer did not exit after AbortFFmpeg")
	}
	if !waitGroupWithTimeout(audioWG, 5*time.Second) {
		t.Fatal("idle audio writer did not exit after AbortFFmpeg")
	}

	procMu.Lock()
	gotVideoAbort, gotAudioAbort := videoAbort, audioAbort
	procMu.Unlock()

	if gotVideoAbort != videoSignal {
		t.Error("AbortFFmpeg replaced the video abort signal instead of retaining it")
	}
	if gotAudioAbort != audioSignal {
		t.Error("AbortFFmpeg replaced the audio abort signal instead of retaining it")
	}
	if !videoSignal.isAborted() || !audioSignal.isAborted() {
		t.Error("AbortFFmpeg did not abort the retained signals")
	}

	if got := currentVideoAbort(); got != videoSignal {
		t.Error("currentVideoAbort did not return the retained aborted signal")
	}
	if got := currentAudioAbort(); got != audioSignal {
		t.Error("currentAudioAbort did not return the retained aborted signal")
	}

	if _, ok := waitVideoPBO(make(chan *PBO), currentVideoAbort()); ok {
		t.Error("waitVideoPBO returned a PBO after AbortFFmpeg")
	}
	if _, ok := waitAudioBuffer(make(chan []byte), currentAudioAbort()); ok {
		t.Error("waitAudioBuffer returned data after AbortFFmpeg")
	}
}

func TestCombineTimesOutAndReaps(t *testing.T) {
	saveFFmpegStopState(t)
	ffmpegCombineTimeout = 50 * time.Millisecond
	output = "combine-timeout"

	cmd := helperCommand(t)
	outputDir, tempDir, finalPath := createCombineOutput(t, output)
	muxPathCh := make(chan string, 1)
	setCombineSeams(t, outputDir, combinePrepareSeam(t, cmd, muxPathCh, "new-partial"))

	requireCombinePanic(t, combine)
	muxPath := <-muxPathCh

	assertCombineMuxTempPath(t, muxPath, finalPath)
	if cmd.ProcessState == nil {
		t.Fatal("combine did not reap the timed out ffmpeg process")
	}
	if _, err := os.Stat(tempDir); err != nil {
		t.Errorf("timed out combine removed intermediate dir needed for recovery: %v", err)
	}
	if _, err := os.Stat(muxPath); err != nil {
		t.Errorf("timed out combine removed partial mux output: %v", err)
	}
	assertCombineFinalContent(t, finalPath, "existing-complete")
}

func TestAbortFFmpegKillsRunningCombine(t *testing.T) {
	saveFFmpegStopState(t)

	marker := filepath.Join(t.TempDir(), "combine-started")
	cmd := helperCommand(t)
	cmd.Env = append(cmd.Env, "DANSER_FFMPEG_HELPER_MARKER="+marker)
	output = "combine-abort"
	outputDir, tempDir, finalPath := createCombineOutput(t, output)
	muxPathCh := make(chan string, 1)
	setCombineSeams(t, outputDir, combinePrepareSeam(t, cmd, muxPathCh, "new-partial"))

	done := make(chan struct{})
	go func() {
		defer close(done)
		combine()
	}()

	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("combine helper did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}

	AbortFFmpeg()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("combine blocked after AbortFFmpeg")
	}

	if cmd.ProcessState == nil {
		t.Fatal("combine did not reap the aborted ffmpeg process")
	}
	muxPath := <-muxPathCh
	assertCombineMuxTempPath(t, muxPath, finalPath)
	if _, err := os.Stat(tempDir); !os.IsNotExist(err) {
		t.Errorf("aborted combine left intermediate dir behind (stat err=%v)", err)
	}
	if _, err := os.Stat(muxPath); !os.IsNotExist(err) {
		t.Errorf("aborted combine left temporary mux output behind (stat err=%v)", err)
	}
	assertCombinePartFilesGone(t, outputDir)
	assertCombineFinalContent(t, finalPath, "existing-complete")

	procMu.Lock()
	gotCombine := cmdCombine
	gotAborted := ffmpegAborted
	procMu.Unlock()

	if gotCombine != nil {
		t.Error("cmdCombine was not cleared after AbortFFmpeg")
	}
	if !gotAborted {
		t.Error("AbortFFmpeg did not mark ffmpeg aborted")
	}
}

func TestVideoWriterWriteTimeoutReportsCapturedEncoderError(t *testing.T) {
	saveFFmpegStopState(t)
	ffmpegWriteTimeout = 50 * time.Millisecond
	ffmpegVideoErrorWaitTimeout = time.Second

	writer := newBlockingWriteCloser()
	abort := newAbortSignal()
	queue := make(chan *PBO, 1)
	queue <- &PBO{data: []byte("frame")}
	pool := make(chan *PBO)
	wg := &sync.WaitGroup{}
	wg.Add(1)

	errWG := &sync.WaitGroup{}
	errWG.Add(1)
	gen := nextVideoErrorGen()

	procMu.Lock()
	videoWriteQueue = queue
	endSyncVideo = wg
	videoAbort = abort
	videoPipe = writer
	videoErrorWait = errWG
	procMu.Unlock()

	const wantErr = "h264_videotoolbox: Error: cannot create compression session: -12908"
	go func() {
		time.Sleep(15 * time.Millisecond)
		setVideoErrorIfGen(gen, wantErr)
		errWG.Done()
	}()

	var gotPanic atomic.Value
	go func() {
		defer wg.Done()
		runVideoWriter(writer, queue, pool, abort, func(msg string) {
			gotPanic.Store(msg)
		})
	}()

	if !waitGroupWithTimeout(wg, 5*time.Second) {
		_ = writer.Close()
		t.Fatal("video writer did not exit after write timeout")
	}

	msg, _ := gotPanic.Load().(string)
	if !strings.Contains(msg, wantErr) {
		t.Fatalf("panicFn message = %q, want it to contain %q", msg, wantErr)
	}
}

func TestAbortFFmpegReturnsTransitionState(t *testing.T) {
	saveFFmpegStopState(t)

	if !abortFFmpeg("first abort") {
		t.Fatal("first abortFFmpeg() = false, want true")
	}
	if abortFFmpeg("second abort") {
		t.Fatal("second abortFFmpeg() = true, want false")
	}
}

type delayedCloseWriter struct {
	*blockingWriteCloser
	closeStarted chan struct{}
	releaseClose chan struct{}
	closeOnce    sync.Once
}

func newDelayedCloseWriter() *delayedCloseWriter {
	return &delayedCloseWriter{
		blockingWriteCloser: newBlockingWriteCloser(),
		closeStarted:        make(chan struct{}),
		releaseClose:        make(chan struct{}),
	}
}

func (w *delayedCloseWriter) Close() error {
	// Unblock Write first so runVideoWriter checks writeTimedOut while
	// abortFFmpegWithCallback is still blocked inside Close().
	err := w.blockingWriteCloser.Close()
	w.closeOnce.Do(func() {
		close(w.closeStarted)
	})
	<-w.releaseClose
	return err
}

func TestVideoWriterWriteTimeoutSetsFlagBeforePipeClose(t *testing.T) {
	saveFFmpegStopState(t)
	ffmpegWriteTimeout = 30 * time.Millisecond
	ffmpegVideoErrorWaitTimeout = time.Second

	writer := newDelayedCloseWriter()
	abort := newAbortSignal()
	queue := make(chan *PBO, 1)
	queue <- &PBO{data: []byte("frame")}
	pool := make(chan *PBO)
	wg := &sync.WaitGroup{}
	wg.Add(1)

	errWG := &sync.WaitGroup{}
	errWG.Add(1)
	gen := nextVideoErrorGen()

	procMu.Lock()
	videoWriteQueue = queue
	endSyncVideo = wg
	videoAbort = abort
	videoPipe = writer
	videoErrorWait = errWG
	procMu.Unlock()

	const wantErr = "h264_videotoolbox: Error: cannot create compression session: -12908"
	var gotPanic atomic.Value
	panicCh := make(chan struct{}, 1)
	go func() {
		defer wg.Done()
		runVideoWriter(writer, queue, pool, abort, func(msg string) {
			gotPanic.Store(msg)
			select {
			case panicCh <- struct{}{}:
			default:
			}
		})
	}()

	select {
	case <-writer.closeStarted:
	case <-time.After(5 * time.Second):
		close(writer.releaseClose)
		t.Fatal("timed out waiting for watchdog to close writer")
	}

	// While abortFFmpegWithCallback is still stuck in Close(), deliver the
	// encoder error and verify runVideoWriter reports it instead of exiting
	// silently after seeing isFFmpegAborted()==true.
	setVideoErrorIfGen(gen, wantErr)
	errWG.Done()

	select {
	case <-panicCh:
	case <-time.After(5 * time.Second):
		close(writer.releaseClose)
		t.Fatal("runVideoWriter did not report encoder error before Close returned")
	}

	close(writer.releaseClose)

	if !waitGroupWithTimeout(wg, 5*time.Second) {
		t.Fatal("video writer did not exit")
	}

	msg, _ := gotPanic.Load().(string)
	if !strings.Contains(msg, wantErr) {
		t.Fatalf("panicFn message = %q, want it to contain %q", msg, wantErr)
	}
}

func TestVideoWriterWriteTimeoutReportsFallbackErrorWhenNoEncoderError(t *testing.T) {
	saveFFmpegStopState(t)
	ffmpegWriteTimeout = 30 * time.Millisecond
	ffmpegVideoErrorWaitTimeout = 200 * time.Millisecond

	writer := newBlockingWriteCloser()
	abort := newAbortSignal()
	queue := make(chan *PBO, 1)
	queue <- &PBO{data: []byte("frame")}
	pool := make(chan *PBO)
	wg := &sync.WaitGroup{}
	wg.Add(1)

	errWG := &sync.WaitGroup{}
	errWG.Add(1)
	errWG.Done()
	_ = nextVideoErrorGen()

	procMu.Lock()
	videoWriteQueue = queue
	endSyncVideo = wg
	videoAbort = abort
	videoPipe = writer
	videoErrorWait = errWG
	procMu.Unlock()

	var gotPanic atomic.Value
	go func() {
		defer wg.Done()
		runVideoWriter(writer, queue, pool, abort, func(msg string) {
			gotPanic.Store(msg)
		})
	}()

	if !waitGroupWithTimeout(wg, 5*time.Second) {
		_ = writer.Close()
		t.Fatal("video writer did not exit after write timeout")
	}

	msg, _ := gotPanic.Load().(string)
	if !strings.Contains(msg, "timed out") {
		t.Fatalf("panicFn message = %q, want timeout fallback error", msg)
	}
}

func TestRunVideoWriterWatchdogUnblocksRealNamedPipe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX named pipe test")
	}

	saveFFmpegStopState(t)
	ffmpegWriteTimeout = 150 * time.Millisecond
	ffmpegVideoErrorWaitTimeout = time.Second

	pipe, err := files.NewNamedPipe(t.TempDir(), "")
	if err != nil {
		t.Fatalf("NewNamedPipe failed: %v", err)
	}

	abort := newAbortSignal()
	queue := make(chan *PBO, 1)
	// Exceed the 64 KiB pipe buffer so the write blocks inside the kernel.
	queue <- &PBO{data: make([]byte, 256*1024)}
	pool := make(chan *PBO, 1)
	wg := &sync.WaitGroup{}
	wg.Add(1)

	errWG := &sync.WaitGroup{}
	errWG.Add(1)
	gen := nextVideoErrorGen()
	const wantErr = "h264_videotoolbox: Error: cannot create compression session: -12908"
	setVideoErrorIfGen(gen, wantErr)
	errWG.Done()

	procMu.Lock()
	videoWriteQueue = queue
	endSyncVideo = wg
	videoAbort = abort
	videoPipe = pipe
	videoErrorWait = errWG
	procMu.Unlock()

	var gotPanic atomic.Value
	go func() {
		defer wg.Done()
		runVideoWriter(pipe, queue, pool, abort, func(msg string) {
			gotPanic.Store(msg)
		})
	}()

	if !waitGroupWithTimeout(wg, 3*time.Second) {
		_ = pipe.Close()
		t.Fatal("video writer stayed deadlocked on real NamedPipe after watchdog timeout")
	}

	msg, _ := gotPanic.Load().(string)
	if !strings.Contains(msg, wantErr) {
		t.Fatalf("panicFn message = %q, want captured encoder error %q", msg, wantErr)
	}
	if !abort.isAborted() {
		t.Error("watchdog timeout did not abort producer signal")
	}
}
