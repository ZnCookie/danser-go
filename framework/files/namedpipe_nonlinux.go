//go:build !windows && !linux

package files

import (
	"io"
	"os"
	"sync"
	"sync/atomic"
	"syscall"

	"golang.org/x/sys/unix"
)

// namedPipeHandle manages a non-blocking FIFO paired with a cancel self-pipe
// so Close deterministically wakes a blocked Read or Write on platforms where
// Go does not poll FIFOs with kqueue (notably macOS, golang/go#24164).
type namedPipeHandle struct {
	path      string
	fd        int
	cancelR   int
	cancelW   int
	closed    atomic.Bool
	closeOnce sync.Once
	ioMu      sync.RWMutex
}

func openNamedPipeHandle(fPath string) (*namedPipeHandle, error) {
	fd, err := unix.Open(fPath, unix.O_RDWR|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: fPath, Err: err}
	}

	var cancelFds [2]int
	// On platforms such as Darwin, unix.Pipe does not create the descriptors
	// atomically close-on-exec and unix.Pipe2 is unavailable. Hold ForkLock
	// across pipe creation and the fcntl calls so a concurrent fork/exec cannot
	// inherit cancelW and keep the wake pipe open. Only non-blocking local
	// syscalls run under the read lock, matching os/pipe_unix.go.
	pipeCreated := false
	pipeErr := func() error {
		syscall.ForkLock.RLock()
		defer syscall.ForkLock.RUnlock()

		if err := unix.Pipe(cancelFds[:]); err != nil {
			return err
		}
		pipeCreated = true
		unix.CloseOnExec(cancelFds[0])
		unix.CloseOnExec(cancelFds[1])
		if err := unix.SetNonblock(cancelFds[0], true); err != nil {
			return err
		}
		return unix.SetNonblock(cancelFds[1], true)
	}()
	if pipeErr != nil {
		op := "pipe"
		if pipeCreated {
			op = "setnonblock"
			_ = unix.Close(cancelFds[0])
			_ = unix.Close(cancelFds[1])
		}
		_ = unix.Close(fd)
		return nil, &os.PathError{Op: op, Path: fPath, Err: pipeErr}
	}

	return &namedPipeHandle{
		path:    fPath,
		fd:      fd,
		cancelR: cancelFds[0],
		cancelW: cancelFds[1],
	}, nil
}

func (h *namedPipeHandle) Read(p []byte) (int, error) {
	h.ioMu.RLock()
	defer h.ioMu.RUnlock()

	if h.closed.Load() || h.fd < 0 {
		return 0, os.ErrClosed
	}
	if len(p) == 0 {
		return 0, nil
	}

	for {
		if h.closed.Load() {
			return 0, os.ErrClosed
		}
		n, err := unix.Read(h.fd, p)
		if n > 0 {
			return n, nil
		}
		if n == 0 && err == nil {
			return 0, io.EOF
		}
		if err == unix.EINTR {
			continue
		}
		if err != unix.EAGAIN && err != unix.EWOULDBLOCK {
			return 0, &os.PathError{Op: "read", Path: h.path, Err: err}
		}

		fds := []unix.PollFd{
			{Fd: int32(h.fd), Events: unix.POLLIN},
			{Fd: int32(h.cancelR), Events: unix.POLLIN},
		}
		for {
			_, perr := unix.Poll(fds, -1)
			if perr == unix.EINTR {
				continue
			}
			if perr != nil {
				return 0, &os.PathError{Op: "poll", Path: h.path, Err: perr}
			}
			break
		}
		if h.closed.Load() || fds[1].Revents != 0 {
			return 0, os.ErrClosed
		}
	}
}

func (h *namedPipeHandle) Write(p []byte) (int, error) {
	h.ioMu.RLock()
	defer h.ioMu.RUnlock()

	if h.closed.Load() || h.fd < 0 {
		return 0, os.ErrClosed
	}

	total := 0
	for total < len(p) {
		if h.closed.Load() {
			return total, os.ErrClosed
		}
		n, err := unix.Write(h.fd, p[total:])
		if n > 0 {
			total += n
			continue
		}
		if err == unix.EINTR {
			continue
		}
		if err != unix.EAGAIN && err != unix.EWOULDBLOCK {
			return total, &os.PathError{Op: "write", Path: h.path, Err: err}
		}

		fds := []unix.PollFd{
			{Fd: int32(h.fd), Events: unix.POLLOUT},
			{Fd: int32(h.cancelR), Events: unix.POLLIN},
		}
		for {
			_, perr := unix.Poll(fds, -1)
			if perr == unix.EINTR {
				continue
			}
			if perr != nil {
				return total, &os.PathError{Op: "poll", Path: h.path, Err: perr}
			}
			break
		}
		if h.closed.Load() || fds[1].Revents != 0 {
			return total, os.ErrClosed
		}
		if fds[0].Revents&(unix.POLLERR|unix.POLLNVAL) != 0 {
			return total, &os.PathError{Op: "write", Path: h.path, Err: unix.EPIPE}
		}
	}

	return total, nil
}

func (h *namedPipeHandle) Close() error {
	closedHere := false
	var closeErr error
	h.closeOnce.Do(func() {
		closedHere = true
		h.closed.Store(true)
		// Wake any Write/Read blocked in unix.Poll while holding ioMu.RLock:
		// write one byte to the non-blocking cancel pipe so POLLIN fires
		// immediately, then close cancelW so a later poll also sees POLLHUP.
		// If the pipe is already full the write fails with EAGAIN and is
		// ignored; the byte already queued still triggers POLLIN.
		if h.cancelW >= 0 {
			_, _ = unix.Write(h.cancelW, []byte{0})
			_ = unix.Close(h.cancelW)
			h.cancelW = -1
		}

		h.ioMu.Lock()
		defer h.ioMu.Unlock()
		if h.fd >= 0 {
			if err := unix.Close(h.fd); err != nil {
				closeErr = &os.PathError{Op: "close", Path: h.path, Err: err}
			}
			h.fd = -1
		}
		if h.cancelR >= 0 {
			_ = unix.Close(h.cancelR)
			h.cancelR = -1
		}
	})
	if !closedHere {
		return os.ErrClosed
	}
	return closeErr
}
