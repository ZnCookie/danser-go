package ffmpeg

import (
	"bufio"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/go-gl/gl/v3.3-core/gl"

	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/framework/frame"
	"github.com/wieku/danser-go/framework/goroutines"
	"github.com/wieku/danser-go/framework/graphics/effects"
	"github.com/wieku/danser-go/framework/graphics/hacks"
	"github.com/wieku/danser-go/framework/graphics/texture"
	"github.com/wieku/danser-go/framework/platform"
	"github.com/wieku/danser-go/framework/util/pixconv"
)

const MaxVideoBuffers = 10

var cmdVideo *exec.Cmd

var videoPipe io.WriteCloser

var videoWriteQueue chan *PBO
var endSyncVideo *sync.WaitGroup

var videoError string
var videoErrorMu sync.Mutex
var videoErrorGen uint64
var videoErrorWait *sync.WaitGroup

// videoLogScannerInitialBuffer and videoLogScannerMaxToken size the ffmpeg
// stdout/stderr scanner so unusually long log lines do not trip ErrTooLong and
// prematurely stop draining the child pipes.
var videoLogScannerInitialBuffer = 64 * 1024
var videoLogScannerMaxToken = 1024 * 1024

func setVideoError(msg string) {
	videoErrorMu.Lock()
	videoError = msg
	videoErrorMu.Unlock()
}

func getVideoError() string {
	videoErrorMu.Lock()
	defer videoErrorMu.Unlock()
	return videoError
}

// nextVideoErrorGen advances the video error generation and clears any stale
// message, so log scanners from an earlier recording can no longer write.
func nextVideoErrorGen() uint64 {
	videoErrorMu.Lock()
	defer videoErrorMu.Unlock()
	videoErrorGen++
	videoError = ""
	return videoErrorGen
}

// setVideoErrorIfGen records msg only if gen is still the current generation
// and either no error has been recorded yet or msg is a specific fatal error
// that should replace an earlier generic one.
func setVideoErrorIfGen(gen uint64, msg string) {
	videoErrorMu.Lock()
	defer videoErrorMu.Unlock()
	if gen != videoErrorGen {
		return
	}
	if videoError != "" && !isMoreSevereVideoError(msg, videoError) {
		return
	}
	videoError = msg
}

// scanVideoLogLines splits FFmpeg output on '\n', '\r\n', and bare '\r' so
// long progress updates never accumulate into a single oversized token.
func scanVideoLogLines(data []byte, atEOF bool) (advance int, token []byte, err error) {
	if atEOF && len(data) == 0 {
		return 0, nil, nil
	}
	for i := 0; i < len(data); i++ {
		switch data[i] {
		case '\n':
			return i + 1, data[:i], nil
		case '\r':
			if i+1 < len(data) {
				if data[i+1] == '\n' {
					return i + 2, data[:i], nil
				}
				return i + 1, data[:i], nil
			}
			if !atEOF {
				// Request more data so a split '\r\n' is consumed as one terminator.
				return 0, nil, nil
			}
			return i + 1, data[:i], nil
		}
	}
	if atEOF {
		return len(data), data, nil
	}
	return 0, nil, nil
}

func newVideoLogScanner(r io.Reader) *bufio.Scanner {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, videoLogScannerInitialBuffer), videoLogScannerMaxToken)
	sc.Split(scanVideoLogLines)
	return sc
}

// claimVideoCaptureScannerLocked marks the video log scanner as the owner of
// rFile and publishes errWG so waiters can wait for the scanner. It reports
// false when the capture files were already detached (for example by an abort
// during startVideo), in which case no scanner must be started. The caller must
// hold procMu.
func claimVideoCaptureScannerLocked(rFile *os.File, errWG *sync.WaitGroup) bool {
	if videoCaptureRead != rFile {
		return false
	}
	videoErrorWait = errWG
	videoCaptureScannerStarted = true
	return true
}

// finishVideoCaptureScanner closes the scanner-owned capture files and clears
// the published capture state if this scanner still owns it. A late scanner
// from a previous recording must not clear a newer recording's capture files.
func finishVideoCaptureScanner(rFile, oFile *os.File) {
	_ = rFile.Close()
	_ = oFile.Close()

	procMu.Lock()
	if videoCaptureRead == rFile {
		videoCaptureRead, videoCaptureWrite = nil, nil
		videoCaptureScannerStarted = false
	}
	procMu.Unlock()
}

var freePBOPool chan *PBO

var frameReadQueue = make([]*PBO, 0)

// videoPBOs tracks every PBO allocated for the current recording so the next
// startVideo can release them on the OpenGL thread after the previous writer
// has stopped. Protected by procMu.
var videoPBOs []*PBO

var blend *effects.Blend

var w, h int

var limiter *frame.Limiter

var parsedFormat pixconv.PixFmt

type PBO struct {
	handle     uint32
	memPointer unsafe.Pointer
	data       []byte
	persistent bool

	convFormat pixconv.PixFmt

	sync uintptr
}

