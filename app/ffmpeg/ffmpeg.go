package ffmpeg

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/framework/files"
	"github.com/wieku/danser-go/framework/platform"
)

var (
	output string
	procMu sync.Mutex
	// combineFFmpegOutput runs the final mux; variable for unit test seams.
	combineFFmpegOutput = combine
	// prepareCombineFFMpeg prepares the final mux process; variable for tests.
	prepareCombineFFMpeg = func(options ...string) (*exec.Cmd, error) {
		return platform.PrepareFFMpeg("ffmpeg", options...)
	}
	// combineOutputDir resolves the recording output directory; variable for
	// tests that run combine without initializing the application environment.
	combineOutputDir = func() string {
		return settings.Recording.GetOutputDir()
	}

	// ffmpegAborted is set by AbortFFmpeg and checked by startVideo/startAudio
	// before they create pipes or spawn encoder processes. Protected by procMu.
	ffmpegAborted bool

	// ffmpegAbortEpoch is bumped by AbortFFmpeg. StartFFmpeg snapshots it before
	// preCheck so an abort issued while preCheck is running is not cleared when
	// the state is reset for the new recording. Protected by procMu.
	ffmpegAbortEpoch uint64

	// ffmpegAbortReason records why the current recording was aborted, so stop
	// and mux logs can report the cause. The first non-empty reason wins.
	// Protected by procMu.
	ffmpegAbortReason string

	// videoAbort and audioAbort release producer goroutines that are blocked on
	// the frame/audio queues or pools when the corresponding writer exits early.
	// They stay aborted until the next recording replaces them with fresh
	// signals, so a late producer never sees a nil (non-aborting) signal.
	// Protected by procMu.
	videoAbort *abortSignal
	audioAbort *abortSignal

	// cmdCombine holds the final mux process while it is running. Protected by
	// procMu.
	cmdCombine *exec.Cmd

	// videoCaptureRead/videoCaptureWrite hold the ffmpeg stdout pipe used by the
	// video log scanner. videoCaptureScannerStarted records whether the scanner
	// goroutine has taken ownership of the read end: on abort the scanner then
	// closes rFile itself after draining to EOF, while reset/close helpers still
	// close both ends directly. Protected by procMu.
	videoCaptureRead           *os.File
	videoCaptureWrite          *os.File
	videoCaptureScannerStarted bool

	// Timeouts for stopping encoding writers and ffmpeg processes. Variables so
	// tests can shorten them; production values are deliberately generous to let
	// ffmpeg flush its output before being killed.
	ffmpegStopWriterTimeout  = 10 * time.Second
	ffmpegStopProcessTimeout = 30 * time.Second
	ffmpegCleanupWaitTimeout = 5 * time.Second
	ffmpegWriteTimeout       = 10 * time.Second
	ffmpegCombineTimeout     = 5 * time.Minute
	// ffmpegCombineTimeoutMax is the upper bound for the input-size-adjusted
	// final mux timeout. ffmpegCombineBytesPerSecond is the conservative
	// throughput used to grant extra time for large inputs.
	ffmpegCombineTimeoutMax     = time.Hour
	ffmpegCombineBytesPerSecond = int64(8 * 1024 * 1024)
	combineTimeoutFor           = ffmpegCombineTimeoutFor

	// ffmpegVideoErrorWaitTimeout bounds how long a failed video writer waits
	// for the stdout/stderr log scanner before falling back to the pipe error.
	ffmpegVideoErrorWaitTimeout = 2 * time.Second
	// renameMuxOutput replaces the final output with the completed temporary
	// mux file. Rename retries tolerate transient Windows file locks (for
	// example antivirus scanners or an open media player).
	renameMuxOutput        = os.Rename
	ffmpegRenameAttempts   = 5
	ffmpegRenameRetryDelay = 150 * time.Millisecond
)

// abortSignal is a close-once broadcast channel used to unblock producers.
type abortSignal struct {
	once sync.Once
	ch   chan struct{}
}

func newAbortSignal() *abortSignal {
	return &abortSignal{ch: make(chan struct{})}
}

// Done returns a channel that is closed when the signal is aborted. A nil
// signal returns a nil channel so it can never fire in a select.
func (a *abortSignal) Done() <-chan struct{} {
	if a == nil {
		return nil
	}
	return a.ch
}

