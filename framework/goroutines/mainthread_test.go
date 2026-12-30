package goroutines

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCallMainOrDoneRunsFunction(t *testing.T) {
	var called atomic.Bool
	done := make(chan struct{})

	RunMain(func() {
		if !CallMainOrDone(func() {
			called.Store(true)
		}, done) {
			t.Error("CallMainOrDone() = false, want true")
		}
	})

	if !called.Load() {
		t.Fatal("CallMainOrDone() did not run the function")
	}
}

func TestCallMainOrDoneStopsWhenMainLoopExits(t *testing.T) {
	loopDone := make(chan struct{})
	mainEntered := make(chan struct{})
	releaseMain := make(chan struct{})
	result := make(chan bool, 1)
	called := make(chan struct{}, 1)

	helperDone := make(chan struct{})
	go func() {
		defer close(helperDone)

		<-mainEntered

		go func() {
			result <- CallMainOrDone(func() {
				called <- struct{}{}
			}, loopDone)
		}()

		deadline := time.Now().Add(2 * time.Second)
		for len(callQueue) == 0 {
			if time.Now().After(deadline) {
				t.Error("timed out waiting for CallMainOrDone() to queue its task")
				break
			}
			time.Sleep(time.Millisecond)
		}

		close(loopDone)
		close(releaseMain)
	}()

	RunMain(func() {
		CallMain(func() {
			close(mainEntered)
			<-releaseMain
		})
	})

	<-helperDone

	select {
	case got := <-result:
		if got {
			t.Fatal("CallMainOrDone() = true after the main loop exited, want false")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("CallMainOrDone() blocked after the main loop exited")
	}

	select {
	case <-called:
		t.Fatal("CallMainOrDone() ran the canceled function")
	default:
	}
}

func TestCallMainOrDonePanicDoesNotDeadlock(t *testing.T) {
	prevQueue := callQueue
	t.Cleanup(func() { callQueue = prevQueue })

	queue := make(chan func(), 1)
	callQueue = queue

	result := make(chan bool, 1)
	go func() {
		result <- CallMainOrDone(func() {
			panic("test panic")
		}, make(chan struct{}))
	}()

	var task func()
	select {
	case task = <-queue:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for CallMainOrDone() to queue its task")
	}

	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected f() panic to propagate")
			}
		}()
		task()
	}()

	select {
	case got := <-result:
		if !got {
			t.Fatal("CallMainOrDone() = false after f() panicked, want true")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("CallMainOrDone() deadlocked after f() panicked")
	}
}

func TestCallMainOrDoneCancelIsExclusiveWithExecution(t *testing.T) {
	prevQueue := callQueue
	t.Cleanup(func() { callQueue = prevQueue })

	const (
		rounds          = 8
		callersPerRound = 64
	)

	for round := 0; round < rounds; round++ {
		queue := make(chan func(), callersPerRound*2)
		callQueue = queue

		var workerWG sync.WaitGroup
		workerWG.Add(1)
		go func() {
			defer workerWG.Done()
			for task := range queue {
				task()
			}
		}()

		executed := make([]atomic.Bool, callersPerRound)
		results := make([]bool, callersPerRound)

		start := make(chan struct{})
		var callerWG sync.WaitGroup
		callerWG.Add(callersPerRound)

		for i := 0; i < callersPerRound; i++ {
			go func(i int) {
				defer callerWG.Done()
				<-start

				done := make(chan struct{})
				delay := time.Duration(i%4) * 20 * time.Microsecond
				if delay == 0 {
					close(done)
				} else {
					time.AfterFunc(delay, func() { close(done) })
				}

				results[i] = CallMainOrDone(func() {
					executed[i].Store(true)
				}, done)
			}(i)
		}

		close(start)
		callerWG.Wait()
		close(queue)
		workerWG.Wait()

		for i := 0; i < callersPerRound; i++ {
			if results[i] && !executed[i].Load() {
				t.Fatalf("round %d caller %d: CallMainOrDone() = true but f() did not run", round, i)
			}
			if !results[i] && executed[i].Load() {
				t.Fatalf("round %d caller %d: CallMainOrDone() = false but f() ran", round, i)
			}
		}
	}
}

