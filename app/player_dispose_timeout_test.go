package app

import (
	"testing"
	"time"

	"github.com/wieku/danser-go/app/states"
)

type p0TimeoutStateStub struct {
	ok bool
}

func (s *p0TimeoutStateStub) Show()                                 {}
func (s *p0TimeoutStateStub) Hide()                                 {}
func (s *p0TimeoutStateStub) Draw(float64)                          {}
func (s *p0TimeoutStateStub) Dispose()                              {}
func (s *p0TimeoutStateStub) DisposeWithTimeout(time.Duration) bool { return s.ok }

type p0LegacyStateStub struct {
	disposed bool
}

func (s *p0LegacyStateStub) Show()                            {}
func (s *p0LegacyStateStub) Hide()                            {}
func (s *p0LegacyStateStub) Draw(float64)                     {}
func (s *p0LegacyStateStub) Dispose()                         { s.disposed = true }
func (s *p0LegacyStateStub) DisposeWithTimeout(time.Duration) { s.disposed = true }

var (
	_ states.State = (*p0TimeoutStateStub)(nil)
	_ states.State = (*p0LegacyStateStub)(nil)
)

func TestDisposeWithTimeoutResultTracking(t *testing.T) {
	if !disposeState(nil) {
		t.Error("disposeState(nil) = false, want true")
	}
	if disposeState(&p0TimeoutStateStub{ok: false}) {
		t.Error("disposeState(timeout state) = true, want false")
	}
	if !disposeState(&p0TimeoutStateStub{ok: true}) {
		t.Error("disposeState(stopped state) = false, want true")
	}
	legacy := &p0LegacyStateStub{}
	if got := disposeState(legacy); !got || !legacy.disposed {
		t.Errorf("disposeState(legacy state) = (%v, disposed=%v), want (true, true)", got, legacy.disposed)
	}

	playerMu.Lock()
	savedDone := playerDisposeDone
	playerDisposeDone = nil
	playerMu.Unlock()
	t.Cleanup(func() {
		playerMu.Lock()
		playerDisposeDone = savedDone
		playerMu.Unlock()
		playerDisposeOK.Store(false)
	})

	if !waitPlayerDispose(10 * time.Millisecond) {
		t.Error("waitPlayerDispose with nil done = false, want true")
	}

	done := make(chan struct{})
	playerMu.Lock()
	playerDisposeDone = done
	playerMu.Unlock()
	playerDisposeOK.Store(false)
	if waitPlayerDispose(10 * time.Millisecond) {
		t.Error("waitPlayerDispose timed out = true, want false")
	}
	close(done)
	if waitPlayerDispose(time.Second) {
		t.Error("waitPlayerDispose after done with disposeOK=false = true, want false")
	}
	playerDisposeOK.Store(true)
	if !waitPlayerDispose(time.Second) {
		t.Error("waitPlayerDispose after done with disposeOK=true = false, want true")
	}
}

func TestWaitPlayerDisposeRetainsFailureAfterCompletion(t *testing.T) {
	playerMu.Lock()
	savedPlayer, savedDone := player, playerDisposeDone
	player = nil
	playerDisposeDone = nil
	playerMu.Unlock()
	playerDisposeOK.Store(false)
	t.Cleanup(func() {
		playerMu.Lock()
		player, playerDisposeDone = savedPlayer, savedDone
		playerMu.Unlock()
		playerDisposeOK.Store(false)
	})

	setPlayer(&p0TimeoutStateStub{ok: false})
	p, done := takePlayerForDispose()
	if p == nil || done == nil {
		t.Fatal("takePlayerForDispose did not take pending player")
	}
	ok := disposeState(p)
	playerDisposeOK.Store(ok)
	finishPlayerDispose(done)

	if waitPlayerDispose(20 * time.Millisecond) {
		t.Fatal("waitPlayerDispose after failed disposal returned true (cleared done channel)")
	}

	// Simulate closeHandler arriving after normal-loop disposal goroutine finished.
	p2, done2 := takePlayerForDispose()
	if p2 != nil || done2 != done {
		t.Fatalf("second takePlayerForDispose = (%v, %v), want (nil, %v)", p2, done2, done)
	}
	if waitPlayerDispose(20 * time.Millisecond) {
		t.Fatal("closeHandler-style waitPlayerDispose masked failed stateStopped result")
	}
}

func TestShouldReleaseRuntimeResources(t *testing.T) {
	cases := []struct{ loop, state, want bool }{
		{true, true, true},
		{true, false, false},
		{false, true, false},
		{false, false, false},
	}
	for _, tc := range cases {
		if got := shouldReleaseRuntimeResources(tc.loop, tc.state); got != tc.want {
			t.Errorf("shouldReleaseRuntimeResources(%v, %v) = %v, want %v", tc.loop, tc.state, got, tc.want)
		}
	}
}

func TestTrackActiveLoopRegistersAndCloses(t *testing.T) {
	activeLoopMu.Lock()
	prev := activeLoopDone
	activeLoopDone = nil
	activeLoopMu.Unlock()
	t.Cleanup(func() {
		activeLoopMu.Lock()
		activeLoopDone = prev
		activeLoopMu.Unlock()
	})

	end := trackActiveLoop()
	activeLoopMu.Lock()
	registered := activeLoopDone
	activeLoopMu.Unlock()
	if registered == nil {
		t.Fatal("trackActiveLoop did not publish activeLoopDone (needed by mainLoopNormal)")
	}
	select {
	case <-registered:
		t.Fatal("activeLoopDone closed before loop exit")
	default:
	}
	end()
	activeLoopMu.Lock()
	cleared := activeLoopDone
	activeLoopMu.Unlock()
	if cleared != nil {
		t.Fatal("activeLoopDone not cleared after loop cleanup")
	}
	select {
	case <-registered:
	default:
		t.Fatal("activeLoopDone channel not closed after loop cleanup")
	}
}
