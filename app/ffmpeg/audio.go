package ffmpeg

import (
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/framework/bass"
	"github.com/wieku/danser-go/framework/goroutines"
	"github.com/wieku/danser-go/framework/platform"
)

const MaxAudioBuffers = 2000

var cmdAudio *exec.Cmd

var audioPipe io.WriteCloser

var audioPool chan []byte

var audioWriteQueue chan []byte
var endSyncAudio *sync.WaitGroup

func startAudio(audioFPS float64) {
	tempDir := filepath.Join(settings.Recording.GetOutputDir(), output+"_temp")
	if err := os.MkdirAll(tempDir, 0755); err != nil {
		panic(err)
	}

	audioCodec := strings.ToLower(settings.Recording.AudioCodec)

	audioFilters := strings.TrimSpace(settings.Recording.AudioFilters)

	encOptions, err := settings.Recording.GetAudioOptions().GenerateFFmpegArgs()
	if err != nil {
		panic(fmt.Sprintf("encoder \"%s\": %s", audioCodec, err))
	}

	procMu.Lock()

	inputName, aborted, err := prepareInputPipeLocked(tempDir, &audioPipe)
	if aborted {
		procMu.Unlock()
		return
	}
	if err != nil {
		procMu.Unlock()
		panic(err)
	}

	options := []string{
		"-y",

		"-f", "f32le",
		"-acodec", "pcm_f32le",
		"-ar", "48000",
		"-ac", "2",
		"-i", inputName,

		"-nostats", //hide audio encoding statistics because video ones are more important
		"-vn",
	}

	if len(audioFilters) > 0 {
		options = append(options, "-af", audioFilters)
	}

	options = append(options, "-c:a", audioCodec, "-strict", "-2")

	if encOptions != nil {
		options = append(options, encOptions...)
	}

	options = append(options, filepath.Join(tempDir, "audio."+settings.Recording.Container))

	log.Println("Running ffmpeg with options:", options)

	cmdAudio, err = platform.PrepareFFMpeg("ffmpeg", options...)
	if err != nil || cmdAudio == nil {
		ap, ac := detachAudioLocked()
		procMu.Unlock()
		cleanupFFmpegStart(ap, ac)
		if err != nil {
			panic(err)
		}
		panic("ffmpeg's audio process could not be prepared")
	}

	if err = attachInputPipeLocked(cmdAudio, &audioPipe); err != nil {
		ap, ac := detachAudioLocked()
		procMu.Unlock()
		cleanupFFmpegStart(ap, ac)
		panic(err)
	}

	if settings.Recording.ShowFFmpegLogs {
		cmdAudio.Stdout = os.Stdout
		cmdAudio.Stderr = os.Stderr
	}

	err = cmdAudio.Start()
	if err != nil {
		ap, ac := detachAudioLocked()
		procMu.Unlock()
		cleanupFFmpegStart(ap, ac)
		panic(fmt.Sprintf("ffmpeg's audio process failed to start! Please check if audio parameters are entered correctly or audio codec is supported by provided container. Error: %s", err))
	}

	ap := audioPipe
	if ap == nil {
		// Defensive: never hand a nil writer to the audio goroutine.
		_, cmd := detachAudioLocked()
		procMu.Unlock()
		cleanupFFmpegStart(nil, cmd)
		panic("ffmpeg's audio pipe was not created")
	}

	abort := newAbortSignal()
	audioAbort = abort
	procMu.Unlock()

	audioBufSize := bass.GetMixerRequiredBufferSize(1 / audioFPS)

	audioPool = make(chan []byte, MaxAudioBuffers)

	for range MaxAudioBuffers {
		audioPool <- make([]byte, audioBufSize)
	}

	queue := make(chan []byte, MaxAudioBuffers)

	procMu.Lock()
	audioWriteQueue = queue
	procMu.Unlock()

	wg := &sync.WaitGroup{}
	endSyncAudio = wg
	wg.Add(1)

	pool := audioPool
	goroutines.RunOS(func() {
		defer wg.Done()
		runAudioWriter(ap, queue, pool, abort, func(msg string) { panic(msg) })
	})
}

