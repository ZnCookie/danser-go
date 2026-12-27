//go:build windows

package launcher

import (
	"errors"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// prepareDanserCmd is a no-op on Windows. Process tree termination happens at
// cancel time through the Job Object (or taskkill fallback).
func prepareDanserCmd(cmd *exec.Cmd) {}

// danserJobHandles tracks one Job Object handle per running launch. Kernel calls
// on a registered handle are made while holding the mutex so releaseDanserJob
// cannot close a handle concurrently with TerminateJobObject.
var danserJobHandles = struct {
	sync.Mutex
	m map[*exec.Cmd]windows.Handle
}{m: make(map[*exec.Cmd]windows.Handle)}

// setJobKillOnClose configures JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE on job.
func setJobKillOnClose(job windows.Handle, enabled bool) error {
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	if enabled {
		info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	}
	_, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	)
	runtime.KeepAlive(&info)
	return err
}

// registerDanserJob creates a Job Object for cmd and assigns the child process
// to it. Children spawned by cmd after assignment inherit the Job Object, so
// descendants are tracked by kernel job membership rather than by a root PID
// that may exit and be reused. There is a small window between cmd.Start and
// AssignProcessToJobObject during which very early grandchildren are not in
// the Job Object; danser only starts FFmpeg after substantial startup work.
func registerDanserJob(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return errors.New("cannot register job for nil danser process")
	}

	danserJobHandles.Lock()
	defer danserJobHandles.Unlock()
	if _, exists := danserJobHandles.m[cmd]; exists {
		return nil
	}

	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	if err := setJobKillOnClose(job, true); err != nil {
		_ = windows.CloseHandle(job)
		return err
	}

	var assignErr error
	handleErr := cmd.Process.WithHandle(func(processHandle uintptr) {
		assignErr = windows.AssignProcessToJobObject(job, windows.Handle(processHandle))
	})
	if handleErr != nil || assignErr != nil {
		// Nothing was assigned on failure, so closing the empty Job Object is
		// safe and releases the handle.
		_ = windows.CloseHandle(job)
		if handleErr != nil {
			return handleErr
		}
		return assignErr
	}

	danserJobHandles.m[cmd] = job
	return nil
}

// releaseDanserJob releases the launch's Job Object handle after cmd.Wait has
// returned. KILL_ON_JOB_CLOSE is cleared first so closing our last reference
// never kills processes that legitimately outlived the root command (for
// example a quick-restart replacement danser that inherited stdout and stayed
// in the same Job Object). While the launcher is still running, the flag stays
// set so an abrupt launcher crash/kill closes all handles and cleans the tree.
func releaseDanserJob(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}

	danserJobHandles.Lock()
	defer danserJobHandles.Unlock()
	job, ok := danserJobHandles.m[cmd]
	if !ok {
		return
	}
	delete(danserJobHandles.m, cmd)

	if err := setJobKillOnClose(job, false); err != nil {
		log.Printf("Failed to clear KILL_ON_JOB_CLOSE before closing danser job handle: %v", err)
	}
	_ = windows.CloseHandle(job)
}

// killDanserProcessTree terminates danser and all processes in its Job Object.
// TerminateJobObject works even after the root danser process has exited, and
// does not depend on root PID lookup or process creation times. If no usable
// Job Object is registered, it falls back to taskkill /T (guarded by the live
// os.Process handle) and then to Process.Kill.
func killDanserProcessTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}

	danserJobHandles.Lock()
	job, ok := danserJobHandles.m[cmd]
	if ok {
		err := windows.TerminateJobObject(job, 1)
		danserJobHandles.Unlock()
		if err == nil {
			return
		}
		log.Printf("Failed to terminate danser job object: %v; falling back to taskkill.", err)
	} else {
		danserJobHandles.Unlock()
	}

	if pid := cmd.Process.Pid; pid > 0 {
		// WithHandle fails once Process.Wait/Release has released the process
		// handle, avoiding taskkill against a long-gone PID. Run taskkill while
		// still holding the handle so the PID cannot exit and be reused before
		// taskkill executes.
		taskkillOK := false
		_ = cmd.Process.WithHandle(func(uintptr) {
			killCmd := exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F")
			killCmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
			if err := killCmd.Run(); err == nil {
				taskkillOK = true
			}
		})
		if taskkillOK {
			return
		}
	}
	_ = cmd.Process.Kill()
}

var launcherTerminationSignals = []os.Signal{os.Interrupt, syscall.SIGTERM}

// installLauncherSignalHandler starts a goroutine that, on os.Interrupt or
// SIGTERM (Go's Windows runtime maps CTRL_CLOSE_EVENT / CTRL_LOGOFF_EVENT /
// CTRL_SHUTDOWN_EVENT to SIGTERM), kills the active child process tree and then
// terminates the launcher. It returns an idempotent function that stops listening.
func installLauncherSignalHandler(killChild func()) (stop func()) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, launcherTerminationSignals...)
	done := make(chan struct{})
	go func() {
		defer signal.Stop(ch)
		select {
		case sig := <-ch:
			handleLauncherSignal(sig, killChild, func(sig os.Signal) {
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

// terminateLauncherBySignal restores the default handler and terminates the
// launcher. Windows cannot re-raise os.Interrupt/SIGTERM with Unix-like signal
// exit status semantics, so exit with a nonzero status as the closest equivalent.
func terminateLauncherBySignal(sig os.Signal) {
	signal.Reset(sig)
	os.Exit(1)
}