func (a *abortSignal) Abort() {
	if a == nil {
		return
	}
	a.once.Do(func() {
		close(a.ch)
	})
}

func (a *abortSignal) isAborted() bool {
	if a == nil {
		return false
	}
	select {
	case <-a.ch:
		return true
	default:
		return false
	}
}

// writeChunkSize bounds each pipe write so a slow-but-progressing encoder can
// refresh the watchdog between chunks of a large frame.
const writeChunkSize = 512 * 1024

// writeWatchdog aborts the recording when a single pipe write stalls longer
// than timeout. Writes are chunked, and each chunk refreshes the progress
// generation, so a large frame that keeps making progress does not trip the
// timeout. It runs alongside a writer goroutine instead of wrapping every write
// in another goroutine, so a stalled ffmpeg that stops reading stdin cannot
// block the producer forever.
type writeWatchdog struct {
	timeout   time.Duration
	onTimeout func()

	active     atomic.Bool
	generation atomic.Uint64
	stopOnce   sync.Once
	stop       chan struct{}
	done       chan struct{}
}

func newWriteWatchdog(timeout time.Duration, onTimeout func()) *writeWatchdog {
	w := &writeWatchdog{
		timeout:   timeout,
		onTimeout: onTimeout,
		stop:      make(chan struct{}),
		done:      make(chan struct{}),
	}

	if timeout <= 0 {
		close(w.done)
		return w
	}

	go w.run()
	return w
}

func (w *writeWatchdog) write(dst io.Writer, p []byte) (int, error) {
	watch := w != nil && w.timeout > 0
	if watch {
		w.active.Store(true)
		defer w.active.Store(false)
	}

	written := 0
	for written < len(p) {
		end := written + writeChunkSize
		if end > len(p) {
			end = len(p)
		}

		n, err := dst.Write(p[written:end])
		written += n
		if watch && n > 0 {
			w.generation.Add(1)
		}
		if err != nil {
			return written, err
		}
		if n == 0 {
			return written, io.ErrShortWrite
		}
	}

	return written, nil
}

