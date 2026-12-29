//go:build linux

package files

import (
	"os"

	"golang.org/x/sys/unix"
)

type namedPipeHandle struct {
	file *os.File
}

// openNamedPipeHandle opens the FIFO and grows its buffer to 64 KiB via
// SyscallConn().Control. Avoid file.Fd(), which switches the descriptor to
// blocking mode and prevents Close from waking a blocked Write via the poller.
func openNamedPipeHandle(fPath string) (*namedPipeHandle, error) {
	file, err := os.OpenFile(fPath, os.O_RDWR, os.ModeNamedPipe)
	if err != nil {
		return nil, err
	}

	rawConn, err := file.SyscallConn()
	if err != nil {
		_ = file.Close()
		return nil, err
	}

	var fcntlErr error
	if err := rawConn.Control(func(fd uintptr) {
		_, fcntlErr = unix.FcntlInt(fd, unix.F_SETPIPE_SZ, 65536)
	}); err != nil {
		_ = file.Close()
		return nil, err
	}
	if fcntlErr != nil {
		_ = file.Close()
		return nil, fcntlErr
	}

	return &namedPipeHandle{file: file}, nil
}

func (h *namedPipeHandle) Read(p []byte) (int, error) {
	return h.file.Read(p)
}

func (h *namedPipeHandle) Write(p []byte) (int, error) {
	return h.file.Write(p)
}

func (h *namedPipeHandle) Close() error {
	return h.file.Close()
}
