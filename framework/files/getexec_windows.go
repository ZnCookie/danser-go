//go:build windows

package files

import "os"

// hasExecPermission reports whether path resolves to a regular file with an
// execute permission bit set. On Windows, getLocalExecForOS uses exec.LookPath.
func hasExecPermission(path string) bool {
	d, err := os.Stat(path)
	if err != nil || !d.Mode().IsRegular() {
		return false
	}
	return d.Mode().Perm()&0o111 != 0
}
