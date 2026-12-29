//go:build linux || darwin

package launcher

import (
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"
)

const (
	envLauncherSignalHelper   = "DANSER_TEST_LAUNCHER_SIGNAL_HELPER"
	envLauncherSignalChild    = "DANSER_TEST_LAUNCHER_SIGNAL_CHILD"
	envLauncherSignalReady    = "DANSER_TEST_LAUNCHER_SIGNAL_READY"
	envLauncherSignalChildPID = "DANSER_TEST_LAUNCHER_SIGNAL_CHILD_PID"
)

func TestLauncherSignalChild(t *testing.T) {
	if os.Getenv(envLauncherSignalChild) != "1" {
		return
	}

	time.Sleep(30 * time.Second)
}

func TestLauncherSignalHelper(t *testing.T) {
	if os.Getenv(envLauncherSignalHelper) != "1" {
		return
	}

	readyFile := os.Getenv(envLauncherSignalReady)
	childPIDFile := os.Getenv(envLauncherSignalChildPID)

	child := exec.Command(os.Args[0], "-test.run=^TestLauncherSignalChild$")
	child.Env = append(os.Environ(), envLauncherSignalChild+"=1")
	prepareDanserCmd(child)
	if err := child.Start(); err != nil {
		os.Exit(2)
	}
	if childPIDFile != "" {
		_ = os.WriteFile(childPIDFile, []byte(strconv.Itoa(child.Process.Pid)), 0600)
	}

	l := &launcher{danserCmd: child, activeChildCmd: child}
	stop := installLauncherSignalHandler(l.signalTerminate)
	defer stop()

	if readyFile != "" {
		_ = os.WriteFile(readyFile, []byte("ready"), 0600)
	}

	time.Sleep(30 * time.Second)
	os.Exit(0)
}

func TestLauncherSignalKillsChildTreeAndTerminatesBySignal(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			testLauncherSignalTerminates(t, sig)
		})
	}
}

func testLauncherSignalTerminates(t *testing.T, sig syscall.Signal) {
	dir := t.TempDir()
	readyFile := filepath.Join(dir, "ready")
	childPIDFile := filepath.Join(dir, "child.pid")
	cmd := exec.Command(os.Args[0], "-test.run=^TestLauncherSignalHelper$")
	cmd.Env = append(os.Environ(),
		envLauncherSignalHelper+"=1",
		envLauncherSignalReady+"="+readyFile,
		envLauncherSignalChildPID+"="+childPIDFile,
	)
	// Some CI runners and shells ignore SIGHUP/SIGINT (SIG_IGN), which execve
	// preserves. Temporarily catching sig resets it to SIG_DFL across execve so
	// the helper always sees the default disposition. Do this unconditionally:
	// signal.Notify clears Go's internal ignored flag and signal.Stop does not
	// restore it, so signal.Ignored can return false on later runs even though
	// the inherited disposition is still SIG_IGN.
	resetCh := make(chan os.Signal, 1)
	signal.Notify(resetCh, sig)
	defer signal.Stop(resetCh)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	signal.Stop(resetCh)

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()
	waited := false
	childPID := 0
	t.Cleanup(func() {
		if childPID == 0 {
			childPID = readPIDFileValue(childPIDFile)
		}
		if childPID > 0 {
			_ = syscall.Kill(childPID, syscall.SIGKILL)
		}
		if waited {
			return
		}
		_ = cmd.Process.Kill()
		select {
		case <-waitCh:
		case <-time.After(2 * time.Second):
			t.Error("signal helper did not exit during cleanup")
		}
	})

	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(readyFile); err == nil {
			if pid := readPIDFileValue(childPIDFile); pid > 0 {
				childPID = pid
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("signal helper child did not become ready")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !processAlive(childPID) {
		t.Fatalf("helper child %d is not running before signal", childPID)
	}

	if err := syscall.Kill(cmd.Process.Pid, sig); err != nil {
		t.Fatal(err)
	}

	var waitErr error
	select {
	case waitErr = <-waitCh:
		waited = true
	case <-time.After(5 * time.Second):
		t.Fatalf("signal helper did not terminate after %s", sig)
	}

	var exitErr *exec.ExitError
	if !errors.As(waitErr, &exitErr) {
		t.Fatalf("signal helper Wait error = %v, want signal termination", waitErr)
	}
	status, ok := exitErr.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() || status.Signal() != sig {
		t.Fatalf("signal helper exit = %v, want %s signal status", waitErr, sig)
	}

	deadline = time.Now().Add(3 * time.Second)
	for processAlive(childPID) {
		if time.Now().After(deadline) {
			t.Fatalf("helper child %d is still running after launcher signal", childPID)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestLauncherSignalIgnoredHelper(t *testing.T) {
	if os.Getenv("DANSER_TEST_SIGNAL_IGNORED_HELPER") != "1" {
		return
	}

	// Simulate an inherited SIG_IGN disposition (such as nohup for SIGHUP).
	// signal.Ignore also sets Go's signal.Ignored bookkeeping bit.
	signal.Ignore(syscall.SIGHUP)
	defer signal.Reset(syscall.SIGHUP)

	stop := installLauncherSignalHandler(func() {})
	defer stop()

	if readyFile := os.Getenv("DANSER_TEST_SIGNAL_IGNORED_READY"); readyFile != "" {
		_ = os.WriteFile(readyFile, []byte("ready"), 0600)
	}
	time.Sleep(30 * time.Second)
	os.Exit(0)
}

func TestInstallLauncherSignalHandlerPreservesIgnoredSIGHUP(t *testing.T) {
	readyFile := filepath.Join(t.TempDir(), "ready")
	cmd := exec.Command(os.Args[0], "-test.run=^TestLauncherSignalIgnoredHelper$")
	cmd.Env = append(os.Environ(),
		"DANSER_TEST_SIGNAL_IGNORED_HELPER=1",
		"DANSER_TEST_SIGNAL_IGNORED_READY="+readyFile,
	)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()
	waited := false
	t.Cleanup(func() {
		if waited {
			return
		}
		_ = cmd.Process.Kill()
		select {
		case <-waitCh:
		case <-time.After(2 * time.Second):
			t.Error("ignored-signal helper did not exit during cleanup")
		}
	})

	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(readyFile); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("ignored-signal helper did not become ready")
		}
		time.Sleep(10 * time.Millisecond)
	}

	if err := syscall.Kill(cmd.Process.Pid, syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-waitCh:
		waited = true
		t.Fatalf("helper terminated on ignored SIGHUP: %v", err)
	case <-time.After(150 * time.Millisecond):
	}

	// SIGTERM was not ignored, so it must still be handled and re-raised with
	// real signal exit status (not the 128+sig fallback exit code).
	if err := syscall.Kill(cmd.Process.Pid, syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	var waitErr error
	select {
	case waitErr = <-waitCh:
		waited = true
	case <-time.After(5 * time.Second):
		t.Fatal("helper did not terminate after SIGTERM")
	}

	var exitErr *exec.ExitError
	if !errors.As(waitErr, &exitErr) {
		t.Fatalf("helper Wait error = %v, want signal termination", waitErr)
	}
	status, ok := exitErr.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() || status.Signal() != syscall.SIGTERM {
		t.Fatalf("helper exit = %v, want SIGTERM signal status", waitErr)
	}
}

func TestInstallLauncherSignalHandlerStopIsIdempotent(t *testing.T) {
	stop1 := installLauncherSignalHandler(func() {})
	stop1()
	stop1()

	stop2 := installLauncherSignalHandler(func() {})
	stop2()
	stop2()
}
