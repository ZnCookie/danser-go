package ffmpeg

import (
	"strings"
	"testing"
)

func TestVideoLogErrorLine(t *testing.T) {
	tests := []struct {
		name    string
		line    string
		wantMsg string
		wantOK  bool
	}{
		{
			name:    "videotoolbox constant bit rate not supported",
			line:    "[h264_videotoolbox @ 0x7f000000] Error: -constant_bit_rate true is not supported by the encoder.",
			wantMsg: "Error: -constant_bit_rate true is not supported by the encoder.",
			wantOK:  true,
		},
		{
			name:    "videotoolbox cannot create compression session",
			line:    "[h264_videotoolbox @ 0x7f000000] Error: cannot create compression session: -12908",
			wantMsg: "Error: cannot create compression session: -12908",
			wantOK:  true,
		},
		{
			name:    "videotoolbox qscale not available for encoder",
			line:    "[h264_videotoolbox @ 0x7f000000] -q:v qscale not available for encoder. Use -b:v bitrate instead.",
			wantMsg: "-q:v qscale not available for encoder. Use -b:v bitrate instead.",
			wantOK:  true,
		},
		{
			name:    "videotoolbox error encoding frame",
			line:    "[hevc_videotoolbox @ 0x7f000000] Error encoding frame: -12902",
			wantMsg: "Error encoding frame: -12902",
			wantOK:  true,
		},
		{
			name:    "does not support still matched",
			line:    "[libx264 @ 0x1] encoder does not support this pixel format",
			wantMsg: "encoder does not support this pixel format",
			wantOK:  true,
		},
		{
			name:   "videotoolbox profile fallback is non-fatal",
			line:   "[h264_videotoolbox @ 0x1] Error setting profile/level property: -12900. Output will be encoded using a supported profile/level combination.",
			wantOK: false,
		},
		{
			name:   "videotoolbox realtime fallback is non-fatal",
			line:   "[h264_videotoolbox @ 0x1] Error setting realtime property: -12908",
			wantOK: false,
		},
		{
			name:   "videotoolbox unsupported option value ignored is non-fatal",
			line:   "[h264_videotoolbox @ 0x1] This device does not support the prior_speed_quality option. Value ignored.",
			wantOK: false,
		},
		{
			name:   "videotoolbox session restart warning is non-fatal",
			line:   "[hevc_videotoolbox @ 0x1] VT session restarted because of a kVTInvalidSessionErr error.",
			wantOK: false,
		},
		{
			name:   "videotoolbox prio_speed property warning is non-fatal",
			line:   "[h264_videotoolbox @ 0x1] PrioritizeEncodingSpeedOverQuality property is not supported on this device. Ignoring.",
			wantOK: false,
		},
		{
			name:   "videotoolbox frames_before property warning is non-fatal",
			line:   "[h264_videotoolbox @ 0x1] frames_before property is not supported on this device. Ignoring.",
			wantOK: false,
		},
		{
			name:   "videotoolbox frames_after property warning is non-fatal",
			line:   "[hevc_videotoolbox @ 0x1] frames_after property is not supported on this device. Ignoring.",
			wantOK: false,
		},
		{
			name:    "videotoolbox non-property is not supported warning still matched",
			line:    "[h264_videotoolbox @ 0x1] Requested codec feature is not supported on this device.",
			wantMsg: "Requested codec feature is not supported on this device.",
			wantOK:  true,
		},
		{
			name:    "videotoolbox unsupported feature without value ignored is still matched",
			line:    "[h264_videotoolbox @ 0x1] This device does not support the requested codec profile.",
			wantMsg: "This device does not support the requested codec profile.",
			wantOK:  true,
		},
		{
			name:    "videotoolbox bitrate property failure is fatal",
			line:    "[h264_videotoolbox @ 0x1] Error setting bitrate property: -12908",
			wantMsg: "Error setting bitrate property: -12908",
			wantOK:  true,
		},
		{
			name:   "videotoolbox hevc max bitrate property failure is ignored",
			line:   "[hevc_videotoolbox @ 0x1] Error setting max bitrate property: -12908",
			wantOK: false,
		},
		{
			name:    "videotoolbox h264 max bitrate property failure is fatal",
			line:    "[h264_videotoolbox @ 0x1] Error setting max bitrate property: -12908",
			wantMsg: "Error setting max bitrate property: -12908",
			wantOK:  true,
		},
		{
			name:    "videotoolbox error sending frame for extradata is fatal",
			line:    "[h264_videotoolbox @ 0x1] Error sending frame for extradata: -12902",
			wantMsg: "Error sending frame for extradata: -12902",
			wantOK:  true,
		},
		{
			name:    "videotoolbox pixel buffer lock failure is fatal",
			line:    "[hevc_videotoolbox @ 0x1] Could not lock base address of CVPixelBuffer: -12902.",
			wantMsg: "Could not lock base address of CVPixelBuffer: -12902.",
			wantOK:  true,
		},
		{
			name:   "videotoolbox entropy property failure is non-fatal",
			line:   "[h264_videotoolbox @ 0x1] Error setting entropy property: -12908",
			wantOK: false,
		},
		{
			name:    "videotoolbox quality property failure is fatal",
			line:    "[h264_videotoolbox @ 0x1] Error setting quality property: -12908",
			wantMsg: "Error setting quality property: -12908",
			wantOK:  true,
		},
		{
			name:    "videotoolbox constant bit rate property failure is fatal",
			line:    "[h264_videotoolbox @ 0x1] Error setting constant bit rate property: -12908",
			wantMsg: "Error setting constant bit rate property: -12908",
			wantOK:  true,
		},
		{
			name:    "libx264 error setting profile is still matched",
			line:    "[libx264 @ 0x1] Error setting profile bogus.",
			wantMsg: "Error setting profile bogus.",
			wantOK:  true,
		},
		{
			name:    "videotoolbox error getting param set sizes is fatal",
			line:    "[h264_videotoolbox @ 0x1] Error getting parameter set sizes: -12908",
			wantMsg: "Error getting parameter set sizes: -12908",
			wantOK:  true,
		},
		{
			name:    "videotoolbox cannot encode frame",
			line:    "[hevc_videotoolbox @ 0x1] Cannot encode frame: -12902",
			wantMsg: "Cannot encode frame: -12902",
			wantOK:  true,
		},
		{
			name:    "videotoolbox error flushing frames",
			line:    "[h264_videotoolbox @ 0x1] Error flushing frames: -12902",
			wantMsg: "Error flushing frames: -12902",
			wantOK:  true,
		},
		{
			name:    "videotoolbox cannot prepare encoder",
			line:    "[h264_videotoolbox @ 0x1] Cannot prepare encoder: -12908",
			wantMsg: "Cannot prepare encoder: -12908",
			wantOK:  true,
		},
		{
			name:    "videotoolbox pixel buffer pool error",
			line:    "[h264_videotoolbox @ 0x1] Could not get pixel buffer pool.",
			wantMsg: "Could not get pixel buffer pool.",
			wantOK:  true,
		},
		{
			name:    "videotoolbox extradata frame dropped",
			line:    "[hevc_videotoolbox @ 0x1] Extradata frame dropped, no param sets",
			wantMsg: "Extradata frame dropped, no param sets",
			wantOK:  true,
		},
		{
			name:    "videotoolbox allow_sw hint",
			line:    "[h264_videotoolbox @ 0x1] Try -allow_sw 1. The hardware encoder may be busy, or not supported.",
			wantMsg: "Try -allow_sw 1. The hardware encoder may be busy, or not supported.",
			wantOK:  true,
		},
		{
			name:    "bare output stream initialization error without prefix",
			line:    "Error initializing output stream 0:0 -- Error while opening encoder",
			wantMsg: "Error initializing output stream 0:0 -- Error while opening encoder",
			wantOK:  true,
		},
		{
			name:    "bare error while opening encoder without prefix",
			line:    "Error while opening encoder - maybe incorrect parameters such as bit_rate, rate, width or height.",
			wantMsg: "Error while opening encoder - maybe incorrect parameters such as bit_rate, rate, width or height.",
			wantOK:  true,
		},
		{
			name:   "no encoder prefix separator",
			line:   "Error: -constant_bit_rate true is not supported by the encoder.",
			wantOK: false,
		},
		{
			name:   "unrelated info line",
			line:   "[h264_videotoolbox @ 0x1] Stream mapping:",
			wantOK: false,
		},
		{
			name:   "empty line",
			line:   "",
			wantOK: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			msg, ok := videoLogErrorLine(tc.line)
			if ok != tc.wantOK || msg != tc.wantMsg {
				t.Errorf("videoLogErrorLine(%q) = (%q, %v), want (%q, %v)", tc.line, msg, ok, tc.wantMsg, tc.wantOK)
			}
		})
	}
}

