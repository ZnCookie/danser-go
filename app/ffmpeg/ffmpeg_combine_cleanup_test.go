package ffmpeg

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wieku/danser-go/app/settings"
)

// createCombineOutput lays out the intermediate inputs and a pre-existing
// completed final output inside a temporary output directory.
func createCombineOutput(t *testing.T, outputName string) (outputDir, tempDir, finalPath string) {
	t.Helper()

	outputDir = t.TempDir()
	container := settings.Recording.Container
	tempDir = filepath.Join(outputDir, outputName+"_temp")
	if err := os.MkdirAll(tempDir, 0755); err != nil {
		t.Fatalf("failed to create temp output dir: %v", err)
	}

	for _, name := range []string{"video." + container, "audio." + container} {
		if err := os.WriteFile(filepath.Join(tempDir, name), []byte("input"), 0644); err != nil {
			t.Fatalf("failed to create intermediate %s: %v", name, err)
		}
	}

	finalPath = filepath.Join(outputDir, outputName+"."+container)
	if err := os.WriteFile(finalPath, []byte("existing-complete"), 0644); err != nil {
		t.Fatalf("failed to create existing final output: %v", err)
	}

	return outputDir, tempDir, finalPath
}

func setCombineSeams(t *testing.T, outputDir string, prepare func(options ...string) (*exec.Cmd, error)) {
	t.Helper()

	origOutputDir := combineOutputDir
	combineOutputDir = func() string {
		return outputDir
	}
	origPrepare := prepareCombineFFMpeg
	prepareCombineFFMpeg = prepare

	t.Cleanup(func() {
		combineOutputDir = origOutputDir
		prepareCombineFFMpeg = origPrepare
	})
}

// combinePrepareSeam records the mux temp path and optionally writes partial
// output to it to simulate ffmpeg opening the output.
func combinePrepareSeam(t *testing.T, cmd *exec.Cmd, muxPathCh chan<- string, partial string) func(options ...string) (*exec.Cmd, error) {
	t.Helper()

	return func(options ...string) (*exec.Cmd, error) {
		if len(options) == 0 {
			t.Error("combine prepared ffmpeg without options")
			return cmd, nil
		}

		muxPath := options[len(options)-1]
		if muxPathCh != nil {
			muxPathCh <- muxPath
		}
		if partial != "" {
			if err := os.WriteFile(muxPath, []byte(partial), 0644); err != nil {
				t.Errorf("failed to write partial mux output %q: %v", muxPath, err)
			}
		}
		return cmd, nil
	}
}

func assertCombinePartFilesGone(t *testing.T, outputDir string) {
	t.Helper()

	matches, err := filepath.Glob(filepath.Join(outputDir, "*.part-*"))
	if err != nil {
		t.Fatalf("failed to glob temporary mux outputs: %v", err)
	}
	if len(matches) != 0 {
		t.Errorf("temporary mux output(s) were not cleaned up: %v", matches)
	}
}

func requireCombinePanic(t *testing.T, fn func()) string {
	t.Helper()
	var got any
	func() {
		defer func() { got = recover() }()
		fn()
	}()
	if got == nil {
		t.Fatal("expected combine to panic, but it returned normally")
	}
	return fmt.Sprint(got)
}

func assertCombineFinalContent(t *testing.T, finalPath, want string) {
	t.Helper()

	content, err := os.ReadFile(finalPath)
	if err != nil {
		t.Fatalf("final output %q is missing: %v", finalPath, err)
	}
	if string(content) != want {
		t.Errorf("final output content = %q, want %q", content, want)
	}
}

func assertCombineMuxTempPath(t *testing.T, muxPath, finalPath string) {
	t.Helper()

	if muxPath == finalPath {
		t.Error("combine passed the final output path directly to ffmpeg")
	}
	if filepath.Dir(muxPath) != filepath.Dir(finalPath) {
		t.Errorf("temporary mux output dir = %q, want same dir as final %q", filepath.Dir(muxPath), filepath.Dir(finalPath))
	}
	if filepath.Ext(muxPath) != filepath.Ext(finalPath) {
		t.Errorf("temporary mux output ext = %q, want %q", filepath.Ext(muxPath), filepath.Ext(finalPath))
	}
	if !strings.Contains(filepath.Base(muxPath), ".part-") {
		t.Errorf("temporary mux output %q does not look like a unique part file", muxPath)
	}
}

