//go:build windows

package lazer

import (
	"errors"
	"math"

	"golang.org/x/sys/windows"
)

const stillActiveExitCode = 259

// isProcessAlive reports whether pid appears to reference a live process and
// whether the liveness check produced a definitive answer.
func isProcessAlive(pid int) (alive bool, known bool) {
	if pid <= 0 {
		return false, false
	}
	if uint64(pid) > math.MaxUint32 {
		return false, true
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return false, true
		}
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			// Process exists but cannot be opened for query (e.g. elevated).
			return true, true
		}
		return false, false
	}
	defer windows.CloseHandle(h)

	var exitCode uint32
	if err := windows.GetExitCodeProcess(h, &exitCode); err != nil {
		return false, false
	}
	if exitCode == stillActiveExitCode {
		return true, true
	}
	return false, true
}