func TestVideoLogErrorSeverityOrdering(t *testing.T) {
	gen := nextVideoErrorGen()
	t.Cleanup(func() { nextVideoErrorGen() })

	setVideoErrorIfGen(gen, "h264_videotoolbox: Initial error")
	setVideoErrorIfGen(gen, "h264_videotoolbox: Cannot encode frame: -12902")
	if got := getVideoError(); got != "h264_videotoolbox: Cannot encode frame: -12902" {
		t.Fatalf("getVideoError() = %q, want fatal error to replace earlier error", got)
	}

	// A second fatal error must not replace the first fatal one.
	setVideoErrorIfGen(gen, "h264_videotoolbox: Error flushing frames: -12902")
	if got := getVideoError(); got != "h264_videotoolbox: Cannot encode frame: -12902" {
		t.Fatalf("getVideoError() = %q, want first fatal error kept", got)
	}

	// A non-fatal message must not replace an existing error.
	setVideoErrorIfGen(gen, "h264_videotoolbox: Initial error")
	if got := getVideoError(); got != "h264_videotoolbox: Cannot encode frame: -12902" {
		t.Fatalf("getVideoError() = %q, want fatal error kept over non-fatal", got)
	}
}

func TestVideoLogErrorSeverityThroughLogMatcher(t *testing.T) {
	gen := nextVideoErrorGen()
	t.Cleanup(func() { nextVideoErrorGen() })

	// Feed lines through videoLogErrorLine exactly like the log scanner so
	// messages that never pass the matcher (non-fatal prefixes, HEVC maxrate)
	// cannot pollute videoError, and generic matches can be superseded.
	feed := func(line string) {
		if msg, ok := videoLogErrorLine(line); ok {
			setVideoErrorIfGen(gen, "hevc_videotoolbox: "+msg)
		}
	}

	feed("[hevc_videotoolbox @ 0x1] Error setting profile/level property: -12900. Output will be encoded using a supported profile/level combination.")
	feed("[hevc_videotoolbox @ 0x1] Error setting max bitrate property: -12908")
	if got := getVideoError(); got != "" {
		t.Fatalf("non-fatal lines recorded videoError = %q, want empty", got)
	}

	// Generic keyword match ("does not support") is recorded first.
	feed("[libx264 @ 0x1] encoder does not support this pixel format")
	generic := "hevc_videotoolbox: encoder does not support this pixel format"
	if got := getVideoError(); got != generic {
		t.Fatalf("generic error not recorded: got %q, want %q", got, generic)
	}

	// Trailing wrapper summary lines must never overwrite the root-cause error.
	feed("[vost#0:0/hevc_videotoolbox @ 0x1] Error while opening encoder - maybe incorrect parameters such as bit_rate, rate, width or height.")
	feed("Error initializing output stream 0:0 -- Error while opening encoder")
	if got := getVideoError(); got != generic {
		t.Fatalf("wrapper summary overwrote root-cause error: got %q, want %q", got, generic)
	}

	// A specific fatal error from the actual VideoToolbox encoder replaces it.
	feed("[hevc_videotoolbox @ 0x1] Cannot encode frame: -12902")
	specific := "hevc_videotoolbox: Cannot encode frame: -12902"
	if got := getVideoError(); got != specific {
		t.Fatalf("specific fatal error did not replace generic error: got %q, want %q", got, specific)
	}

	// Later specific fatal errors, wrapper lines, and generic matches keep the first fatal one.
	feed("[hevc_videotoolbox @ 0x1] Error flushing frames: -12902")
	feed("[hevc_videotoolbox @ 0x1] Error while opening encoder")
	feed("[hevc_videotoolbox @ 0x1] Something invalid happened")
	if got := getVideoError(); got != specific {
		t.Fatalf("first specific fatal error not kept: got %q, want %q", got, specific)
	}
}

