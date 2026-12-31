package app

import (
	"os"
	"strings"
	"testing"
)

func TestShouldContinueRecordLoop(t *testing.T) {
	cases := []struct {
		name          string
		appClosing    bool
		ffmpegAborted bool
		want          bool
	}{
		{name: "active", appClosing: false, ffmpegAborted: false, want: true},
		{name: "ffmpeg aborted", appClosing: false, ffmpegAborted: true, want: false},
		{name: "app closing", appClosing: true, ffmpegAborted: false, want: false},
		{name: "closing and aborted", appClosing: true, ffmpegAborted: true, want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldContinueRecordLoop(tc.appClosing, tc.ffmpegAborted); got != tc.want {
				t.Errorf("shouldContinueRecordLoop(%v, %v) = %v, want %v", tc.appClosing, tc.ffmpegAborted, got, tc.want)
			}
		})
	}
}

func TestRecordLoopExitAction(t *testing.T) {
	cases := []struct {
		name          string
		appClosing    bool
		ffmpegAborted bool
		want          recordLoopAction
	}{
		{name: "normal completion", appClosing: false, ffmpegAborted: false, want: recordLoopStop},
		{name: "ffmpeg aborted outside close", appClosing: false, ffmpegAborted: true, want: recordLoopFailExit},
		{name: "app closing", appClosing: true, ffmpegAborted: false, want: recordLoopAbortOnly},
		{name: "app closing wins over ffmpeg abort", appClosing: true, ffmpegAborted: true, want: recordLoopAbortOnly},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := recordLoopExitAction(tc.appClosing, tc.ffmpegAborted); got != tc.want {
				t.Errorf("recordLoopExitAction(%v, %v) = %v, want %v", tc.appClosing, tc.ffmpegAborted, got, tc.want)
			}
		})
	}
}

func TestRecordingFailureIncludesAbortReason(t *testing.T) {
	err := recordingFailure("audio pipe write stalled for 10s")
	if err == nil {
		t.Fatal("recordingFailure returned nil")
	}
	if !strings.Contains(err.Error(), "audio pipe write stalled for 10s") {
		t.Errorf("recordingFailure error = %q, want it to include the abort reason", err.Error())
	}

	err = recordingFailure("")
	if err == nil {
		t.Fatal("recordingFailure(\"\") returned nil")
	}
	if !strings.Contains(err.Error(), "recording failed") {
		t.Errorf("recordingFailure error = %q, want a recording failure message", err.Error())
	}
}

// TestRunMainLoopRecordRechecksAbortAfterStopFFmpeg guards against computing
// recordLoopStop and never re-checking ffmpeg.IsAborted() after StopFFmpeg:
// StopFFmpeg can itself mark the recording aborted and skip the final mux.
func TestRunMainLoopRecordRechecksAbortAfterStopFFmpeg(t *testing.T) {
	data, err := os.ReadFile("app.go")
	if err != nil {
		t.Fatalf("read app.go: %v", err)
	}
	src := strings.ReplaceAll(string(data), "\r\n", "\n")

	start := strings.Index(src, "func runMainLoopRecord() (recordLoopAction, error) {")
	if start < 0 {
		t.Fatal("runMainLoopRecord not found")
	}
	end := strings.Index(src[start:], "\n}\n")
	if end < 0 {
		t.Fatal("runMainLoopRecord closing brace not found")
	}
	body := strings.Join(strings.Fields(src[start:start+end]), "")

	stopCall := strings.Index(body, "ffmpeg.StopFFmpeg()")
	if stopCall < 0 {
		t.Fatal("runMainLoopRecord does not call ffmpeg.StopFFmpeg()")
	}
	recheck := strings.LastIndex(body, "action=recordLoopExitAction(")
	if recheck < 0 || recheck < stopCall {
		t.Fatal("runMainLoopRecord must re-evaluate recordLoopExitAction after StopFFmpeg()")
	}
}

// TestRunMainLoopRecordUsesPlainCaptureFBO guards against the recording loop
// using a multisampled capture framebuffer. The frame is consumed by the
// encoder, not presented to the hidden window, so Unbind must not blit it.
func TestRunMainLoopRecordUsesPlainCaptureFBO(t *testing.T) {
	data, err := os.ReadFile("app.go")
	if err != nil {
		t.Fatalf("read app.go: %v", err)
	}
	src := strings.ReplaceAll(string(data), "\r\n", "\n")

	start := strings.Index(src, "func runMainLoopRecord() (recordLoopAction, error) {")
	if start < 0 {
		t.Fatal("runMainLoopRecord not found")
	}
	end := strings.Index(src[start:], "\n}\n")
	if end < 0 {
		t.Fatal("runMainLoopRecord closing brace not found")
	}
	body := strings.Join(strings.Fields(src[start:start+end]), "")

	if !strings.Contains(body, "fbo=buffer.NewFrame(") {
		t.Fatal("runMainLoopRecord must use a plain single-sample capture FBO")
	}
	if strings.Contains(body, "NewFrameMultisampleScreen") {
		t.Fatal("runMainLoopRecord must not use a multisampled capture FBO")
	}
}
