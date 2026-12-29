package i18n

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	commandOutputHelperEnv  = "DANSER_I18N_COMMAND_OUTPUT_HELPER"
	commandOutputHelperMode = "DANSER_I18N_COMMAND_OUTPUT_MODE"
	commandOutputHelperSize = "DANSER_I18N_COMMAND_OUTPUT_SIZE"
	commandOutputPattern    = "0123456789abcdef"
)

// TestCommandOutputHelper is launched as a subprocess by the
// readCommandOutputLimited tests; it exits without running the test harness so
// stdout contains only the requested bytes.
func TestCommandOutputHelper(t *testing.T) {
	if os.Getenv(commandOutputHelperEnv) != "1" {
		return
	}

	switch os.Getenv(commandOutputHelperMode) {
	case "bytes":
		size, err := strconv.Atoi(os.Getenv(commandOutputHelperSize))
		if err != nil || size < 0 {
			os.Exit(2)
		}
		_, _ = os.Stdout.Write(bytes.Repeat([]byte(commandOutputPattern), (size+len(commandOutputPattern)-1)/len(commandOutputPattern))[:size])
	case "text":
		_, _ = os.Stdout.WriteString("hello")
	case "fail":
		os.Exit(7)
	case "hang":
		time.Sleep(10 * time.Second)
	}

	os.Exit(0)
}

func TestReadCommandOutputLimited(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable() failed: %v", err)
	}

	run := func(t *testing.T, mode string, size int, limit int64) ([]byte, error) {
		t.Helper()

		t.Setenv(commandOutputHelperEnv, "1")
		t.Setenv(commandOutputHelperMode, mode)
		t.Setenv(commandOutputHelperSize, strconv.Itoa(size))

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		return readCommandOutputLimited(ctx, exe, []string{"-test.run=^TestCommandOutputHelper$"}, limit)
	}

	t.Run("small output is returned unchanged", func(t *testing.T) {
		out, err := run(t, "text", 0, 32)
		if err != nil {
			t.Fatalf("readCommandOutputLimited() error = %v", err)
		}
		if string(out) != "hello" {
			t.Fatalf("readCommandOutputLimited() = %q, want %q", out, "hello")
		}
	})

	t.Run("oversized output keeps prefix and does not fail with SIGPIPE", func(t *testing.T) {
		const limit = 32
		out, err := run(t, "bytes", 1<<20, limit)
		if err != nil {
			t.Fatalf("readCommandOutputLimited() error = %v", err)
		}
		want := strings.Repeat(commandOutputPattern, 2)
		if string(out) != want {
			t.Fatalf("readCommandOutputLimited() = %q, want %q", out, want)
		}
	})

	t.Run("zero limit returns no output but drains the child", func(t *testing.T) {
		out, err := run(t, "bytes", 1<<20, 0)
		if err != nil {
			t.Fatalf("readCommandOutputLimited() error = %v", err)
		}
		if len(out) != 0 {
			t.Fatalf("readCommandOutputLimited() = %d bytes, want 0", len(out))
		}
	})

	t.Run("negative limit is treated as zero", func(t *testing.T) {
		out, err := run(t, "text", 0, -1)
		if err != nil {
			t.Fatalf("readCommandOutputLimited() error = %v", err)
		}
		if len(out) != 0 {
			t.Fatalf("readCommandOutputLimited() = %d bytes, want 0", len(out))
		}
	})

	t.Run("non-zero exit returns an error", func(t *testing.T) {
		out, err := run(t, "fail", 0, 32)
		if err == nil {
			t.Fatal("readCommandOutputLimited() error = nil, want non-nil")
		}
		if out != nil {
			t.Fatalf("readCommandOutputLimited() = %q, want nil", out)
		}
	})
}

func TestReadCommandOutputLimitedTimeoutWithDescendant(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("/bin/sh is not available on Windows")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	// The direct child exits immediately, but the background descendant keeps
	// stdout's write end open for 2s so the pipe never reaches EOF on its own.
	start := time.Now()
	out, err := readCommandOutputLimited(ctx, "/bin/sh", []string{"-c", "(sleep 2) & exit 0"}, 64)
	elapsed := time.Since(start)
	t.Logf("readCommandOutputLimited() took %v", elapsed)

	if elapsed >= time.Second {
		t.Fatalf("readCommandOutputLimited() took %v, want < 1s", elapsed)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("readCommandOutputLimited() error = %v, want context.DeadlineExceeded", err)
	}
	if out != nil {
		t.Fatalf("readCommandOutputLimited() = %q, want nil", out)
	}
}