func TestVideoLogWrapperFallbackAndOverride(t *testing.T) {
	cases := []struct {
		name  string
		root  string
		wantR string
	}{
		{
			name:  "cannot create compression session",
			root:  "[h264_videotoolbox @ 0x1] Error: cannot create compression session: -12908",
			wantR: "h264_videotoolbox: Error: cannot create compression session: -12908",
		},
		{
			name:  "constant_bit_rate not supported",
			root:  "[h264_videotoolbox @ 0x1] Error: -constant_bit_rate true is not supported by the encoder.",
			wantR: "h264_videotoolbox: Error: -constant_bit_rate true is not supported by the encoder.",
		},
		{
			name:  "qscale not available",
			root:  "[h264_videotoolbox @ 0x1] -q:v qscale not available for encoder. Use -b:v bitrate instead.",
			wantR: "h264_videotoolbox: -q:v qscale not available for encoder. Use -b:v bitrate instead.",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gen := nextVideoErrorGen()
			t.Cleanup(func() { nextVideoErrorGen() })

			if msg, ok := videoLogErrorLine(tc.root); ok {
				setVideoErrorIfGen(gen, "h264_videotoolbox: "+msg)
			}
			if msg, ok := videoLogErrorLine("[vost#0:0/h264_videotoolbox @ 0x1] Error while opening encoder - maybe incorrect parameters."); ok {
				setVideoErrorIfGen(gen, "h264_videotoolbox: "+msg)
			}
			if got := getVideoError(); got != tc.wantR {
				t.Fatalf("getVideoError() = %q, want %q", got, tc.wantR)
			}
		})
	}

	t.Run("wrapper error alone is recorded and superseded by later generic error", func(t *testing.T) {
		gen := nextVideoErrorGen()
		t.Cleanup(func() { nextVideoErrorGen() })

		if msg, ok := videoLogErrorLine("[vost#0:0 @ 0x1] Error while opening encoder"); ok {
			setVideoErrorIfGen(gen, "h264_videotoolbox: "+msg)
		}
		if got := getVideoError(); got != "h264_videotoolbox: Error while opening encoder" {
			t.Fatalf("wrapper alone = %q, want recorded", got)
		}
		if msg, ok := videoLogErrorLine("[h264_videotoolbox @ 0x1] Error: cannot create compression session: -12908"); ok {
			setVideoErrorIfGen(gen, "h264_videotoolbox: "+msg)
		}
		want := "h264_videotoolbox: Error: cannot create compression session: -12908"
		if got := getVideoError(); got != want {
			t.Fatalf("getVideoError() = %q, want %q", got, want)
		}
	})
}

