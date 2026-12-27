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

func TestStopLoopsReleasesActiveLoopsWithoutClose(t *testing.T) {
	initOffscreenBASS(t)
	sample := NewSampleData(nil)

	loops := []*SampleChannel{sample.PlayLoop(), sample.PlayVLoop(0.7), sample.PlayRVPosLoop(0.5, 0.2)}
	var rawHandles []uint32
	for _, ch := range loops {
		if !sampleChannelUsable(ch) {
			t.Fatalf("loop channel not initially active: %+v", ch)
		}
		active, _ := probeRawHandleForTest(rawChannelHandleForTest(ch))
		if active == 0 {
			t.Fatal("BASS_ChannelIsActive = 0 for newly started loop")
		}
		rawHandles = append(rawHandles, rawChannelHandleForTest(ch))
	}

	// Exactly one StopLoops call, no Close and no mop-up cleanup.
	StopLoops()

	if got := loopingStreamCount(); got != 0 {
		t.Fatalf("len(loopingStreams) after single StopLoops = %d, want 0", got)
	}
	if !bassIsInitialized() {
		t.Fatal("StopLoops closed BASS")
	}
	for i, ch := range loops {
		if !sampleChannelFreed(ch) {
			t.Errorf("loop %d not marked freed", i)
		}
		active, errCode := probeRawHandleForTest(rawHandles[i])
		if active != 0 || errCode != bassHandleErrorCodeForTest() {
			t.Errorf("BASS handle %d still live or wrong error after AUTOFREE remove: active=%d err=%d, want active=0 err=BASS_ERROR_HANDLE(%d)", i, active, errCode, bassHandleErrorCodeForTest())
		}
	}
}

func TestStopSampleAutofreeReleasesOnlyTargetChannel(t *testing.T) {
	initOffscreenBASS(t)
	sample := NewSampleData(nil)

	ch1 := sample.PlayLoop()
	ch2 := sample.PlayLoop()
	if !sampleChannelUsable(ch1) || !sampleChannelUsable(ch2) {
		t.Fatal("expected two active loop channels")
	}
	h1, h2 := rawChannelHandleForTest(ch1), rawChannelHandleForTest(ch2)

	StopSample(ch1)

	active1, err1 := probeRawHandleForTest(h1)
	if active1 != 0 || err1 != bassHandleErrorCodeForTest() {
		t.Fatalf("stopped handle not invalid in BASS: active=%d err=%d (want BASS_ERROR_HANDLE=%d)", active1, err1, bassHandleErrorCodeForTest())
	}
	active2, _ := probeRawHandleForTest(h2)
	if active2 == 0 || !sampleChannelUsable(ch2) {
		t.Fatalf("unrelated loop channel was affected by StopSample(other): active=%d usable=%v", active2, sampleChannelUsable(ch2))
	}

	// Repeated controls and StopSample on freed handle must not disturb ch2.
	StopSample(ch1)
	StopSample(ch1)
	SetRate(ch1, 22050)
	PauseSample(ch1)
	PlaySample(ch1)
	if a2, _ := probeRawHandleForTest(h2); a2 == 0 {
		t.Fatal("repeated operations on freed handle disturbed sibling channel")
	}
	StopSample(ch2)
}

func TestStopSampleAfterNaturalEndSkipsExpiredHandle(t *testing.T) {
	initOffscreenBASS(t)
	sample := NewSampleData(nil)

	sibling := sample.PlayLoop()
	if !sampleChannelUsable(sibling) {
		t.Fatalf("PlayLoop returned unusable channel: %+v", sibling)
	}
	siblingHandle := rawChannelHandleForTest(sibling)

	ended := sample.PlayV(0.5)
	if !sampleChannelUsable(ended) {
		t.Fatalf("PlayV returned unusable channel: %+v", ended)
	}
	endedHandle := rawChannelHandleForTest(ended)

	// Offscreen BASS renders only while ProcessMixer is called. Let the
	// non-loop sample play to its natural end; BASS removes and (via AUTOFREE)
	// eventually frees its HSTREAM on its own.
	buf := make([]byte, 4096)
	detached := false
	for range 10000 {
		if rawMixerHandleForTest(endedHandle) == 0 {
			detached = true
			break
		}
		ProcessMixer(buf)
	}
	if !detached {
		t.Fatal("non-loop sample channel did not end naturally")
	}

	origRemove := mixerChannelRemove
	var removed []uint32
	mixerChannelRemove = func(handle uint32) bool {
		removed = append(removed, handle)
		return origRemove(handle)
	}
	t.Cleanup(func() { mixerChannelRemove = origRemove })

	StopSample(ended)

	if !sampleChannelFreed(ended) {
		t.Error("naturally ended channel was not marked freed by StopSample")
	}
	if len(removed) != 0 {
		t.Fatalf("StopSample after natural end called BASS_Mixer_ChannelRemove on %v, want no call", removed)
	}
	if !sampleChannelUsable(sibling) {
		t.Error("naturally ended sample's StopSample disturbed the sibling channel")
	}
	if active, _ := probeRawHandleForTest(siblingHandle); active == 0 {
		t.Fatalf("sibling channel handle %d is no longer active after StopSample(naturalEnd)", siblingHandle)
	}

	// AUTOFREE should finish releasing the expired stream without any
	// BASS_Mixer_ChannelRemove from Go.
	released := false
	for range 10000 {
		active, errCode := probeRawHandleForTest(endedHandle)
		if active == 0 && errCode == bassHandleErrorCodeForTest() {
			released = true
			break
		}
		ProcessMixer(buf)
	}
	if !released {
		t.Error("naturally ended stream was not released by BASS AUTOFREE")
	}

	// The seam must still be used for a channel that is actually in the mixer.
	StopSample(sibling)
	if len(removed) != 1 || removed[0] != siblingHandle {
		t.Fatalf("explicit StopSample called BASS_Mixer_ChannelRemove on %v, want exactly [%d]", removed, siblingHandle)
	}
}

