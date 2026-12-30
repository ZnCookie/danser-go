package ffmpeg

import (
	"bytes"
	"errors"
	"io"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// saveFFmpegStopState isolates stop-related package globals and restores them
// when the test finishes. Tests use shared globals and must not run in parallel.
func saveFFmpegStopState(t *testing.T) {
	t.Helper()

	procMu.Lock()
	oldCmdVideo, oldCmdAudio := cmdVideo, cmdAudio
	oldVideoPipe, oldAudioPipe := videoPipe, audioPipe
	oldVideoQ, oldAudioQ := videoWriteQueue, audioWriteQueue
	oldVideoWG, oldAudioWG := endSyncVideo, endSyncAudio
	oldVideoAbort, oldAudioAbort := videoAbort, audioAbort
	oldCombineCmd := cmdCombine
	oldCaptureRead, oldCaptureWrite := videoCaptureRead, videoCaptureWrite
	oldCaptureScannerStarted := videoCaptureScannerStarted
	oldErrorWait := videoErrorWait
	videoErrorMu.Lock()
	oldVideoError := videoError
	oldVideoErrorGen := videoErrorGen
	videoError = ""
	videoErrorGen = 0
	videoErrorMu.Unlock()
	oldAborted, oldEpoch := ffmpegAborted, ffmpegAbortEpoch
	oldAbortReason := ffmpegAbortReason
	oldWriterTimeout := ffmpegStopWriterTimeout
	oldProcessTimeout := ffmpegStopProcessTimeout
	oldCleanupTimeout := ffmpegCleanupWaitTimeout
	oldWriteTimeout := ffmpegWriteTimeout
	oldVideoErrorWaitTimeout := ffmpegVideoErrorWaitTimeout
	oldCombineTimeout := ffmpegCombineTimeout
	oldCombineTimeoutMax := ffmpegCombineTimeoutMax
	oldCombineBytesPerSecond := ffmpegCombineBytesPerSecond
	oldCombineTimeoutFor := combineTimeoutFor
	oldRenameMuxOutput := renameMuxOutput
	oldRenameAttempts := ffmpegRenameAttempts
	oldRenameDelay := ffmpegRenameRetryDelay
	oldCombineOutputDir := combineOutputDir
	oldPrepareCombineFFMpeg := prepareCombineFFMpeg
	oldScannerBuf, oldScannerMax := videoLogScannerInitialBuffer, videoLogScannerMaxToken
	oldFrameQueue := frameReadQueue
	oldFreePool, oldAudioPool := freePBOPool, audioPool
	oldVideoPBOs := videoPBOs
	oldReleaseVideoPBO := releaseVideoPBO
	oldRunOnMain := runOnMain
	oldOutput := output

	cmdVideo, cmdAudio = nil, nil
	videoPipe, audioPipe = nil, nil
	videoWriteQueue, audioWriteQueue = nil, nil
	endSyncVideo, endSyncAudio = nil, nil
	videoAbort, audioAbort = nil, nil
	cmdCombine = nil
	videoCaptureRead, videoCaptureWrite = nil, nil
	videoCaptureScannerStarted = false
	videoErrorWait = nil
	ffmpegAborted, ffmpegAbortEpoch = false, 0
	ffmpegAbortReason = ""
	frameReadQueue = make([]*PBO, 0)
	freePBOPool, audioPool = nil, nil
	videoPBOs = nil
	releaseVideoPBO = releaseVideoPBOObjects
	runOnMain = func(f func()) { f() }
	output = ""
	ffmpegVideoErrorWaitTimeout = 2 * time.Second
	renameMuxOutput = os.Rename
	ffmpegRenameAttempts = 5
	ffmpegRenameRetryDelay = 150 * time.Millisecond
	videoLogScannerInitialBuffer = 64 * 1024
	videoLogScannerMaxToken = 1024 * 1024
	ffmpegCombineTimeoutMax = time.Hour
	ffmpegCombineBytesPerSecond = 8 * 1024 * 1024
	combineTimeoutFor = ffmpegCombineTimeoutFor
	procMu.Unlock()

	t.Cleanup(func() {
		procMu.Lock()
		cmdVideo, cmdAudio = oldCmdVideo, oldCmdAudio
		videoPipe, audioPipe = oldVideoPipe, oldAudioPipe
		videoWriteQueue, audioWriteQueue = oldVideoQ, oldAudioQ
		endSyncVideo, endSyncAudio = oldVideoWG, oldAudioWG
		videoAbort, audioAbort = oldVideoAbort, oldAudioAbort
		videoCaptureRead, videoCaptureWrite = oldCaptureRead, oldCaptureWrite
		videoCaptureScannerStarted = oldCaptureScannerStarted
		videoErrorWait = oldErrorWait
		videoErrorMu.Lock()
		videoError = oldVideoError
		videoErrorGen = oldVideoErrorGen
		videoErrorMu.Unlock()
		ffmpegAborted, ffmpegAbortEpoch = oldAborted, oldEpoch
		ffmpegAbortReason = oldAbortReason
		ffmpegStopWriterTimeout = oldWriterTimeout
		ffmpegStopProcessTimeout = oldProcessTimeout
		ffmpegCleanupWaitTimeout = oldCleanupTimeout
		ffmpegWriteTimeout = oldWriteTimeout
		ffmpegVideoErrorWaitTimeout = oldVideoErrorWaitTimeout
		ffmpegCombineTimeout = oldCombineTimeout
		ffmpegCombineTimeoutMax = oldCombineTimeoutMax
		ffmpegCombineBytesPerSecond = oldCombineBytesPerSecond
		combineTimeoutFor = oldCombineTimeoutFor
		renameMuxOutput = oldRenameMuxOutput
		ffmpegRenameAttempts = oldRenameAttempts
		ffmpegRenameRetryDelay = oldRenameDelay
		videoLogScannerInitialBuffer, videoLogScannerMaxToken = oldScannerBuf, oldScannerMax
		cmdCombine = oldCombineCmd
		combineOutputDir = oldCombineOutputDir
		prepareCombineFFMpeg = oldPrepareCombineFFMpeg
		frameReadQueue = oldFrameQueue
		freePBOPool, audioPool = oldFreePool, oldAudioPool
		videoPBOs = oldVideoPBOs
		releaseVideoPBO = oldReleaseVideoPBO
		runOnMain = oldRunOnMain
		output = oldOutput
		procMu.Unlock()
	})
}

// blockingWriteCloser blocks every Write until Close is called. It simulates a
// pipe whose consumer stopped reading while the writer is still busy.
type blockingWriteCloser struct {
	startOnce sync.Once
	started   chan struct{}
	unblock   chan struct{}
	closeOnce sync.Once
	closes    atomic.Int32
}

func newBlockingWriteCloser() *blockingWriteCloser {
	return &blockingWriteCloser{
		started: make(chan struct{}),
		unblock: make(chan struct{}),
	}
}

func (b *blockingWriteCloser) Write(p []byte) (int, error) {
	b.startOnce.Do(func() {
		close(b.started)
	})
	<-b.unblock
	return 0, errors.New("writer closed")
}

func (b *blockingWriteCloser) Close() error {
	b.closes.Add(1)
	b.closeOnce.Do(func() {
		close(b.unblock)
	})
	return nil
}

func TestStopVideoWriterTimeoutAbortsAndReturns(t *testing.T) {
	saveFFmpegStopState(t)

	ffmpegStopWriterTimeout = 40 * time.Millisecond
	ffmpegStopProcessTimeout = 40 * time.Millisecond

	writer := newBlockingWriteCloser()
	abort := newAbortSignal()
	queue := make(chan *PBO, 1)
	queue <- &PBO{data: []byte("frame")}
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
		runVideoWriter(writer, queue, make(chan *PBO, 1), abort, func(string) {
			panicCalls.Add(1)
		})
	}()

	select {
	case <-writer.started:
	case <-time.After(10 * time.Second):
		t.Fatal("video writer did not start writing")
	}

	done := make(chan struct{})
	go func() {
		stopVideo()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		_ = writer.Close()
		t.Fatal("stopVideo blocked on a writer that never drained")
	}

	if !abort.isAborted() {
		t.Error("stopVideo timeout did not abort producers")
	}

	procMu.Lock()
	gotAborted := ffmpegAborted
	procMu.Unlock()
	if !gotAborted {
		t.Error("stopVideo timeout did not mark ffmpeg aborted")
	}

	if got := writer.closes.Load(); got != 1 {
		t.Errorf("video pipe close count = %d, want 1", got)
	}

	if got := panicCalls.Load(); got != 0 {
		t.Errorf("timed-out video writer called panicFn %d times, want 0", got)
	}
	if reason := currentFFmpegAbortReason(); !strings.Contains(reason, "video writer flush timed out") {
		t.Errorf("video stop timeout reason = %q, want it to mention the writer flush timeout", reason)
	}

	var buf bytes.Buffer
	oldLogOutput := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() {
		log.SetOutput(oldLogOutput)
	})
	StopFFmpeg()
	if logged := buf.String(); !strings.Contains(logged, "video writer flush timed out") {
		t.Errorf("StopFFmpeg log does not include the stop timeout reason: %q", logged)
	}
}

