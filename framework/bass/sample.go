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
}

type Sample struct {
	bassSample C.DWORD
}

var (
	loopMu         sync.Mutex
	loopingStreams = make(map[*SampleChannel]int)
)

func StopLoops() {
	loopMu.Lock()
	channels := make([]*SampleChannel, 0, len(loopingStreams))
	for k := range loopingStreams {
		channels = append(channels, k)
	}
	clear(loopingStreams)
	loopMu.Unlock()

	for _, k := range channels {
		stopSampleChannel(k)
	}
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

func (sample *Sample) playV(volume float64, loop bool) *SampleChannel {
	channel := &SampleChannel{source: sample.bassSample}

	if channel.source == 0 {
		return channel
	}

	withMixerRLock(func(mixer C.HSTREAM) {
		channel.channel = C.BASS_SampleGetChannel(channel.source, C.BASS_SAMCHAN_STREAM|C.BASS_STREAM_DECODE)

		if channel.channel != 0 {
			C.BASS_ChannelSetAttribute(channel.channel, C.BASS_ATTRIB_VOL, C.float(volume))

			if loop {
				C.BASS_ChannelFlags(channel.channel, C.BASS_SAMPLE_LOOP, C.BASS_SAMPLE_LOOP)
			}

			C.BASS_Mixer_StreamAddChannel(mixer, channel.channel, C.BASS_MIXER_CHAN_NORAMPIN|C.BASS_STREAM_AUTOFREE)

			if loop {
				// Lock ordering: always bassMu -> loopMu.
				loopMu.Lock()
				loopingStreams[channel] = 1
				loopMu.Unlock()
			}
		}
	})

	return channel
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
	channel := &SampleChannel{source: sample.bassSample}

	if channel.source == 0 {
		return channel
	}

	withMixerRLock(func(mixer C.HSTREAM) {
		channel.channel = C.BASS_SampleGetChannel(channel.source, C.BASS_SAMCHAN_STREAM|C.BASS_STREAM_DECODE)

		if channel.channel != 0 {
			C.BASS_ChannelSetAttribute(channel.channel, C.BASS_ATTRIB_VOL, C.float(settings.Audio.GeneralVolume*settings.Audio.SampleVolume*volume))
			C.BASS_ChannelSetAttribute(channel.channel, C.BASS_ATTRIB_PAN, C.float(balance))

			if loop {
				C.BASS_ChannelFlags(channel.channel, C.BASS_SAMPLE_LOOP, C.BASS_SAMPLE_LOOP)
			}

			C.BASS_Mixer_StreamAddChannel(mixer, channel.channel, C.BASS_MIXER_CHAN_NORAMPIN|C.BASS_STREAM_AUTOFREE)

			if loop {
				// Lock ordering: always bassMu -> loopMu.
				loopMu.Lock()
				loopingStreams[channel] = 1
				loopMu.Unlock()
			}
		}
	})

	return channel
}

func SetRate(channel *SampleChannel, rate float64) {
	if channel == nil || channel.channel == 0 {
		return
	}

	withInitRLock(func() {
		C.BASS_ChannelSetAttribute(channel.channel, C.BASS_ATTRIB_FREQ, C.float(rate))
	})
}

func StopSample(channel *SampleChannel) {
	loopMu.Lock()
	delete(loopingStreams, channel)
	loopMu.Unlock()

	stopSampleChannel(channel)
}

func stopSampleChannel(channel *SampleChannel) {
	if channel == nil || channel.channel == 0 {
		return
	}

	withInitRLock(func() {
		C.BASS_Mixer_ChannelRemove(channel.channel)

		C.BASS_ChannelFree(channel.channel)
	})
}

func PauseSample(channel *SampleChannel) {
	if channel == nil || channel.channel == 0 {
		return
	}

	withInitRLock(func() {
		C.BASS_Mixer_ChannelFlags(channel.channel, C.BASS_MIXER_CHAN_PAUSE, C.BASS_MIXER_CHAN_PAUSE)
	})
}

func PlaySample(channel *SampleChannel) {
	if channel == nil || channel.channel == 0 {
		return
	}

	withInitRLock(func() {
		C.BASS_Mixer_ChannelFlags(channel.channel, 0, C.BASS_MIXER_CHAN_PAUSE)
	})
}
