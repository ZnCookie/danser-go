package common

import (
	"sync"
	"testing"
	"time"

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
