package bass

/*
#include "bass.h"
#include "bassmix.h"
*/
import "C"

import (
	"io/ioutil"
	"os"
	"sync"
	"unsafe"

	"github.com/wieku/danser-go/app/settings"
)

var emptyData = make([]byte, 1024)

type SampleChannel struct {
	source  C.HSAMPLE
	channel C.HSTREAM
	// freed is protected by loopMu. It is set exactly once, when this code
	// releases the channel's HSTREAM (StopSample, StopLoops or Close); once
	// set, the handle is never passed to BASS again.
	freed bool
	// generation records the BASS instance the channel was created in. It is
	// immutable after creation and compared with bassEpoch while holding
	// bassMu.RLock, so a channel created before Close can never touch a handle
	// that BASS_Free already released, even after Init runs again.
	generation uint64
}

type Sample struct {
	bassSample C.DWORD
	// generation records the BASS instance epoch this HSAMPLE belongs to and is
	// only read under bassMu (inside withInitRLock/withMixerRLock).
	generation uint64
}

var (
	loopMu         sync.Mutex
	loopingStreams = make(map[*SampleChannel]int)
	// mixerChannelRemove is a test seam around BASS_Mixer_ChannelRemove. It
	// takes the raw handle so tests can verify that expired handles are never
	// passed to BASS.
	mixerChannelRemove = func(handle uint32) bool {
		return C.BASS_Mixer_ChannelRemove(C.HSTREAM(handle)) != 0
	}
)

// Lock ordering: bassMu -> loopMu. Channel operations hold bassMu.RLock
// (directly or through withInitRLock/withMixerRLock) before taking loopMu,
// while Close holds bassMu.Lock before touching the loop bookkeeping. The
// reverse order is never taken.
//
// Contract:
//   - SetRate, PauseSample, PlaySample, StopSample and StopLoops are safe to
//     call concurrently with each other, with PlayLoop/PlayVLoop/
//     PlayRVPosLoop and with Close.
//   - Each HSTREAM is released at most once. Once a SampleChannel is marked
//     freed, its handle is never passed to BASS again.
//   - A loop channel is added to the mixer and registered in loopingStreams
//     in one critical section, so StopLoops either frees it or the channel is
//     created after StopLoops' cleanup.

// StopLoops releases every loop channel created with PlayLoop, PlayVLoop or
// PlayRVPosLoop. It is safe to call concurrently with those creators,
// SetRate, PauseSample, PlaySample, StopSample, Close and itself.
func StopLoops() {
	// bassMu.RLock is taken directly instead of using withInitRLock, which
	// skips its callback when BASS is not initialized: we still need to clear
	// stale bookkeeping in that case. BASS_Free cannot run concurrently, and
	// BASS is only touched when initialized was true under the same lock.
	bassMu.RLock()
	defer bassMu.RUnlock()

	loopMu.Lock()
	defer loopMu.Unlock()

	stopAllLoopsLocked(initialized)
}

// stopAllLoopsLocked releases every tracked looping stream. The caller must
// hold bassMu (read or write) and loopMu.
func stopAllLoopsLocked(bassReady bool) {
	for channel := range loopingStreams {
		stopSampleLocked(channel, bassReady)
	}
	clear(loopingStreams)
}

// stopSampleLocked releases channel at most once. The caller must hold bassMu
// (read or write) and loopMu; bassReady reports whether BASS is initialized
// under that lock. Bookkeeping is updated even when BASS is not initialized or
// the channel belongs to an older BASS instance, so its handle is never passed
// to BASS again.
func stopSampleLocked(channel *SampleChannel, bassReady bool) {
	if channel == nil {
		return
	}

	delete(loopingStreams, channel)

	if channel.freed {
		return
	}

	if channel.channel != 0 && bassReady && channel.generation == bassEpoch {
		// Channels are added to the mixer with BASS_MIXER_CHAN_AUTOFREE
		// (BASS_STREAM_AUTOFREE), so BASS automatically frees the source HSTREAM
		// when playback ends. Before removing, probe whether the handle is still
		// attached to the master mixer: BASS_Mixer_ChannelGetMixer returns 0 for
		// a handle that expired or was already detached (which BASS_ChannelIsActive
		// can still report as BASS_ACTIVE_STOPPED for a short while). Removing an
		// expired handle is unnecessary and could target a reused handle, so only
		// mark it freed in that case.
		if mixer := C.BASS_Mixer_ChannelGetMixer(channel.channel); mixer != 0 && mixer == masterMixer {
			mixerChannelRemove(uint32(channel.channel))
		}
	}

	channel.freed = true
}

