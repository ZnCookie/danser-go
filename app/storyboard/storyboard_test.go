package storyboard

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wieku/danser-go/framework/frame"
	"github.com/wieku/danser-go/framework/graphics/sprite"
)

func TestStoryboardThreadLifecycleAndNoRestartAfterDispose(t *testing.T) {
	sb := &Storyboard{
		background: sprite.NewManager(),
		pass:       sprite.NewManager(),
		foreground: sprite.NewManager(),
		overlay:    sprite.NewManager(),
		limiter:    frame.NewLimiter(1000),
		counter:    frame.NewCounter(),
	}

	sb.StartThread()
	sb.StartThread()
	if !sb.IsThreadRunning() {
		t.Fatal("expected storyboard thread to be running")
	}

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				sb.StartThread()
				sb.UpdateTime(float64(time.Now().UnixNano()))
				sb.StopThread()
			}
		}()
	}
	wg.Wait()

	sb.StartThread()
	if ok := sb.DisposeWithTimeout(time.Second); !ok {
		t.Fatal("DisposeWithTimeout(time.Second) = false, want true")
	}
	if sb.IsThreadRunning() {
		t.Fatal("storyboard thread still running after Dispose")
	}

	sb.StartThread()
	if sb.IsThreadRunning() {
		t.Fatal("storyboard thread restarted after Dispose")
	}
}

func TestStoryboardDisposeWithTimeoutResults(t *testing.T) {
	var nilSb *Storyboard
	if !nilSb.DisposeWithTimeout(time.Millisecond) {
		t.Error("nil Storyboard DisposeWithTimeout = false, want true")
	}

	sb := &Storyboard{threadDone: make(chan struct{})}
	start := time.Now()
	if ok := sb.DisposeWithTimeout(20 * time.Millisecond); ok {
		t.Error("DisposeWithTimeout on blocked threadDone = true, want false")
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("DisposeWithTimeout took %v, want bounded near 20ms", elapsed)
	}
	close(sb.threadDone)
	if ok := sb.DisposeWithTimeout(time.Second); !ok {
		t.Error("DisposeWithTimeout after thread exit = false, want true")
	}
}

func TestNormalizeStoryboardPath(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{`./SB\bg.jpg`, "SB/bg.jpg"},
		{`  sb/BG.JPG `, "sb/BG.JPG"},
		{`.\a\.\b.png`, "a/b.png"},
		{`sb//sub/../bg.jpg`, "sb/bg.jpg"},
		{`.`, ""},
	}
	for _, tc := range cases {
		if got := normalizeStoryboardPath(tc.in); got != tc.want {
			t.Errorf("normalizeStoryboardPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if !strings.EqualFold(normalizeStoryboardPath(`SB\BG.JPG`), normalizeStoryboardPath(`sb/bg.jpg`)) {
		t.Error("expected normalized Windows and custom background paths to match case-insensitively")
	}
}
