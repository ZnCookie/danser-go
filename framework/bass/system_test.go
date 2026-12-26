package bass

import (
	"sync"
	"testing"
)

func TestCloseBeforeInitAndDoubleClose(t *testing.T) {
	Close()
	Close()
	if bassIsInitialized() {
		t.Fatal("BASS reported initialized before Init")
	}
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

	if got := loopingStreamCount(); got != 0 {
		t.Fatalf("len(loopingStreams) = %d, want 0", got)
	}
}

func TestCloseInvalidatesSampleChannels(t *testing.T) {
	initOffscreenBASS(t)

	sample := NewSampleData(nil)
	loopCh := sample.PlayLoop()
	plainCh := sample.PlayV(0.5)

	if !sampleChannelUsable(loopCh) {
		t.Fatalf("PlayLoop returned unusable channel: %+v", loopCh)
	}
	if !sampleChannelUsable(plainCh) {
		t.Fatalf("PlayV returned unusable channel: %+v", plainCh)
	}

	Close()

	if bassIsInitialized() {
		t.Fatal("BASS still initialized after Close")
	}
	if !sampleChannelFreed(loopCh) {
		t.Error("loop channel was not marked freed by Close")
	}
	if sampleChannelUsable(plainCh) {
		t.Error("plain sample channel still usable after Close")
	}
	if got := loopingStreamCount(); got != 0 {
		t.Errorf("len(loopingStreams) after Close = %d, want 0", got)
	}

	// Stale handles must stay rejected after BASS is initialized again.
	Init(true)
	if got := testSampleRate(); got != 48000 {
		t.Fatalf("offscreen sampleRate after re-Init = %d, want 48000", got)
	}

	SetRate(loopCh, 48000)
	PauseSample(loopCh)
	PlaySample(loopCh)
	StopSample(loopCh)
	SetRate(plainCh, 48000)
	PauseSample(plainCh)
	PlaySample(plainCh)
	StopSample(plainCh)

	if !sampleChannelFreed(loopCh) {
		t.Error("loop channel was not freed")
	}
	if !sampleChannelFreed(plainCh) {
		t.Error("stale plain sample channel was not marked freed by StopSample")
	}
	if got := loopingStreamCount(); got != 0 {
		t.Errorf("len(loopingStreams) after stale StopSample = %d, want 0", got)
	}

	// New channels from the current BASS instance still work.
	fresh := NewSampleData(nil).PlayLoop()
	if !sampleChannelUsable(fresh) {
		t.Fatalf("PlayLoop after re-Init returned unusable channel: %+v", fresh)
	}
	StopLoops()
	if got := loopingStreamCount(); got != 0 {
		t.Errorf("len(loopingStreams) after StopLoops = %d, want 0", got)
	}
	if !sampleChannelFreed(fresh) {
		t.Error("fresh loop channel was not freed by StopLoops")
	}
	if got := GetMixerRequiredBufferSize(0.01); got <= 0 {
		t.Errorf("GetMixerRequiredBufferSize after re-Init = %d, want > 0", got)
	}
}

func TestStopSampleConcurrentIdempotent(t *testing.T) {
	initOffscreenBASS(t)

	sample := NewSampleData(nil)
	ch := sample.PlayLoop()
	if !sampleChannelUsable(ch) {
		t.Fatalf("PlayLoop returned unusable channel: %+v", ch)
	}

	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			StopSample(ch)
			StopSample(ch)
		}()
	}
	close(start)
	wg.Wait()

	if !sampleChannelFreed(ch) {
		t.Error("channel was not marked freed after concurrent StopSample")
	}
	if got := loopingStreamCount(); got != 0 {
		t.Errorf("len(loopingStreams) after concurrent StopSample = %d, want 0", got)
	}

	// Every control must be a no-op on the released channel.
	StopSample(ch)
	StopSample(ch)
	SetRate(ch, 12345)
	PauseSample(ch)
	PlaySample(ch)

	if !sampleChannelFreed(ch) {
		t.Error("channel became usable again after post-free controls")
	}
	if got := loopingStreamCount(); got != 0 {
		t.Errorf("len(loopingStreams) after post-free controls = %d, want 0", got)
	}

	// Concurrent stop must not damage the active BASS instance.
	ProcessMixer(make([]byte, 128))
	if got := GetMixerRequiredBufferSize(0.01); got <= 0 {
		t.Errorf("GetMixerRequiredBufferSize after concurrent StopSample = %d, want > 0", got)
	}
}

