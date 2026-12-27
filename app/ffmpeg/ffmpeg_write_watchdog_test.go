package ffmpeg

import (
	"bytes"
	"errors"
	"io"
	"sync/atomic"
	"testing"
	"time"
)

// pacedChunkWriter simulates a pipe that accepts writeChunkSize per delay. A
// single unchunked frame write would exceed the watchdog timeout, while chunked
// writes refresh progress after each accepted chunk.
type pacedChunkWriter struct {
	delay time.Duration
	calls atomic.Int32
	bytes atomic.Int64
}

func (p *pacedChunkWriter) Write(data []byte) (int, error) {
	for off := 0; off < len(data); {
		n := len(data) - off
		if n > writeChunkSize {
			n = writeChunkSize
		}
		time.Sleep(p.delay)
		off += n
	}

	p.calls.Add(1)
	p.bytes.Add(int64(len(data)))
	return len(data), nil
}

func TestWriteWatchdogChunksLargeWriteAndRefreshesProgress(t *testing.T) {
	saveFFmpegStopState(t)
	ffmpegWriteTimeout = 800 * time.Millisecond

	var timedOut atomic.Bool
	watchdog := newWriteWatchdog(ffmpegWriteTimeout, func() {
		timedOut.Store(true)
	})
	defer watchdog.stopWatchdog()

	writer := &pacedChunkWriter{delay: 500 * time.Millisecond}
	data := make([]byte, 3*writeChunkSize)

	n, err := watchdog.write(writer, data)
	if err != nil {
		t.Fatalf("watchdog.write returned error: %v", err)
	}
	if n != len(data) {
		t.Fatalf("watchdog.write wrote %d bytes, want %d", n, len(data))
	}
	if got := writer.calls.Load(); got != 3 {
		t.Errorf("pipe Write calls = %d, want 3 chunks", got)
	}
	if got := writer.bytes.Load(); got != int64(len(data)) {
		t.Errorf("pipe received %d bytes, want %d", got, len(data))
	}
	if timedOut.Load() {
		t.Error("watchdog timed out although every chunk made progress")
	}
}

type recordingWriter struct {
	maxChunk int
	data     []byte
	lens     []int
	calls    int
	zero     bool
	err      error
}

func (r *recordingWriter) Write(p []byte) (int, error) {
	r.calls++
	r.lens = append(r.lens, len(p))
	if r.zero {
		return 0, nil
	}

	n := len(p)
	if r.maxChunk > 0 && n > r.maxChunk {
		n = r.maxChunk
	}
	if r.err != nil {
		return 0, r.err
	}
	r.data = append(r.data, p[:n]...)
	return n, nil
}

func TestWriteWatchdogChunkingAndPartialWrites(t *testing.T) {
	t.Run("splits long writes", func(t *testing.T) {
		watchdog := newWriteWatchdog(0, nil)
		data := make([]byte, 2*writeChunkSize+123)

		writer := &recordingWriter{}
		n, err := watchdog.write(writer, data)
		if err != nil {
			t.Fatalf("watchdog.write returned error: %v", err)
		}
		if n != len(data) {
			t.Fatalf("watchdog.write wrote %d bytes, want %d", n, len(data))
		}
		if len(writer.lens) != 3 || writer.lens[0] != writeChunkSize || writer.lens[1] != writeChunkSize || writer.lens[2] != 123 {
			t.Errorf("Write call sizes = %v, want [%d %d 123]", writer.lens, writeChunkSize, writeChunkSize)
		}
		if !bytes.Equal(writer.data, data) {
			t.Error("chunked write did not deliver the original bytes")
		}
	})

	t.Run("loops partial writes", func(t *testing.T) {
		watchdog := newWriteWatchdog(0, nil)
		data := []byte("0123456789abcdefghij")

		writer := &recordingWriter{maxChunk: 3}
		n, err := watchdog.write(writer, data)
		if err != nil {
			t.Fatalf("watchdog.write returned error: %v", err)
		}
		if n != len(data) {
			t.Fatalf("watchdog.write wrote %d bytes, want %d", n, len(data))
		}
		if writer.calls <= 1 {
			t.Errorf("partial writes were not looped (Write calls = %d)", writer.calls)
		}
		if !bytes.Equal(writer.data, data) {
			t.Error("partial write loop did not deliver the original bytes")
		}
	})

	t.Run("zero-length write returns ErrShortWrite", func(t *testing.T) {
		watchdog := newWriteWatchdog(0, nil)
		writer := &recordingWriter{zero: true}

		n, err := watchdog.write(writer, []byte("data"))
		if n != 0 {
			t.Errorf("watchdog.write wrote %d bytes, want 0", n)
		}
		if !errors.Is(err, io.ErrShortWrite) {
			t.Errorf("watchdog.write error = %v, want io.ErrShortWrite", err)
		}
	})

	t.Run("returns partial count with error", func(t *testing.T) {
		watchdog := newWriteWatchdog(0, nil)
		boom := errors.New("boom")
		writer := &partialErrorWriter{n: 4, err: boom}

		n, err := watchdog.write(writer, []byte("0123456789"))
		if n != 4 {
			t.Errorf("watchdog.write wrote %d bytes, want 4", n)
		}
		if !errors.Is(err, boom) {
			t.Errorf("watchdog.write error = %v, want %v", err, boom)
		}
	})
}

type partialErrorWriter struct {
	n   int
	err error
}

func (w *partialErrorWriter) Write(p []byte) (int, error) {
	n := w.n
	if n > len(p) {
		n = len(p)
	}
	return n, w.err
}
