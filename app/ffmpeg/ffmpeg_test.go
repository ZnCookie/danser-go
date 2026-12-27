package ffmpeg

import (
	"io"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
)

// fakeWriteCloser is a thread-safe io.WriteCloser that records how many times
// Close was called. It lets the abort tests verify that a pipe is closed
// exactly once even when AbortFFmpeg is invoked concurrently.
type fakeWriteCloser struct {
	closes atomic.Int32
}

func (f *fakeWriteCloser) Write(p []byte) (int, error) {
	return len(p), nil
}

func (f *fakeWriteCloser) Close() error {
	f.closes.Add(1)
	return nil
}

// saveFFmpegGlobals isolates a test from the package-level FFmpeg state and
// restores the previous values when the test finishes. Tests must not use
// t.Parallel because these globals are shared.
func saveFFmpegGlobals(t *testing.T) {
	t.Helper()

	procMu.Lock()
	oldCmdVideo, oldVideoPipe := cmdVideo, videoPipe
	oldCmdAudio, oldAudioPipe := cmdAudio, audioPipe
	oldVideoAbort, oldAudioAbort := videoAbort, audioAbort
	oldCombineCmd := cmdCombine
	oldAborted, oldEpoch := ffmpegAborted, ffmpegAbortEpoch
	oldAbortReason := ffmpegAbortReason
	oldFrameQueue := frameReadQueue
	oldVideoPBOs := videoPBOs

	cmdVideo, videoPipe = nil, nil
	cmdAudio, audioPipe = nil, nil
	videoAbort, audioAbort = nil, nil
	cmdCombine = nil
	ffmpegAborted, ffmpegAbortEpoch = false, 0
	ffmpegAbortReason = ""
	frameReadQueue = make([]*PBO, 0)
	videoPBOs = nil
	procMu.Unlock()

	t.Cleanup(func() {
		procMu.Lock()
		cmdVideo, videoPipe = oldCmdVideo, oldVideoPipe
		cmdAudio, audioPipe = oldCmdAudio, oldAudioPipe
		videoAbort, audioAbort = oldVideoAbort, oldAudioAbort
		cmdCombine = oldCombineCmd
		ffmpegAborted, ffmpegAbortEpoch = oldAborted, oldEpoch
		ffmpegAbortReason = oldAbortReason
		frameReadQueue = oldFrameQueue
		videoPBOs = oldVideoPBOs
		procMu.Unlock()
	})
}

func TestAbortFFmpegConcurrent(t *testing.T) {
	saveFFmpegGlobals(t)

	video := &fakeWriteCloser{}
	audio := &fakeWriteCloser{}

	procMu.Lock()
	videoPipe = video
	audioPipe = audio
	cmdVideo = &exec.Cmd{}
	cmdAudio = &exec.Cmd{}
	procMu.Unlock()

	const aborts = 16

	var wg sync.WaitGroup
	start := make(chan struct{})

	for range aborts {
		wg.Add(1)

		go func() {
			defer wg.Done()
			<-start
			AbortFFmpeg()
		}()
	}

	close(start)
	wg.Wait()

	procMu.Lock()
	gotCmdVideo, gotVideoPipe := cmdVideo, videoPipe
	gotCmdAudio, gotAudioPipe := cmdAudio, audioPipe
	gotAborted := ffmpegAborted
	gotEpoch := ffmpegAbortEpoch
	procMu.Unlock()

	if gotVideoPipe != nil || gotCmdVideo != nil {
		t.Errorf("AbortFFmpeg left video handles behind: pipe=%v cmd=%v", gotVideoPipe, gotCmdVideo)
	}

	if gotAudioPipe != nil || gotCmdAudio != nil {
		t.Errorf("AbortFFmpeg left audio handles behind: pipe=%v cmd=%v", gotAudioPipe, gotCmdAudio)
	}

	if !gotAborted {
		t.Error("AbortFFmpeg did not set ffmpegAborted")
	}

	if gotEpoch == 0 {
		t.Error("AbortFFmpeg did not bump ffmpegAbortEpoch")
	}

	if got := video.closes.Load(); got != 1 {
		t.Errorf("video pipe close count = %d, want 1", got)
	}

	if got := audio.closes.Load(); got != 1 {
		t.Errorf("audio pipe close count = %d, want 1", got)
	}
}

