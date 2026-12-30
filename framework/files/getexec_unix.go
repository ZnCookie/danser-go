//go:build !windows

package files

import (
	"os"

	"golang.org/x/sys/unix"
)

// hasExecPermission reports whether path resolves to a regular file that the
// current process can execute.
func hasExecPermission(path string) bool {
	d, err := os.Stat(path)
	if err != nil || !d.Mode().IsRegular() || d.Mode().Perm()&0o111 == 0 {
		return false
	}
	return unix.Access(path, unix.X_OK) == nil
}
