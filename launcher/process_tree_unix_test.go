//go:build linux

package launcher

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestKillDanserProcessTreeHelper(t *testing.T) {
	if os.Getenv("DANSER_TEST_PROCESS_TREE_HELPER") != "1" {
		return
	}

	pidFile := os.Getenv("DANSER_TEST_PROCESS_TREE_PIDFILE")
	grandchild := exec.Command(os.Args[0], "-test.run=^TestKillDanserProcessTreeGrandchild$")
	grandchild.Env = append(os.Environ(), "DANSER_TEST_PROCESS_TREE_GRANDCHILD=1")
	if err := grandchild.Start(); err != nil {
		os.Exit(2)
	}
	if pidFile != "" {
		_ = os.WriteFile(pidFile, []byte(strconv.Itoa(grandchild.Process.Pid)), 0600)
	}

	time.Sleep(30 * time.Second)
	os.Exit(0)
}

func TestKillDanserProcessTreeGrandchild(t *testing.T) {
	if os.Getenv("DANSER_TEST_PROCESS_TREE_GRANDCHILD") != "1" {
		return
	}

	time.Sleep(30 * time.Second)
}

func readPIDFileValue(pidFile string) int {
	data, err := os.ReadFile(pidFile)
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return 0
	}
	return pid
}

func readPIDFile(t *testing.T, pidFile string) int {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)
	for {
		if pid := readPIDFileValue(pidFile); pid > 0 {
			return pid
		}
		if time.Now().After(deadline) {
			t.Fatalf("grandchild pid file %s was not written", pidFile)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// processAlive reports whether pid is still running. A killed child that is
// reparented to init may linger briefly as a zombie until reaped, which counts
// as exited here.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	if err := syscall.Kill(pid, 0); err != nil {
		return err == syscall.EPERM
	}
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	s := string(stat)
	if idx := strings.LastIndexByte(s, ')'); idx >= 0 {
		fields := strings.Fields(s[idx+1:])
		if len(fields) > 0 && fields[0] == "Z" {
			return false
		}
	}
	return true
}

func TestKillDanserProcessTreeKillsGrandchildren(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
	cmd := exec.Command(os.Args[0], "-test.run=^TestKillDanserProcessTreeHelper$")
	cmd.Env = append(os.Environ(),
		"DANSER_TEST_PROCESS_TREE_HELPER=1",
		"DANSER_TEST_PROCESS_TREE_PIDFILE="+pidFile,
	)
	prepareDanserCmd(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	waitDone := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(waitDone)
	}()
	t.Cleanup(func() {
		select {
		case <-waitDone:
			return
		default:
		}
		killDanserProcessTree(cmd)
		select {
		case <-waitDone:
		case <-time.After(2 * time.Second):
			t.Error("helper process did not exit during cleanup")
		}
	})

	grandchildPID := readPIDFile(t, pidFile)
	if !processAlive(grandchildPID) {
		t.Fatalf("grandchild %d is not running before kill", grandchildPID)
	}

	l := &launcher{danserCmd: cmd}
	if !l.killDanser(cmd) {
		t.Fatal("killDanser returned false for matching cmd")
	}

	select {
	case <-waitDone:
	case <-time.After(3 * time.Second):
		t.Fatal("killed helper process did not exit")
	}

	deadline := time.Now().Add(3 * time.Second)
	for processAlive(grandchildPID) {
		if time.Now().After(deadline) {
			t.Fatalf("grandchild %d is still running after process tree kill", grandchildPID)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestKillDanserSkipsSignalForReapedCommand(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	prepareDanserCmd(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		killDanserProcessTree(cmd)
		_ = cmd.Wait()
	})

	l := &launcher{danserCmd: cmd}
	l.markDanserCmdReaped(cmd)
	if !l.killDanser(cmd) {
		t.Fatal("killDanser returned false for reaped matching cmd")
	}

	l.recordMu.Lock()
	canceled := l.danserCanceled
	l.recordMu.Unlock()
	if !canceled {
		t.Fatal("killDanser did not mark reaped command as canceled")
	}

	time.Sleep(50 * time.Millisecond)
	if !processAlive(cmd.Process.Pid) {
		t.Fatal("killDanser signaled a reaped command's PID")
	}
}

func TestKillDanserProcessTreeFallsBackForNonGroupLeader(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	// Deliberately do not call prepareDanserCmd: cmd shares the test process's
	// process group and Getpgid(pid) != pid. killDanserProcessTree must fall back
	// to cmd.Process.Kill instead of signaling a negative group ID.
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		select {
		case <-waitCh:
		case <-time.After(2 * time.Second):
		}
	})

	killDanserProcessTree(cmd)
	select {
	case <-waitCh:
	case <-time.After(3 * time.Second):
		t.Fatal("non-group-leader child was not killed by fallback Process.Kill")
	}
}

