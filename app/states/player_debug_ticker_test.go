package states

import (
	"sync"
	"testing"
	"time"

	"github.com/wieku/danser-go/app/settings"
)

func playerDebugMemTickerDone(t *testing.T, p *Player) <-chan struct{} {
	t.Helper()

	p.disposeMu.Lock()
	defer p.disposeMu.Unlock()

	done := p.memTickerDone
	if done == nil {
		t.Fatal("debug memory sampler is not running")
	}
	return done
}

func waitPlayerDebugMemTickerClosed(t *testing.T, done <-chan struct{}, timeout time.Duration) {
	t.Helper()

	select {
	case <-done:
	case <-time.After(timeout):
		t.Fatalf("debug memory sampler did not exit within %v", timeout)
	}
}

func assertPlayerDebugMemTickerStopped(t *testing.T, p *Player) {
	t.Helper()

	p.disposeMu.Lock()
	defer p.disposeMu.Unlock()

	if p.memTicker != nil {
		t.Fatal("memTicker not cleared after stop")
	}
	if p.memTickerStop != nil {
		t.Fatal("memTickerStop not cleared after stop")
	}
}

func TestPlayerDebugMemTickerStopExitsGoroutine(t *testing.T) {
	p := &Player{}
	if !p.startDebugMemTicker() {
		t.Fatal("startDebugMemTicker = false on fresh player")
	}
	done := playerDebugMemTickerDone(t, p)

	if p.startDebugMemTicker() {
		t.Fatal("startDebugMemTicker = true while sampler already running")
	}

	p.stopDebugMemTicker()
	waitPlayerDebugMemTickerClosed(t, done, time.Second)
	assertPlayerDebugMemTickerStopped(t, p)
}

func TestPlayerDebugMemTickerStopIsIdempotent(t *testing.T) {
	p := &Player{}
	p.stopDebugMemTicker()

	if !p.startDebugMemTicker() {
		t.Fatal("startDebugMemTicker = false on fresh player")
	}
	done := playerDebugMemTickerDone(t, p)

	p.stopDebugMemTicker()
	p.stopDebugMemTicker()
	p.stopDebugMemTicker()

	waitPlayerDebugMemTickerClosed(t, done, time.Second)
	assertPlayerDebugMemTickerStopped(t, p)

	p.stopDebugMemTicker()
}

func TestPlayerDebugMemTickerStopWaitsForSamplerExit(t *testing.T) {
	p := &Player{}
	if !p.startDebugMemTicker() {
		t.Fatal("startDebugMemTicker = false on fresh player")
	}
	done := playerDebugMemTickerDone(t, p)

	p.stopDebugMemTicker()

	p.disposeMu.Lock()
	stillRunning := p.memTickerDone != nil
	p.disposeMu.Unlock()

	if stillRunning {
		t.Fatal("stopDebugMemTicker returned before the sampler exited")
	}
	waitPlayerDebugMemTickerClosed(t, done, time.Second)
}

func TestPlayerDebugMemTickerStopsWhenDebugDisabled(t *testing.T) {
	oldDebug := settings.DEBUG
	t.Cleanup(func() {
		settings.DEBUG = oldDebug
	})

	settings.DEBUG = true
	p := &Player{}
	p.updateDebugMemTicker(settings.DEBUG)
	done := playerDebugMemTickerDone(t, p)

	settings.DEBUG = false
	p.updateDebugMemTicker(settings.DEBUG)

	waitPlayerDebugMemTickerClosed(t, done, time.Second)
	assertPlayerDebugMemTickerStopped(t, p)
}

func TestPlayerDebugMemTickerRestartWaitsForPreviousSampler(t *testing.T) {
	p := &Player{}
	if !p.startDebugMemTicker() {
		t.Fatal("startDebugMemTicker = false on fresh player")
	}
	firstDone := playerDebugMemTickerDone(t, p)
	p.stopDebugMemTicker()

	started := make(chan bool, 1)
	go func() {
		started <- p.startDebugMemTicker()
	}()

	select {
	case ok := <-started:
		if !ok {
			t.Fatal("restart startDebugMemTicker = false")
		}
	case <-time.After(time.Second):
		t.Fatal("restart blocked waiting for previous sampler to exit")
	}

	select {
	case <-firstDone:
	default:
		t.Fatal("previous sampler still running when a new one started")
	}

	secondDone := playerDebugMemTickerDone(t, p)
	p.stopDebugMemTicker()
	waitPlayerDebugMemTickerClosed(t, secondDone, time.Second)
}