func stopAudio() {
	log.Println("Audio finished! Stopping audio pipe...")

	procMu.Lock()
	q, wg, abort := audioWriteQueue, endSyncAudio, audioAbort
	if q == nil || wg == nil {
		procMu.Unlock()
		log.Println("Audio writer was not started, skipping audio stop.")
		return
	}

	close(q)
	audioWriteQueue = nil
	procMu.Unlock()

	writerTimedOut := !waitGroupWithTimeout(wg, ffmpegStopWriterTimeout)
	if writerTimedOut {
		log.Printf("Audio writer did not finish within %s, aborting ffmpeg audio process.", ffmpegStopWriterTimeout)
		procMu.Lock()
		markFFmpegAbortedLocked(fmt.Sprintf("audio writer flush timed out after %s", ffmpegStopWriterTimeout))
		abort.Abort()
		procMu.Unlock()
	}

	procMu.Lock()
	ap, ac := detachAudioLocked()
	procMu.Unlock()

	if writerTimedOut {
		if ap != nil {
			_ = ap.Close()
			ap = nil
		}
		if ac != nil && ac.Process != nil {
			_ = ac.Process.Kill()
		}
		if !waitGroupWithTimeout(wg, ffmpegStopWriterTimeout) {
			log.Println("Timed out waiting for audio writer to exit after abort.")
		}
	}

	if ap != nil {
		_ = ap.Close()
	}

	log.Println("Audio pipe closed. Waiting for audio ffmpeg process to finish...")

	if ac != nil {
		processTimedOut, err := waitProcessWithTimeout(ac, ffmpegStopProcessTimeout)
		if processTimedOut {
			log.Printf("Audio ffmpeg process did not exit within %s after pipe close; killed it.", ffmpegStopProcessTimeout)
			procMu.Lock()
			markFFmpegAbortedLocked(fmt.Sprintf("audio ffmpeg process did not exit within %s after pipe close", ffmpegStopProcessTimeout))
			procMu.Unlock()
		}
		if err != nil {
			log.Printf("Audio ffmpeg process exited with error: %s", err)
			if !processTimedOut {
				procMu.Lock()
				if !ffmpegAborted {
					markFFmpegAbortedLocked(fmt.Sprintf("audio ffmpeg process exited with error: %s", err))
				}
				procMu.Unlock()
			}
		}
	}

	log.Println("Audio process finished.")
}

func PushAudio() {
	procMu.Lock()
	queue, abort := audioWriteQueue, audioAbort
	procMu.Unlock()
	if queue == nil || abort.isAborted() {
		return
	}

	data, ok := waitAudioBuffer(audioPool, abort)
	if !ok {
		return
	}

	bass.ProcessMixer(data)

	sendAudioBuffer(queue, data, abort)
}

// waitAudioBuffer receives a free audio buffer or returns false when aborted.
func waitAudioBuffer(pool <-chan []byte, abort *abortSignal) ([]byte, bool) {
	select {
	case data := <-pool:
		return data, true
	case <-abort.Done():
		return nil, false
	}
}

// sendAudioBuffer queues audio data or returns false when aborted, so a dead
// writer cannot block the producer forever.
func sendAudioBuffer(queue chan<- []byte, data []byte, abort *abortSignal) bool {
	if queue == nil {
		return false
	}
	select {
	case queue <- data:
		return true
	case <-abort.Done():
		return false
	}
}

// runAudioWriter drains audio buffers into ap and recycles them. A stalled
// write aborts the recording after ffmpegWriteTimeout, and an abort signal ends
// an idle writer. When this writer's watchdog triggered the abort, the write
// error is reported via panicFn (even though the recording is already marked
// aborted) so the process exits non-zero, matching runVideoWriter. An external
// AbortFFmpeg (for example from closeHandler or an explicit abort) leaves this
// writer's timeout flag unset, so its write error returns quietly. Other write
// errors are reported via panicFn unless already aborted. It aborts the producer
// signal when exiting so producers never block on a dead writer.
func runAudioWriter(ap io.Writer, queue <-chan []byte, pool chan<- []byte, abort *abortSignal, panicFn func(string)) {
	defer abort.Abort()
	writeTimeout := ffmpegWriteTimeout
	var writeTimedOut atomic.Bool
	watchdog := newWriteWatchdog(writeTimeout, func() {
		if !abort.isAborted() {
			abortFFmpegWithCallback(fmt.Sprintf("audio pipe write stalled for %s", writeTimeout), func() {
				writeTimedOut.Store(true)
			})
		}
	})
	defer watchdog.stopWatchdog()

	for {
		var data []byte

		select {
		case next, ok := <-queue:
			if !ok {
				return
			}
			data = next
		case <-abort.Done():
			return
		}

		if _, err := watchdog.write(ap, data); err != nil {
			if writeTimedOut.Load() {
				panicFn(fmt.Sprintf("ffmpeg's audio process stalled or exited early! Please check if you have enough storage or audio parameters are entered correctly. Error: audio pipe write timed out after %s (%s)", writeTimeout, err.Error()))
				return
			}
			if isFFmpegAborted() || abort.isAborted() {
				return
			}
			panicFn(fmt.Sprintf("ffmpeg's audio process finished abruptly! Please check if you have enough storage or audio parameters are entered correctly. Error: %s", err))
			return
		}
		if !sendAudioBuffer(pool, data, abort) {
			return
		}
	}
}