func createPBO(format pixconv.PixFmt) *PBO {
	pbo := new(PBO)
	pbo.convFormat = format

	glSize := w * h * 3

	if pbo.convFormat == pixconv.I420 || pbo.convFormat == pixconv.NV12 {
		glSize = w * h * 3 / 2
	}

	gl.CreateBuffers(1, &pbo.handle)

	if hacks.HasBufferStorage {
		gl.NamedBufferStorage(pbo.handle, glSize, gl.Ptr(nil), gl.MAP_PERSISTENT_BIT|gl.MAP_COHERENT_BIT|gl.MAP_READ_BIT)

		pbo.memPointer = gl.MapNamedBufferRange(pbo.handle, 0, glSize, gl.MAP_PERSISTENT_BIT|gl.MAP_COHERENT_BIT|gl.MAP_READ_BIT)
		pbo.data = unsafe.Slice((*byte)(pbo.memPointer), glSize)
		pbo.persistent = true
	} else {
		gl.NamedBufferData(pbo.handle, glSize, gl.Ptr(nil), gl.STREAM_READ)

		pbo.data = make([]byte, glSize)
	}

	return pbo
}

// releaseVideoPBOObjects deletes the GL sync and buffer objects owned by a PBO.
// It must run on the main/OpenGL thread.
func releaseVideoPBOObjects(pbo *PBO) {
	if pbo == nil {
		return
	}
	if pbo.sync != 0 {
		gl.DeleteSync(pbo.sync)
		pbo.sync = 0
	}
	if pbo.handle != 0 {
		gl.DeleteBuffers(1, &pbo.handle)
		pbo.handle = 0
	}
	pbo.memPointer = nil
	pbo.data = nil
}

// releaseVideoPBO is a seam for tests without a GL context.
var releaseVideoPBO = releaseVideoPBOObjects

// runOnMain runs a function on the main/OpenGL thread. The variable is a seam
// for tests that do not initialize goroutines.RunMain.
var runOnMain = goroutines.CallMain

// resetVideoState releases PBOs from a previous recording and clears the video
// pipeline globals before startVideo allocates new resources. GL release is
// dispatched to the main thread. If the previous writer has not stopped yet,
// its PBOs are not released, because the writer may still be reading from them.
func resetVideoState() {
	procMu.Lock()
	wg := endSyncVideo
	procMu.Unlock()

	if wg != nil && !waitGroupWithTimeout(wg, ffmpegStopWriterTimeout) {
		log.Printf("Previous video writer did not stop within %s; leaving its PBOs allocated.", ffmpegStopWriterTimeout)
		procMu.Lock()
		videoPBOs = nil
		frameReadQueue = nil
		freePBOPool = nil
		videoWriteQueue = nil
		endSyncVideo = nil
		videoErrorWait = nil
		procMu.Unlock()
		// Close capture pipes so the previous recording's log scanner reaches EOF
		// instead of leaking its pipe fds when the next startVideo overwrites them.
		closeVideoCaptureFiles()
		// Advance the generation so the stuck recording's scanner can't pollute
		// the next recording's error state.
		nextVideoErrorGen()
		return
	}

	// Close the previous capture pipe so its log scanner can reach EOF, then
	// wait for that scanner to exit before starting the new one.
	closeVideoCaptureFiles()

	procMu.Lock()
	oldErrWG := videoErrorWait
	videoErrorWait = nil
	procMu.Unlock()

	if oldErrWG != nil {
		if !waitGroupWithTimeout(oldErrWG, ffmpegVideoErrorWaitTimeout) {
			log.Printf("Previous video log scanner did not stop within %s; ignoring its late errors.", ffmpegVideoErrorWaitTimeout)
		}
	}

	// Only the first error/warning line per recording is kept by the log
	// scanner; advancing the generation and clearing any stale message ensures
	// a previous recording's scanner can't pollute this one and a second
	// recording in the same process reports its own failures.
	nextVideoErrorGen()

	procMu.Lock()
	pbos := videoPBOs
	videoPBOs = nil
	frameReadQueue = nil
	freePBOPool = nil
	videoWriteQueue = nil
	endSyncVideo = nil
	procMu.Unlock()

	if len(pbos) > 0 {
		runOnMain(func() {
			for _, pbo := range pbos {
				releaseVideoPBO(pbo)
			}
		})
	}
}

var rgbToYuvConverter *effects.RGBYUV

// videoEncoderContainerArgs returns container-specific codec arguments for the
// selected encoder. VideoToolbox HEVC output needs the hvc1 tag to play in
// Apple players; FFmpeg defaults to hev1.
func videoEncoderContainerArgs(encoder, container string) []string {
	if strings.ToLower(encoder) == "hevc_videotoolbox" && strings.EqualFold(container, "mp4") {
		return []string{"-tag:v", "hvc1"}
	}

	return nil
}

// resolveVideoOutputPixelFormat returns the raw input pixel format for the
// selected encoder. QSV and VideoToolbox prefer nv12, and Software AV1 only
// accepts yuv420p, so the configured PixelFormat is ignored for those encoders.
func resolveVideoOutputPixelFormat(encoder, pixelFormat string) string {
	encoder = strings.ToLower(encoder)

	switch {
	case strings.HasSuffix(encoder, "_qsv"):
		return "nv12"
	case encoder == "libsvtav1":
		return "yuv420p"
	case encoder == "h264_videotoolbox" || encoder == "hevc_videotoolbox":
		return "nv12"
	default:
		return strings.ToLower(pixelFormat)
	}
}

