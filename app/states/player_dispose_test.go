package states

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wieku/danser-go/app/beatmap"
	"github.com/wieku/danser-go/app/graphics"
	"github.com/wieku/danser-go/app/states/components/overlays"
	"github.com/wieku/danser-go/app/states/components/overlays/play"
)

type gatedDisposeController struct {
	started     chan struct{}
	release     chan struct{}
	maxBlock    time.Duration
	startedOnce sync.Once
	calls       atomic.Int32
}

func (c *gatedDisposeController) SetBeatMap(*beatmap.BeatMap) {}

func (c *gatedDisposeController) InitCursors() {}

func (c *gatedDisposeController) Update(float64, float64) {}

func (c *gatedDisposeController) GetCursors() []*graphics.Cursor { return nil }

func (c *gatedDisposeController) Dispose() {
	c.calls.Add(1)
	c.startedOnce.Do(func() {
		close(c.started)
	})
	select {
	case <-c.release:
	case <-time.After(c.maxBlock):
	}
}

// gatedDisposeOverlay embeds the Overlay interface so the test only needs to
// implement Dispose; any other method would panic if called.
type gatedDisposeOverlay struct {
	overlays.Overlay

	started     chan struct{}
	release     chan struct{}
	maxBlock    time.Duration
	startedOnce sync.Once
	calls       atomic.Int32
}

func (o *gatedDisposeOverlay) Dispose() {
	o.calls.Add(1)
	o.startedOnce.Do(func() {
		close(o.started)
	})
	select {
	case <-o.release:
	case <-time.After(o.maxBlock):
	}
}

func TestPlayerDisposeRetriesUntilAllSubtasksFinish(t *testing.T) {
	p := &Player{updateDone: make(chan struct{})}

	play.BeginPendingLoad()
	rankingPending := true
	t.Cleanup(func() {
		if rankingPending {
			play.EndPendingLoad()
		}
	})

	if ok := p.DisposeWithTimeout(20 * time.Millisecond); ok {
		t.Fatal("first DisposeWithTimeout = true while update thread and ranking load pending")
	}

	// Update thread finishes, ranking load still running: a subsequent call must
	// keep waiting on the remaining child handle rather than return cached state.
	close(p.updateDone)
	if ok := p.DisposeWithTimeout(20 * time.Millisecond); ok {
		t.Fatal("DisposeWithTimeout = true while ranking load still pending")
	}

	okCh := make(chan bool, 1)
	go func() {
		okCh <- p.DisposeWithTimeout(2 * time.Second)
	}()
	select {
	case ok := <-okCh:
		t.Fatalf("retry DisposeWithTimeout finished early with %v before ranking load ended", ok)
	case <-time.After(25 * time.Millisecond):
	}

	play.EndPendingLoad()
	rankingPending = false
	select {
	case ok := <-okCh:
		if !ok {
			t.Fatal("retry DisposeWithTimeout = false after all child tasks finished")
		}
	case <-time.After(time.Second):
		t.Fatal("retry DisposeWithTimeout stayed blocked after all child tasks finished")
	}

	p.disposeMu.Lock()
	doneCh := p.disposeDone
	closed := p.disposeDoneClosed
	p.disposeMu.Unlock()
	if doneCh == nil || !closed {
		t.Fatal("player disposeDone not closed after allStopped=true")
	}
	select {
	case <-doneCh:
	default:
		t.Fatal("disposeDone channel closed flag set but channel not closed")
	}

	p.Dispose()
	if !p.DisposeWithTimeout(10 * time.Millisecond) {
		t.Fatal("idempotent Dispose after completion = false")
	}
}

func TestPlayerConcurrentDisposeCallersShareCompletion(t *testing.T) {
	p := &Player{updateDone: make(chan struct{})}
	const n = 8
	results := make(chan bool, n)
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- p.DisposeWithTimeout(30 * time.Millisecond)
		}()
	}
	wg.Wait()
	close(results)
	for ok := range results {
		if ok {
			t.Fatal("concurrent caller returned true before update thread exited")
		}
	}
	close(p.updateDone)
	wg.Wait()
	var wg2 sync.WaitGroup
	results2 := make(chan bool, n)
	for range n {
		wg2.Add(1)
		go func() {
			defer wg2.Done()
			results2 <- p.DisposeWithTimeout(time.Second)
		}()
	}
	wg2.Wait()
	close(results2)
	for ok := range results2 {
		if !ok {
			t.Fatal("post-completion concurrent caller did not receive true")
		}
	}
}