func TestStopAudioWriterTimeoutAbortsAndReturns(t *testing.T) {
	saveFFmpegStopState(t)

	ffmpegStopWriterTimeout = 40 * time.Millisecond
	ffmpegStopProcessTimeout = 40 * time.Millisecond

	writer := newBlockingWriteCloser()
	abort := newAbortSignal()
	queue := make(chan []byte, 1)
	queue <- []byte("audio")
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
		runAudioWriter(writer, queue, make(chan []byte, 1), abort, func(string) {
			panicCalls.Add(1)
		})
	}()

	select {
	case <-writer.started:
	case <-time.After(10 * time.Second):
		t.Fatal("audio writer did not start writing")
	}

	done := make(chan struct{})
	go func() {
		stopAudio()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		_ = writer.Close()
		t.Fatal("stopAudio blocked on a writer that never drained")
	}

	if !abort.isAborted() {
		t.Error("stopAudio timeout did not abort producers")
	}

	procMu.Lock()
	gotAborted := ffmpegAborted
	procMu.Unlock()
	if !gotAborted {
		t.Error("stopAudio timeout did not mark ffmpeg aborted")
	}

	if got := writer.closes.Load(); got != 1 {
		t.Errorf("audio pipe close count = %d, want 1", got)
	}

	if got := panicCalls.Load(); got != 0 {
		t.Errorf("timed-out audio writer called panicFn %d times, want 0", got)
	}
	if reason := currentFFmpegAbortReason(); !strings.Contains(reason, "audio writer flush timed out") {
		t.Errorf("audio stop timeout reason = %q, want it to mention the writer flush timeout", reason)
	}
}