// videoLogErrorLine extracts the encoder error message from an ffmpeg log line.
// Lines without the "] " prefix separator or without a recognized fatal error
// phrase are ignored. It returns the message after "] " (without the encoder
// prefix).
func videoLogErrorLine(line string) (string, bool) {
	msg, matched := matchVideoLogErrorLine(line)
	return msg, matched
}

// videoLogNonFatalErrorPhrases are encoder log lines that contain error
// wording but do not abort encoding; FFmpeg continues with a fallback. They are
// ignored so they cannot mask a later fatal error with the first-error-wins
// policy.
var videoLogNonFatalErrorPhrases = []string{
	"unknown profile id:",
	"vt session restarted because of a kvtinvalidsessionerr error.",
	"property is not supported on this device. ignoring.",
	"ignoring ",
	"using default",
	"value ignored",
	"non monotonically increasing dts to muxer",
}

// videoLogFatalErrorPhrases are fatal encoder error phrases that take
// precedence over the non-fatal fallback phrases, generic error keywords, and
// trailing wrapper summaries below.
var videoLogFatalErrorPhrases = []string{
	"cannot create compression session",
	"-constant_bit_rate true is not supported",
	"not available for encoder",
	"no capable devices found",
	"cannot encode frame:",
	"error encoding frame:",
	"error flushing frames:",
	"cannot prepare encoder:",
	"could not get pixel buffer pool.",
	"error getting pixel buffer pool.",
	"could not create pixel buffer from pool:",
	"error creating frame from pool:",
	"extradata frame dropped, no param sets",
	"try -allow_sw 1.",
	"error setting bitrate property:",
	"error setting max bitrate property:",
	"error setting quality property:",
	"error setting constant bit rate property:",
	"error setting pixel aspect ratio",
	"error setting 'max key-frame interval' property:",
	"error setting 'allow frame reordering' property:",
	"error getting parameter set sizes:",
	"error getting parameter set data:",
	"buffer too small for parameter sets.",
	"no video format.",
	"could not get parameter sets.",
	"could not copy param sets.",
	"error getting buffer format description.",
	"error getting length code size:",
	"could not get pixel format for color format",
	"error retrieving the supported property dictionary",
	"no mapping for avcodecid",
	"doesn't support automatic bitrate in low_delay mode",
	"cannot copy length:",
	"cannot copy type:",
	"cannot copy data:",
	"cannot get format description.",
	"error copying packet data:",
	"error getting block buffer",
	"dts is invalid.",
	"different number of planes in avframe and cvpixelbuffer.",
	"could not lock base address of cvpixelbuffer",
	"could not unlock cvpixelbuffer base address",
	"cannot convert format",
	"error sending frame for extradata:",
	"error writing trailer",
	"error closing file",
	"error muxing a packet",
	"error submitting a packet to the muxer",
	// FFmpeg 8 muxer/filter graph failures (e.g. out#0/mp4, vf#0:0, AVFilterGraph).
	"could not write header",
	"could not write trailer",
	"error sending frames to consumers",
	"task finished with error code:",
	"terminating thread with return code",
	"nothing was written into output file",
	"no such filter:",
	"could not open encoder before eof",
}

// videoLogWrapperErrorPhrases are generic summary lines FFmpeg prints after an
// encoder already logged its specific failure reason. They are matched as a
// fallback with the lowest severity so they never overwrite a root-cause error.
var videoLogWrapperErrorPhrases = []string{
	"error while opening encoder",
	"error initializing output stream",
	"error initializing the output stream",
	"error opening output",
}

// videoLogBareFatalPrefixes are fatal messages that FFmpeg may print without a
// "[context] " prefix. Generic bare "Error:" lines are intentionally excluded
// so unrelated log text is not misclassified.
var videoLogBareFatalPrefixes = []string{
	"error initializing output stream",
	"error initializing the output stream",
	"error while opening encoder",
	"error opening output",
}

// videoLogGenericErrorKeywords are generic fatal error phrases matched
// case-insensitively after the "] " prefix separator.
var videoLogGenericErrorKeywords = []string{
	"error initializing",
	"error creating",
	"error setting",
	"invalid",
	"incompatible",
	"not divisible",
	"exceeds",
	"failed",
	"no capable devices found",
	"does not support",
	"is not supported",
	"cannot create compression session",
	"not available for encoder",
	"error encoding",
	"error getting",
	"error copying",
}

const (
	videoErrorSeverityWrapper = 1
	videoErrorSeverityGeneric = 2
	videoErrorSeverityFatal   = 3
)

// matchVideoLogErrorLine extracts the encoder error message from an ffmpeg log
// line. FFmpeg emits progress updates separated by bare '\r', so a single token
// from bufio.ScanLines may concatenate a progress line and a fatal error; split
// on '\r' and keep the highest-severity match (earliest on ties). Lines without
// a leading "[context] " tag are only matched against explicit bare fatal
// prefixes. Non-fatal fallback lines are recognized and excluded so they do not
// mask later fatal errors. Fatal phrases take precedence over generic matching,
// and trailing wrapper summaries act only as a lowest-priority fallback.
func matchVideoLogErrorLine(line string) (string, bool) {
	if !strings.ContainsRune(line, '\r') {
		return matchVideoLogErrorSegment(line)
	}

	var bestMsg string
	bestSeverity := 0
	for _, seg := range strings.Split(line, "\r") {
		if strings.TrimSpace(seg) == "" {
			continue
		}
		msg, ok := matchVideoLogErrorSegment(seg)
		if !ok {
			continue
		}
		sev := videoErrorMessageSeverity(msg)
		if bestMsg == "" || sev > bestSeverity {
			bestMsg = msg
			bestSeverity = sev
		}
	}
	if bestMsg == "" {
		return "", false
	}
	return bestMsg, true
}