func TestFFmpegCombineTimeoutScalesWithInputSize(t *testing.T) {
	saveFFmpegStopState(t)

	ffmpegCombineTimeout = 5 * time.Minute
	ffmpegCombineTimeoutMax = time.Hour
	ffmpegCombineBytesPerSecond = 1 << 20 // 1 MiB/s for easier arithmetic

	if got, want := ffmpegCombineTimeoutFor(0), ffmpegCombineTimeout; got != want {
		t.Errorf("timeout for empty input = %s, want baseline %s", got, want)
	}
	if got, want := ffmpegCombineTimeoutFor(-1), ffmpegCombineTimeout; got != want {
		t.Errorf("timeout for negative input = %s, want baseline %s", got, want)
	}
	if got, want := ffmpegCombineTimeoutFor(2<<20), ffmpegCombineTimeout+2*time.Second; got != want {
		t.Errorf("timeout for 2 MiB input = %s, want %s", got, want)
	}
	if got, want := ffmpegCombineTimeoutFor(int64(1)<<60), ffmpegCombineTimeoutMax; got != want {
		t.Errorf("timeout for huge input = %s, want capped %s", got, want)
	}

	ffmpegCombineTimeoutMax = time.Minute
	if got, want := ffmpegCombineTimeoutFor(int64(1)<<60), ffmpegCombineTimeout; got != want {
		t.Errorf("timeout with max below baseline = %s, want baseline %s", got, want)
	}
}

func TestCombineInputSize(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "video.mp4")
	second := filepath.Join(dir, "audio.mp4")
	missing := filepath.Join(dir, "missing.mp4")

	if err := os.WriteFile(first, make([]byte, 10), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, make([]byte, 20), 0644); err != nil {
		t.Fatal(err)
	}

	if got, want := combineInputSize(first, second, missing), int64(30); got != want {
		t.Errorf("combineInputSize = %d, want %d", got, want)
	}
	if got := combineInputSize(missing); got != 0 {
		t.Errorf("combineInputSize for missing file = %d, want 0", got)
	}
}

func TestCombineTimeoutKeepsIntermediatesAndTemporaryMux(t *testing.T) {
	saveFFmpegStopState(t)
	output = "cleanup-timeout"
	outputDir, tempDir, finalPath := createCombineOutput(t, output)

	cmd := helperCommand(t)
	muxPathCh := make(chan string, 1)
	setCombineSeams(t, outputDir, combinePrepareSeam(t, cmd, muxPathCh, "new-partial"))

	var seenInputBytes int64
	combineTimeoutFor = func(inputBytes int64) time.Duration {
		seenInputBytes = inputBytes
		return 50 * time.Millisecond
	}

	msg := requireCombinePanic(t, combine)
	muxPath := <-muxPathCh

	if seenInputBytes <= 0 {
		t.Errorf("combine did not compute the timeout from the input size (got %d bytes)", seenInputBytes)
	}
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
	if !strings.Contains(msg, tempDir) || !strings.Contains(msg, muxPath) {
		t.Errorf("timeout panic %q does not mention retained paths %q and %q", msg, tempDir, muxPath)
	}
	assertCombineFinalContent(t, finalPath, "existing-complete")
}

