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
