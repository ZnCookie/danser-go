package ffmpeg

import (
	"os"
	"sync"
	"testing"
	"time"
)

func TestClaimVideoCaptureScannerRequiresPublishedReadEnd(t *testing.T) {
	saveFFmpegStopState(t)

	rFile, oFile, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = rFile.Close()
		_ = oFile.Close()
	})

	errWG := &sync.WaitGroup{}

	// Detached capture files (for example an abort during startVideo) must not
	// be claimed by a scanner.
	procMu.Lock()
	claimed := claimVideoCaptureScannerLocked(rFile, errWG)
	gotWG, gotStarted := videoErrorWait, videoCaptureScannerStarted
	procMu.Unlock()
	if claimed {
		t.Fatal("claimVideoCaptureScannerLocked = true for detached capture files, want false")
	}
	if gotWG != nil || gotStarted {
		t.Errorf("rejected claim changed capture state: wait=%v started=%v", gotWG, gotStarted)
	}

	// Published capture files are claimed and the scanner becomes the owner.
	procMu.Lock()
	videoCaptureRead, videoCaptureWrite = rFile, oFile
	procMu.Unlock()

	procMu.Lock()
	claimed = claimVideoCaptureScannerLocked(rFile, errWG)
	gotWG, gotStarted = videoErrorWait, videoCaptureScannerStarted
	procMu.Unlock()
	if !claimed {
		t.Fatal("claimVideoCaptureScannerLocked = false for published capture files, want true")
	}
	if gotWG != errWG || !gotStarted {
		t.Errorf("claim state: wait=%v started=%v, want %v true", gotWG, gotStarted, errWG)
	}
}

func TestAbortFFmpegClosesUnclaimedCaptureRead(t *testing.T) {
	saveFFmpegStopState(t)

	rFile, oFile, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = rFile.Close()
		_ = oFile.Close()
	})

	procMu.Lock()
	videoCaptureRead, videoCaptureWrite = rFile, oFile
	videoCaptureScannerStarted = false
	procMu.Unlock()

	AbortFFmpeg()

	if _, err := rFile.Stat(); !isClosedCaptureFileErr(err) {
		t.Errorf("AbortFFmpeg left unclaimed capture read end open (stat err=%v), want closed handle", err)
	}
	if _, err := oFile.Stat(); !isClosedCaptureFileErr(err) {
		t.Errorf("AbortFFmpeg left capture write end open (stat err=%v), want closed handle", err)
	}

	procMu.Lock()
	gotR, gotW, gotStarted := videoCaptureRead, videoCaptureWrite, videoCaptureScannerStarted
	procMu.Unlock()
	if gotR != nil || gotW != nil || gotStarted {
		t.Errorf("AbortFFmpeg left capture state attached: read=%v write=%v started=%v", gotR, gotW, gotStarted)
	}
}

func TestCloseVideoCaptureFilesClosesBothEndsWhenScannerStarted(t *testing.T) {
	saveFFmpegStopState(t)

	rFile, oFile, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = rFile.Close()
		_ = oFile.Close()
	})

	procMu.Lock()
	videoCaptureRead, videoCaptureWrite = rFile, oFile
	videoCaptureScannerStarted = true
	procMu.Unlock()

	// resetVideoState relies on closeVideoCaptureFiles unblocking a scanner even
	// when the previous encoder process still holds its stdout write end open.
	closeVideoCaptureFiles()

	if _, err := rFile.Stat(); !isClosedCaptureFileErr(err) {
		t.Errorf("closeVideoCaptureFiles left capture read end open (stat err=%v), want closed handle", err)
	}
	if _, err := oFile.Stat(); !isClosedCaptureFileErr(err) {
		t.Errorf("closeVideoCaptureFiles left capture write end open (stat err=%v), want closed handle", err)
	}
}