func TestCombineSuccessReplacesFinalOutputAndCleansIntermediates(t *testing.T) {
	saveFFmpegStopState(t)
	output = "cleanup-success"
	outputDir, tempDir, finalPath := createCombineOutput(t, output)

	cmd := immediateHelperCommand(t)
	muxPathCh := make(chan string, 1)
	setCombineSeams(t, outputDir, combinePrepareSeam(t, cmd, muxPathCh, "new-complete"))

	combine()
	muxPath := <-muxPathCh

	assertCombineMuxTempPath(t, muxPath, finalPath)
	if _, err := os.Stat(tempDir); !os.IsNotExist(err) {
		t.Errorf("successful combine left intermediate dir behind (stat err=%v)", err)
	}
	if _, err := os.Stat(muxPath); !os.IsNotExist(err) {
		t.Errorf("successful combine left temporary mux output behind (stat err=%v)", err)
	}
	assertCombinePartFilesGone(t, outputDir)
	assertCombineFinalContent(t, finalPath, "new-complete")
}

func TestCombineAbortedBeforeStartCleansIntermediatesAndKeepsOutput(t *testing.T) {
	saveFFmpegStopState(t)
	output = "cleanup-abort-before-start"
	outputDir, tempDir, finalPath := createCombineOutput(t, output)

	cmd := helperCommand(t)
	muxPathCh := make(chan string, 1)
	setCombineSeams(t, outputDir, combinePrepareSeam(t, cmd, muxPathCh, "new-partial"))

	AbortFFmpeg()
	combine()
	muxPath := <-muxPathCh

	assertCombineMuxTempPath(t, muxPath, finalPath)
	if cmd.ProcessState != nil {
		t.Error("aborted combine started the ffmpeg process")
	}
	if _, err := os.Stat(tempDir); !os.IsNotExist(err) {
		t.Errorf("aborted combine left intermediate dir behind (stat err=%v)", err)
	}
	if _, err := os.Stat(muxPath); !os.IsNotExist(err) {
		t.Errorf("aborted combine left temporary mux output behind (stat err=%v)", err)
	}
	assertCombinePartFilesGone(t, outputDir)
	assertCombineFinalContent(t, finalPath, "existing-complete")
}

func TestCombineFailureKeepsIntermediatesAndTemporaryMux(t *testing.T) {
	saveFFmpegStopState(t)
	output = "cleanup-failure"
	outputDir, tempDir, finalPath := createCombineOutput(t, output)

	cmd := failingHelperCommand(t)
	muxPathCh := make(chan string, 1)
	setCombineSeams(t, outputDir, combinePrepareSeam(t, cmd, muxPathCh, "new-partial"))

	msg := requireCombinePanic(t, combine)
	muxPath := <-muxPathCh

	assertCombineMuxTempPath(t, muxPath, finalPath)
	if _, err := os.Stat(tempDir); err != nil {
		t.Errorf("failed combine removed intermediate dir needed for recovery: %v", err)
	}
	data, err := os.ReadFile(muxPath)
	if err != nil {
		t.Fatalf("failed combine removed mux output %q: %v", muxPath, err)
	}
	if string(data) != "new-partial" {
		t.Errorf("kept mux output content = %q, want %q", string(data), "new-partial")
	}
	if !strings.Contains(msg, tempDir) || !strings.Contains(msg, muxPath) {
		t.Errorf("failure panic %q does not mention retained paths %q and %q", msg, tempDir, muxPath)
	}
	assertCombineFinalContent(t, finalPath, "existing-complete")
}

func TestCombinePrepareFailureKeepsIntermediatesAndRemovesPart(t *testing.T) {
	saveFFmpegStopState(t)
	output = "cleanup-prepare-failure"
	outputDir, tempDir, finalPath := createCombineOutput(t, output)

	setCombineSeams(t, outputDir, func(options ...string) (*exec.Cmd, error) {
		return nil, errors.New("ffmpeg unavailable")
	})

	func() {
		defer func() {
			if recover() == nil {
				t.Error("combine did not panic when prepare failed")
			}
		}()
		combine()
	}()

	if _, err := os.Stat(tempDir); err != nil {
		t.Errorf("combine with failed prepare removed intermediate dir: %v", err)
	}
	assertCombinePartFilesGone(t, outputDir)
	assertCombineFinalContent(t, finalPath, "existing-complete")
}