func matchVideoLogErrorSegment(line string) (string, bool) {
	trimmedLine := strings.TrimLeft(line, " ")
	var (
		contextPrefix string
		cutLine       string
		ok            bool
	)
	if strings.HasPrefix(trimmedLine, "[") {
		contextPrefix, cutLine, ok = strings.Cut(trimmedLine, "] ") // searching for encoder error
	}
	if !ok {
		lower := strings.ToLower(strings.TrimSpace(line))
		for _, prefix := range videoLogBareFatalPrefixes {
			if strings.HasPrefix(lower, prefix) {
				return strings.TrimSpace(line), true
			}
		}
		return "", false
	}

	// FFmpeg may emit multiple leading bracketed tags, e.g.
	// "[enc#0:0 @ 0x...] [hevc_videotoolbox @ 0x...] message". Walk through
	// consecutive leading bracket tags so contextPrefix covers all of them
	// while preserving the body starting after the last leading tag.
	trimmedRest := strings.TrimLeft(cutLine, " ")
	for strings.HasPrefix(trimmedRest, "[") {
		nextTag, nextRest, found := strings.Cut(trimmedRest, "] ")
		if !found {
			break
		}
		contextPrefix += "] " + nextTag
		cutLine = nextRest
		trimmedRest = strings.TrimLeft(cutLine, " ")
	}

	contextPrefix = strings.ToLower(contextPrefix)
	lineLower := strings.ToLower(cutLine)

	for _, phrase := range videoLogFatalErrorPhrases {
		if strings.Contains(lineLower, phrase) {
			// videotoolboxenc ignores kVTCompressionPropertyKey_DataRateLimits
			// failures for HEVC (older macOS releases lack it) and keeps encoding.
			if phrase == "error setting max bitrate property:" && strings.Contains(contextPrefix, "hevc_videotoolbox") {
				return "", false
			}
			return cutLine, true
		}
	}

	for _, phrase := range videoLogNonFatalErrorPhrases {
		if strings.Contains(lineLower, phrase) {
			return "", false
		}
	}

	// VideoToolbox logs non-fatal fallback errors for optional properties
	// (profile/level, realtime, entropy, alpha) and keeps encoding. Fatal
	// VideoToolbox property errors are matched above in videoLogFatalErrorPhrases;
	// scope this ignore to VideoToolbox so libx264/libx265/libsvtav1 "Error setting"
	// failures remain reported.
	if strings.Contains(contextPrefix, "videotoolbox") && strings.Contains(lineLower, "error setting") {
		return "", false
	}

	for _, keyword := range videoLogGenericErrorKeywords {
		if strings.Contains(lineLower, keyword) {
			return cutLine, true
		}
	}

	for _, phrase := range videoLogWrapperErrorPhrases {
		if strings.Contains(lineLower, phrase) {
			return cutLine, true
		}
	}

	return "", false
}

// isMoreSevereVideoError reports whether msg should replace prev as the
// recorded video error. A specific fatal encoder error supersedes generic and
// wrapper errors; a generic error supersedes a trailing FFmpeg wrapper summary;
// equal severity keeps the earliest message.
func isMoreSevereVideoError(msg, prev string) bool {
	return videoErrorMessageSeverity(msg) > videoErrorMessageSeverity(prev)
}

// videoErrorMessageSeverity rates a recorded message by how specific its match
// is: explicit fatal encoder phrases rank highest, generic encoder errors (and
// output-open errors carrying a concrete ": <reason>") rank in the middle, and
// trailing FFmpeg wrapper summaries rank lowest so they never overwrite a
// root-cause encoder error.
func videoErrorMessageSeverity(msg string) int {
	lower := strings.ToLower(msg)
	for _, phrase := range videoLogFatalErrorPhrases {
		if strings.Contains(lower, phrase) {
			return videoErrorSeverityFatal
		}
	}
	for _, phrase := range videoLogWrapperErrorPhrases {
		if strings.Contains(lower, phrase) {
			// "Error opening output file <path>: No space left on device" carries
			// the underlying OS/muxer cause rather than summarizing an earlier
			// encoder error, so keep it at generic severity where later generic
			// keywords cannot overwrite it.
			if phrase == "error opening output" &&
				!strings.Contains(lower, "error while opening encoder") &&
				!strings.Contains(lower, "error initializing") {
				if idx := strings.Index(lower, phrase); idx >= 0 {
					if _, reason, ok := strings.Cut(lower[idx+len(phrase):], ": "); ok && strings.TrimSpace(reason) != "" {
						return videoErrorSeverityGeneric
					}
				}
			}
			return videoErrorSeverityWrapper
		}
	}
	return videoErrorSeverityGeneric
}