func NewSample(path string) *Sample {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil
	}

	defer f.Close()

	data, err := ioutil.ReadAll(f)
	if err != nil {
		return nil
	}

	return NewSampleData(data)
}

func NewSampleData(data []byte) *Sample {
	sample := new(Sample)

	withInitRLock(func() {
		sample.generation = bassEpoch
		if len(data) < 1024 { // If we have useless data, create ~10ms empty sample, simpler solution than creating a flag and checking it later
			sample.bassSample = C.BASS_SampleCreate(1024, 44100, 2, 32, C.BASS_SAMPLE_OVER_POS)

			C.BASS_SampleSetData(sample.bassSample, unsafe.Pointer(&emptyData[0]))
		} else {
			sample.bassSample = C.BASS_SampleLoad(1, unsafe.Pointer(&data[0]), 0, C.DWORD(len(data)), 32, C.BASS_SAMPLE_OVER_POS)
		}
	})

	return sample
}

func (sample *Sample) GetLength() float64 {
	var length float64
	withInitRLock(func() {
		if sample == nil || sample.bassSample == 0 || sample.generation != bassEpoch {
			return
		}
		length = float64(C.BASS_ChannelBytes2Seconds(sample.bassSample, C.BASS_ChannelGetLength(sample.bassSample, C.BASS_POS_BYTE)))
	})
	return length
}

func (sample *Sample) Play() *SampleChannel {
	return sample.PlayRV(1)
}

func (sample *Sample) PlayLoop() *SampleChannel {
	return sample.PlayRVLoop(1)
}

func (sample *Sample) PlayV(volume float64) *SampleChannel {
	return sample.playV(volume, false)
}

func (sample *Sample) PlayVLoop(volume float64) *SampleChannel {
	return sample.playV(volume, true)
}

// playSampleChannel creates a sample stream, applies its attributes and plugs
// it into the master mixer. For loop channels the creation, mixer add and
// loopingStreams registration all happen while loopMu is held, so StopLoops
// cannot miss a channel that is already in the mixer and PlayLoop cannot slip
// in between StopLoops' cleanup and its return. Lock order: bassMu (held by
// withMixerRLock) -> loopMu.
func (sample *Sample) playSampleChannel(volume, balance float64, setPan, loop bool) *SampleChannel {
	channel := &SampleChannel{source: sample.bassSample, freed: true}

	if channel.source == 0 {
		return channel
	}

	withMixerRLock(func(mixer C.HSTREAM) {
		if sample.generation != bassEpoch {
			// HSAMPLE belongs to a previous BASS instance already freed by Close.
			return
		}
		// Hold loopMu for every channel creation so channel.channel,
		// generation and freed are always written under loopMu as well.
		loopMu.Lock()
		defer loopMu.Unlock()

		channel.generation = bassEpoch
		channel.channel = C.BASS_SampleGetChannel(channel.source, C.BASS_SAMCHAN_STREAM|C.BASS_STREAM_DECODE)

		if channel.channel == 0 {
			channel.freed = true
			return
		}

		C.BASS_ChannelSetAttribute(channel.channel, C.BASS_ATTRIB_VOL, C.float(volume))
		if setPan {
			C.BASS_ChannelSetAttribute(channel.channel, C.BASS_ATTRIB_PAN, C.float(balance))
		}

		if loop {
			C.BASS_ChannelFlags(channel.channel, C.BASS_SAMPLE_LOOP, C.BASS_SAMPLE_LOOP)
		}

		if C.BASS_Mixer_StreamAddChannel(mixer, channel.channel, C.BASS_MIXER_CHAN_NORAMPIN|C.BASS_STREAM_AUTOFREE) == 0 {
			// Nothing references the stream, so release it instead of returning
			// an untracked handle. For loop channels this runs under loopMu.
			C.BASS_ChannelFree(channel.channel)
			channel.channel = 0
			channel.freed = true
			return
		}

		channel.freed = false
		if loop {
			loopingStreams[channel] = 1
		}
	})

	return channel
}

func (sample *Sample) playV(volume float64, loop bool) *SampleChannel {
	return sample.playSampleChannel(volume, 0, false, loop)
}