func TestCombineStartFailurePanicsAndKeepsIntermediates(t *testing.T) {
	saveFFmpegStopState(t)
	output = "cleanup-start-failure"
	outputDir, tempDir, finalPath := createCombineOutput(t, output)

	missingExecutable := filepath.Join(t.TempDir(), "missing-ffmpeg")
	cmd := exec.Command(missingExecutable)
	muxPathCh := make(chan string, 1)
	setCombineSeams(t, outputDir, combinePrepareSeam(t, cmd, muxPathCh, "new-partial"))

	requireCombinePanic(t, combine)
	muxPath := <-muxPathCh

	assertCombineMuxTempPath(t, muxPath, finalPath)
	if cmd.ProcessState != nil {
		t.Error("combine reported a process state for an ffmpeg that failed to start")
	}
	if _, err := os.Stat(tempDir); err != nil {
		t.Errorf("combine with failed start removed intermediate dir: %v", err)
	}
	if _, err := os.Stat(muxPath); !os.IsNotExist(err) {
		t.Errorf("combine with failed start left empty placeholder behind (stat err=%v)", err)
	}
	assertCombinePartFilesGone(t, outputDir)
	assertCombineFinalContent(t, finalPath, "existing-complete")
}

func TestCombineRenameRetriesTransientFailure(t *testing.T) {
	saveFFmpegStopState(t)
	output = "cleanup-rename-retry"
	outputDir, tempDir, finalPath := createCombineOutput(t, output)

	cmd := immediateHelperCommand(t)
	muxPathCh := make(chan string, 1)
	setCombineSeams(t, outputDir, combinePrepareSeam(t, cmd, muxPathCh, "new-complete"))

	ffmpegRenameAttempts = 5
	ffmpegRenameRetryDelay = 0
	calls := 0
	renameMuxOutput = func(from, to string) error {
		calls++
		if calls < 3 {
			return errors.New("simulated transient lock")
		}
		return os.Rename(from, to)
	}

	combine()
	<-muxPathCh

	if calls != 3 {
		t.Errorf("rename attempts = %d, want 3 (2 transient failures then success)", calls)
	}
	if _, err := os.Stat(tempDir); !os.IsNotExist(err) {
		t.Errorf("successful rename after retries left intermediate dir behind (stat err=%v)", err)
	}
	assertCombineFinalContent(t, finalPath, "new-complete")
}

func TestCombineRenameFailureKeepsCompletedPartAndIntermediates(t *testing.T) {
	saveFFmpegStopState(t)
	output = "cleanup-rename-failure"
	outputDir, tempDir, finalPath := createCombineOutput(t, output)

	cmd := immediateHelperCommand(t)
	muxPathCh := make(chan string, 1)
	setCombineSeams(t, outputDir, combinePrepareSeam(t, cmd, muxPathCh, "new-complete"))

	ffmpegRenameAttempts = 4
	ffmpegRenameRetryDelay = 0
	calls := 0
	renameMuxOutput = func(from, to string) error {
		calls++
		return errors.New("simulated destination lock")
	}

	msg := requireCombinePanic(t, combine)
	muxPath := <-muxPathCh

	if calls != 4 {
		t.Errorf("rename attempts = %d, want 4", calls)
	}
	assertCombineMuxTempPath(t, muxPath, finalPath)
	data, err := os.ReadFile(muxPath)
	if err != nil {
		t.Fatalf("rename failure removed completed mux output: %v", err)
	}
	if string(data) != "new-complete" {
		t.Errorf("kept part content = %q, want %q", string(data), "new-complete")
	}
	if _, err := os.Stat(tempDir); err != nil {
		t.Errorf("rename failure removed intermediate dir: %v", err)
	}
	if !strings.Contains(msg, muxPath) || !strings.Contains(msg, tempDir) {
		t.Errorf("rename panic %q does not mention retained paths %q and %q", msg, muxPath, tempDir)
	}
	assertCombineFinalContent(t, finalPath, "existing-complete")
}
