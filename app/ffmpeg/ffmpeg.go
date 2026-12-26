package ffmpeg

import (
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/framework/files"
	"github.com/wieku/danser-go/framework/platform"
)

var (
	output string
	procMu sync.Mutex
	// combineFFmpegOutput runs the final mux; variable for unit test seams.
	combineFFmpegOutput = combine

	// ffmpegAborted is set by AbortFFmpeg and checked by startVideo/startAudio
	// before they create pipes or spawn encoder processes. Protected by procMu.
	ffmpegAborted bool

	// ffmpegAbortEpoch is bumped by AbortFFmpeg. StartFFmpeg snapshots it before
	// preCheck so an abort issued while preCheck is running is not cleared when
	// the state is reset for the new recording. Protected by procMu.
	ffmpegAbortEpoch uint64
)

// isFFmpegAbortedLocked reports whether the current recording has been aborted.
// The caller must hold procMu.
func isFFmpegAbortedLocked() bool {
	return ffmpegAborted
}

// isFFmpegAborted reports whether the current recording has been aborted.
func isFFmpegAborted() bool {
	procMu.Lock()
	defer procMu.Unlock()

	return isFFmpegAbortedLocked()
}

// resetFFmpegAbortStateLocked clears the abort flag for a new recording. The
// caller must hold procMu.
func resetFFmpegAbortStateLocked() {
	ffmpegAborted = false
}

// resetFFmpegAbortState clears the abort flag for a new recording.
func resetFFmpegAbortState() {
	procMu.Lock()
	defer procMu.Unlock()

	resetFFmpegAbortStateLocked()
}

// detachVideoLocked removes the video process and pipe handles from the package
// globals so they can be closed/killed after releasing procMu. The caller must
// hold procMu.
func detachVideoLocked() (io.WriteCloser, *exec.Cmd) {
	vp, vc := videoPipe, cmdVideo
	videoPipe, cmdVideo = nil, nil
	return vp, vc
}

// detachAudioLocked removes the audio process and pipe handles from the package
// globals so they can be closed/killed after releasing procMu. The caller must
// hold procMu.
func detachAudioLocked() (io.WriteCloser, *exec.Cmd) {
	ap, ac := audioPipe, cmdAudio
	audioPipe, cmdAudio = nil, nil
	return ap, ac
}

