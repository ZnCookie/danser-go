package common

import (
	"sync"
	"testing"
	"time"

	"github.com/wieku/danser-go/app/beatmap"
	"github.com/wieku/danser-go/framework/goroutines"
)

func TestBackgroundBeginEndAndDisposeConcurrency(t *testing.T) {
	bg := &Background{}

	if !bg.beginLoad() {
		t.Fatal("beginLoad() = false before Dispose")
	}

	// DisposeWithTimeout waits up to timeout without WaitGroup reuse panics.
	start := time.Now()
	if ok := bg.DisposeWithTimeout(20 * time.Millisecond); ok {
		t.Fatal("DisposeWithTimeout() = true while background load pending, want false")
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("DisposeWithTimeout timed out slowly: %v", elapsed)
	}

	if bg.beginLoad() {
		t.Fatal("beginLoad() = true after Dispose, want false")
	}

	// Concurrent endLoad and ClearBackground after Dispose must not panic (even before SDL init).
	goroutines.RunMain(func() {
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			bg.endLoad()
		}()
		go func() {
			defer wg.Done()
			bg.ClearBackground()
		}()
		wg.Wait()
	})

	if ok := bg.DisposeWithTimeout(time.Second); !ok {
		t.Fatal("DisposeWithTimeout() = false after loads finished, want true")
	}
}

func TestBackgroundDisposeWithTimeoutResults(t *testing.T) {
	var nilBg *Background
	if !nilBg.DisposeWithTimeout(time.Millisecond) {
		t.Error("nil Background DisposeWithTimeout = false, want true")
	}
	bg := &Background{}
	if !bg.DisposeWithTimeout(time.Second) {
		t.Error("idle Background DisposeWithTimeout = false, want true")
	}
}

func TestBackgroundTracksMainThreadCallbacksAndRejectsPostDisposeLoads(t *testing.T) {
	bg := &Background{}
	bg.beginCallback()
	if ok := bg.DisposeWithTimeout(20 * time.Millisecond); ok {
		bg.endCallback()
		t.Fatal("DisposeWithTimeout = true while main-thread callback still pending")
	}

	doneEnding := make(chan struct{})
	go func() {
		time.Sleep(10 * time.Millisecond)
		bg.endCallback()
		close(doneEnding)
	}()
	if ok := bg.DisposeWithTimeout(time.Second); !ok {
		t.Fatal("DisposeWithTimeout = false after callback completed")
	}
	<-doneEnding

	// SetBeatmap after Dispose must not start workers or create storyboards.
	bMap := beatmap.NewBeatMap()
	bMap.Bg = "bg.png"
	bg.SetBeatmap(bMap, true, true)

	bg.loadMu.Lock()
	defer bg.loadMu.Unlock()
	if bg.storyboard != nil || bg.loadActive != 0 || bg.cbActive != 0 {
		t.Fatalf("post-dispose SetBeatmap started work: sb=%v loadActive=%d cbActive=%d", bg.storyboard, bg.loadActive, bg.cbActive)
	}
}

func TestBackgroundMainThreadSkipsCallbackWaitWithoutSelfDeadlock(t *testing.T) {
	origMain := isMainThreadFn
	t.Cleanup(func() { isMainThreadFn = origMain })

	bg := &Background{}
	bg.beginCallback()
	t.Cleanup(func() { bg.endCallback() })

	isMainThreadFn = func() bool { return true }
	start := time.Now()
	if ok := bg.DisposeWithTimeout(20 * time.Millisecond); !ok {
		t.Fatal("main-thread DisposeWithTimeout should not block/fail waiting on own queued callbacks")
	}
	if time.Since(start) > 100*time.Millisecond {
		t.Fatal("main-thread DisposeWithTimeout took too long")
	}

	// Off the main thread with the same pending callback it reports false on timeout.
	isMainThreadFn = func() bool { return false }
	if ok := bg.DisposeWithTimeout(20 * time.Millisecond); ok {
		t.Fatal("non-main-thread DisposeWithTimeout ignored pending callback")
	}
}
