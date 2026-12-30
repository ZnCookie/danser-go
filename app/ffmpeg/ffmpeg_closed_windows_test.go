//go:build windows

package ffmpeg

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// isClosedCaptureFileErr reports whether err indicates a closed os.File handle.
// On Windows, os.(*File).Stat() calls GetFileType on the handle and returns
// ERROR_INVALID_HANDLE, which syscall.Errno.Is does not map to os.ErrClosed
// (only Unix EBADF maps to os.ErrClosed).
func isClosedCaptureFileErr(err error) bool {
	return errors.Is(err, os.ErrClosed) || errors.Is(err, windows.ERROR_INVALID_HANDLE)
}
