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
	if ok := WaitPendingLoads(20 * time.Millisecond); ok {
		t.Fatal("WaitPendingLoads() = true while load pending, want false")
	}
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

	if ok := WaitPendingLoads(time.Second); !ok {
		t.Fatal("WaitPendingLoads(time.Second) = false after loads completed, want true")
	}
	wg.Wait()
	if ok := WaitPendingLoads(time.Second); !ok {
		t.Fatal("final WaitPendingLoads(time.Second) = false, want true")
	}
}
