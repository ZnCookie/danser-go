//go:build linux

package launcher

import (
	"fmt"
	"os"
	"strings"
	"syscall"
)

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