func TestIsDanserExitOK(t *testing.T) {
	cases := []struct {
		name           string
		waitErr        error
		processSuccess bool
		want           bool
	}{
		{name: "nil wait error", waitErr: nil, processSuccess: true, want: true},
		{name: "nil wait error but state not successful", waitErr: nil, processSuccess: false, want: false},
		{name: "wait delay after clean exit", waitErr: exec.ErrWaitDelay, processSuccess: true, want: true},
		{name: "wait delay without successful state", waitErr: exec.ErrWaitDelay, processSuccess: false, want: false},
		{name: "wrapped wait delay after clean exit", waitErr: fmt.Errorf("wait: %w", exec.ErrWaitDelay), processSuccess: true, want: true},
		{name: "process exit error", waitErr: errors.New("exit status 1"), processSuccess: false, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isDanserExitOK(tc.waitErr, tc.processSuccess); got != tc.want {
				t.Fatalf("isDanserExitOK(%v, %v) = %v, want %v", tc.waitErr, tc.processSuccess, got, tc.want)
			}
		})
	}
}

func TestDanserWaitDelayGrandchild(t *testing.T) {
	if os.Getenv("DANSER_TEST_WAIT_DELAY_GRANDCHILD") != "1" {
		return
	}
	time.Sleep(30 * time.Second)
}

func TestDanserWaitDelayHelper(t *testing.T) {
	if os.Getenv("DANSER_TEST_WAIT_DELAY_HELPER") != "1" {
		return
	}

	grandchild := exec.Command(os.Args[0], "-test.run=^TestDanserWaitDelayGrandchild$")
	grandchild.Env = append(os.Environ(), "DANSER_TEST_WAIT_DELAY_GRANDCHILD=1")
	// Hold the parent's stdout pipe open after this helper exits with status 0.
	grandchild.Stdout = os.Stdout
	if err := grandchild.Start(); err != nil {
		os.Exit(2)
	}
	if pidFile := os.Getenv("DANSER_TEST_WAIT_DELAY_PIDFILE"); pidFile != "" {
		_ = os.WriteFile(pidFile, []byte(strconv.Itoa(grandchild.Process.Pid)), 0600)
	}
	os.Exit(0)
}

func TestDanserWaitDelayBoundsInheritedStdoutHold(t *testing.T) {
	oldDelay := danserWaitDelay
	danserWaitDelay = 200 * time.Millisecond
	t.Cleanup(func() {
		danserWaitDelay = oldDelay
	})

	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
	cmd := exec.Command(os.Args[0], "-test.run=^TestDanserWaitDelayHelper$")
	cmd.Env = append(os.Environ(),
		"DANSER_TEST_WAIT_DELAY_HELPER=1",
		"DANSER_TEST_WAIT_DELAY_PIDFILE="+pidFile,
	)
	// Non-*os.File Stdout makes os/exec use an I/O copy goroutine.
	cmd.Stdout = io.Discard
	cmd.WaitDelay = danserWaitDelay
	prepareDanserCmd(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()
	waited := false
	grandchildPID := 0
	t.Cleanup(func() {
		if grandchildPID == 0 {
			grandchildPID = readPIDFileValue(pidFile)
		}
		if grandchildPID > 0 {
			_ = syscall.Kill(grandchildPID, syscall.SIGKILL)
		}
		if waited {
			return
		}
		killDanserProcessTree(cmd)
		select {
		case <-waitCh:
		case <-time.After(2 * time.Second):
			t.Error("WaitDelay helper did not exit during cleanup")
		}
	})

	grandchildPID = readPIDFile(t, pidFile)
	start := time.Now()
	var waitErr error
	select {
	case waitErr = <-waitCh:
		waited = true
	case <-time.After(5 * time.Second):
		t.Fatal("cmd.Wait blocked past WaitDelay while grandchild held stdout open")
	}

	if !errors.Is(waitErr, exec.ErrWaitDelay) {
		t.Fatalf("cmd.Wait error = %v, want exec.ErrWaitDelay", waitErr)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("cmd.Wait took %v to honor WaitDelay %v", elapsed, danserWaitDelay)
	}
	if cmd.ProcessState == nil || !cmd.ProcessState.Success() {
		t.Fatalf("ProcessState = %v, want successful direct child exit", cmd.ProcessState)
	}
	if !isDanserExitOK(waitErr, cmd.ProcessState.Success()) {
		t.Fatalf("isDanserExitOK(ErrWaitDelay after exit 0) = false, want true")
	}
}
