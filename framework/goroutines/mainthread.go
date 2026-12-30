package goroutines

import (
	"errors"
	"runtime"
	"sync/atomic"

	"github.com/wieku/danser-go/framework/profiler"
)

// CallQueueCap is the capacity of the call queue. This means how many calls to CallNonBlock will not
// block until some call finishes.
var CallQueueCap = 100000

const (
	callStatePending int32 = iota
	callStateRunning
	callStateCanceled
)

var (
	callQueue        chan func()
	mainLoopAdded    chan bool
	mainLoopCond     func() bool
	mainLoopFunc     func()
	mainLoopFinished chan bool
)

func init() {
	runtime.LockOSThread()
}

func checkRun() {
	if callQueue == nil {
		panic(errors.New("did not call RunMain"))
	}
}

// RunMain enables processing tasks on main thread. To use it, put your main function
// code into the run function (the argument to RunMain) and simply call RunMain from the real main function.
//
// RunMain returns when run (argument) function finishes and runCond argument for RunMainLoop returns false.
func RunMain(run func()) {
	callQueue = make(chan func(), CallQueueCap)

	mainLoopAdded = make(chan bool)
	mainLoopFinished = make(chan bool)

	done := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		run()
		done <- struct{}{}
	}()

	for {
		select {
		case f := <-callQueue:
			f()
		case <-mainLoopAdded:
			goto mainLoop
		case <-done:
			return
		}
	}

mainLoop:

	for mainLoopCond() {
		profiler.Reset()

		profiler.StartGroup("goroutines.RunMain", profiler.PRoot)

		profiler.StartGroup("goroutines.RunMain", profiler.PSched)

		for sRun := len(callQueue) > 0; sRun; {
			select {
			case f := <-callQueue:
				f()
			default:
				sRun = false
			}
		}

		profiler.EndGroup()

		mainLoopFunc()

		profiler.EndGroup()
	}

	mainLoopFinished <- true
}

// RunMainLoop wires runFunc to the main thread and runs it in a loop as long as runCond returns true
//
// RunMainLoop returns when runCond returns false
func RunMainLoop(runCond func() bool, runFunc func()) {
	checkRun()

	mainLoopCond = runCond
	mainLoopFunc = runFunc
	mainLoopAdded <- true

	<-mainLoopFinished
}

// CallNonBlockMain queues function f on the main thread and returns immediately. Does not wait until f
// finishes.
func CallNonBlockMain(f func()) {
	checkRun()
	callQueue <- f
}

// CallQueueLen returns the number of tasks waiting in the main thread call queue.
// It is mainly intended for diagnostics and tests.
func CallQueueLen() int {
	if callQueue == nil {
		return 0
	}
	return len(callQueue)
}

// CallMain queues function f on the main thread and blocks until the function f finishes.
func CallMain(f func()) {
	checkRun()

	done := make(chan uint8)

	callQueue <- func() {
		f()
		done <- 1
	}

	<-done
}

// CallMainOrDone queues f on the main thread and blocks until f finishes. If
// done is closed before f starts, it returns false without waiting for the main
// loop, so callers can avoid blocking after the loop has stopped. Returning
// false and executing f are mutually exclusive.
//
// A nil done disables cancellation: a receive on a nil channel never succeeds,
// so the select cases waiting on done are never selected and the call waits for
// the main loop to run f, matching CallMain. Never call blocking CallMain or
// CallMainOrDone from the main thread itself: the main loop cannot run f while
// it is blocked in this call, which self-deadlocks. Check
// gcontext.IsMainThread() and dispatch asynchronously instead.
//
// Note that gcontext.IsMainThread() is only meaningful after
// gcontext.IsSDLLoaded() returns true; before SDL is initialized (or in tests
// that never load SDL) it always returns false. Never rely on it alone to avoid
// self-deadlock, and never simulate it with a global flag (concurrent
// background goroutines would see true).
// Note that callQueue is not cleared after RunMain returns; callers must close
// done when shutting down the main loop so queued/new calls return false.
func CallMainOrDone(f func(), done <-chan struct{}) bool {
	select {
	case <-done:
		return false
	default:
	}

	checkRun()

	var state atomic.Int32
	finished := make(chan struct{})

	task := func() {
		// Prefer cancellation when done is already closed before the task runs,
		// so a stopped main loop does not start new work.
		select {
		case <-done:
			return
		default:
		}

		// Claim the task atomically against the cancellation path. Only the
		// winner may touch f or finished.
		if !state.CompareAndSwap(callStatePending, callStateRunning) {
			return
		}

		// Close finished even if f panics so callers never block forever.
		defer close(finished)

		f()
	}

	select {
	case callQueue <- task:
	case <-done:
		return false
	}

	select {
	case <-finished:
		return true
	case <-done:
		// Cancel only if the main thread has not claimed the task yet. If it
		// won the race, it owns the call and will always close finished, even
		// when f panics, so wait instead of returning while f is running.
		if state.CompareAndSwap(callStatePending, callStateCanceled) {
			return false
		}

		<-finished
		return true
	}
}
