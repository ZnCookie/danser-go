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
	bg.DisposeWithTimeout(20 * time.Millisecond)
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

	bg.DisposeWithTimeout(time.Second)
}
