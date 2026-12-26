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

func TestSampleControlsIgnoreNilAndZeroChannel(t *testing.T) {
	loopMu.Lock()
	clear(loopingStreams)
	loopMu.Unlock()

	SetRate(nil, 44100)
	SetRate(&SampleChannel{source: 1, channel: 0}, 44100)
	PauseSample(nil)
	PauseSample(&SampleChannel{source: 1, channel: 0})
	PlaySample(nil)
	PlaySample(&SampleChannel{source: 1, channel: 0})
	StopSample(nil)
	StopSample(&SampleChannel{source: 1, channel: 0})

	zeroSample := &Sample{}
	zeroSample.PlayLoop()
	zeroSample.PlayRVPosLoop(1, 0)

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

	sample := NewSampleData(nil)
	ch := sample.PlayLoop()
	if ch == nil || ch.channel == 0 {
		t.Fatalf("PlayLoop returned empty channel: %+v", ch)
	}

	var wg sync.WaitGroup
	buf := make([]byte, 256)
	wg.Add(4)
	go func() {
		defer wg.Done()
		for range 50 {
			ProcessMixer(buf)
			_ = sample.GetLength()
		}
	}()
	go func() {
		defer wg.Done()
		for range 50 {
			SetRate(ch, 48000)
			PauseSample(ch)
			PlaySample(ch)
			_ = NewSampleData(nil)
			_ = NewTrack("")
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