// cleanupFFmpegStart closes a pipe and terminates an encoder process that has
// already been detached from the package globals. It must be called without
// procMu held.
func cleanupFFmpegStart(pipe io.WriteCloser, cmd *exec.Cmd) {
	if pipe != nil {
		_ = pipe.Close()
	}

	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

// prepareInputPipeLocked checks whether the current recording has been aborted
// and prepares the encoder input pipe. The caller must hold procMu.
//
// On non-Windows it creates a named pipe inside tempDir and publishes it to
// dst. On Windows the stdin pipe is only available after PrepareFFMpeg, so only
// the abort check happens here and attachInputPipeLocked connects it later.
//
// It returns the input name for ffmpeg and whether the start was aborted.
func prepareInputPipeLocked(tempDir string, dst *io.WriteCloser) (inputName string, aborted bool, err error) {
	if isFFmpegAbortedLocked() {
		return "", true, nil
	}

	inputName = "-"

	if runtime.GOOS != "windows" {
		pipe, err := files.NewNamedPipe(tempDir, "")
		if err != nil {
			return "", false, err
		}

		*dst = pipe
		inputName = pipe.Path()
	}

	return inputName, false, nil
}

// attachInputPipeLocked connects the child process stdin pipe to dst on
// Windows. On non-Windows the named pipe created earlier is used. The caller
// must hold procMu.
func attachInputPipeLocked(cmd *exec.Cmd, dst *io.WriteCloser) error {
	if runtime.GOOS != "windows" {
		return nil
	}

	pipe, err := cmd.StdinPipe()
	if err != nil {
		return err
	}

	*dst = pipe
	return nil
}

// check used encoders exist
func preCheck() {
	cmd, err := platform.PrepareFFMpeg("ffmpeg", "-encoders")
	if err != nil {
		panic(err)
	}

	out, err := cmd.Output()
	if err != nil {
		if strings.Contains(err.Error(), "127") || strings.Contains(strings.ToLower(err.Error()), "0xc0000135") {
			panic(fmt.Sprintf("ffmpeg was installed incorrectly! Please make sure needed libraries (libs/*.so or bin/*.dll) are installed as well. Follow download instructions at https://github.com/Wieku/danser-go/wiki/FFmpeg. Error: %s", err))
		}

		panic(fmt.Sprintf("Failed to get encoder info. Error: %s", err))
	}

	encoders := strings.Split(string(out[:]), "\n")
	for i, v := range encoders {
		if strings.TrimSpace(v) == "------" {
			encoders = encoders[i+1 : len(encoders)-1]
			break
		}
	}

	vcodec := settings.Recording.Encoder
	acodec := settings.Recording.AudioCodec
	vfound := false
	afound := false

	for _, v := range encoders {
		encoder := strings.SplitN(strings.TrimSpace(v), " ", 3)
		codecType := string(encoder[0][0])

		if string(encoder[0][3]) == "X" {
			continue // experimental codec
		}

		if !vfound && codecType == "V" {
			vfound = encoder[1] == vcodec
		} else if !afound && codecType == "A" {
			afound = encoder[1] == acodec
		}
	}

	if !vfound {
		panic(fmt.Sprintf("Video codec %q does not exist", vcodec))
	}

	if !afound {
		panic(fmt.Sprintf("Audio codec %q does not exist", acodec))
	}
}

func StartFFmpeg(fps, _w, _h int, audioFPS float64, _output string) {
	procMu.Lock()
	abortEpoch := ffmpegAbortEpoch
	procMu.Unlock()

	preCheck()

	if strings.TrimSpace(_output) == "" {
		_output = "danser_" + time.Now().Format("2006-01-02_15-04-05")
	}

	output = _output

	log.Println("Starting encoding!")

	_ = os.RemoveAll(filepath.Join(settings.Recording.GetOutputDir(), output+"_temp"))

	err := os.MkdirAll(filepath.Join(settings.Recording.GetOutputDir(), output+"_temp"), 0755)
	if err != nil && !os.IsExist(err) {
		panic(err)
	}

	// Clear the abort state left by a previous recording. Keep an abort that
	// was issued while preCheck was running: it must stop this start as well.
	procMu.Lock()
	if ffmpegAbortEpoch == abortEpoch {
		resetFFmpegAbortStateLocked()
	}
	procMu.Unlock()

	startVideo(fps, _w, _h)

	if isFFmpegAborted() {
		log.Println("FFmpeg start aborted after video initialization.")
		return
	}

	startAudio(audioFPS)
}

func StopFFmpeg() {
	log.Println("Finishing rendering...")

	stopVideo()
	stopAudio()

	if isFFmpegAborted() {
		log.Println("Skipping FFmpeg mux: recording was aborted.")
		return
	}

	log.Println("Ffmpeg finished.")

	combineFFmpegOutput()
}

// AbortFFmpeg terminates any running video/audio ffmpeg processes without
// waiting on writer WaitGroups or muxing incomplete output. Used on crash or
// early shutdown to avoid deadlocking when a writer goroutine panics.
func AbortFFmpeg() {
	procMu.Lock()
	ffmpegAborted = true
	ffmpegAbortEpoch++
	vp, vc := detachVideoLocked()
	ap, ac := detachAudioLocked()
	procMu.Unlock()

	cleanupFFmpegStart(vp, vc)
	cleanupFFmpegStart(ap, ac)
}

func combine() {
	options := []string{
		"-y",
		"-i", filepath.Join(settings.Recording.GetOutputDir(), output+"_temp", "video."+settings.Recording.Container),
		"-i", filepath.Join(settings.Recording.GetOutputDir(), output+"_temp", "audio."+settings.Recording.Container),
		"-c:v", "copy",
		"-c:a", "copy", "-strict", "-2",
	}

	if settings.Recording.Container == "mp4" {
		options = append(options, "-movflags", "+faststart")
	}

	finalOutputPath := filepath.Join(settings.Recording.GetOutputDir(), output+"."+settings.Recording.Container)

	options = append(options, finalOutputPath)

	log.Println("Starting composing audio and video into one file...")
	log.Println("Running ffmpeg with options:", options)

	cmd2, err := platform.PrepareFFMpeg("ffmpeg", options...)
	if err != nil {
		panic(err)
	}

	if settings.Recording.ShowFFmpegLogs {
		cmd2.Stdout = os.Stdout
		cmd2.Stderr = os.Stderr
	}

	if err := cmd2.Start(); err != nil {
		log.Println("Failed to start ffmpeg:", err)
	} else {
		if err = cmd2.Wait(); err != nil {
			panic(fmt.Sprintf("ffmpeg finished abruptly! Please check if you have enough storage. Error: %s", err))
		} else {
			log.Println("Finished!")
			log.Println("Video is available at:", finalOutputPath)
		}
	}

	cleanup()
}

func cleanup() {
	log.Println("Cleaning up intermediate files...")

	_ = os.RemoveAll(filepath.Join(settings.Recording.GetOutputDir(), output+"_temp"))

	log.Println("Finished.")
}
