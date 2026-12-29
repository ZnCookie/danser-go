package i18n

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"runtime"
	"sync"
)

// readCommandOutputLimited runs name with args and returns at most limit bytes
// of stdout, bounded by ctx's deadline. Output beyond limit is drained instead
// of closing the pipe early, so the child does not die from SIGPIPE and the
// captured prefix remains valid.
func readCommandOutputLimited(ctx context.Context, name string, args []string, limit int64) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}

	if err := cmd.Start(); err != nil {
		return nil, err
	}

	// CommandContext kills only the direct child. Descendants may keep the
	// stdout write end open after that, so reads never see EOF; close the
	// parent's read end once ctx is done to unblock them.
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		select {
		case <-ctx.Done():
			_ = stdout.Close()
		case <-done:
		}
	}()
	stopWatcher := sync.OnceFunc(func() {
		close(done)
		<-stopped
	})
	defer stopWatcher()

	if limit < 0 {
		limit = 0
	}

	out, readErr := io.ReadAll(io.LimitReader(stdout, limit))
	if readErr == nil {
		_, readErr = io.Copy(io.Discard, stdout)
	}
	stopWatcher()
	waitErr := cmd.Wait()

	return commandOutputResult(out, ctx.Err(), readErr, waitErr)
}

func commandOutputResult(out []byte, ctxErr, readErr, waitErr error) ([]byte, error) {
	// A ctx timeout can surface as a closed-pipe read error; prefer ctx.Err()
	// then, but keep a fully completed result even if ctx expires right after.
	// If the child exited normally with a non-zero status and the context
	// merely expired by the time Wait returned, report the exit status rather
	// than masking it with ctxErr. Only prefer ctxErr when reading failed or
	// the process was not a normal exit (e.g. killed by CommandContext).
	// On Windows, ProcessState.Exited() always returns true (TerminateProcess
	// has no POSIX signal status), so it cannot distinguish a normal non-zero
	// exit from a context kill; keep preferring ctxErr there.
	if ctxErr != nil && (readErr != nil || waitErr != nil) {
		var exitErr *exec.ExitError
		normalNonZeroExit := readErr == nil && runtime.GOOS != "windows" &&
			errors.As(waitErr, &exitErr) &&
			exitErr.ProcessState != nil && exitErr.ProcessState.Exited()
		if !normalNonZeroExit {
			return nil, ctxErr
		}
		return nil, waitErr
	}
	if readErr != nil {
		return nil, readErr
	}
	if waitErr != nil {
		return nil, waitErr
	}

	return out, nil
}
