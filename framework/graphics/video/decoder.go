package video

import (
	"fmt"
	"io"
	"log"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/wieku/danser-go/framework/goroutines"
	"github.com/wieku/danser-go/framework/platform"
	"github.com/wieku/danser-go/framework/util/pixconv"
)

const BufferSize = 3

type Frame []byte

type VideoDecoder struct {
	filePath string

	Metadata *Metadata

	decodingQueue chan Frame
	readyQueue    chan Frame

	mu       sync.Mutex
	stopCh   chan struct{}
	command  *exec.Cmd
	pipe     io.ReadCloser
	running  bool
	disposed bool
	wg       *sync.WaitGroup
	finished atomic.Bool
	format   pixconv.PixFmt
}

func NewVideoDecoder(filePath string) *VideoDecoder {
	metadata := LoadMetadata(filePath)
	if metadata == nil {
		return nil
	}

	decoder := &VideoDecoder{
		filePath: filePath,
		Metadata: metadata,
		wg:       &sync.WaitGroup{},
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
	dec.mu.Lock()
	defer dec.mu.Unlock()
	dec.stopLocked()
}

// Dispose permanently stops the decoder and prevents future StartFFmpeg calls
// from respawning ffmpeg. It is idempotent.
func (dec *VideoDecoder) Dispose() {
	dec.mu.Lock()
	defer dec.mu.Unlock()
	dec.disposed = true
	dec.stopLocked()
}

func (dec *VideoDecoder) stopLocked() {
	dec.finished.Store(true)

	if dec.stopCh == nil {
		return
	}

	close(dec.stopCh)
	dec.stopCh = nil
	dec.running = false

	cmd := dec.command
	dec.command = nil
	dec.pipe = nil

	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}

	dec.wg.Wait()

	if cmd != nil {
		_ = cmd.Wait()
	}
}

func (dec *VideoDecoder) StartFFmpeg(millis int64) {
	dec.mu.Lock()
	defer dec.mu.Unlock()

	if dec.disposed {
		return
	}

	dec.stopLocked()
	dec.finished.Store(false)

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

	var err error
	dec.command, err = platform.PrepareFFMpeg("ffmpeg", args...)
	if err != nil {
		log.Println(err)
	}

	dec.pipe, err = dec.command.StdoutPipe()
	if err != nil {
		dec.command = nil
		dec.pipe = nil
		panic(err)
	}

	err = dec.command.Start()
	if err != nil {
		dec.command = nil
		dec.pipe = nil
		if strings.Contains(err.Error(), "127") || strings.Contains(strings.ToLower(err.Error()), "0xc0000135") {
			panic(fmt.Sprintf("ffmpeg was installed incorrectly! Please make sure needed libraries (libs/*.so or bin/*.dll) are installed as well. Follow download instructions at https://github.com/Wieku/danser-go/wiki/FFmpeg. Error: %s", err))
		}

		panic(fmt.Sprintf("Failed to start ffmpeg decoder. Error: %s", err))
	}

	stopCh := make(chan struct{})
	decodingQueue := make(chan Frame, BufferSize)
	readyQueue := make(chan Frame, BufferSize)
	pipe := dec.pipe

	dec.stopCh = stopCh
	dec.running = true
	dec.decodingQueue = decodingQueue
	dec.readyQueue = readyQueue

	for range BufferSize {
		decodingQueue <- make([]byte, dec.Metadata.Width*dec.Metadata.Height*3)
	}

	dec.wg.Add(1)
	goroutines.RunOS(func() {
		defer func() {
			dec.finished.Store(true)
			dec.wg.Done()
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

				pixconv.Convert(readBuffer, dec.format, frame, pixconv.RGB, dec.Metadata.Width, dec.Metadata.Height)
			}

			if err1 != nil {
				dec.finished.Store(true)
				select {
				case <-stopCh:
				case readyQueue <- frame:
				}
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
	dec.mu.Unlock()

	if ready == nil || stopCh == nil {
		return nil
	}

	select {
	case frame := <-ready:
		return frame
	case <-stopCh:
		return nil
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
