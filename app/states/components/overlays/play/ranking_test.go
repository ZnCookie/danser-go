package play

import (
	"sync"
	"testing"
	"time"
)

func TestPendingLoadsWaitTimeoutAndConcurrentAdd(t *testing.T) {
	// Ensure no WaitGroup reuse panic when BeginPendingLoad runs concurrently
	// with WaitPendingLoads and after timed-out WaitPendingLoads calls.
	BeginPendingLoad()

	start := time.Now()
	WaitPendingLoads(20 * time.Millisecond)
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("WaitPendingLoads timed out slowly: %v", elapsed)
	}

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				BeginPendingLoad()
				EndPendingLoad()
			}
		}()
	}
	go func() {
		time.Sleep(10 * time.Millisecond)
		EndPendingLoad()
	}()

	WaitPendingLoads(time.Second)
	wg.Wait()
	WaitPendingLoads(time.Second)
}
