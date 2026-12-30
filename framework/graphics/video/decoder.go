package video

import (
	"fmt"
	"io"
	"log"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wieku/danser-go/framework/goroutines"
	"github.com/wieku/danser-go/framework/platform"
	"github.com/wieku/danser-go/framework/util/pixconv"
)

const BufferSize = 3

// prepareFFmpegCmd builds the ffmpeg child process; variable for unit test seams.
var prepareFFmpegCmd = platform.PrepareFFMpeg

type Frame []byte

type VideoDecoder struct {
	filePath string

	Metadata *Metadata

	decodingQueue chan Frame
	readyQueue    chan Frame

	mu         sync.Mutex
	startMu    sync.Mutex // serializes Stop-wait-and-restart sequences in StartFFmpeg
	stopCh     chan struct{}
	eofCh      chan struct{}
	readerDone chan struct{}
	command    *exec.Cmd
	pipe       io.ReadCloser
	running    bool
	disposed   bool
	finished   atomic.Bool
	format     pixconv.PixFmt
}

func NewVideoDecoder(filePath string) *VideoDecoder {
	metadata := LoadMetadata(filePath)
	if metadata == nil {
		return nil
	}

	decoder := &VideoDecoder{
		filePath: filePath,
		Metadata: metadata,
		format:   pixconv.RGB,
	}

	switch strings.ToLower(metadata.PixFmt) {
	case "yuv420p":
		decoder.format = pixconv.I420
	case "yuv422p":
		decoder.format = pixconv.I422
	case "yuv444p":
		decoder.format = pixconv.I444
	case "nv12":
		decoder.format = pixconv.NV12
	case "nv21":
		decoder.format = pixconv.NV21
	}

	return decoder
}

// Stop terminates any running ffmpeg decoder process and waits for the
// reader goroutine to exit before reaping the process. It is idempotent.
func (dec *VideoDecoder) Stop() {
	_ = dec.StopWithTimeout(0)
}

// StopWithTimeout terminates any running ffmpeg decoder process and waits up
// to timeout (0 waits indefinitely) for the reader goroutine to finish.
// It returns true if the reader goroutine exited, false on timeout.
func (dec *VideoDecoder) StopWithTimeout(timeout time.Duration) bool {
	dec.mu.Lock()
	done := dec.beginStopLocked()
	dec.mu.Unlock()
	return waitReaderDone(done, timeout)
}

// Dispose permanently stops the decoder and prevents future StartFFmpeg calls
// from respawning ffmpeg. It is idempotent.
func (dec *VideoDecoder) Dispose() {
	_ = dec.DisposeWithTimeout(0)
}

// DisposeWithTimeout permanently stops the decoder and waits up to timeout
// (0 waits indefinitely) for the reader goroutine to exit. It returns true
// if the reader goroutine exited, false on timeout.
func (dec *VideoDecoder) DisposeWithTimeout(timeout time.Duration) bool {
	dec.mu.Lock()
	dec.disposed = true
	done := dec.beginStopLocked()
	dec.mu.Unlock()
	return waitReaderDone(done, timeout)
}

