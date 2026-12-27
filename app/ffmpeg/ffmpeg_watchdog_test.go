package ffmpeg

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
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

	if got := panicCalls.Load(); got != 0 {
		t.Errorf("write timeout called panicFn %d times, want 0", got)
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

	if got := panicCalls.Load(); got != 0 {
		t.Errorf("write timeout called panicFn %d times, want 0", got)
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