func TestMatchVideoLogErrorLineMultipleBracketPrefixes(t *testing.T) {
	ignored := []string{
		"[enc#0:0 @ 0x1] [hevc_videotoolbox @ 0x2] Error setting max bitrate property: -12900",
		"[enc#0:0 @ 0x1] [h264_videotoolbox @ 0x2] Error setting profile property: -12900",
	}
	for _, line := range ignored {
		if msg, ok := matchVideoLogErrorLine(line); ok {
			t.Errorf("matchVideoLogErrorLine(%q) = (%q, true), want ignored", line, msg)
		}
	}

	reported := "[enc#0:0 @ 0x1] [libx264 @ 0x2] Error setting profile property: invalid"
	msg, ok := matchVideoLogErrorLine(reported)
	if !ok {
		t.Fatalf("matchVideoLogErrorLine(%q) = false, want reported", reported)
	}
	if msg != "Error setting profile property: invalid" {
		t.Fatalf("matchVideoLogErrorLine(%q) msg = %q, want body after leading brackets", reported, msg)
	}
}

func TestMatchVideoLogErrorLineBareLineWithBracketSeparator(t *testing.T) {
	bareFatal := "Error opening output file /tmp/a] b.mp4: No space left on device"
	msg, ok := matchVideoLogErrorLine(bareFatal)
	if !ok || msg != bareFatal {
		t.Fatalf("matchVideoLogErrorLine(%q) = (%q, %v), want bare fatal match", bareFatal, msg, ok)
	}

	spoofed := "Error opening output file /tmp/videotoolbox] foo.mp4: Error setting something"
	msg, ok = matchVideoLogErrorLine(spoofed)
	if !ok || msg != spoofed {
		t.Fatalf("matchVideoLogErrorLine(%q) = (%q, %v), want bare fatal match without context spoofing", spoofed, msg, ok)
	}
}

func TestVideoErrorInitFatalNotOverwrittenByFlushOrExtradata(t *testing.T) {
	gen := nextVideoErrorGen()
	t.Cleanup(func() { nextVideoErrorGen() })

	rootCause := "[h264_videotoolbox @ 0x1] Error: cannot create compression session: -12908"
	if msg, ok := videoLogErrorLine(rootCause); ok {
		setVideoErrorIfGen(gen, "h264_videotoolbox: "+msg)
	}
	for _, trailing := range []string{
		"[h264_videotoolbox @ 0x1] Error flushing frames: -12902",
		"[h264_videotoolbox @ 0x1] Extradata frame dropped, no param sets",
	} {
		if msg, ok := videoLogErrorLine(trailing); ok {
			setVideoErrorIfGen(gen, "h264_videotoolbox: "+msg)
		}
	}

	want := "h264_videotoolbox: Error: cannot create compression session: -12908"
	if got := getVideoError(); got != want {
		t.Fatalf("getVideoError() = %q, want root cause %q", got, want)
	}
}