func TestCallMainOrDoneNilDoneWaitsForTask(t *testing.T) {
	prevQueue := callQueue
	t.Cleanup(func() { callQueue = prevQueue })

	queue := make(chan func(), 1)
	callQueue = queue

	var called atomic.Bool
	result := make(chan bool, 1)
	go func() {
		result <- CallMainOrDone(func() {
			called.Store(true)
		}, nil)
	}()

	var task func()
	select {
	case task = <-queue:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for CallMainOrDone() to queue its task")
	}

	// A nil done channel never becomes ready, so the call must keep blocking
	// until the queued task actually runs.
	select {
	case got := <-result:
		t.Fatalf("CallMainOrDone() = %v before f() ran with nil done", got)
	case <-time.After(50 * time.Millisecond):
	}

	task()

	select {
	case got := <-result:
		if !got {
			t.Fatal("CallMainOrDone() = false with nil done, want true")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("CallMainOrDone() blocked with nil done after f() ran")
	}

	if !called.Load() {
		t.Fatal("CallMainOrDone() did not run f() with nil done")
	}
}

func TestCallMainOrDoneClosedDoneWithFullQueue(t *testing.T) {
	prevQueue := callQueue
	t.Cleanup(func() { callQueue = prevQueue })

	queue := make(chan func(), 1)
	queue <- func() {}
	callQueue = queue

	done := make(chan struct{})
	close(done)

	result := make(chan bool, 1)
	go func() {
		result <- CallMainOrDone(func() {
			t.Error("CallMainOrDone() ran f() after done was closed")
		}, done)
	}()

	select {
	case got := <-result:
		if got {
			t.Fatal("CallMainOrDone() = true after done was closed, want false")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("CallMainOrDone() blocked with a full queue and closed done")
	}

	if got := len(queue); got != 1 {
		t.Fatalf("queue length = %d, want 1", got)
	}
}

func TestCallMainOrDoneDoneClosedWhileRunningWaitsForFinish(t *testing.T) {
	prevQueue := callQueue
	t.Cleanup(func() { callQueue = prevQueue })

	queue := make(chan func(), 1)
	callQueue = queue

	done := make(chan struct{})
	started := make(chan struct{})
	release := make(chan struct{})
	var called atomic.Bool
	result := make(chan bool, 1)

	go func() {
		result <- CallMainOrDone(func() {
			called.Store(true)
			close(started)
			<-release
		}, done)
	}()

	var task func()
	select {
	case task = <-queue:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for CallMainOrDone() to queue its task")
	}

	taskDone := make(chan struct{})
	go func() {
		defer close(taskDone)
		task()
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for f() to start")
	}

	close(done)

	// The main thread already claimed the task, so closing done must not let
	// the caller return while f() is still running.
	select {
	case got := <-result:
		t.Fatalf("CallMainOrDone() = %v while f() was still running", got)
	case <-time.After(50 * time.Millisecond):
	}

	close(release)
	<-taskDone

	select {
	case got := <-result:
		if !got {
			t.Fatal("CallMainOrDone() = false after f() finished, want true")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("CallMainOrDone() blocked after f() finished")
	}

	if !called.Load() {
		t.Fatal("CallMainOrDone() did not run f()")
	}
}

func TestCallMainOrDoneClosedDoneBeforeRunMain(t *testing.T) {
	oldQueue := callQueue
	callQueue = nil
	t.Cleanup(func() { callQueue = oldQueue })

	done := make(chan struct{})
	close(done)

	called := false
	if got := CallMainOrDone(func() { called = true }, done); got {
		t.Fatal("CallMainOrDone() = true with closed done before RunMain, want false")
	}
	if called {
		t.Fatal("CallMainOrDone() ran f() with closed done")
	}
}