func waitReaderDone(done chan struct{}, timeout time.Duration) bool {
	if done == nil {
		return true
	}
	if timeout <= 0 {
		<-done
		return true
	}
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

func (dec *VideoDecoder) beginStopLocked() chan struct{} {
	dec.finished.Store(true)

	// Keep dec.readerDone set until StartFFmpeg replaces it for a new session:
	// the reader closes it only after cmd.Wait() finishes, so later Stop/Dispose
	// calls can keep waiting on it while the old reader is still running.
	if dec.stopCh != nil {
		close(dec.stopCh)
		dec.stopCh = nil
		dec.running = false

		cmd := dec.command
		dec.command = nil
		dec.pipe = nil

		if cmd != nil && cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	}

	return dec.readerDone
}

func (dec *VideoDecoder) StartFFmpeg(millis int64) {
	// Serialize restart sequences without holding dec.mu while waiting for the
	// previous reader to exit. This prevents two concurrent StartFFmpeg calls
	// from spawning overlapping ffmpeg processes and prevents an old reader's
	// defer from setting dec.finished after a new session starts.
	dec.startMu.Lock()
	defer dec.startMu.Unlock()

	dec.mu.Lock()
	if dec.disposed {
		dec.mu.Unlock()
		return
	}
	prevDone := dec.beginStopLocked()
	dec.mu.Unlock()

	waitReaderDone(prevDone, 0)

	dec.mu.Lock()
	defer dec.mu.Unlock()
	if dec.disposed {
		return
	}

	var args []string

	if dec.Metadata.IsMOV {
		args = append(args, "-ignore_editlist", "1")
	}

	if millis != 0 {
		args = append(args,
			"-ss", fmt.Sprintf("%d.%d", millis/1000, millis%1000),
		)
	}

	args = append(args,
		"-i", dec.filePath,
		"-f", "rawvideo",
	)

	var readBuffer []byte

	if dec.format == pixconv.ARGB {
		args = append(args, "-pix_fmt", "rgb24")
	} else {
		args = append(args, "-pix_fmt", dec.Metadata.PixFmt)
		readBuffer = make([]byte, pixconv.GetRequiredBufferSize(dec.format, dec.Metadata.Width, dec.Metadata.Height))
	}

	args = append(args, "-")

	cmd, err := prepareFFmpegCmd("ffmpeg", args...)
	if err != nil {
		log.Println(err)
		panic(fmt.Sprintf("Failed to prepare ffmpeg decoder. Error: %s", err))
	}

	pipe, err := cmd.StdoutPipe()
	if err != nil {
		panic(err)
	}

	// Capture bounded stderr so asynchronous dyld/ld.so failures (which exit
	// after a successful Start and surface via cmd.Wait in the reader) can be
	// diagnosed instead of silently producing zero frames.
	stderrBuf := &limitedStderrBuffer{limit: decoderStderrCaptureLimit}
	cmd.Stderr = stderrBuf

	err = cmd.Start()
	if err != nil {
		if isMissingSharedLibraryError(err) {
			panic(fmt.Sprintf("ffmpeg was installed incorrectly! Please make sure needed libraries (libs/*.so, libs/*.dylib or bin/*.dll) are installed as well. Follow download instructions at https://github.com/Wieku/danser-go/wiki/FFmpeg. Error: %s", err))
		}

		panic(fmt.Sprintf("Failed to start ffmpeg decoder. Error: %s", err))
	}

	stopCh := make(chan struct{})
	eofCh := make(chan struct{})
	readerDone := make(chan struct{})
	decodingQueue := make(chan Frame, BufferSize)
	readyQueue := make(chan Frame, BufferSize)

	dec.command = cmd
	dec.pipe = pipe
	dec.stopCh = stopCh
	dec.eofCh = eofCh
	dec.readerDone = readerDone
	dec.running = true
	dec.decodingQueue = decodingQueue
	dec.readyQueue = readyQueue
	dec.finished.Store(false)

	for range BufferSize {
		decodingQueue <- make([]byte, dec.Metadata.Width*dec.Metadata.Height*3)
	}

	goroutines.RunOS(func() {
		defer func() {
			stoppedBeforeEOF := false
			select {
			case <-stopCh:
				stoppedBeforeEOF = true
			default:
			}
			dec.finished.Store(true)
			close(eofCh)
			waitErr := cmd.Wait()
			if hint := decoderMissingLibraryHint(waitErr, stderrBuf.Bytes(), stoppedBeforeEOF); hint != "" {
				log.Println(hint)
			}
			close(readerDone)
		}()

		for {
			var (
				frame  Frame
				opened bool
			)
			select {
			case <-stopCh:
				return
			case frame, opened = <-decodingQueue:
				if !opened {
					return
				}
			}

			var err1 error

			if dec.format == pixconv.RGB {
				_, err1 = io.ReadFull(pipe, frame)
			} else {
				_, err1 = io.ReadFull(pipe, readBuffer)
				if err1 == nil {
					pixconv.Convert(readBuffer, dec.format, frame, pixconv.RGB, dec.Metadata.Width, dec.Metadata.Height)
				}
			}

			if err1 != nil {
				return
			}

			select {
			case <-stopCh:
				return
			case readyQueue <- frame:
			}
		}
	})
}

func (dec *VideoDecoder) GetFrame() Frame {
	dec.mu.Lock()
	ready := dec.readyQueue
	stopCh := dec.stopCh
	eofCh := dec.eofCh
	dec.mu.Unlock()

	if ready == nil || stopCh == nil {
		return nil
	}

	select {
	case frame := <-ready:
		return frame
	case <-stopCh:
		return nil
	case <-eofCh:
		select {
		case frame := <-ready:
			return frame
		default:
			return nil
		}
	}
}

func (dec *VideoDecoder) Free(frame Frame) {
	if frame == nil {
		return
	}

	dec.mu.Lock()
	q := dec.decodingQueue
	stopCh := dec.stopCh
	dec.mu.Unlock()

	if q == nil || stopCh == nil {
		return
	}

	select {
	case q <- frame:
	case <-stopCh:
	}
}

func (dec *VideoDecoder) HasFinished() bool {
	return dec.finished.Load()
}