func TestStopVideoProcessTimeoutRecordsReason(t *testing.T) {
	saveFFmpegStopState(t)
	ffmpegStopProcessTimeout = 50 * time.Millisecond

	cmd := helperCommand(t)
	if err := cmd.Start(); err != nil {
		t.Fatalf("failed to start helper process: %v", err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil && cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	})

	procMu.Lock()
	videoWriteQueue = make(chan *PBO, 1)
	endSyncVideo = &sync.WaitGroup{}
	videoAbort = newAbortSignal()
	videoPipe = &fakeWriteCloser{}
	cmdVideo = cmd
	procMu.Unlock()

	stopVideo()

	if cmd.ProcessState == nil {
		t.Fatal("stopVideo did not reap the timed out video ffmpeg process")
	}
	if reason := currentFFmpegAbortReason(); !strings.Contains(reason, "video ffmpeg process did not exit within") {
		t.Errorf("video process timeout reason = %q, want it to mention the killed process", reason)
	}
}

func TestStopAudioProcessTimeoutRecordsReason(t *testing.T) {
	saveFFmpegStopState(t)
	ffmpegStopProcessTimeout = 50 * time.Millisecond

	cmd := helperCommand(t)
	if err := cmd.Start(); err != nil {
		t.Fatalf("failed to start helper process: %v", err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil && cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	})

	procMu.Lock()
	audioWriteQueue = make(chan []byte, 1)
	endSyncAudio = &sync.WaitGroup{}
	audioAbort = newAbortSignal()
	audioPipe = &fakeWriteCloser{}
	cmdAudio = cmd
	procMu.Unlock()

	stopAudio()

	if cmd.ProcessState == nil {
		t.Fatal("stopAudio did not reap the timed out audio ffmpeg process")
	}
	if reason := currentFFmpegAbortReason(); !strings.Contains(reason, "audio ffmpeg process did not exit within") {
		t.Errorf("audio process timeout reason = %q, want it to mention the killed process", reason)
	}
}

