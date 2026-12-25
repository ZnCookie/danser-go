//go:build windows

package realm

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// toWindowsLongPath prefixes absolute paths approaching MAX_PATH with \\?\
// (or \\?\UNC\ for UNC paths) so CreateFile works without system LongPathsEnabled.
func toWindowsLongPath(path string) string {
	if strings.HasPrefix(path, `\\?\`) || strings.HasPrefix(path, `\\.\`) {
		return path
	}
	abs, err := filepath.Abs(path)
	if err != nil || len(abs) < 248 {
		return path
	}
	if strings.HasPrefix(abs, `\\`) {
		return `\\?\UNC\` + strings.TrimPrefix(abs, `\\`)
	}
	return `\\?\` + abs
}

// openReadOnly opens path for reading while allowing concurrent readers,
// writers, and deletes/renames so a live osu!lazer client.realm can be read
// without blocking Realm commits.
func openReadOnly(path string) (*os.File, error) {
	p, err := syscall.UTF16PtrFromString(toWindowsLongPath(path))
	if err != nil {
		return nil, err
	}
	const shareMode = syscall.FILE_SHARE_READ | syscall.FILE_SHARE_WRITE | syscall.FILE_SHARE_DELETE
	h, err := syscall.CreateFile(
		p,
		syscall.GENERIC_READ,
		shareMode,
		nil,
		syscall.OPEN_EXISTING,
		syscall.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}
