package video

import (
	"fmt"
	"os/exec"
	"sync"
	"unicode/utf8"

	"github.com/wieku/danser-go/framework/platform"
)

// isMissingSharedLibraryError reports whether err looks like a dynamic loader
// failure: exit status 127 on non-darwin POSIX, 0xc0000135 on Windows, or
// dyld/ld.so diagnostics on stderr.
func isMissingSharedLibraryError(err error) bool {
	return platform.IsMissingSharedLibraryError(err)
}

// hasMissingLibraryStderr reports whether stderr contains dynamic loader
// diagnostics for an unresolved shared library (macOS dyld or Linux ld.so).
func hasMissingLibraryStderr(stderr []byte) bool {
	return platform.HasMissingLibraryStderr(stderr)
}

// decoderStderrCaptureLimit bounds decoder stderr retained in memory. It is
// large enough to hold macOS dyld4 "Library not loaded" headers together with
// lengthy "Reason: tried:" search lists while keeping normal decoder noise
// strictly bounded.
const decoderStderrCaptureLimit = 8 * 1024

// limitedStderrBuffer retains bounded subprocess stderr while always draining
// the pipe so a noisy child cannot block on a full pipe. Once output exceeds
// limit, it preserves the first half (loader/startup headers such as macOS
// dyld4 "Library not loaded:") and the trailing half (fatal diagnostics at
// exit).
type limitedStderrBuffer struct {
	mu    sync.Mutex
	limit int
	head  []byte
	tail  []byte
	full  bool
}

func (b *limitedStderrBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.limit <= 0 {
		return len(p), nil
	}
	if b.limit <= 2 {
		// Limits of 1 or 2 bytes cannot hold head + '\n' + tail, so retain
		// only the trailing bytes.
		b.full = true
		b.appendTail(p, b.limit)
		return len(p), nil
	}
	headCap := b.limit / 2
	tailCap := b.limit - headCap - 1 // Reserve 1 byte for the '\n' separator between head and tail.

	if !b.full {
		if len(b.head)+len(p) <= b.limit {
			b.head = append(b.head, p...)
			return len(p), nil
		}
		// Transition to head+tail mode: keep the first headCap bytes in head
		// and seed tail with the remainder (capped to the last tailCap bytes).
		remaining := append(append([]byte(nil), b.head...), p...)
		b.head = append(b.head[:0], remaining[:headCap]...)
		b.full = true
		b.appendTail(remaining[headCap:], tailCap)
		return len(p), nil
	}

	b.appendTail(p, tailCap)
	return len(p), nil
}

func (b *limitedStderrBuffer) appendTail(p []byte, tailCap int) {
	if tailCap <= 0 {
		return
	}
	if len(p) >= tailCap {
		b.tail = append(b.tail[:0], p[len(p)-tailCap:]...)
		return
	}
	overflow := len(b.tail) + len(p) - tailCap
	if overflow > 0 {
		copy(b.tail, b.tail[overflow:])
		b.tail = b.tail[:len(b.tail)-overflow]
	}
	b.tail = append(b.tail, p...)
}

// trimIncompleteTrailingUTF8 copies src and drops an incomplete multi-byte
// UTF-8 sequence split by truncation at the end (at most utf8.UTFMax-1 bytes),
// leaving any earlier invalid bytes untouched.
func trimIncompleteTrailingUTF8(src []byte) []byte {
	head := append([]byte(nil), src...)
	if len(head) == 0 {
		return head
	}
	limit := min(len(head), utf8.UTFMax)
	for back := 1; back <= limit; back++ {
		start := len(head) - back
		if utf8.RuneStart(head[start]) {
			if !utf8.FullRune(head[start:]) {
				head = head[:start]
			}
			break
		}
	}
	return head
}

func (b *limitedStderrBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.full {
		return append([]byte(nil), b.head...)
	}
	head := trimIncompleteTrailingUTF8(b.head)
	tail := append([]byte(nil), b.tail...)
	for len(tail) > 0 && !utf8.RuneStart(tail[0]) {
		tail = tail[1:]
	}
	if len(head) == 0 {
		return tail
	}
	out := make([]byte, 0, len(head)+1+len(tail))
	out = append(out, head...)
	if len(tail) > 0 {
		out = append(out, '\n')
		out = append(out, tail...)
	}
	return out
}

// decoderMissingLibraryHint returns a diagnostic log message when the decoder
// child exited on its own (not via Stop) due to missing shared libraries.
// cmd.Start() never returns *exec.ExitError; loader failures surface from the
// read loop's cmd.Wait() together with captured stderr.
func decoderMissingLibraryHint(waitErr error, stderr []byte, stoppedBeforeEOF bool) string {
	if waitErr == nil || stoppedBeforeEOF {
		return ""
	}
	if !isMissingSharedLibraryError(waitErr) && !hasMissingLibraryStderr(stderr) {
		return ""
	}

	msg := fmt.Sprintf("ffmpeg decoder failed to load required shared libraries; make sure libs (*.so, *.dylib or *.dll) are installed as described at https://github.com/Wieku/danser-go/wiki/FFmpeg. Error: %s", waitErr)
	if detail := missingLibraryErrorDetail(&exec.ExitError{Stderr: stderr}); detail != "" {
		msg += " (" + detail + ")"
	}
	return msg
}

// missingLibraryErrorDetail adds a truncated, single-line stderr snippet from
// exitErr to a loader-failure message. It returns "" when there is no stderr.
func missingLibraryErrorDetail(err error) string {
	return platform.MissingLibraryErrorDetail(err)
}
