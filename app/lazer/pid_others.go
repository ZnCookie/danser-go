//go:build !windows

package lazer

import (
	"errors"
	"syscall"
)

// isProcessAlive reports whether pid appears to reference a live process and
// whether the liveness check produced a definitive answer.
func isProcessAlive(pid int) (alive bool, known bool) {
	if pid <= 0 {
		return false, false
	}
	err := syscall.Kill(pid, 0)
	switch {
	case err == nil, errors.Is(err, syscall.EPERM):
		return true, true
	case errors.Is(err, syscall.ESRCH):
		return false, true
	default:
		return false, false
	}
}