func TestOffscreenConcurrentLoopsAndStopLoops(t *testing.T) {
	initOffscreenBASS(t)
	sample := NewSampleData(nil)

	controlCh := sample.PlayLoop()
	var (
		mu      sync.Mutex
		tracked = []*SampleChannel{controlCh}
	)
	track := func(ch *SampleChannel) {
		mu.Lock()
		tracked = append(tracked, ch)
		mu.Unlock()
	}

	var wg sync.WaitGroup
	for creator := range 4 {
		wg.Add(1)
		go func(creator int) {
			defer wg.Done()
			for i := range 25 {
				if creator%2 == 0 {
					track(sample.PlayLoop())
				} else {
					track(sample.PlayRVPosLoop(0.5, float64(i%3-1)))
				}
			}
		}(creator)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := range 50 {
			SetRate(controlCh, float64(40000+i))
			PauseSample(controlCh)
			PlaySample(controlCh)
			StopSample(controlCh)
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 100 {
			StopLoops()
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		buf := make([]byte, 256)
		for range 50 {
			ProcessMixer(buf)
			_ = sample.GetLength()
		}
	}()
	wg.Wait()

	// Without any extra StopLoops or Close: every tracked channel is either
	// freed-and-untracked or still registered-and-unfreed in loopingStreams.
	mu.Lock()
	defer mu.Unlock()
	loopMu.Lock()
	defer loopMu.Unlock()
	if len(loopingStreams) > len(tracked) {
		t.Fatalf("loopingStreams has %d entries, more than %d tracked channels", len(loopingStreams), len(tracked))
	}
	mapMembers := make(map[*SampleChannel]bool, len(loopingStreams))
	for ch := range loopingStreams {
		if ch.freed {
			t.Errorf("loopingStreams still tracks freed channel %p", ch)
		}
		mapMembers[ch] = true
	}
	seen := make(map[*SampleChannel]bool)
	freedOutside := 0
	for _, ch := range tracked {
		if seen[ch] {
			continue
		}
		seen[ch] = true
		if ch.freed && !mapMembers[ch] {
			freedOutside++
		} else if !ch.freed && mapMembers[ch] {
			continue
		} else {
			t.Errorf("inconsistent channel state: freed=%v inMap=%v", ch.freed, mapMembers[ch])
		}
	}
	if got := len(seen) - freedOutside; got != len(loopingStreams) {
		t.Fatalf("registered non-freed count = %d, want len(loopingStreams)=%d", got, len(loopingStreams))
	}
	if !bassIsInitialized() {
		t.Fatal("BASS was closed during StopLoops stress")
	}
}

func TestConcurrentCloseWithLoopCreation(t *testing.T) {
	initOffscreenBASS(t)
	sample := NewSampleData(nil)

	stageCh := sample.PlayLoop()
	var (
		mu      sync.Mutex
		tracked = []*SampleChannel{stageCh}
	)
	track := func(ch *SampleChannel) {
		if ch == nil {
			return
		}
		mu.Lock()
		tracked = append(tracked, ch)
		mu.Unlock()
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 50 {
			SetRate(stageCh, 48000)
			PauseSample(stageCh)
			PlaySample(stageCh)
			StopSample(stageCh)
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 50 {
			ch := sample.PlayLoop()
			track(ch)
			SetRate(ch, 44100)
			PauseSample(ch)
			PlaySample(ch)
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 50 {
			StopLoops()
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 50 {
			ProcessMixer(make([]byte, 256))
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		Close()
		Close()
	}()
	wg.Wait()

	if bassIsInitialized() {
		t.Fatal("BASS still initialized after concurrent Close")
	}
	mu.Lock()
	notFreed := 0
	for _, ch := range tracked {
		loopMu.Lock()
		freedFlag := ch.freed
		loopMu.Unlock()
		if !freedFlag {
			notFreed++
		}
	}
	mu.Unlock()
	if notFreed > 0 {
		t.Errorf("%d tracked loop channels were not marked freed after Close", notFreed)
	}

	// Re-Init must start clean and stale channels from before Close stay inert.
	Init(true)
	if got := testSampleRate(); got != 48000 {
		t.Fatalf("offscreen sampleRate after re-Init = %d, want 48000", got)
	}
	if sample == nil {
		t.Fatal("sample unexpectedly nil")
	}
	mu.Lock()
	snapshot := append([]*SampleChannel(nil), tracked...)
	mu.Unlock()
	for _, ch := range snapshot {
		SetRate(ch, 48000)
		PauseSample(ch)
		PlaySample(ch)
		StopSample(ch)
	}
	StopLoops()
	Close()
	if bassIsInitialized() {
		t.Fatal("BASS still initialized after final Close")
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