func (w *writeWatchdog) run() {
	defer close(w.done)

	interval := w.timeout / 4
	if interval < time.Millisecond {
		interval = time.Millisecond
	}
	if interval > time.Second {
		interval = time.Second
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	var seenGeneration uint64
	var stalledSince time.Time

	for {
		select {
		case <-w.stop:
			return
		case <-ticker.C:
			if !w.active.Load() {
				stalledSince = time.Time{}
				continue
			}

			generation := w.generation.Load()
			if stalledSince.IsZero() || generation != seenGeneration {
				seenGeneration = generation
				stalledSince = time.Now()
				continue
			}

			if time.Since(stalledSince) >= w.timeout {
				if w.onTimeout != nil {
					w.onTimeout()
				}
				return
			}
		}
	}
}

func (w *writeWatchdog) stopWatchdog() {
	if w == nil || w.timeout <= 0 {
		return
	}

	w.stopOnce.Do(func() {
		close(w.stop)
	})
	<-w.done
}

func currentVideoAbort() *abortSignal {
	procMu.Lock()
	defer procMu.Unlock()
	return videoAbort
}

func currentAudioAbort() *abortSignal {
	procMu.Lock()
	defer procMu.Unlock()
	return audioAbort
}

func waitGroupWithTimeout(wg *sync.WaitGroup, timeout time.Duration) bool {
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

// waitProcessWithTimeout waits for cmd, killing it if the timeout elapses.
// It returns timedOut=true when the process had to be killed, and always
// attempts to reap the process via Wait.
func waitProcessWithTimeout(cmd *exec.Cmd, timeout time.Duration) (timedOut bool, err error) {
	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()
	select {
	case err = <-done:
		return false, err
	case <-time.After(timeout):
		timedOut = true
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		select {
		case err = <-done:
			return true, err
		case <-time.After(timeout):
			return true, fmt.Errorf("timed out waiting for ffmpeg process to exit after kill")
		}
	}
}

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

// IsAborted reports whether the current recording has been aborted.
func IsAborted() bool {
	return isFFmpegAborted()
}

// currentFFmpegAbortReason returns the recorded abort cause, if any.
func currentFFmpegAbortReason() string {
	procMu.Lock()
	defer procMu.Unlock()

	return ffmpegAbortReason
}

// AbortReason returns the recorded abort cause, if any.
func AbortReason() string {
	return currentFFmpegAbortReason()
}

// resetFFmpegAbortStateLocked clears the abort flag for a new recording. The
// caller must hold procMu.
func resetFFmpegAbortStateLocked() {
	ffmpegAborted = false
	ffmpegAbortReason = ""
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

		// Reap the killed child so it does not stay around as a zombie.
		done := make(chan struct{})
		go func() {
			_ = cmd.Wait()
			close(done)
		}()

		select {
		case <-done:
		case <-time.After(ffmpegCleanupWaitTimeout):
			log.Println("Timed out waiting for killed ffmpeg process to be reaped.")
		}
	}
}

// detachVideoCaptureFilesLocked removes the video stdout capture files from the
// package globals so they can be closed after releasing procMu. It also returns
// whether the log scanner had taken ownership of rFile and clears that state.
// The caller must hold procMu.
func detachVideoCaptureFilesLocked() (rFile, oFile *os.File, scannerStarted bool) {
	rFile, oFile = videoCaptureRead, videoCaptureWrite
	scannerStarted = videoCaptureScannerStarted
	videoCaptureRead, videoCaptureWrite = nil, nil
	videoCaptureScannerStarted = false
	return rFile, oFile, scannerStarted
}

func closeVideoCaptureFiles() {
	procMu.Lock()
	rFile, oFile, _ := detachVideoCaptureFilesLocked()
	procMu.Unlock()

	if oFile != nil {
		_ = oFile.Close()
	}
	if rFile != nil {
		// Used by resetVideoState and stopVideo, where the encoder may still be
		// holding the pipe write end open; closing rFile forces the scanner out.
		_ = rFile.Close()
	}
}

// finishVideoCaptureFiles closes the write end first and waits briefly for the
// log scanner to drain to EOF before closing the read end, avoiding spurious
// os.ErrClosed scanner errors on normal recording shutdown.
func finishVideoCaptureFiles() {
	procMu.Lock()
	rFile, oFile, _ := detachVideoCaptureFilesLocked()
	errWG := videoErrorWait
	procMu.Unlock()

	if oFile != nil {
		_ = oFile.Close()
	}
	if errWG != nil {
		waitGroupWithTimeout(errWG, ffmpegVideoErrorWaitTimeout)
	}
	if rFile != nil {
		_ = rFile.Close()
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
		if platform.IsMissingSharedLibraryError(err) {
			msg := fmt.Sprintf("ffmpeg was installed incorrectly! Please make sure needed libraries (libs/*.so, libs/*.dylib or bin/*.dll) are installed as well. Follow download instructions at https://github.com/Wieku/danser-go/wiki/FFmpeg. Error: %s", err)
			if detail := platform.MissingLibraryErrorDetail(err); detail != "" {
				msg += " (" + detail + ")"
			}
			panic(msg)
		}

		panic(fmt.Sprintf("Failed to get encoder info. Error: %s%s", err, exitErrorDetail(err)))
	}

	vcodec := settings.Recording.Encoder
	acodec := settings.Recording.AudioCodec

	if msg := encoderCheckFailure(string(out), vcodec, acodec); msg != "" {
		panic(msg)
	}
}

// encoderCheckFailure validates `ffmpeg -encoders` output against the
// configured video and audio codecs. It returns an empty string when both
// codecs are available, otherwise the message describing the failure.
func encoderCheckFailure(out, vcodec, acodec string) string {
	vfound, afound, parsedOK := parseFFmpegEncoders(out, vcodec, acodec)

	if !parsedOK {
		return fmt.Sprintf("Failed to parse the output of `ffmpeg -encoders`; cannot verify that the configured encoders exist (%s)", encoderTableSummary(out))
	}

	if !vfound {
		return fmt.Sprintf("Video codec %q does not exist", vcodec)
	}

	if !afound {
		return fmt.Sprintf("Audio codec %q does not exist", acodec)
	}

	return ""
}

// parseFFmpegEncoders scans the output of `ffmpeg -encoders` for the requested
// video and audio encoder names (case-insensitive). Experimental encoders
// (marked with 'X' in the fourth flag column) and malformed lines are skipped.
// parsedOK is false when the output does not contain the "------" header or has
// no encoder rows after it, which means the encoder table could not be located
// at all (for example a wrapper script or a changed ffmpeg output format)
// rather than the codecs being absent.
func parseFFmpegEncoders(out, vcodec, acodec string) (vfound, afound, parsedOK bool) {
	encoders := strings.Split(out, "\n")
	flagWidth := 0
	foundHeader := false
	for i, v := range encoders {
		if width, ok := encoderTableSeparatorWidth(v); ok {
			encoders = encoders[i+1:]
			flagWidth = width
			foundHeader = true
			break
		}
	}
	if !foundHeader {
		return false, false, false
	}

	validRows := 0
	for _, v := range encoders {
		encoder := strings.Fields(v)
		if !isEncoderTableRow(encoder, flagWidth) {
			continue
		}

		validRows++

		codecType := string(encoder[0][0])

		if strings.ContainsRune(encoder[0], 'X') {
			continue // experimental codec
		}

		if !vfound && codecType == "V" {
			vfound = strings.EqualFold(encoder[1], vcodec)
		} else if !afound && codecType == "A" {
			afound = strings.EqualFold(encoder[1], acodec)
		}
	}

	return vfound, afound, validRows > 0
}

// encoderTableSeparatorWidth returns the width of the flag column when line is
// ffmpeg's dashed encoder table separator. Taking the width from the header
// instead of assuming six columns keeps a future ffmpeg column from rejecting
// every encoder row as unparsable.
func encoderTableSeparatorWidth(line string) (int, bool) {
	trimmed := strings.TrimSpace(line)
	if len(trimmed) < 2 || strings.Trim(trimmed, "-") != "" {
		return 0, false
	}

	return len(trimmed), true
}

// isEncoderTableRow reports whether fields is an encoder row from the
// `ffmpeg -encoders` table: a flag column of flagWidth characters starting
// with a V/A/S type flag, followed by an encoder name. The remaining flag
// columns are a fixed ffmpeg legend (frame/slice threading, experimental,
// draw_horiz_band, direct rendering), so anything else is error text rather
// than an encoder row. The legend lines themselves use "=" as the second field
// and are rejected too.
func isEncoderTableRow(fields []string, flagWidth int) bool {
	if flagWidth < 1 || len(fields) < 2 || len(fields[0]) != flagWidth || fields[1] == "=" {
		return false
	}

	switch fields[0][0] {
	case 'V', 'A', 'S':
	default:
		return false
	}

	for i := 1; i < len(fields[0]); i++ {
		c := fields[0][i]
		if c != '.' && (c < 'A' || c > 'Z') {
			return false
		}
	}

	return true
}

// encoderTableSummary describes the output so an unparsable encoder table can be
// diagnosed from the log alone: its size and the first non-empty line, which
// separates a wrapper script from a changed ffmpeg table format.
func encoderTableSummary(out string) string {
	lines := strings.Split(out, "\n")

	// Prefer the first line after the table separator, since that is where an
	// unexpected row or error text shows up.
	start := 0
	foundSep := false
	for i, line := range lines {
		if _, ok := encoderTableSeparatorWidth(line); ok {
			start = i + 1
			foundSep = true
			break
		}
	}

	firstLine := ""
	fallbackLine := ""
	for _, line := range lines[start:] {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if fallbackLine == "" {
			fallbackLine = trimmed
		}
		// When the separator is missing, skip the generic "Encoders:" header
		// line so the summary surfaces actual body or error text.
		if !foundSep && strings.EqualFold(trimmed, "Encoders:") {
			continue
		}
		firstLine = trimmed
		break
	}
	if firstLine == "" {
		firstLine = fallbackLine
	}

	firstLine = truncateUTF8(firstLine, 80)

	return fmt.Sprintf("output %d bytes, first non-empty line %q", len(out), firstLine)
}

// truncateUTF8 truncates s to at most maxBytes bytes (including the "..."
// suffix when cut) without splitting a UTF-8 rune.
func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}

	const ellipsis = "..."
	if maxBytes <= len(ellipsis) {
		cut := maxBytes
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		return s[:cut]
	}

	cut := maxBytes - len(ellipsis)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}

	return s[:cut] + ellipsis
}

