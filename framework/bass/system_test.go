package bass

import (
	"sync"
	"testing"
)

func TestCloseBeforeInitAndDoubleClose(t *testing.T) {
	Close()
	Close()
	if got := GetMixerRequiredBufferSize(0.1); got != 0 {
		t.Errorf("GetMixerRequiredBufferSize before Init = %d, want 0", got)
	}
	ProcessMixer(make([]byte, 64))
	ProcessMixer(nil)
}

func TestSetLoopIgnoresZeroChannel(t *testing.T) {
	loopMu.Lock()
	clear(loopingStreams)
	loopMu.Unlock()

	setLoop(nil)
	setLoop(&SampleChannel{source: 1, channel: 0})

	loopMu.Lock()
	n := len(loopingStreams)
	loopMu.Unlock()
	if n != 0 {
		t.Fatalf("len(loopingStreams) = %d, want 0", n)
	}
}

func TestOffscreenInitCloseConcurrentAndLoopClear(t *testing.T) {
	t.Cleanup(func() {
		Close()
		sampleRate = 44100
	})

	Init(true)
	if sampleRate != 48000 {
		t.Fatalf("offscreen sampleRate = %d, want 48000", sampleRate)
	}

	// Verify loopingStreams is cleared on Close.
	loopMu.Lock()
	loopingStreams[&SampleChannel{source: 1, channel: 12345}] = 1
	loopMu.Unlock()

	var wg sync.WaitGroup
	buf := make([]byte, 256)
	wg.Add(3)
	go func() {
		defer wg.Done()
		for range 50 {
			ProcessMixer(buf)
		}
	}()
	go func() {
		defer wg.Done()
		for range 50 {
			StopLoops()
		}
	}()
	go func() {
		defer wg.Done()
		Close()
		Close()
	}()
	wg.Wait()

	loopMu.Lock()
	n := len(loopingStreams)
	loopMu.Unlock()
	if n != 0 {
		t.Errorf("len(loopingStreams) after Close = %d, want 0", n)
	}

	// Re-init offscreen after Close succeeds cleanly.
	Init(true)
	if got := GetMixerRequiredBufferSize(0.01); got <= 0 {
		t.Errorf("GetMixerRequiredBufferSize after re-Init = %d, want > 0", got)
	}
	Close()
}