func TestAbortFFmpegKeepsScannerOwnedCaptureReadOpen(t *testing.T) {
	saveFFmpegStopState(t)

	rFile, oFile, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = rFile.Close()
		_ = oFile.Close()
	})

	if _, err := oFile.WriteString("first\nsecond"); err != nil {
		t.Fatal(err)
	}

	scannerWG := &sync.WaitGroup{}
	scannerWG.Add(1)
	procMu.Lock()
	videoCaptureRead, videoCaptureWrite = rFile, oFile
	videoCaptureScannerStarted = true
	videoErrorWait = scannerWG
	procMu.Unlock()

	firstLine := make(chan struct{})
	var (
		scannerMu sync.Mutex
		lines     []string
		scanErr   error
	)
	scannerDone := make(chan struct{})
	go func() {
		defer close(scannerDone)
		defer scannerWG.Done()
		defer finishVideoCaptureScanner(rFile, oFile)

		sc := newVideoLogScanner(rFile)
		for sc.Scan() {
			scannerMu.Lock()
			lines = append(lines, sc.Text())
			scannerMu.Unlock()
			select {
			case <-firstLine:
			default:
				close(firstLine)
			}
		}
		scannerMu.Lock()
		scanErr = sc.Err()
		scannerMu.Unlock()
	}()

	select {
	case <-firstLine:
	case <-time.After(5 * time.Second):
		t.Fatal("scanner did not read buffered capture data before abort")
	}

	AbortFFmpeg()

	select {
	case <-scannerDone:
	case <-time.After(5 * time.Second):
		t.Fatal("scanner did not exit after AbortFFmpeg closed the capture write end")
	}

	scannerMu.Lock()
	gotLines := append([]string(nil), lines...)
	gotErr := scanErr
	scannerMu.Unlock()

	if gotErr != nil {
		t.Fatalf("scanner reported error after AbortFFmpeg: %v (want clean EOF drain)", gotErr)
	}
	if len(gotLines) != 2 || gotLines[0] != "first" || gotLines[1] != "second" {
		t.Fatalf("scanner lines = %q, want [first second]", gotLines)
	}
	if _, err := rFile.Stat(); !isClosedCaptureFileErr(err) {
		t.Errorf("scanner-owned capture read end was not closed after scanner exit (stat err=%v)", err)
	}
}

func TestFinishVideoCaptureScannerOnlyClearsOwnedState(t *testing.T) {
	saveFFmpegStopState(t)

	oldR, oldO, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = oldR.Close()
		_ = oldO.Close()
	})

	procMu.Lock()
	videoCaptureRead, videoCaptureWrite = oldR, oldO
	videoCaptureScannerStarted = true
	procMu.Unlock()

	finishVideoCaptureScanner(oldR, oldO)

	if _, err := oldR.Stat(); !isClosedCaptureFileErr(err) {
		t.Errorf("finishVideoCaptureScanner left capture read end open (stat err=%v), want closed handle", err)
	}
	if _, err := oldO.Stat(); !isClosedCaptureFileErr(err) {
		t.Errorf("finishVideoCaptureScanner left capture write end open (stat err=%v), want closed handle", err)
	}

	procMu.Lock()
	gotR, gotW, gotStarted := videoCaptureRead, videoCaptureWrite, videoCaptureScannerStarted
	procMu.Unlock()
	if gotR != nil || gotW != nil || gotStarted {
		t.Errorf("finishVideoCaptureScanner left capture state: read=%v write=%v started=%v", gotR, gotW, gotStarted)
	}

	// A late scanner from an older recording must not clear the capture state
	// published by a newer recording.
	newR, newO, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = newR.Close()
		_ = newO.Close()
	})
	procMu.Lock()
	videoCaptureRead, videoCaptureWrite = newR, newO
	videoCaptureScannerStarted = true
	procMu.Unlock()

	lateR, lateO, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	finishVideoCaptureScanner(lateR, lateO)

	procMu.Lock()
	gotR, gotW, gotStarted = videoCaptureRead, videoCaptureWrite, videoCaptureScannerStarted
	procMu.Unlock()
	if gotR != newR || gotW != newO || !gotStarted {
		t.Errorf("late scanner cleared newer capture state: read=%v write=%v started=%v", gotR, gotW, gotStarted)
	}
}