// tailUTF8 keeps at most the last maxBytes bytes of s without starting in the
// middle of a UTF-8 rune. If s already fits, it is returned unchanged.
func tailUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}

	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}

	tail := s[start:]
	if !utf8.ValidString(tail) {
		tail = strings.ToValidUTF8(tail, "")
	}

	return tail
}

// exitErrorDetail appends the tail of the captured stderr of a failed ffmpeg
// run. ffmpeg prints its banner and configuration first and reports the real
// failure at the end, so keep the tail bounded to avoid flooding the message.
func exitErrorDetail(err error) string {
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		return ""
	}

	stderr := flattenStderrLines(string(exitErr.Stderr))
	if stderr == "" {
		return ""
	}

	stderr = strings.ToValidUTF8(tailUTF8(stderr, 512), "")

	return fmt.Sprintf(" (stderr: %s)", stderr)
}

// flattenStderrLines collapses multi-line subprocess stderr onto a single line
// so single-line panic scanners (such as the launcher crash dialog) keep the
// trailing error message instead of truncating at the first newline.
func flattenStderrLines(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	rawLines := strings.Split(s, "\n")
	parts := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			parts = append(parts, trimmed)
		}
	}
	return strings.Join(parts, " | ")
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
		logSkippedFFmpegMux()
		// stopVideo/stopAudio above have already stopped the writers and encoder
		// processes, so intermediate files can be removed safely.
		cleanup()
		return
	}

	log.Println("Ffmpeg finished.")

	combineFFmpegOutput()
}

