//go:build windows

package lazer

import (
	"errors"
	"math"
	"strconv"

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

// processStartToken returns an identifier for the process instance behind pid
// so PID reuse can be distinguished from the original owner. The Windows
// creation time (100ns FILETIME ticks) is unique for a process instance. It
// returns ok=false when the token cannot be determined.
func processStartToken(pid int) (token string, ok bool) {
	if pid <= 0 || uint64(pid) > math.MaxUint32 {
		return "", false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return "", false
	}
	defer windows.CloseHandle(h)

	var creationTime, exitTime, kernelTime, userTime windows.Filetime
	if err := windows.GetProcessTimes(h, &creationTime, &exitTime, &kernelTime, &userTime); err != nil {
		return "", false
	}
	creation := uint64(creationTime.HighDateTime)<<32 | uint64(creationTime.LowDateTime)
	if creation == 0 {
		return "", false
	}
	return strconv.FormatUint(creation, 10), true
}