func TestOffscreenInitCloseConcurrentAndLoopClear(t *testing.T) {
	initOffscreenBASS(t)

	if got := testSampleRate(); got != 48000 {
		t.Fatalf("offscreen sampleRate = %d, want 48000", got)
	}

	sample := NewSampleData(nil)

	// Stage A: BASS stays initialized. Loop creators, StopLoops and controls
	// race without Close, so the explicit StopLoops at the end of the phase must
	// clear the map on its own.
	controlCh := sample.PlayLoop()
	if !sampleChannelUsable(controlCh) {
		t.Fatalf("PlayLoop returned unusable channel: %+v", controlCh)
	}

	var (
		stageA        sync.WaitGroup
		stageATrackMu sync.Mutex
		stageATracked = []*SampleChannel{controlCh}
	)
	trackA := func(ch *SampleChannel) {
		if !sampleChannelHasHandle(ch) {
			return
		}
		stageATrackMu.Lock()
		stageATracked = append(stageATracked, ch)
		stageATrackMu.Unlock()
	}

	for creator := range 4 {
		stageA.Add(1)
		go func(creator int) {
			defer stageA.Done()
			for i := range 25 {
				if creator%2 == 0 {
					trackA(sample.PlayLoop())
				} else {
					trackA(sample.PlayRVPosLoop(0.5, float64(i%3-1)))
				}
			}
		}(creator)
	}

	// Controls on an already-returned loop channel race with StopLoops and with
	// StopSample; stop must be idempotent once another goroutine freed it.
	stageA.Add(1)
	go func() {
		defer stageA.Done()
		for i := range 50 {
			SetRate(controlCh, float64(40000+i))
			PauseSample(controlCh)
			PlaySample(controlCh)
			StopSample(controlCh)
			StopSample(controlCh)
		}
	}()

	stageA.Add(1)
	go func() {
		defer stageA.Done()
		for range 100 {
			StopLoops()
		}
	}()

	stageA.Add(1)
	go func() {
		defer stageA.Done()
		buf := make([]byte, 256)
		for range 50 {
			ProcessMixer(buf)
			_ = sample.GetLength()
		}
	}()

	stageA.Wait()

	// No Close here: StopLoops alone must finish the cleanup.
	StopLoops()

	if got := loopingStreamCount(); got != 0 {
		t.Fatalf("len(loopingStreams) after explicit StopLoops = %d, want 0", got)
	}
	if !bassIsInitialized() {
		t.Fatal("StopLoops closed BASS")
	}

	stageATrackMu.Lock()
	for _, ch := range stageATracked {
		if !sampleChannelFreed(ch) {
			t.Errorf("loop channel %p still alive after explicit StopLoops", ch)
		}
	}
	stageATrackMu.Unlock()

	if got := GetMixerRequiredBufferSize(0.01); got <= 0 {
		t.Errorf("GetMixerRequiredBufferSize after StopLoops = %d, want > 0", got)
	}

	// Stage B: Close races with loop creation, controls, StopLoops and mixer
	// processing. Close must either release a tracked channel itself or make
	// later operations safe no-ops.
	stageBCh := sample.PlayLoop()
	if !sampleChannelUsable(stageBCh) {
		t.Fatalf("stage B PlayLoop returned unusable channel: %+v", stageBCh)
	}

	var (
		stageB        sync.WaitGroup
		stageBTrackMu sync.Mutex
		stageBTracked = []*SampleChannel{stageBCh}
	)
	trackB := func(ch *SampleChannel) {
		if !sampleChannelHasHandle(ch) {
			return
		}
		stageBTrackMu.Lock()
		stageBTracked = append(stageBTracked, ch)
		stageBTrackMu.Unlock()
	}

	stageB.Add(1)
	go func() {
		defer stageB.Done()
		for range 50 {
			SetRate(stageBCh, 48000)
			PauseSample(stageBCh)
			PlaySample(stageBCh)
			StopSample(stageBCh)
		}
	}()

	stageB.Add(1)
	go func() {
		defer stageB.Done()
		for range 50 {
			ch := sample.PlayLoop()
			trackB(ch)
			SetRate(ch, 44100)
			PauseSample(ch)
			PlaySample(ch)
		}
	}()

	stageB.Add(1)
	go func() {
		defer stageB.Done()
		for range 50 {
			StopLoops()
		}
	}()

	stageB.Add(1)
	go func() {
		defer stageB.Done()
		buf := make([]byte, 256)
		for range 50 {
			ProcessMixer(buf)
		}
	}()

	stageB.Add(1)
	go func() {
		defer stageB.Done()
		Close()
		Close()
	}()

	stageB.Wait()

	if got := loopingStreamCount(); got != 0 {
		t.Errorf("len(loopingStreams) after concurrent Close = %d, want 0", got)
	}
	if bassIsInitialized() {
		t.Error("BASS still initialized after concurrent Close")
	}

	stageBTrackMu.Lock()
	for _, ch := range stageBTracked {
		if !sampleChannelFreed(ch) {
			t.Errorf("loop channel %p still alive after concurrent Close", ch)
		}
	}
	stageBTrackMu.Unlock()

	// Re-init must start clean, and stale channels from before Close must not
	// become usable again.
	Init(true)
	if got := testSampleRate(); got != 48000 {
		t.Fatalf("offscreen sampleRate after second Init = %d, want 48000", got)
	}
	if got := GetMixerRequiredBufferSize(0.01); got <= 0 {
		t.Errorf("GetMixerRequiredBufferSize after second Init = %d, want > 0", got)
	}

	reinitCh := NewSampleData(nil).PlayLoop()
	if !sampleChannelUsable(reinitCh) {
		t.Fatalf("PlayLoop after re-Init returned unusable channel: %+v", reinitCh)
	}

	stageBTrackMu.Lock()
	for _, ch := range stageBTracked {
		SetRate(ch, 48000)
		PauseSample(ch)
		PlaySample(ch)
		StopSample(ch)
	}
	stageBTrackMu.Unlock()

	StopLoops()
	if got := loopingStreamCount(); got != 0 {
		t.Errorf("len(loopingStreams) after re-Init StopLoops = %d, want 0", got)
	}
	if !sampleChannelFreed(reinitCh) {
		t.Error("re-Init loop channel was not freed by StopLoops")
	}

	Close()
	if bassIsInitialized() {
		t.Error("BASS still initialized after final Close")
	}
	if got := loopingStreamCount(); got != 0 {
		t.Errorf("len(loopingStreams) after final Close = %d, want 0", got)
	}
}