func TestMatchVideoLogErrorLineCarriageReturn(t *testing.T) {
	line := "frame=  123 fps=60 q=-0.0 size=  1024kB time=00:00:02.05\r[hevc_videotoolbox @ 0x1] Error encoding frame: -12902"
	msg, ok := matchVideoLogErrorLine(line)
	if !ok {
		t.Fatalf("matchVideoLogErrorLine(%q) = false, want match", line)
	}
	want := "Error encoding frame: -12902"
	if msg != want {
		t.Fatalf("matchVideoLogErrorLine(%q) msg = %q, want %q", line, msg, want)
	}

	bareAfterCR := "frame=  42 fps=60\rError opening output file /tmp/out.mp4: No space left on device"
	msg, ok = matchVideoLogErrorLine(bareAfterCR)
	wantBare := "Error opening output file /tmp/out.mp4: No space left on device"
	if !ok || msg != wantBare {
		t.Fatalf("matchVideoLogErrorLine(%q) = (%q, %v), want (%q, true)", bareAfterCR, msg, ok, wantBare)
	}
}

func TestVideoErrorOutputOpenWithReasonNotOverwrittenByGeneric(t *testing.T) {
	gen := nextVideoErrorGen()
	t.Cleanup(func() { nextVideoErrorGen() })

	rootCause := "Error opening output file /tmp/out.mp4: No space left on device"
	if msg, ok := videoLogErrorLine(rootCause); ok {
		setVideoErrorIfGen(gen, "h264_videotoolbox: "+msg)
	}
	if msg, ok := videoLogErrorLine("[out#0/mp4 @ 0x1] Conversion failed!"); ok {
		setVideoErrorIfGen(gen, "h264_videotoolbox: "+msg)
	}

	want := "h264_videotoolbox: " + rootCause
	if got := getVideoError(); got != want {
		t.Fatalf("getVideoError() = %q, want %q", got, want)
	}

	if sev := videoErrorMessageSeverity("[out#0/mp4 @ 0x1] Error opening output file /tmp/out.mp4"); sev != videoErrorSeverityWrapper {
		t.Fatalf("bare output-open wrapper severity = %d, want %d", sev, videoErrorSeverityWrapper)
	}
}

func TestVideoLogErrorLineWriteFailuresSurviveProgressAndGeneric(t *testing.T) {
	lines := []string{
		"frame=  123 fps=60 q=-0.0 size= 1024KiB time=00:00:04.10 speed=1x    \r[out#0/mpegts @ 0x1] Error writing trailer: No space left on device",
		"[out#0/mp4 @ 0x1] Error closing file: No space left on device",
		"[out#0/mp4 @ 0x1] Error muxing a packet: Invalid argument",
		"[out#0/mp4 @ 0x1] Error submitting a packet to the muxer: Broken pipe",
	}
	for _, line := range lines {
		sc := newVideoLogScanner(strings.NewReader(line + "\n"))
		var msg string
		var ok bool
		tokens := 0
		for sc.Scan() {
			tokens++
			if m, matched := videoLogErrorLine(sc.Text()); matched {
				msg, ok = m, true
			}
		}
		if err := sc.Err(); err != nil {
			t.Fatalf("scanner error for %q: %v", line, err)
		}
		if tokens == 0 {
			t.Fatalf("scanner produced no token for %q", line)
		}
		if !ok {
			t.Fatalf("videoLogErrorLine missed write failure %q", line)
		}
		if sev := videoErrorMessageSeverity(msg); sev != videoErrorSeverityFatal {
			t.Errorf("severity(%q) = %d, want fatal (%d)", msg, sev, videoErrorSeverityFatal)
		}
	}

	// Real ENOSPC failure observed on ffmpeg 8.0.1 writing to /dev/full after
	// progress output, followed by wrapper summaries and generic noise.
	gen := nextVideoErrorGen()
	t.Cleanup(func() { nextVideoErrorGen() })
	feed := func(line string) {
		if msg, ok := videoLogErrorLine(line); ok {
			setVideoErrorIfGen(gen, "libx264: "+msg)
		}
	}
	feed("[libx264 @ 0x1] encoder does not support this pixel format") // earlier generic warning
	feed("frame=   42 fps=25.0\r[out#0/mpegts @ 0x1] Error writing trailer: No space left on device")
	feed("Error initializing output stream 0:0 -- Error while opening encoder")
	want := "libx264: Error writing trailer: No space left on device"
	if got := getVideoError(); got != want {
		t.Fatalf("getVideoError() = %q, want %q", got, want)
	}
}

