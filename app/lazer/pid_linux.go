//go:build linux

package lazer

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// processStartToken returns the process start time in clock ticks since boot
// from /proc/<pid>/stat. The start time is stable for a process instance and
// changes when a PID is reused, so it identifies the original owner even when
// the PID is alive again. It returns ok=false when the token cannot be read.
func processStartToken(pid int) (token string, ok bool) {
	if pid <= 0 {
		return "", false
	}
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return "", false
	}
	stat := string(data)
	// The comm field (field 2) is parenthesized and may contain spaces or
	// parentheses, so resume parsing after its last closing parenthesis.
	endComm := strings.LastIndexByte(stat, ')')
	if endComm < 0 || endComm+1 >= len(stat) {
		return "", false
	}
	// Fields start at field 3 (state) after the comm field; starttime is
	// field 22 overall.
	const startTimeIndex = 22 - 3
	fields := strings.Fields(stat[endComm+1:])
	if len(fields) <= startTimeIndex {
		return "", false
	}
	token = fields[startTimeIndex]
	if _, err := strconv.ParseUint(token, 10, 64); err != nil {
		return "", false
	}
	return token, true
}
