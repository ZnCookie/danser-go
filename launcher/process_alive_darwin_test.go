//go:build darwin

package launcher

import (
	"syscall"

	"golang.org/x/sys/unix"
)

// darwinProcessZombie is SZOMB from Darwin's <sys/proc.h>.
const darwinProcessZombie = 5

// processAlive reports whether pid is still running. A killed child that is
// reparented to launchd may linger briefly as a zombie until reaped, which
// counts as exited here.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	if err := syscall.Kill(pid, 0); err != nil {
		return err == syscall.EPERM
	}
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || info == nil {
		// The process passed the existence check above, so treat an
		// inconclusive sysctl as alive and let the caller retry.
		return true
	}
	return info.Proc.P_stat != darwinProcessZombie
}