func initOffscreenBASS(t *testing.T) {
	t.Helper()

	t.Cleanup(func() {
		Close()
		bassMu.Lock()
		sampleRate = 44100
		bassMu.Unlock()
	})

	Close()
	Init(true)
}

func bassIsInitialized() bool {
	bassMu.RLock()
	defer bassMu.RUnlock()

	return initialized
}

func testSampleRate() int {
	bassMu.RLock()
	defer bassMu.RUnlock()

	return sampleRate
}

func loopingStreamCount() int {
	loopMu.Lock()
	defer loopMu.Unlock()

	return len(loopingStreams)
}

func sampleChannelHasHandle(ch *SampleChannel) bool {
	if ch == nil {
		return false
	}

	loopMu.Lock()
	defer loopMu.Unlock()

	return ch.channel != 0
}

func sampleChannelFreed(ch *SampleChannel) bool {
	if ch == nil {
		return true
	}

	loopMu.Lock()
	defer loopMu.Unlock()

	return ch.freed
}

// sampleChannelUsable reports whether a channel still refers to the active BASS
// instance. It takes the locks in the documented order: bassMu -> loopMu.
func sampleChannelUsable(ch *SampleChannel) bool {
	if ch == nil {
		return false
	}

	bassMu.RLock()
	defer bassMu.RUnlock()

	loopMu.Lock()
	defer loopMu.Unlock()

	return !ch.freed && ch.channel != 0 && ch.generation == bassEpoch
}
