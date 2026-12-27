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

func TestRankingTracksMainThreadCallbackLoads(t *testing.T) {
	beginCallbackLoad()
	t.Cleanup(func() { endCallbackLoad() })
	if ok := WaitPendingLoads(20 * time.Millisecond); ok {
		t.Fatal("WaitPendingLoads = true while main-thread texture upload pending")
	}

	doneEnding := make(chan struct{})
	go func() {
		time.Sleep(10 * time.Millisecond)
		endCallbackLoad()
		close(doneEnding)
	}()
	if ok := WaitPendingLoads(time.Second); !ok {
		t.Fatal("WaitPendingLoads = false after texture upload callback finished")
	}
	<-doneEnding
}

func TestRankingMainThreadSkipsCallbackWaitWithoutSelfDeadlock(t *testing.T) {
	origMain := isMainThreadFn
	t.Cleanup(func() { isMainThreadFn = origMain })

	beginCallbackLoad()
	t.Cleanup(func() { endCallbackLoad() })

	isMainThreadFn = func() bool { return true }
	start := time.Now()
	if ok := WaitPendingLoads(20 * time.Millisecond); !ok {
		t.Fatal("main-thread WaitPendingLoads should not fail waiting on own queued callbacks")
	}
	if time.Since(start) > 100*time.Millisecond {
		t.Fatal("main-thread WaitPendingLoads took too long")
	}

	isMainThreadFn = func() bool { return false }
	if ok := WaitPendingLoads(20 * time.Millisecond); ok {
		t.Fatal("non-main-thread WaitPendingLoads ignored pending callback")
	}
}