func logSkippedFFmpegMux() {
	if reason := currentFFmpegAbortReason(); reason != "" {
		log.Printf("Skipping FFmpeg mux: recording was aborted: %s", reason)
		return
	}
	log.Println("Skipping FFmpeg mux: recording was aborted.")
}

// markFFmpegAbortedLocked marks the current recording aborted and records the
// first non-empty reason. It reports whether the reason was newly recorded. The
// caller must hold procMu.
func markFFmpegAbortedLocked(reason string) bool {
	ffmpegAborted = true
	if reason != "" && ffmpegAbortReason == "" {
		ffmpegAbortReason = reason
		return true
	}
	return false
}

// AbortFFmpeg terminates any running video/audio ffmpeg processes and the final
// mux process without waiting on writer WaitGroups or muxing incomplete output.
// Used on crash, early shutdown, or a stalled pipe write to avoid deadlocking
// when a writer goroutine cannot make progress.
func AbortFFmpeg() {
	abortFFmpeg("")
}

// abortFFmpeg implements AbortFFmpeg and optionally records the abort cause.
// It reports whether this call transitioned the current recording from active
// to aborted. The reason is only recorded the first time and is cleared for a
// new recording by resetFFmpegAbortStateLocked.
func abortFFmpeg(reason string) bool {
	return abortFFmpegWithCallback(reason, nil)
}

// abortFFmpegWithCallback behaves like abortFFmpeg and invokes onTransition
// while holding procMu when this call transitions the recording from active to
// aborted, before any pipes are closed or processes are signaled.
func abortFFmpegWithCallback(reason string, onTransition func()) bool {
	procMu.Lock()
	ffmpegAbortEpoch++
	transitioned := !ffmpegAborted
	reasonRecorded := markFFmpegAbortedLocked(reason)
	if transitioned && onTransition != nil {
		onTransition()
	}
	videoAbort.Abort()
	audioAbort.Abort()
	vp, vc := detachVideoLocked()
	ap, ac := detachAudioLocked()
	cc := cmdCombine
	cmdCombine = nil
	rFile, oFile, scannerStarted := detachVideoCaptureFilesLocked()
	frameReadQueue = nil
	procMu.Unlock()

	if reasonRecorded {
		log.Printf("FFmpeg recording aborted: %s", reason)
	}

	// If the log scanner has not taken ownership of the read end yet, close it
	// here so the pipe FD does not leak. Once the scanner owns it, closing the
	// write end below lets it drain to EOF and close rFile itself.
	if rFile != nil && !scannerStarted {
		_ = rFile.Close()
	}
	if vp != nil {
		_ = vp.Close()
	}
	if vc != nil && vc.Process != nil {
		_ = vc.Process.Kill()
	}
	if ap != nil {
		_ = ap.Close()
	}
	if ac != nil && ac.Process != nil {
		_ = ac.Process.Kill()
	}
	if cc != nil && cc.Process != nil {
		_ = cc.Process.Kill()
	}
	// Reap the killed video encoder before closing oFile so os/exec's
	// stdout/stderr copy goroutines finish flushing trailing error lines into
	// the capture pipe instead of failing with os.ErrClosed. cleanupFFmpegStart
	// bounds Wait with ffmpegCleanupWaitTimeout so a grandchild holding stdout
	// open cannot block indefinitely.
	cleanupFFmpegStart(nil, vc)
	if oFile != nil {
		_ = oFile.Close()
	}
	cleanupFFmpegStart(nil, ac)
	return transitioned
}