func TestPlayerDebugMemTickerPublishesStats(t *testing.T) {
	p := &Player{}
	if !p.startDebugMemTicker() {
		t.Fatal("startDebugMemTicker = false on fresh player")
	}

	deadline := time.Now().Add(2 * time.Second)
	for {
		p.disposeMu.Lock()
		alloc := p.mStats2.Alloc
		p.disposeMu.Unlock()
		if alloc > 0 {
			break
		}
		if time.Now().After(deadline) {
			done := playerDebugMemTickerDone(t, p)
			p.stopDebugMemTicker()
			waitPlayerDebugMemTickerClosed(t, done, time.Second)
			t.Fatal("debug memory sampler did not publish stats")
		}
		time.Sleep(10 * time.Millisecond)
	}

	done := playerDebugMemTickerDone(t, p)
	p.stopDebugMemTicker()
	waitPlayerDebugMemTickerClosed(t, done, time.Second)
	assertPlayerDebugMemTickerStopped(t, p)
}

func TestPlayerDisposeWithTimeoutStopsDebugMemTicker(t *testing.T) {
	p := &Player{}
	if !p.startDebugMemTicker() {
		t.Fatal("startDebugMemTicker = false on fresh player")
	}
	done := playerDebugMemTickerDone(t, p)

	if !p.DisposeWithTimeout(time.Second) {
		t.Fatal("DisposeWithTimeout = false after starting debug sampler")
	}
	waitPlayerDebugMemTickerClosed(t, done, time.Second)
	assertPlayerDebugMemTickerStopped(t, p)

	if p.startDebugMemTicker() {
		t.Fatal("startDebugMemTicker = true after player was disposed")
	}
	if !p.DisposeWithTimeout(20 * time.Millisecond) {
		t.Fatal("repeated DisposeWithTimeout = false")
	}
}

func TestPlayerDebugMemTickerStopTimeoutDetachesStuckSampler(t *testing.T) {
	p := &Player{}
	stop := make(chan struct{})
	done := make(chan struct{})
	release := make(chan struct{})

	p.disposeMu.Lock()
	p.memTickerStop = stop
	p.memTickerDone = done
	p.disposeMu.Unlock()

	// Emulate a sampler that is stuck ignoring stop and exits only once
	// released, using the same cleanup as runDebugMemTicker.
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		<-release
		p.disposeMu.Lock()
		if p.memTickerStop == stop {
			p.memTickerStop = nil
			p.memTicker = nil
		}
		if p.memTickerDone == done {
			p.memTickerDone = nil
		}
		close(done)
		p.disposeMu.Unlock()
	}()

	var releaseOnce sync.Once
	releaseSampler := func() {
		releaseOnce.Do(func() { close(release) })
	}
	t.Cleanup(func() {
		releaseSampler()
		select {
		case <-exited:
		case <-time.After(time.Second):
			t.Error("stuck sampler did not finish after release")
		}
	})

	p.stopDebugMemTickerTimeout(20 * time.Millisecond)

	p.disposeMu.Lock()
	leftDone := p.memTickerDone
	p.disposeMu.Unlock()
	if leftDone != nil {
		t.Fatal("memTickerDone still set after stop timeout; a later start would block forever")
	}

	started := make(chan bool, 1)
	go func() {
		started <- p.startDebugMemTicker()
	}()
	select {
	case ok := <-started:
		if !ok {
			t.Fatal("startDebugMemTicker = false after stop timeout")
		}
	case <-time.After(time.Second):
		t.Fatal("startDebugMemTicker blocked after stop timeout")
	}
	newDone := playerDebugMemTickerDone(t, p)
	t.Cleanup(func() {
		p.stopDebugMemTicker()
	})

	releaseSampler()
	select {
	case <-exited:
	case <-time.After(time.Second):
		t.Fatal("stuck sampler did not finish after release")
	}

	// The late-exiting sampler must not clear the new sampler's done channel.
	p.disposeMu.Lock()
	stillCurrent := p.memTickerDone == newDone
	p.disposeMu.Unlock()
	if !stillCurrent {
		t.Fatal("late-exiting old sampler disturbed the new sampler's done channel")
	}

	p.stopDebugMemTicker()
	waitPlayerDebugMemTickerClosed(t, newDone, time.Second)
	assertPlayerDebugMemTickerStopped(t, p)
}
