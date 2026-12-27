//go:build windows

package launcher

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

func TestWindowsDanserJobHelper(t *testing.T) {
	if os.Getenv("DANSER_TEST_WINDOWS_JOB_HELPER") != "1" {
		return
	}
	time.Sleep(30 * time.Second)
}

func TestDanserJobLifecycleAndTerminate(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestWindowsDanserJobHelper$")
	cmd.Env = append(os.Environ(), "DANSER_TEST_WINDOWS_JOB_HELPER=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := false
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		releaseDanserJob(cmd)
		if !waited {
			_ = cmd.Wait()
		}
	})

	if err := registerDanserJob(cmd); err != nil {
		t.Fatalf("registerDanserJob failed: %v", err)
	}
	// Registering the same command twice is a no-op.
	if err := registerDanserJob(cmd); err != nil {
		t.Fatalf("second registerDanserJob failed: %v", err)
	}

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	killDanserProcessTree(cmd)
	select {
	case err := <-waitCh:
		waited = true
		if err == nil {
			t.Fatal("cmd.Wait returned nil for terminated job member")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("job member did not exit after TerminateJobObject")
	}

	// releaseDanserJob must be idempotent and remove the registry entry.
	releaseDanserJob(cmd)
	releaseDanserJob(cmd)
	danserJobHandles.Lock()
	_, exists := danserJobHandles.m[cmd]
	danserJobHandles.Unlock()
	if exists {
		t.Fatal("releaseDanserJob left command in registry")
	}
}

func TestDanserJobHelpersValidateNil(t *testing.T) {
	if err := registerDanserJob(nil); err == nil {
		t.Fatal("registerDanserJob(nil) returned nil error")
	}
	// Must be safe no-ops.
	releaseDanserJob(nil)
	killDanserProcessTree(nil)
}

func TestWindowsLauncherTerminationSignals(t *testing.T) {
	want := []os.Signal{os.Interrupt, syscall.SIGTERM}
	for _, expected := range want {
		found := false
		for _, sig := range launcherTerminationSignals {
			if sig == expected {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("launcherTerminationSignals = %v, missing %v", launcherTerminationSignals, expected)
		}
	}
}