func TestProducersUnblockWhenWriterExitsEarly(t *testing.T) {
	t.Run("video pool wait", func(t *testing.T) {
		abort := newAbortSignal()
		pool := make(chan *PBO)
		res := make(chan bool, 1)
		go func() {
			_, ok := waitVideoPBO(pool, abort)
			res <- ok
		}()
		abort.Abort()
		select {
		case ok := <-res:
			if ok {
				t.Error("waitVideoPBO reported a PBO after abort")
			}
		case <-time.After(2 * time.Second):
			t.Error("waitVideoPBO blocked after writer exited")
		}
	})

	t.Run("video queue send", func(t *testing.T) {
		abort := newAbortSignal()
		queue := make(chan *PBO)
		res := make(chan bool, 1)
		go func() {
			res <- sendVideoPBO(queue, &PBO{}, abort)
		}()
		abort.Abort()
		select {
		case sent := <-res:
			if sent {
				t.Error("sendVideoPBO reported a send after abort")
			}
		case <-time.After(2 * time.Second):
			t.Error("sendVideoPBO blocked after writer exited")
		}
	})

	t.Run("audio pool wait", func(t *testing.T) {
		abort := newAbortSignal()
		pool := make(chan []byte)
		res := make(chan bool, 1)
		go func() {
			_, ok := waitAudioBuffer(pool, abort)
			res <- ok
		}()
		abort.Abort()
		select {
		case ok := <-res:
			if ok {
				t.Error("waitAudioBuffer returned data after abort")
			}
		case <-time.After(2 * time.Second):
			t.Error("waitAudioBuffer blocked after writer exited")
		}
	})

	t.Run("audio queue send", func(t *testing.T) {
		abort := newAbortSignal()
		queue := make(chan []byte)
		res := make(chan bool, 1)
		go func() {
			res <- sendAudioBuffer(queue, []byte("a"), abort)
		}()
		abort.Abort()
		select {
		case sent := <-res:
			if sent {
				t.Error("sendAudioBuffer reported a send after abort")
			}
		case <-time.After(2 * time.Second):
			t.Error("sendAudioBuffer blocked after writer exited")
		}
	})

	t.Run("writer exit signals producers", func(t *testing.T) {
		abort := newAbortSignal()
		queue := make(chan *PBO)
		done := make(chan struct{})
		go func() {
			runVideoWriter(io.Discard, queue, make(chan *PBO, 1), abort, func(string) {
				t.Error("unexpected panicFn for empty queue")
			})
			close(done)
		}()
		close(queue)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("video writer did not exit on closed queue")
		}
		if !abort.isAborted() {
			t.Error("video writer exit did not abort producers")
		}

		audioAbort := newAbortSignal()
		audioQueue := make(chan []byte)
		audioDone := make(chan struct{})
		go func() {
			runAudioWriter(io.Discard, audioQueue, make(chan []byte, 1), audioAbort, func(string) {
				t.Error("unexpected panicFn for empty queue")
			})
			close(audioDone)
		}()
		close(audioQueue)
		select {
		case <-audioDone:
		case <-time.After(2 * time.Second):
			t.Fatal("audio writer did not exit on closed queue")
		}
		if !audioAbort.isAborted() {
			t.Error("audio writer exit did not abort producers")
		}
	})
}

func TestFFmpegHelperProcess(t *testing.T) {
	if os.Getenv("DANSER_FFMPEG_HELPER") != "1" {
		return
	}
	if marker := os.Getenv("DANSER_FFMPEG_HELPER_MARKER"); marker != "" {
		_ = os.WriteFile(marker, []byte("started"), 0644)
	}
	if os.Getenv("DANSER_FFMPEG_HELPER_EXIT") == "1" {
		os.Exit(1)
	}
	if os.Getenv("DANSER_FFMPEG_HELPER_SLEEP") == "1" {
		time.Sleep(30 * time.Second)
	}
}

func helperCommand(t *testing.T) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestFFmpegHelperProcess$")
	cmd.Env = append(os.Environ(), "DANSER_FFMPEG_HELPER=1", "DANSER_FFMPEG_HELPER_SLEEP=1")
	return cmd
}

func immediateHelperCommand(t *testing.T) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestFFmpegHelperProcess$")
	cmd.Env = append(os.Environ(), "DANSER_FFMPEG_HELPER=1")
	return cmd
}

func failingHelperCommand(t *testing.T) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestFFmpegHelperProcess$")
	cmd.Env = append(os.Environ(), "DANSER_FFMPEG_HELPER=1", "DANSER_FFMPEG_HELPER_EXIT=1")
	return cmd
}

