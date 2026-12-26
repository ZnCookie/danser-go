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

	audioFilters := strings.TrimSpace(settings.Recording.AudioFilters)

	encOptions, err := settings.Recording.GetAudioOptions().GenerateFFmpegArgs()
	if err != nil {
		panic(fmt.Sprintf("encoder \"%s\": %s", settings.Recording.AudioCodec, err))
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

	options = append(options, "-c:a", settings.Recording.AudioCodec, "-strict", "-2")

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

	procMu.Unlock()

	audioBufSize := bass.GetMixerRequiredBufferSize(1 / audioFPS)

	audioPool = make(chan []byte, MaxAudioBuffers)

	for range MaxAudioBuffers {
		audioPool <- make([]byte, audioBufSize)
	}

	queue := make(chan []byte, MaxAudioBuffers)
	audioWriteQueue = queue

	wg := &sync.WaitGroup{}
	endSyncAudio = wg
	wg.Add(1)

	pool := audioPool
	goroutines.RunOS(func() {
		defer wg.Done()
		runAudioWriter(ap, queue, pool, func(msg string) { panic(msg) })
	})
}

func stopAudio() {
	log.Println("Audio finished! Stopping audio pipe...")

	procMu.Lock()
	q, wg := audioWriteQueue, endSyncAudio
	if q == nil || wg == nil {
		procMu.Unlock()
		log.Println("Audio writer was not started, skipping audio stop.")
		return
	}
	close(q)
	audioWriteQueue = nil
	procMu.Unlock()

	wg.Wait()

	procMu.Lock()
	ap, ac := detachAudioLocked()
	procMu.Unlock()

	if ap != nil {
		_ = ap.Close()
	}

	log.Println("Audio pipe closed. Waiting for audio ffmpeg process to finish...")

	if ac != nil {
		_ = ac.Wait()
	}

	log.Println("Audio process finished.")
}

func PushAudio() {
	data := <-audioPool

	bass.ProcessMixer(data)

	audioWriteQueue <- data
}

// runAudioWriter drains audio buffers into ap and recycles them. Write errors
// after an abort are ignored quietly; otherwise reported via panicFn.
func runAudioWriter(ap io.Writer, queue <-chan []byte, pool chan<- []byte, panicFn func(string)) {
	for data := range queue {
		if _, err := ap.Write(data); err != nil {
			if isFFmpegAborted() {
				return
			}
			panicFn(fmt.Sprintf("ffmpeg's audio process finished abruptly! Please check if you have enough storage or audio parameters are entered correctly. Error: %s", err))
			return
		}
		pool <- data
	}
}