func TestCommandOutputResult(t *testing.T) {
	readFailure := errors.New("read failed")
	waitFailure := errors.New("exit status 1")
	pipeClosed := errors.New("file already closed")
	ctxDone := context.DeadlineExceeded
	complete := []byte("done")

	cases := []struct {
		name      string
		out       []byte
		ctxErr    error
		readErr   error
		waitErr   error
		wantOut   string
		wantErrIs error
	}{
		{name: "success before ctx expiry", out: complete, ctxErr: ctxDone, wantOut: "done"},
		{name: "ctx closes pipe", ctxErr: ctxDone, readErr: pipeClosed, wantErrIs: ctxDone},
		{name: "ctx kills process", ctxErr: ctxDone, waitErr: errors.New("signal: killed"), wantErrIs: ctxDone},
		{name: "read error before wait error", readErr: readFailure, waitErr: waitFailure, wantErrIs: readFailure},
		{name: "non-zero exit", waitErr: waitFailure, wantErrIs: waitFailure},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotOut, gotErr := commandOutputResult(tc.out, tc.ctxErr, tc.readErr, tc.waitErr)
			if !errors.Is(gotErr, tc.wantErrIs) {
				t.Fatalf("error = %v, want %v", gotErr, tc.wantErrIs)
			}
			if string(gotOut) != tc.wantOut {
				t.Fatalf("out = %q, want %q", gotOut, tc.wantOut)
			}
		})
	}
}

func TestCommandOutputResultPrefersNormalNonZeroExitOverCtxError(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable() failed: %v", err)
	}

	t.Setenv(commandOutputHelperEnv, "1")
	t.Setenv(commandOutputHelperMode, "fail")
	failErr := exec.Command(exe, "-test.run=^TestCommandOutputHelper$").Run()
	var exitErr *exec.ExitError
	if !errors.As(failErr, &exitErr) {
		t.Fatalf("expected *exec.ExitError from helper, got %v", failErr)
	}

	gotOut, gotErr := commandOutputResult([]byte("partial"), context.DeadlineExceeded, nil, failErr)
	if runtime.GOOS == "windows" {
		// Windows cannot distinguish a normal non-zero exit from TerminateProcess
		// via ProcessState.Exited(), so ctxErr is preferred there.
		if !errors.Is(gotErr, context.DeadlineExceeded) {
			t.Fatalf("commandOutputResult() error = %v, want context.DeadlineExceeded on Windows", gotErr)
		}
	} else if !errors.Is(gotErr, failErr) || errors.Is(gotErr, context.DeadlineExceeded) {
		t.Fatalf("commandOutputResult() error = %v, want original wait error %v", gotErr, failErr)
	}
	if string(gotOut) != "" {
		t.Fatalf("commandOutputResult() out = %q, want empty", gotOut)
	}

	// If the process was killed by the context (not a normal exit), prefer ctxErr.
	t.Setenv(commandOutputHelperMode, "hang")
	ctx, cancel := context.WithCancel(context.Background())
	killCmd := exec.CommandContext(ctx, exe, "-test.run=^TestCommandOutputHelper$")
	if err := killCmd.Start(); err != nil {
		t.Fatalf("start helper: %v", err)
	}
	cancel()
	killErr := killCmd.Wait()
	if killErr == nil {
		t.Fatal("expected error from killed command")
	}
	_, gotErr = commandOutputResult(nil, context.Canceled, nil, killErr)
	if !errors.Is(gotErr, context.Canceled) {
		t.Fatalf("commandOutputResult() error = %v, want context.Canceled for killed process", gotErr)
	}
}

func TestReadCommandOutputLimitedTimeoutWhileChildRuns(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable() failed: %v", err)
	}

	t.Setenv(commandOutputHelperEnv, "1")
	t.Setenv(commandOutputHelperMode, "hang")

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	start := time.Now()
	out, err := readCommandOutputLimited(ctx, exe, []string{"-test.run=^TestCommandOutputHelper$"}, 64)
	elapsed := time.Since(start)

	if elapsed >= time.Second {
		t.Fatalf("readCommandOutputLimited() took %v, want < 1s", elapsed)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("readCommandOutputLimited() error = %v, want context.DeadlineExceeded", err)
	}
	if out != nil {
		t.Fatalf("readCommandOutputLimited() = %q, want nil", out)
	}
}