const maxCombineInputSize = int64(^uint64(0) >> 1)

// combineInputSize returns the total size of the existing files at paths.
// Missing or unreadable paths contribute zero.
func combineInputSize(paths ...string) int64 {
	var total int64
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil || info.IsDir() || info.Size() <= 0 {
			continue
		}

		size := info.Size()
		if size > maxCombineInputSize-total {
			return maxCombineInputSize
		}
		total += size
	}
	return total
}

// ffmpegCombineTimeoutFor converts the combined input size into a final mux
// timeout bounded by ffmpegCombineTimeout and ffmpegCombineTimeoutMax. Extra
// time is granted at ffmpegCombineBytesPerSecond to account for slow storage and
// +faststart rewriting large outputs.
func ffmpegCombineTimeoutFor(inputBytes int64) time.Duration {
	base := ffmpegCombineTimeout
	maxTimeout := ffmpegCombineTimeoutMax
	if maxTimeout < base {
		maxTimeout = base
	}
	if inputBytes <= 0 || ffmpegCombineBytesPerSecond <= 0 {
		return base
	}

	extraSeconds := inputBytes / ffmpegCombineBytesPerSecond
	maxExtraSeconds := int64(maxTimeout-base) / int64(time.Second)
	if extraSeconds >= maxExtraSeconds {
		return maxTimeout
	}

	timeout := base + time.Duration(extraSeconds)*time.Second
	if timeout > maxTimeout {
		return maxTimeout
	}
	return timeout
}

// newCombineTempOutput returns a unique same-directory path for the final mux.
// The path keeps the container extension so ffmpeg selects the same muxer, but
// is never the final output path itself: failed or timed-out muxes can keep this
// file for recovery and never overwrite or remove an existing final output.
func newCombineTempOutput(finalOutputPath string) (string, error) {
	dir := filepath.Dir(finalOutputPath)
	containerExt := filepath.Ext(finalOutputPath)
	base := strings.TrimSuffix(filepath.Base(finalOutputPath), containerExt)

	file, err := os.CreateTemp(dir, base+".part-*"+containerExt)
	if err != nil {
		return "", err
	}
	path := file.Name()

	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return path, err
	}
	// Let ffmpeg create the file with its normal permissions instead of the
	// 0600 mode os.CreateTemp uses. The random suffix still keeps the name
	// unique within this recording.
	if err := os.Remove(path); err != nil {
		return path, err
	}
	return path, nil
}