func (sample *Sample) PlayRV(volume float64) *SampleChannel {
	return sample.PlayV(settings.Audio.GeneralVolume * settings.Audio.SampleVolume * volume)
}

func (sample *Sample) PlayRVLoop(volume float64) *SampleChannel {
	return sample.PlayVLoop(settings.Audio.GeneralVolume * settings.Audio.SampleVolume * volume)
}

func (sample *Sample) PlayRVPos(volume float64, balance float64) *SampleChannel {
	return sample.playRVPos(volume, balance, false)
}

func (sample *Sample) PlayRVPosLoop(volume float64, balance float64) *SampleChannel {
	return sample.playRVPos(volume, balance, true)
}

func (sample *Sample) playRVPos(volume float64, balance float64, loop bool) *SampleChannel {
	return sample.playSampleChannel(settings.Audio.GeneralVolume*settings.Audio.SampleVolume*volume, balance, true, loop)
}

func SetRate(channel *SampleChannel, rate float64) {
	if channel == nil {
		return
	}

	withInitRLock(func() {
		// Lock ordering: bassMu (held by withInitRLock) -> loopMu. The state
		// check and the BASS call share one loopMu critical section so
		// StopLoops/StopSample cannot free the handle in between.
		loopMu.Lock()
		defer loopMu.Unlock()

		if channel.freed || channel.channel == 0 || channel.generation != bassEpoch {
			return
		}

		C.BASS_ChannelSetAttribute(channel.channel, C.BASS_ATTRIB_FREQ, C.float(rate))
	})
}

func StopSample(channel *SampleChannel) {
	if channel == nil {
		return
	}

	// bassMu.RLock keeps Close from calling BASS_Free while the handle is
	// released; loopMu makes the freed/generation check and the release atomic
	// with respect to StopLoops, PlayLoop and the other controls. Taking the
	// lock directly (rather than withInitRLock) lets us mark the channel freed
	// even when BASS is already closed.
	bassMu.RLock()
	defer bassMu.RUnlock()

	loopMu.Lock()
	defer loopMu.Unlock()

	stopSampleLocked(channel, initialized)
}

func PauseSample(channel *SampleChannel) {
	if channel == nil {
		return
	}

	withInitRLock(func() {
		loopMu.Lock()
		defer loopMu.Unlock()

		if channel.freed || channel.channel == 0 || channel.generation != bassEpoch {
			return
		}

		C.BASS_Mixer_ChannelFlags(channel.channel, C.BASS_MIXER_CHAN_PAUSE, C.BASS_MIXER_CHAN_PAUSE)
	})
}

func PlaySample(channel *SampleChannel) {
	if channel == nil {
		return
	}

	withInitRLock(func() {
		loopMu.Lock()
		defer loopMu.Unlock()

		if channel.freed || channel.channel == 0 || channel.generation != bassEpoch {
			return
		}

		C.BASS_Mixer_ChannelFlags(channel.channel, 0, C.BASS_MIXER_CHAN_PAUSE)
	})
}

// rawChannelHandleForTest returns sc.channel as uint32 for handle-level probes.
func rawChannelHandleForTest(sc *SampleChannel) uint32 {
	if sc == nil {
		return 0
	}
	loopMu.Lock()
	defer loopMu.Unlock()
	return uint32(sc.channel)
}

// probeRawHandleForTest queries BASS directly for a raw HSTREAM handle value
// (captured before stop) so tests verify actual BASS handle release rather than
// only Go-side bookkeeping flags. Must be called without concurrent BASS calls.
func probeRawHandleForTest(h uint32) (active int, errCode int) {
	if h == 0 {
		return 0, -1
	}
	bassMu.RLock()
	defer bassMu.RUnlock()
	active = int(C.BASS_ChannelIsActive(C.HSTREAM(h)))
	errCode = int(C.BASS_ErrorGetCode())
	return active, errCode
}

// rawMixerHandleForTest returns the master mixer that a raw HSTREAM handle is
// currently attached to, or 0 when BASS reports it detached/invalid. It must be
// called without concurrent BASS calls.
func rawMixerHandleForTest(h uint32) uint32 {
	if h == 0 {
		return 0
	}
	bassMu.RLock()
	defer bassMu.RUnlock()
	return uint32(C.BASS_Mixer_ChannelGetMixer(C.HSTREAM(h)))
}

func bassHandleErrorCodeForTest() int {
	return int(C.BASS_ERROR_HANDLE)
}
