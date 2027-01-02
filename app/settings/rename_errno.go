package settings

import (
	"errors"
	"syscall"
)

// Windows rename error codes. They are defined on every platform so the
// transient-error classification can be unit-tested on any host; only the
// Windows build uses them to classify real rename errors.
const (
	winErrorAccessDenied     syscall.Errno = 5
	winErrorSharingViolation syscall.Errno = 32
	winErrorLockViolation    syscall.Errno = 33
)

// isTransientRenameErrno reports whether errno is a transient Windows rename
// conflict. ERROR_ACCESS_DENIED is retried because external editors, sync
// clients, and antivirus scanners briefly deny access while holding the target
// file open; retries are finite, so persistent denials are still reported.
func isTransientRenameErrno(errno syscall.Errno) bool {
	switch errno {
	case winErrorAccessDenied, winErrorSharingViolation, winErrorLockViolation:
		return true
	default:
		return false
	}
}

// classifyRenameError extracts a syscall.Errno from err and reports whether it
// is a transient Windows rename conflict.
func classifyRenameError(err error) bool {
	if err == nil {
		return false
	}

	var errno syscall.Errno
	if errors.As(err, &errno) {
		return isTransientRenameErrno(errno)
	}

	return false
}