func startVideo(fps, _w, _h int) {
	resetVideoState()

	w, h = _w, _h

	if settings.Recording.MotionBlur.Enabled {
		fps /= settings.Recording.MotionBlur.OversampleMultiplier
	}

	encoder := strings.ToLower(settings.Recording.Encoder)
	outputFormat := resolveVideoOutputPixelFormat(encoder, settings.Recording.PixelFormat)

	parsedFormat = pixconv.ARGB

	switch outputFormat {
	case "yuv420p":
		parsedFormat = pixconv.I420
	case "yuv444p":
		parsedFormat = pixconv.I444
	case "nv12":
		parsedFormat = pixconv.NV12
	}

	if parsedFormat != pixconv.ARGB && !hacks.HasGetTextureSubImage {
		log.Printf("GL_ARB_get_texture_sub_image is not supported, falling back to rgb24 readback (ffmpeg will convert to %s)", outputFormat)
		parsedFormat = pixconv.ARGB
	}

	if !hacks.HasBufferStorage {
		log.Println("GL_ARB_buffer_storage is not supported, using non-persistent PBO readback fallback")
	}

	var filters []string

	inputPixFmt := "rgb24"
	if parsedFormat != pixconv.ARGB {
		inputPixFmt = outputFormat
	} else {
		filters = append(filters, "vflip")
	}

	videoFilters := strings.TrimSpace(settings.Recording.Filters)
	if len(videoFilters) > 0 {
		filters = append(filters, videoFilters)
	}

	tempDir := filepath.Join(settings.Recording.GetOutputDir(), output+"_temp")

	if err := os.MkdirAll(tempDir, 0755); err != nil {
		panic(err)
	}

	encOptions, err := settings.Recording.GetEncoderOptions().GenerateFFmpegArgs()
	if err != nil {
		panic(fmt.Sprintf("encoder \"%s\": %s", encoder, err))
	}

	procMu.Lock()

	inputName, aborted, err := prepareInputPipeLocked(tempDir, &videoPipe)
	if aborted {
		procMu.Unlock()
		return
	}
	if err != nil {
		procMu.Unlock()
		panic(err)
	}

	options := []string{
		"-y",  //(optional) overwrite output file if it exists
		"-an", // no audio
		"-f", "rawvideo",
		"-c:v", "rawvideo",
		"-s", fmt.Sprintf("%dx%d", w, h), //size of one frame
		"-pix_fmt", inputPixFmt,
		"-r", strconv.Itoa(fps), //frames per second
	}

	if inputPixFmt != "rgb24" {
		options = append(options,
			"-color_range", "1",
			"-colorspace", "1",
			"-color_trc", "1",
			"-color_primaries", "1",
		)
	}

	options = append(options,
		"-i", inputName, //The input comes from a videoPipe
	)

	if len(filters) > 0 {
		options = append(options, "-vf", strings.Join(filters, ","))
	}

	options = append(options,
		"-c:v", encoder,
		"-color_range", "1",
		"-colorspace", "1",
		"-color_trc", "1",
		"-color_primaries", "1",
		"-movflags", "+write_colr",
	)

	if parsedFormat == pixconv.ARGB {
		options = append(options, "-pix_fmt", outputFormat)
	}

	options = append(options, videoEncoderContainerArgs(encoder, settings.Recording.Container)...)

	if encOptions != nil {
		options = append(options, encOptions...)
	}

	options = append(options, filepath.Join(tempDir, "video."+settings.Recording.Container))

	log.Println("Running ffmpeg with options:", options)

	cmdVideo, err = platform.PrepareFFMpeg("ffmpeg", options...)
	if err != nil || cmdVideo == nil {
		vp, vc := detachVideoLocked()
		procMu.Unlock()
		cleanupFFmpegStart(vp, vc)
		if err != nil {
			panic(err)
		}
		panic("ffmpeg's video process could not be prepared")
	}

	if err = attachInputPipeLocked(cmdVideo, &videoPipe); err != nil {
		vp, vc := detachVideoLocked()
		procMu.Unlock()
		cleanupFFmpegStart(vp, vc)
		panic(err)
	}

	rFile, oFile, err := os.Pipe()
	if err != nil {
		vp, vc := detachVideoLocked()
		procMu.Unlock()
		cleanupFFmpegStart(vp, vc)
		panic(err)
	}

	outList := []io.Writer{oFile}
	errList := []io.Writer{oFile}

	if settings.Recording.ShowFFmpegLogs {
		outList = append(outList, os.Stdout)
		errList = append(errList, os.Stderr)
	}

	cmdVideo.Stdout = io.MultiWriter(outList...)
	cmdVideo.Stderr = io.MultiWriter(errList...)

	err = cmdVideo.Start()
	if err != nil {
		vp, vc := detachVideoLocked()
		procMu.Unlock()
		_ = rFile.Close()
		_ = oFile.Close()
		cleanupFFmpegStart(vp, vc)
		panic(fmt.Sprintf("ffmpeg's video process failed to start! Please check if video parameters are entered correctly or video codec is supported by provided container. Error: %s", err))
	}

	vp := videoPipe
	if vp == nil {
		// Defensive: never hand a nil writer to the video goroutine.
		_, vc := detachVideoLocked()
		procMu.Unlock()
		_ = rFile.Close()
		_ = oFile.Close()
		cleanupFFmpegStart(nil, vc)
		panic("ffmpeg's video pipe was not created")
	}

	abort := newAbortSignal()
	videoAbort = abort
	videoCaptureRead, videoCaptureWrite = rFile, oFile
	procMu.Unlock()

	freePBOPool = make(chan *PBO, MaxVideoBuffers)

	goroutines.CallMain(func() {
		if parsedFormat != pixconv.ARGB {
			rgbToYuvConverter = effects.NewRGBYUV(w, h, parsedFormat != pixconv.I444 && parsedFormat != pixconv.I422)
		}

		created := make([]*PBO, 0, MaxVideoBuffers)
		for range MaxVideoBuffers {
			pbo := createPBO(parsedFormat)
			created = append(created, pbo)
			freePBOPool <- pbo
		}
		procMu.Lock()
		videoPBOs = append(videoPBOs, created...)
		procMu.Unlock()

		if settings.Recording.MotionBlur.Enabled {
			bFrames := settings.Recording.MotionBlur.BlendFrames
			blend = effects.NewBlend(w, h, bFrames, calculateWeights(bFrames))
		}
	})

	queue := make(chan *PBO, MaxVideoBuffers)

	procMu.Lock()
	videoWriteQueue = queue
	procMu.Unlock()

	limiter = frame.NewLimiter(settings.Recording.EncodingFPSCap)

	errWG := &sync.WaitGroup{}
	errWG.Add(1)
	errGen := nextVideoErrorGen()

	procMu.Lock()
	scannerOwned := claimVideoCaptureScannerLocked(rFile, errWG)
	procMu.Unlock()

	if scannerOwned {
		goroutines.Run(func() {
			defer errWG.Done()
			defer finishVideoCaptureScanner(rFile, oFile)

			sc := newVideoLogScanner(rFile)

			for sc.Scan() {
				if msg, ok := videoLogErrorLine(sc.Text()); ok {
					setVideoErrorIfGen(errGen, encoder+": "+msg)
				}
			}
			if err := sc.Err(); err != nil {
				log.Printf("FFmpeg video log scanner error: %v", err)
				_, _ = io.Copy(io.Discard, rFile)
			}

		})
	} else {
		// An abort already detached and closed the capture files before the
		// scanner could claim them. Do not publish writer state or start a
		// writer goroutine for an already-aborted recording.
		_ = rFile.Close()
		_ = oFile.Close()
		procMu.Lock()
		if videoWriteQueue == queue {
			videoWriteQueue = nil
		}
		procMu.Unlock()
		return
	}

	wg := &sync.WaitGroup{}
	endSyncVideo = wg
	wg.Add(1)

	pool := freePBOPool
	goroutines.RunOS(func() {
		defer wg.Done()
		runVideoWriter(vp, queue, pool, abort, func(msg string) { panic(msg) })
	})
}