func combine() {
	outputDir := combineOutputDir()
	tempDir := filepath.Join(outputDir, output+"_temp")
	videoPath := filepath.Join(tempDir, "video."+settings.Recording.Container)
	audioPath := filepath.Join(tempDir, "audio."+settings.Recording.Container)
	options := []string{
		"-y",
		"-i", videoPath,
		"-i", audioPath,
		"-c:v", "copy",
		"-c:a", "copy", "-strict", "-2",
	}

	if strings.EqualFold(settings.Recording.Container, "mp4") {
		options = append(options, "-movflags", "+faststart")
	}

	finalOutputPath := filepath.Join(outputDir, output+"."+settings.Recording.Container)

	muxOutputPath, err := newCombineTempOutput(finalOutputPath)
	if err != nil {
		removeMuxPart(muxOutputPath)
		panic(fmt.Sprintf("failed to create a temporary mux output path (intermediate files kept in %s): %s", tempDir, err))
	}

	options = append(options, muxOutputPath)

	muxTimeout := combineTimeoutFor(combineInputSize(videoPath, audioPath))

	log.Println("Starting composing audio and video into one file...")
	log.Println("Running ffmpeg with options:", options)

	cmd2, err := prepareCombineFFMpeg(options...)
	if err != nil {
		removeMuxPart(muxOutputPath)
		panic(fmt.Sprintf("failed to prepare ffmpeg for muxing (intermediate files kept in %s): %s", tempDir, err))
	}

	if settings.Recording.ShowFFmpegLogs {
		cmd2.Stdout = os.Stdout
		cmd2.Stderr = os.Stderr
	}

	procMu.Lock()
	if ffmpegAborted {
		procMu.Unlock()
		logSkippedFFmpegMux()
		cleanupAbortedMux(muxOutputPath)
		return
	}

	err = cmd2.Start()
	if err != nil {
		aborted := ffmpegAborted
		procMu.Unlock()
		if aborted {
			logSkippedFFmpegMux()
			cleanupAbortedMux(muxOutputPath)
			return
		}
		log.Println("Failed to start ffmpeg:", err)
		removeMuxPart(muxOutputPath)
		panic(fmt.Sprintf("failed to start ffmpeg for muxing (intermediate files kept in %s): %s", tempDir, err))
	}

	abortEpoch := ffmpegAbortEpoch
	cmdCombine = cmd2
	procMu.Unlock()

	timedOut, waitErr := waitProcessWithTimeout(cmd2, muxTimeout)

	procMu.Lock()
	if cmdCombine == cmd2 {
		cmdCombine = nil
	}
	aborted := ffmpegAborted || ffmpegAbortEpoch != abortEpoch
	procMu.Unlock()

	if timedOut {
		if aborted {
			log.Println("FFmpeg mux timed out during an aborted recording.")
			cleanupAbortedMux(muxOutputPath)
			return
		}
		log.Printf("FFmpeg mux did not finish within %s; killed it.", muxTimeout)
		panic(fmt.Sprintf("FFmpeg mux did not finish within %s and was killed (partial mux output kept at %s and intermediate files in %s)", muxTimeout, muxOutputPath, tempDir))
	}
	if waitErr != nil {
		if aborted {
			if reason := currentFFmpegAbortReason(); reason != "" {
				log.Printf("FFmpeg mux was aborted: %s", reason)
			} else {
				log.Println("FFmpeg mux was aborted.")
			}
			cleanupAbortedMux(muxOutputPath)
			return
		}
		panic(fmt.Sprintf("ffmpeg finished abruptly! Please check if you have enough storage. Partial mux output kept at %s and intermediate files in %s. Error: %s", muxOutputPath, tempDir, waitErr))
	}
	if aborted {
		// ffmpeg exited successfully, so the output is complete. A late abort
		// (for example during shutdown) must not discard a finished recording.
		log.Printf("FFmpeg mux was aborted after ffmpeg exited successfully; keeping completed output: %s", finalOutputPath)
	}

	if err := renameMuxFile(muxOutputPath, finalOutputPath); err != nil {
		// The mux itself succeeded: keep the completed .part file as well as the
		// intermediate streams so a locked target cannot destroy the recording.
		panic(fmt.Sprintf("failed to move composed output into place (completed mux output kept at %s and intermediate files in %s): %s", muxOutputPath, tempDir, err))
	}

	log.Println("Finished!")
	log.Println("Video is available at:", finalOutputPath)
	cleanup()
}

func cleanup() {
	log.Println("Cleaning up intermediate files...")

	if output != "" {
		_ = os.RemoveAll(filepath.Join(combineOutputDir(), output+"_temp"))
	}

	log.Println("Finished.")
}

// renameMuxFile moves a completed mux output into place, retrying transient
// rename failures (common on Windows when the destination is briefly locked).
func renameMuxFile(from, to string) error {
	attempts := ffmpegRenameAttempts
	if attempts < 1 {
		attempts = 1
	}

	var err error
	for i := 0; i < attempts; i++ {
		if i > 0 && ffmpegRenameRetryDelay > 0 {
			time.Sleep(ffmpegRenameRetryDelay)
		}
		if err = renameMuxOutput(from, to); err == nil {
			return nil
		}
	}
	return err
}

// removeMuxPart removes only the temporary mux output file, never the
// intermediate streams or an existing final output.
func removeMuxPart(tempOutputPath string) {
	if tempOutputPath == "" {
		return
	}
	if err := os.Remove(tempOutputPath); err != nil && !os.IsNotExist(err) {
		log.Println("Failed to remove temporary mux output file:", err)
	}
}

// cleanupAbortedMux removes temporary mux output and intermediate files for a
// confirmed cancelled recording. Callers must only call this after the mux and
// encoder processes and writers have stopped. It never touches finalOutputPath.
func cleanupAbortedMux(tempOutputPath string) {
	cleanup()
	removeMuxPart(tempOutputPath)
}