func TestAbortedStartDoesNotCreatePipe(t *testing.T) {
	saveFFmpegGlobals(t)

	tempDir := t.TempDir()

	// A prior abort must make both start helpers reject the new start.
	AbortFFmpeg()

	sentinel := &fakeWriteCloser{}

	procMu.Lock()
	videoPipe = sentinel
	audioPipe = sentinel
	videoName, videoAborted, videoErr := prepareInputPipeLocked(tempDir, &videoPipe)
	audioName, audioAborted, audioErr := prepareInputPipeLocked(tempDir, &audioPipe)
	videoAfter, audioAfter := videoPipe, audioPipe
	procMu.Unlock()

	if videoErr != nil || audioErr != nil {
		t.Fatalf("prepareInputPipeLocked returned errors: video=%v audio=%v", videoErr, audioErr)
	}

	if !videoAborted || !audioAborted {
		t.Errorf("aborted start was not rejected: video=%v audio=%v", videoAborted, audioAborted)
	}

	if videoName != "" || audioName != "" {
		t.Errorf("aborted start returned input names: video=%q audio=%q", videoName, audioName)
	}

	if videoAfter != sentinel || audioAfter != sentinel {
		t.Error("aborted start replaced the existing pipe handles")
	}

	entries, err := os.ReadDir(tempDir)
	if err != nil {
		t.Fatalf("failed to read temp dir: %v", err)
	}

	if len(entries) != 0 {
		t.Errorf("aborted start created %d file(s) in temp dir, want 0", len(entries))
	}
}

func TestPrepareInputPipeLocked(t *testing.T) {
	saveFFmpegGlobals(t)

	tempDir := t.TempDir()

	var dst io.WriteCloser

	procMu.Lock()
	inputName, aborted, err := prepareInputPipeLocked(tempDir, &dst)
	procMu.Unlock()

	if err != nil {
		t.Fatalf("prepareInputPipeLocked failed: %v", err)
	}

	if aborted {
		t.Fatal("prepareInputPipeLocked reported an abort for an active recording")
	}

	if dst != nil {
		t.Cleanup(func() {
			_ = dst.Close()
		})
	}

	if runtime.GOOS == "windows" {
		// Windows named pipes are created lazily by attachInputPipeLocked after
		// PrepareFFMpeg, so only the stdin marker is expected here.
		if inputName != "-" {
			t.Errorf("input name on windows = %q, want %q", inputName, "-")
		}

		if dst != nil {
			t.Error("prepareInputPipeLocked assigned a pipe on windows, want stdin pipe later")
		}

		return
	}

	if dst == nil {
		t.Fatal("prepareInputPipeLocked did not assign a pipe on non-windows")
	}

	if inputName == "" || inputName == "-" {
		t.Fatalf("non-windows input name = %q, want named pipe path", inputName)
	}

	if _, err := os.Stat(inputName); err != nil {
		t.Fatalf("named pipe path %q does not exist: %v", inputName, err)
	}

	info, err := os.Stat(inputName)
	if err != nil {
		t.Fatalf("failed to stat named pipe %q: %v", inputName, err)
	}

	if info.Mode()&os.ModeNamedPipe == 0 {
		t.Errorf("input path %q is not a named pipe: mode=%v", inputName, info.Mode())
	}
}

func TestAbortStateHelpers(t *testing.T) {
	saveFFmpegGlobals(t)

	if isFFmpegAborted() {
		t.Fatal("fresh state reports aborted")
	}

	resetFFmpegAbortState()

	if isFFmpegAborted() {
		t.Fatal("resetFFmpegAbortState left ffmpegAborted set")
	}

	AbortFFmpeg()

	if !isFFmpegAborted() {
		t.Fatal("AbortFFmpeg did not set ffmpegAborted")
	}

	resetFFmpegAbortState()

	if isFFmpegAborted() {
		t.Fatal("resetFFmpegAbortState did not clear ffmpegAborted after abort")
	}
}

func TestStopWritersWithoutStart(t *testing.T) {
	saveFFmpegGlobals(t)

	// If a start was rejected by an abort before the writers were launched, the
	// write queues and wait groups are still nil. Stopping must not try to close
	// a nil channel.
	if videoWriteQueue != nil || endSyncVideo != nil || audioWriteQueue != nil || endSyncAudio != nil {
		t.Fatal("expected nil writer state before test")
	}

	stopVideo()
	stopAudio()
}