func stopVideo() {
	log.Println("Waiting for video to finish writing...")

	procMu.Lock()
	q, wg, abort := videoWriteQueue, endSyncVideo, videoAbort
	procMu.Unlock()

	if q == nil || wg == nil {
		log.Println("Video writer was not started, skipping video stop.")
		closeVideoCaptureFiles()
		return
	}

	checkData(true, true)

	procMu.Lock()
	if videoWriteQueue == q {
		close(q)
		videoWriteQueue = nil
	}
	procMu.Unlock()

	writerTimedOut := !waitGroupWithTimeout(wg, ffmpegStopWriterTimeout)
	if writerTimedOut {
		log.Printf("Video writer did not finish within %s, aborting ffmpeg video process.", ffmpegStopWriterTimeout)
		procMu.Lock()
		markFFmpegAbortedLocked(fmt.Sprintf("video writer flush timed out after %s", ffmpegStopWriterTimeout))
		abort.Abort()
		procMu.Unlock()
	}

	procMu.Lock()
	vp, vc := detachVideoLocked()
	procMu.Unlock()

	if writerTimedOut {
		// Unblock the writer by closing the input pipe and kill the child so its
		// stdout closes too; then wait for the writer goroutine to exit.
		if vp != nil {
			_ = vp.Close()
			vp = nil
		}
		if vc != nil && vc.Process != nil {
			_ = vc.Process.Kill()
		}
		if !waitGroupWithTimeout(wg, ffmpegStopWriterTimeout) {
			log.Println("Timed out waiting for video writer to exit after abort.")
		}
	}

	log.Println("Finished! Stopping video pipe...")

	if vp != nil {
		_ = vp.Close()
	}

	log.Println("Video pipe closed. Waiting for video ffmpeg process to finish...")

	var processErr error
	var processTimedOut bool
	if vc != nil {
		processTimedOut, processErr = waitProcessWithTimeout(vc, ffmpegStopProcessTimeout)
		if processTimedOut {
			log.Printf("Video ffmpeg process did not exit within %s after pipe close; killed it.", ffmpegStopProcessTimeout)
			procMu.Lock()
			markFFmpegAbortedLocked(fmt.Sprintf("video ffmpeg process did not exit within %s after pipe close", ffmpegStopProcessTimeout))
			procMu.Unlock()
		}
		if processErr != nil {
			log.Printf("Video ffmpeg process exited with error: %s", processErr)
		}
	}

	finishVideoCaptureFiles()

	// The log scanner drains during finishVideoCaptureFiles, so any captured
	// encoder error is now available and must be included in the abort reason
	// instead of reporting only the bare exit status.
	if videoErr := getVideoError(); videoErr != "" {
		log.Printf("Video ffmpeg reported error: %s", videoErr)
		if processErr != nil && !processTimedOut {
			reason := fmt.Sprintf("video ffmpeg process exited with error: %s: %s", processErr, videoErr)
			procMu.Lock()
			if !ffmpegAborted || strings.HasPrefix(ffmpegAbortReason, "video ffmpeg process exited with error:") {
				markFFmpegAbortedLocked(reason)
			}
			procMu.Unlock()
		}
	}

	if processErr != nil && !processTimedOut {
		procMu.Lock()
		if !ffmpegAborted {
			markFFmpegAbortedLocked(fmt.Sprintf("video ffmpeg process exited with error: %s", processErr))
		}
		procMu.Unlock()
	}

	log.Println("Video process finished.")
}