func TestWaitProcessTimeoutKillsAndReaps(t *testing.T) {
	cmd := helperCommand(t)
	if err := cmd.Start(); err != nil {
		t.Fatalf("failed to start helper process: %v", err)
	}

	timedOut, _ := waitProcessWithTimeout(cmd, 100*time.Millisecond)
	if !timedOut {
		t.Fatal("waitProcessWithTimeout did not report timeout for hanging helper")
	}
	if cmd.ProcessState == nil {
		t.Fatal("hanging helper process was not reaped after kill")
	}
}

func TestCleanupFFmpegStartKillsAndReaps(t *testing.T) {
	saveFFmpegStopState(t)
	ffmpegCleanupWaitTimeout = 500 * time.Millisecond

	cmd := helperCommand(t)
	if err := cmd.Start(); err != nil {
		t.Fatalf("failed to start helper process: %v", err)
	}

	cleanupFFmpegStart(nil, cmd)

	if cmd.ProcessState == nil {
		t.Fatal("cleanupFFmpegStart did not reap the killed process")
	}
}

func TestFinishVideoCaptureFilesDrainsWithoutScannerError(t *testing.T) {
	saveFFmpegStopState(t)
	ffmpegVideoErrorWaitTimeout = 2 * time.Second

	rFile, oFile, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := oFile.WriteString("[h264_videotoolbox @ 0x1] Error: cannot create compression session: -12908\n"); err != nil {
		_ = rFile.Close()
		_ = oFile.Close()
		t.Fatal(err)
	}

	errWG := &sync.WaitGroup{}
	errWG.Add(1)
	gen := nextVideoErrorGen()

	procMu.Lock()
	videoCaptureRead, videoCaptureWrite = rFile, oFile
	videoCaptureScannerStarted = true
	videoErrorWait = errWG
	procMu.Unlock()

	var scanErr atomic.Value
	go func() {
		defer errWG.Done()
		sc := newVideoLogScanner(rFile)
		for sc.Scan() {
			if msg, ok := videoLogErrorLine(sc.Text()); ok {
				setVideoErrorIfGen(gen, msg)
			}
		}
		if err := sc.Err(); err != nil {
			scanErr.Store(err.Error())
		}
	}()

	finishVideoCaptureFiles()

	if errMsg, _ := scanErr.Load().(string); errMsg != "" {
		t.Fatalf("log scanner reported unexpected error: %s", errMsg)
	}
	if got := getVideoError(); !strings.Contains(got, "cannot create compression session") {
		t.Fatalf("getVideoError() = %q, want captured encoder error", got)
	}
}

func TestStopVideoIncludesCapturedEncoderError(t *testing.T) {
	saveFFmpegStopState(t)

	cmd := failingHelperCommand(t)
	if err := cmd.Start(); err != nil {
		t.Fatalf("failed to start helper process: %v", err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil && cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	})

	const fatalLine = "[out#0/mp4 @ 0x1] Could not write header (incorrect codec parameters ?): No space left on device\n"
	rFile, oFile, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := oFile.WriteString(fatalLine); err != nil {
		_ = rFile.Close()
		_ = oFile.Close()
		t.Fatal(err)
	}

	errWG := &sync.WaitGroup{}
	errWG.Add(1)
	gen := nextVideoErrorGen()
	procMu.Lock()
	cmdVideo = cmd
	videoPipe = &fakeWriteCloser{}
	videoWriteQueue = make(chan *PBO, 1)
	endSyncVideo = &sync.WaitGroup{}
	videoAbort = newAbortSignal()
	videoCaptureRead, videoCaptureWrite = rFile, oFile
	videoCaptureScannerStarted = true
	videoErrorWait = errWG
	procMu.Unlock()

	go func() {
		defer errWG.Done()
		sc := newVideoLogScanner(rFile)
		for sc.Scan() {
			if msg, ok := videoLogErrorLine(sc.Text()); ok {
				setVideoErrorIfGen(gen, msg)
			}
		}
	}()

	stopVideo()

	reason := currentFFmpegAbortReason()
	if !strings.Contains(reason, "video ffmpeg process exited with error:") {
		t.Fatalf("abort reason = %q, want it to mention the process exit error", reason)
	}
	if !strings.Contains(reason, "Could not write header") || !strings.Contains(reason, "No space left on device") {
		t.Fatalf("abort reason = %q, want it to include the captured encoder error", reason)
	}
}
