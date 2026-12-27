//go:build !windows

package launcher

import (
	"os"
	"os/exec"
	"os/signal"
	"sync"
	"syscall"
	"time"
)

// terminateSignalFallbackDelay bounds how long a re-raised signal may fail to
// terminate the process before we exit with the conventional 128+signal code.
const terminateSignalFallbackDelay = 2 * time.Second

// prepareDanserCmd puts danser into its own process group so canceling the
// launch can terminate danser together with its FFmpeg and helper children.
// The launcher itself stays in its original process group.
func prepareDanserCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// registerDanserJob and releaseDanserJob are no-ops on Unix, where process
// groups already provide kernel-tracked tree lifetime without PID lookup.
func registerDanserJob(cmd *exec.Cmd) error {
	return nil
}

func releaseDanserJob(cmd *exec.Cmd) {}

// killDanserProcessTree kills the process group created for danser. If the
// process is no longer its own process-group leader or the group kill fails, it
// falls back to killing the direct child process through os.Process (which is
// protected against PID reuse by pidfd/process handles where available).
func killDanserProcessTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if pid := cmd.Process.Pid; pid > 0 {
		// A bare Kill(-pid) would signal any group with PGID == pid even when
		// cmd was never placed in its own group. Verify cmd is a live group leader.
		if pgid, err := syscall.Getpgid(pid); err == nil && pgid == pid {
			if err := syscall.Kill(-pid, syscall.SIGKILL); err == nil {
				return
			}
		}
	}
	_ = cmd.Process.Kill()
}

var launcherTerminationSignals = []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP}

// installLauncherSignalHandler starts a goroutine that, on non-ignored
// SIGINT/SIGTERM/SIGHUP, kills the active child process tree and then re-raises
// the signal. Signals ignored on entry (for example SIGHUP under nohup) are left
// ignored so we neither override nohup semantics nor later Reset back to SIG_IGN
// and fail to terminate on a re-raised ignored signal.
func installLauncherSignalHandler(killChild func()) (stop func()) {
	signals := make([]os.Signal, 0, len(launcherTerminationSignals))
	for _, sig := range launcherTerminationSignals {
		if !signal.Ignored(sig) {
			signals = append(signals, sig)
		}
	}

	bufferSize := len(signals)
	if bufferSize == 0 {
		bufferSize = 1
	}
	ch := make(chan os.Signal, bufferSize)
	if len(signals) > 0 {
		signal.Notify(ch, signals...)
	}
	done := make(chan struct{})
	go func() {
		defer signal.Stop(ch)
		select {
		case sig := <-ch:
			handleLauncherSignal(sig, killChild, func(sig os.Signal) {
				// Stop every subscription on ch before re-raising so no other
				// termination signal is swallowed into an unread channel and
				// default dispositions are already active for subsequent ones.
				signal.Stop(ch)
				terminateLauncherBySignal(sig)
			})
		case <-done:
		}
	}()

	var stopOnce sync.Once
	return func() {
		stopOnce.Do(func() {
			signal.Stop(ch)
			close(done)
		})
	}
}

// terminateLauncherBySignal restores the pre-Notify disposition (SIG_DFL for
// signals that were not ignored or customized on entry) and re-sends sig to the
// launcher so it exits with signal status. A timed fallback covers a custom
// non-terminating disposition.
func terminateLauncherBySignal(sig os.Signal) {
	signal.Reset(sig)
	s, ok := sig.(syscall.Signal)
	if !ok {
		os.Exit(1)
	}
	exitCode := 128 + int(s)
	if err := syscall.Kill(os.Getpid(), s); err != nil {
		os.Exit(exitCode)
	}

	// Wait briefly for normal signal termination; if a non-fatal custom handler
	// returned instead of killing us, exit without hanging indefinitely. The
	// timer never fires when the signal terminates the process, so it cannot
	// replace signal exit status during normal operation.
	<-time.After(terminateSignalFallbackDelay)
	os.Exit(exitCode)
}