func PreFrame() {
	if settings.Recording.MotionBlur.Enabled {
		blend.Begin()
	} else if rgbToYuvConverter != nil {
		rgbToYuvConverter.Begin()
	}
}

var frameNumber = int64(-1)

func MakeFrame() {
	frameNumber++

	if settings.Recording.MotionBlur.Enabled {
		blend.End()

		if frameNumber%int64(settings.Recording.MotionBlur.OversampleMultiplier) != 0 {
			return
		}

		if rgbToYuvConverter != nil {
			rgbToYuvConverter.Begin()
		}

		blend.Blend()
	}

	var yuvFull, yuvHalf []texture.Texture

	if rgbToYuvConverter != nil {
		rgbToYuvConverter.End()

		yuvFull, yuvHalf = rgbToYuvConverter.Draw()
	}

	checkData(len(freePBOPool) == 0, false) // Force wait for at least one frame to be retrieved if pbo pool is empty

	abort := currentVideoAbort()
	if abort.isAborted() {
		return
	}

	pbo, ok := waitVideoPBO(freePBOPool, abort) // Wait for free PBO
	if !ok {
		return
	}

	//gl.MemoryBarrier(gl.PIXEL_BUFFER_BARRIER_BIT)

	gl.BindBuffer(gl.PIXEL_PACK_BUFFER, pbo.handle)

	gl.PixelStorei(gl.PACK_ALIGNMENT, 1)

	if pbo.convFormat == pixconv.NV12 {
		gl.GetTextureSubImage(yuvFull[0].GetID(), 0, 0, 0, 0, int32(w), int32(h), 1, gl.RED, gl.UNSIGNED_BYTE, int32(w*h), gl.Ptr(nil))

		gl.GetTextureSubImage(yuvHalf[0].GetID(), 0, 0, 0, 0, int32(w/2), int32(h/2), 1, gl.RG, gl.UNSIGNED_BYTE, int32(w*h/2), gl.PtrOffset(w*h))
	} else if pbo.convFormat == pixconv.I420 {
		gl.GetTextureSubImage(yuvFull[0].GetID(), 0, 0, 0, 0, int32(w), int32(h), 1, gl.RED, gl.UNSIGNED_BYTE, int32(w*h), gl.Ptr(nil))

		gl.GetTextureSubImage(yuvHalf[0].GetID(), 0, 0, 0, 0, int32(w/2), int32(h/2), 1, gl.RED, gl.UNSIGNED_BYTE, int32(w*h/4), gl.PtrOffset(w*h))
		gl.GetTextureSubImage(yuvHalf[1].GetID(), 0, 0, 0, 0, int32(w/2), int32(h/2), 1, gl.RED, gl.UNSIGNED_BYTE, int32(w*h/4), gl.PtrOffset(w*h*5/4))
	} else if pbo.convFormat != pixconv.ARGB { //Read as yuv444p
		gl.GetTextureSubImage(yuvFull[0].GetID(), 0, 0, 0, 0, int32(w), int32(h), 1, gl.RED, gl.UNSIGNED_BYTE, int32(w*h), gl.Ptr(nil))
		gl.GetTextureSubImage(yuvFull[1].GetID(), 0, 0, 0, 0, int32(w), int32(h), 1, gl.RED, gl.UNSIGNED_BYTE, int32(w*h), gl.PtrOffset(w*h))
		gl.GetTextureSubImage(yuvFull[2].GetID(), 0, 0, 0, 0, int32(w), int32(h), 1, gl.RED, gl.UNSIGNED_BYTE, int32(w*h), gl.PtrOffset(w*h*2))
	} else {
		gl.ReadPixels(0, 0, int32(w), int32(h), uint32(gl.RGB), gl.UNSIGNED_BYTE, gl.Ptr(nil))
	}

	pbo.sync = gl.FenceSync(gl.SYNC_GPU_COMMANDS_COMPLETE, 0)

	gl.Flush()

	procMu.Lock()
	if abort.isAborted() {
		procMu.Unlock()
		return
	}
	frameReadQueue = append(frameReadQueue, pbo)
	procMu.Unlock()

	checkData(false, false)

	limiter.Sync()
}

