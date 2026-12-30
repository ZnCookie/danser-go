//go:build !windows

package ffmpeg

import (
	"errors"
	"os"
)

// isClosedCaptureFileErr reports whether err indicates a closed os.File handle.
func isClosedCaptureFileErr(err error) bool {
	return errors.Is(err, os.ErrClosed)
}
