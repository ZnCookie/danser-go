package ffmpeg

import (
	"bytes"
	"log"
	"strings"
	"sync"
	"testing"
)

func TestStopFFmpegLogsAbortReason(t *testing.T) {
	saveFFmpegStopState(t)

	var buf bytes.Buffer
	oldOutput := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() {
		log.SetOutput(oldOutput)
	})

	abortFFmpeg("video pipe write stalled for 10s")
	StopFFmpeg()

	logged := buf.String()
	if !strings.Contains(logged, "video pipe write stalled for 10s") {
		t.Errorf("StopFFmpeg log does not include the abort reason: %q", logged)
	}
	if !strings.Contains(logged, "Skipping FFmpeg mux") {
		t.Errorf("StopFFmpeg log does not mention skipping the mux: %q", logged)
	}
}

func TestResetFFmpegAbortStateClearsReason(t *testing.T) {
	saveFFmpegStopState(t)

	abortFFmpeg("audio pipe write stalled for 1s")
	if got := currentFFmpegAbortReason(); got == "" {
		t.Fatal("abortFFmpeg did not record the abort reason")
	}

	resetFFmpegAbortState()

	if got := currentFFmpegAbortReason(); got != "" {
		t.Errorf("resetFFmpegAbortState left abort reason %q, want empty", got)
	}
	if isFFmpegAborted() {
		t.Error("resetFFmpegAbortState left ffmpegAborted set")
	}
}

func TestAbortReasonFirstReasonWins(t *testing.T) {
	saveFFmpegStopState(t)

	abortFFmpeg("first abort reason")

	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			abortFFmpeg("later abort reason")
			abortFFmpeg("")
		}()
	}
	close(start)
	wg.Wait()

	if got := currentFFmpegAbortReason(); got != "first abort reason" {
		t.Errorf("abort reason = %q, want the first reason to win", got)
	}
}

func TestAbortReasonConcurrentFirstRecord(t *testing.T) {
	saveFFmpegStopState(t)

	reasons := []string{
		"video pipe write stalled for 1s",
		"audio pipe write stalled for 1s",
		"video writer flush timed out after 1s",
		"audio writer flush timed out after 1s",
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range 32 {
		reason := reasons[i%len(reasons)]
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			abortFFmpeg(reason)
		}()
	}
	close(start)
	wg.Wait()

	got := currentFFmpegAbortReason()
	if got == "" {
		t.Fatal("concurrent aborts did not record any reason")
	}
	valid := false
	for _, reason := range reasons {
		if got == reason {
			valid = true
			break
		}
	}
	if !valid {
		t.Errorf("recorded abort reason = %q, want one of the concurrent reasons", got)
	}
}