func checkData(waitForFirst, waitForAll bool) { // I tried to do that on another thread, but it needs another opengl context and creates other funky problems
	abort := currentVideoAbort()
	if abort.isAborted() {
		return
	}

	procMu.Lock()
	queue := videoWriteQueue
	procMu.Unlock()
	if queue == nil {
		return
	}

	for i := 0; ; i++ {
		procMu.Lock()
		if abort.isAborted() || len(frameReadQueue) == 0 {
			procMu.Unlock()
			return
		}
		pbo := frameReadQueue[0]
		procMu.Unlock()

		status := int32(gl.SIGNALED)

		if (i == 0 && waitForFirst) || waitForAll {
			for {
				if abort.isAborted() {
					return
				}
				iStat := gl.ClientWaitSync(pbo.sync, 0, gl.TIMEOUT_IGNORED)

				if iStat == gl.ALREADY_SIGNALED || iStat == gl.CONDITION_SATISFIED {
					break
				}
			}
		} else {
			gl.GetSynciv(pbo.sync, gl.SYNC_STATUS, 1, nil, &status)
		}

		if status != gl.SIGNALED {
			return
		}

		gl.DeleteSync(pbo.sync)
		pbo.sync = 0

		if !pbo.persistent {
			ptr := gl.MapNamedBufferRange(pbo.handle, 0, len(pbo.data), gl.MAP_READ_BIT)
			if ptr != nil {
				copy(pbo.data, unsafe.Slice((*byte)(ptr), len(pbo.data)))
				gl.UnmapNamedBuffer(pbo.handle)
			} else {
				gl.GetNamedBufferSubData(pbo.handle, 0, len(pbo.data), gl.Ptr(pbo.data))
			}
		}

		procMu.Lock()
		if len(frameReadQueue) > 0 && frameReadQueue[0] == pbo {
			frameReadQueue = frameReadQueue[1:]
		}
		procMu.Unlock()

		if !sendVideoPBO(queue, pbo, abort) {
			return
		}
	}
}

// waitVideoPBO receives a free PBO or returns false when the recording was
// aborted (for example because the writer exited early).
func waitVideoPBO(pool <-chan *PBO, abort *abortSignal) (*PBO, bool) {
	select {
	case pbo := <-pool:
		return pbo, true
	case <-abort.Done():
		return nil, false
	}
}

// sendVideoPBO queues a frame for the writer or returns false when aborted,
// preventing the producer from blocking forever on a dead writer.
func sendVideoPBO(queue chan<- *PBO, pbo *PBO, abort *abortSignal) bool {
	if queue == nil {
		return false
	}
	select {
	case queue <- pbo:
		return true
	case <-abort.Done():
		return false
	}
}

// runVideoWriter writes queued PBO frames to vp and recycles them. A stalled
// write aborts the recording after ffmpegWriteTimeout, and an abort signal ends
// an idle writer. On write error it returns quietly when aborted (abort closes
// pipes intentionally), otherwise reporting via panicFn. It aborts the producer
// signal when exiting so producers never stay blocked on a dead writer.
func runVideoWriter(vp io.Writer, queue <-chan *PBO, pool chan<- *PBO, abort *abortSignal, panicFn func(string)) {
	defer abort.Abort()
	writeTimeout := ffmpegWriteTimeout
	var writeTimedOut atomic.Bool
	watchdog := newWriteWatchdog(writeTimeout, func() {
		if !abort.isAborted() {
			abortFFmpegWithCallback(fmt.Sprintf("video pipe write stalled for %s", writeTimeout), func() {
				writeTimedOut.Store(true)
			})
		}
	})
	defer watchdog.stopWatchdog()

	for {
		var pbo *PBO

		select {
		case next, ok := <-queue:
			if !ok {
				return
			}
			pbo = next
		case <-abort.Done():
			return
		}

		if _, err2 := watchdog.write(vp, pbo.data); err2 != nil {
			if writeTimedOut.Load() {
				// On non-Windows POSIX FIFOs opened O_RDWR, danser keeps a reader
				// descriptor open so ffmpeg exiting early does not produce EPIPE;
				// instead the write stalls until the watchdog fires. Wait briefly
				// for the log scanner and surface the encoder error if captured.
				procMu.Lock()
				errWG := videoErrorWait
				procMu.Unlock()
				if errWG != nil {
					waitGroupWithTimeout(errWG, ffmpegVideoErrorWaitTimeout)
				}
				if msg := getVideoError(); msg != "" {
					panicFn(fmt.Sprintf("ffmpeg's video process finished abruptly! Please check if you have enough storage or video parameters are entered correctly. Error: %s", msg))
					return
				}
				panicFn(fmt.Sprintf("ffmpeg's video process stalled or exited early! Please check if you have enough storage or video parameters are entered correctly. Error: video pipe write timed out after %s (%s)", writeTimeout, err2.Error()))
				return
			}
			if isFFmpegAborted() || abort.isAborted() {
				return
			}

			// A non-abort write error means the encoder input failed. Abort and
			// close capture pipes first so producers unblock and the log scanner
			// can reach EOF instead of leaving us on an unbounded Wait.
			abortFFmpeg(fmt.Sprintf("video pipe write failed: %s", err2.Error()))
			abort.Abort()

			errorMsg := err2.Error()
			procMu.Lock()
			errWG := videoErrorWait
			procMu.Unlock()
			if errWG != nil {
				waitGroupWithTimeout(errWG, ffmpegVideoErrorWaitTimeout)
			}
			if msg := getVideoError(); msg != "" {
				errorMsg = msg
			}
			panicFn(fmt.Sprintf("ffmpeg's video process finished abruptly! Please check if you have enough storage or video parameters are entered correctly. Error: %s", errorMsg))
			return
		}
		if !sendVideoPBO(pool, pbo, abort) {
			return
		}
	}
}