func TestVideoLogErrorLineIgnoresFallbackWarnings(t *testing.T) {
	nonFatal := []string{
		"[drawtext @ 0x1] Invalid number of decimals for N, using default of 0",
		"[AVFormatContext @ 0x1] Ignoring attempt to set invalid timebase 0/0 for st:0",
		"[somecodec @ 0x1] Optional property value ignored, continuing",
	}
	for _, line := range nonFatal {
		if msg, ok := videoLogErrorLine(line); ok {
			t.Errorf("videoLogErrorLine(%q) = (%q, true), want ignored", line, msg)
		}
	}

	// Real invalid-argument error must still match.
	if _, ok := videoLogErrorLine("[libx264 @ 0x1] Invalid argument"); !ok {
		t.Error("Invalid argument was wrongly ignored")
	}
}

func TestNewVideoLogScannerSplitsCarriageReturnsBeyondMaxToken(t *testing.T) {
	progress := strings.Repeat("frame=  123 fps=60.0 q=24.0 size=1024kB time=00:00:02.00 bitrate=4194.3kbits/s\r", 20000)
	if len(progress) <= videoLogScannerMaxToken {
		t.Fatalf("test fixture len=%d must exceed videoLogScannerMaxToken=%d", len(progress), videoLogScannerMaxToken)
	}
	const fatal = "[out#0/mpegts @ 0x1] Error writing trailer: No space left on device\r\n"
	sc := newVideoLogScanner(strings.NewReader(progress + fatal))
	var matched string
	for sc.Scan() {
		if msg, ok := videoLogErrorLine(sc.Text()); ok {
			matched = msg
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scanner error: %v", err)
	}
	if matched != "Error writing trailer: No space left on device" {
		t.Fatalf("matched error = %q, want %q", matched, "Error writing trailer: No space left on device")
	}
}

func TestVideoLogErrorLineFFmpeg8MuxerAndFilterFailures(t *testing.T) {
	lines := []string{
		"[out#0/mp4 @ 0x1] Could not write header (incorrect codec parameters ?): No space left on device",
		"[vf#0:0 @ 0x1] Error sending frames to consumers: No space left on device",
		"[vf#0:0 @ 0x1] Task finished with error code: -28 (No space left on device)",
		"[vf#0:0 @ 0x1] Terminating thread with return code -28 (No space left on device)",
		"[out#0/mp4 @ 0x1] Nothing was written into output file, because at least one of its streams received no packets.",
		"[AVFilterGraph @ 0x1] No such filter: 'x'",
		"[out#0/mp4 @ 0x1] Could not open encoder before EOF",
		"[out#0/mp4 @ 0x1] Could not write trailer: No space left on device",
	}
	for _, line := range lines {
		msg, ok := videoLogErrorLine(line)
		if !ok {
			t.Errorf("videoLogErrorLine(%q) = false, want true", line)
			continue
		}
		if got := videoErrorMessageSeverity(msg); got != videoErrorSeverityFatal {
			t.Errorf("severity(%q) = %d, want %d (fatal)", msg, got, videoErrorSeverityFatal)
		}
	}

	// Non-monotonic DTS is a benign muxer warning and must not mask a real error.
	dtsWarning := "[mp4 @ 0x1] Application provided invalid, non monotonically increasing dts to muxer in stream 0: 100 >= 100"
	if msg, ok := videoLogErrorLine(dtsWarning); ok {
		t.Fatalf("videoLogErrorLine(%q) = (%q, true), want ignored", dtsWarning, msg)
	}
	gen := nextVideoErrorGen()
	sc := newVideoLogScanner(strings.NewReader(dtsWarning + "\n" +
		"[AVFilterGraph @ 0x1] No such filter: 'x'\n" +
		"Error opening output files: Filter not found\n"))
	for sc.Scan() {
		if msg, ok := videoLogErrorLine(sc.Text()); ok {
			setVideoErrorIfGen(gen, msg)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scanner error: %v", err)
	}
	want := "No such filter: 'x'"
	if got := getVideoError(); got != want {
		t.Fatalf("getVideoError() = %q, want %q", got, want)
	}
}