func TestPlayerDisposeWithTimeoutBoundsControllerDispose(t *testing.T) {
	controller := &gatedDisposeController{
		started:  make(chan struct{}),
		release:  make(chan struct{}),
		maxBlock: time.Second,
	}
	p := &Player{controller: controller}

	start := time.Now()
	if ok := p.DisposeWithTimeout(20 * time.Millisecond); ok {
		t.Fatal("DisposeWithTimeout = true while controller dispose is blocked")
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("DisposeWithTimeout took %v, want a bounded wait", elapsed)
	}

	select {
	case <-controller.started:
	case <-time.After(time.Second):
		t.Fatal("controller Dispose was not started")
	}
	if got := controller.calls.Load(); got != 1 {
		t.Fatalf("controller Dispose calls = %d, want 1", got)
	}

	close(controller.release)
	if !p.DisposeWithTimeout(time.Second) {
		t.Fatal("DisposeWithTimeout = false after controller dispose finished")
	}
	if got := controller.calls.Load(); got != 1 {
		t.Fatalf("controller Dispose calls after retry = %d, want 1", got)
	}
}

func TestPlayerConcurrentDisposeCallsControllerDisposeOnce(t *testing.T) {
	controller := &gatedDisposeController{
		started:  make(chan struct{}),
		release:  make(chan struct{}),
		maxBlock: time.Second,
	}
	p := &Player{controller: controller}

	const callers = 8
	results := make(chan bool, callers)
	var wg sync.WaitGroup
	for range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- p.DisposeWithTimeout(20 * time.Millisecond)
		}()
	}
	wg.Wait()
	close(results)

	for ok := range results {
		if ok {
			t.Fatal("concurrent DisposeWithTimeout = true while controller dispose is blocked")
		}
	}

	select {
	case <-controller.started:
	case <-time.After(time.Second):
		t.Fatal("controller Dispose was not started")
	}
	if got := controller.calls.Load(); got != 1 {
		t.Fatalf("controller Dispose calls = %d, want 1", got)
	}

	close(controller.release)
	if !p.DisposeWithTimeout(time.Second) {
		t.Fatal("DisposeWithTimeout = false after controller dispose finished")
	}
	if got := controller.calls.Load(); got != 1 {
		t.Fatalf("controller Dispose calls after completion = %d, want 1", got)
	}
}

func TestPlayerDisposeWithTimeoutBoundsOverlayDispose(t *testing.T) {
	overlay := &gatedDisposeOverlay{
		started:  make(chan struct{}),
		release:  make(chan struct{}),
		maxBlock: time.Second,
	}
	p := &Player{overlay: overlay}

	start := time.Now()
	if ok := p.DisposeWithTimeout(20 * time.Millisecond); ok {
		t.Fatal("DisposeWithTimeout = true while overlay dispose is blocked")
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("DisposeWithTimeout took %v, want a bounded wait", elapsed)
	}

	select {
	case <-overlay.started:
	case <-time.After(time.Second):
		t.Fatal("overlay Dispose was not started")
	}
	if got := overlay.calls.Load(); got != 1 {
		t.Fatalf("overlay Dispose calls = %d, want 1", got)
	}

	close(overlay.release)
	if !p.DisposeWithTimeout(time.Second) {
		t.Fatal("DisposeWithTimeout = false after overlay dispose finished")
	}
	if got := overlay.calls.Load(); got != 1 {
		t.Fatalf("overlay Dispose calls after retry = %d, want 1", got)
	}
}

func TestPlayerConcurrentDisposeCallsOverlayDisposeOnce(t *testing.T) {
	overlay := &gatedDisposeOverlay{
		started:  make(chan struct{}),
		release:  make(chan struct{}),
		maxBlock: time.Second,
	}
	p := &Player{overlay: overlay}

	const callers = 8
	results := make(chan bool, callers)
	var wg sync.WaitGroup
	for range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- p.DisposeWithTimeout(20 * time.Millisecond)
		}()
	}
	wg.Wait()
	close(results)

	for ok := range results {
		if ok {
			t.Fatal("concurrent DisposeWithTimeout = true while overlay dispose is blocked")
		}
	}

	select {
	case <-overlay.started:
	case <-time.After(time.Second):
		t.Fatal("overlay Dispose was not started")
	}
	if got := overlay.calls.Load(); got != 1 {
		t.Fatalf("overlay Dispose calls = %d, want 1", got)
	}

	close(overlay.release)
	if !p.DisposeWithTimeout(time.Second) {
		t.Fatal("DisposeWithTimeout = false after overlay dispose finished")
	}
	if got := overlay.calls.Load(); got != 1 {
		t.Fatalf("overlay Dispose calls after completion = %d, want 1", got)
	}
}
