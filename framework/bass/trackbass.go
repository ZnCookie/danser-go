package bass

/*
#include "bass.h"
#include "bass_fx.h"
#include "bassmix.h"
*/
import "C"

import (
	"math"
	"runtime"
	"unicode/utf16"
	"unsafe"

	"github.com/wieku/danser-go/app/settings"
)

type TrackBass struct {
	channel           C.HSTREAM
	fft               []float32
	boost             float64
	peak              float64
	leftChannel       float64
	rightChannel      float64
	lowMax            float64
	speed             float64
	pitch             float64
	playing           bool
	addedToMixer      bool
	baseFrequency     float64
	relativeFrequency float64
	// relativeVolume caches the last volume applied by SetVolumeRelative.
	// All BASS_ATTRIB_VOL changes for channel must go through SetVolume or
	// SetVolumeRelative, otherwise this cache goes stale.
	volumeRelativeSet bool
	relativeVolume    float64
	fftCleared        bool
}

func NewTrack(path string) *TrackBass {
	player := &TrackBass{
		fft:               make([]float32, 512),
		speed:             1,
		pitch:             1,
		relativeFrequency: 1,
	}

	flags := C.BASS_STREAM_DECODE | C.BASS_STREAM_PRESCAN //| C.BASS_ASYNCFILE

	if !withInitRLock(func() {
		if runtime.GOOS == "windows" {
			wFile := utf16.Encode([]rune(path))
			wFile = append(wFile, 0) // NULL terminated string

			player.channel = C.BASS_StreamCreateFile(0, unsafe.Pointer(&wFile[0]), 0, 0, C.DWORD(flags|C.BASS_UNICODE))
		} else {
			// For the time being, only Linux will use ASYNC flag as it recently got bugged on Windows
			flags |= C.BASS_ASYNCFILE

			player.channel = C.BASS_StreamCreateFile(0, unsafe.Pointer(C.CString(path)), 0, 0, C.DWORD(flags))
		}

		if player.channel == 0 {
			return
		}

		player.channel = C.BASS_FX_TempoCreate(player.channel, C.BASS_FX_FREESOURCE|C.BASS_STREAM_DECODE)

		setupFXChannel(player.channel)

		var freq C.float

		C.BASS_ChannelGetAttribute(player.channel, C.BASS_ATTRIB_FREQ, &freq)

		player.baseFrequency = float64(freq)

		if player.baseFrequency <= 0 {
			player.baseFrequency = float64(sampleRate)
		}
	}) || player.channel == 0 {
		return nil
	}

	return player
}

func setupFXChannel(channel C.HSTREAM) {
	C.BASS_ChannelSetAttribute(channel, C.BASS_ATTRIB_TEMPO_OPTION_OLDPOS, 1)
	C.BASS_ChannelSetAttribute(channel, C.BASS_ATTRIB_TEMPO_OPTION_USE_QUICKALGO, 1)
	C.BASS_ChannelSetAttribute(channel, C.BASS_ATTRIB_TEMPO_OPTION_OVERLAP_MS, C.float(4.0))
	C.BASS_ChannelSetAttribute(channel, C.BASS_ATTRIB_TEMPO_OPTION_SEQUENCE_MS, C.float(30.0))
}

func (track *TrackBass) AddSilence(seconds float64) {
	withInitRLock(func() {
		C.BASS_ChannelSetAttribute(track.channel, C.BASS_ATTRIB_TAIL, C.float(seconds))
	})
}

func (track *TrackBass) Play() {
	withMixerRLock(func(mixer C.HSTREAM) {
		vol := settings.Audio.GeneralVolume * settings.Audio.MusicVolume
		C.BASS_ChannelSetAttribute(track.channel, C.BASS_ATTRIB_VOL, C.float(vol))
		track.volumeRelativeSet = false

		C.BASS_Mixer_StreamAddChannel(mixer, track.channel, C.BASS_MIXER_CHAN_NORAMPIN|C.BASS_MIXER_CHAN_BUFFER)

		track.playing = true
		track.addedToMixer = true
	})
}

func (track *TrackBass) PlayV(volume float64) {
	withMixerRLock(func(mixer C.HSTREAM) {
		C.BASS_ChannelSetAttribute(track.channel, C.BASS_ATTRIB_VOL, C.float(volume))
		track.volumeRelativeSet = false

		track.playing = true

		C.BASS_Mixer_StreamAddChannel(mixer, track.channel, C.BASS_MIXER_CHAN_NORAMPIN|C.BASS_MIXER_CHAN_BUFFER)
		track.addedToMixer = true
	})
}

func (track *TrackBass) Pause() {
	track.playing = false

	withInitRLock(func() {
		C.BASS_Mixer_ChannelFlags(track.channel, C.BASS_MIXER_CHAN_PAUSE, C.BASS_MIXER_CHAN_PAUSE)
	})
}

func (track *TrackBass) Resume() {
	track.playing = true

	withInitRLock(func() {
		C.BASS_Mixer_ChannelFlags(track.channel, 0, C.BASS_MIXER_CHAN_PAUSE)
	})
}

func (track *TrackBass) Stop() {
	track.playing = false
	track.addedToMixer = false

	withInitRLock(func() {
		C.BASS_ChannelStop(track.channel)
	})
}

func (track *TrackBass) SetVolume(vol float64) {
	withInitRLock(func() {
		C.BASS_ChannelSetAttribute(track.channel, C.BASS_ATTRIB_VOL, C.float(vol))
	})

	track.volumeRelativeSet = false
}

// SetVolumeRelative skips the BASS call if the combined volume is unchanged.
// Do not set BASS_ATTRIB_VOL on channel directly, or the cached value will be stale.
func (track *TrackBass) SetVolumeRelative(vol float64) {
	combined := settings.Audio.GeneralVolume * settings.Audio.MusicVolume * vol

	if track.volumeRelativeSet && track.relativeVolume == combined {
		return
	}

	withInitRLock(func() {
		if C.BASS_ChannelSetAttribute(track.channel, C.BASS_ATTRIB_VOL, C.float(combined)) != 0 {
			track.relativeVolume = combined
			track.volumeRelativeSet = true
		}
	})
}

func (track *TrackBass) GetLength() float64 {
	var length float64
	withInitRLock(func() {
		length = float64(C.BASS_ChannelBytes2Seconds(track.channel, C.BASS_ChannelGetLength(track.channel, C.BASS_POS_BYTE)))
	})
	return length
}

func (track *TrackBass) SetPosition(pos float64) {
	withInitRLock(func() {
		if track.addedToMixer {
			C.BASS_Mixer_ChannelSetPosition(track.channel, C.BASS_ChannelSeconds2Bytes(track.channel, C.double(pos)), C.BASS_POS_BYTE)
		} else {
			C.BASS_ChannelSetPosition(track.channel, C.BASS_ChannelSeconds2Bytes(track.channel, C.double(pos)), C.BASS_POS_BYTE)
		}
	})
}

func (track *TrackBass) GetPosition() float64 {
	var bassPos float64

	if track.addedToMixer {
		withInitRLock(func() {
			bassPos = float64(C.BASS_ChannelBytes2Seconds(track.channel, C.BASS_Mixer_ChannelGetPosition(track.channel, C.BASS_POS_BYTE)))
		})
	}

	return bassPos
}

func (track *TrackBass) SetTempo(tempo float64) {
	if track.speed == tempo {
		return
	}

	track.speed = tempo

	withInitRLock(func() {
		C.BASS_ChannelSetAttribute(track.channel, C.BASS_ATTRIB_TEMPO, C.float((tempo-1.0)*100))
	})
}

func (track *TrackBass) GetTempo() float64 {
	return track.speed
}

func (track *TrackBass) SetPitch(pitch float64) {
	if track.pitch == pitch {
		return
	}

	track.pitch = pitch

	withInitRLock(func() {
		C.BASS_ChannelSetAttribute(track.channel, C.BASS_ATTRIB_TEMPO_PITCH, C.float((pitch-1.0)*14.4))
	})
}

func (track *TrackBass) GetPitch() float64 {
	return track.pitch
}

func (track *TrackBass) SetRelativeFrequency(rFreq float64) {
	if track.relativeFrequency == rFreq {
		return
	}

	track.relativeFrequency = rFreq

	withInitRLock(func() {
		C.BASS_ChannelSetAttribute(track.channel, C.BASS_ATTRIB_FREQ, C.float(rFreq*track.baseFrequency))
	})
}

func (track *TrackBass) GetRelativeFrequency() float64 {
	return track.relativeFrequency
}

func (track *TrackBass) GetSpeed() float64 {
	return track.speed * track.relativeFrequency
}

func (track *TrackBass) GetState() int {
	if !track.addedToMixer {
		return MusicStopped
	}

	state := MusicStopped
	withInitRLock(func() {
		state = int(C.BASS_ChannelIsActive(track.channel))

		if state == MusicPlaying && track.addedToMixer && C.BASS_Mixer_ChannelFlags(track.channel, 0, 0)&C.BASS_MIXER_CHAN_PAUSE > 0 {
			state = MusicPaused
		}
	})

	return state
}

func (track *TrackBass) Update() {
	if !track.playing {
		// Zero the analysis data once, then skip until playback resumes
		if !track.fftCleared {
			clear(track.fft)

			track.lowMax = 0
			track.boost = 0
			track.peak = 0
			track.leftChannel = 0
			track.rightChannel = 0

			track.fftCleared = true
		}

		return
	}

	track.fftCleared = false

	ok := withInitRLock(func() {
		if track.addedToMixer {
			C.BASS_Mixer_ChannelGetData(track.channel, unsafe.Pointer(&track.fft[0]), C.BASS_DATA_FFT1024)
		} else {
			C.BASS_ChannelGetData(track.channel, unsafe.Pointer(&track.fft[0]), C.BASS_DATA_FFT1024)
		}
	})
	if !ok {
		return
	}

	toPeak := 0.0
	beatAv := 0.0

	for i, g := range track.fft {
		h := math.Abs(float64(g))

		toPeak = max(toPeak, h)

		if i > 0 && i < 5 {
			beatAv = max(beatAv, float64(g))
		}
	}

	boost := 0.0

	for i := 0; i < 10; i++ {
		boost += float64(track.fft[i]*track.fft[i]) * float64(10-i) / float64(10)
	}

	track.lowMax = beatAv
	track.boost = boost
	track.peak = toPeak

	var level int
	if !withInitRLock(func() {
		if track.addedToMixer {
			level = int(C.BASS_Mixer_ChannelGetLevel(track.channel))
		} else {
			level = int(C.BASS_ChannelGetLevel(track.channel))
		}
	}) {
		return
	}

	left := level & 65535
	right := level >> 16

	track.leftChannel = float64(left) / 32768
	track.rightChannel = float64(right) / 32768
}

func (track *TrackBass) GetFFT() []float32 {
	return track.fft
}

func (track *TrackBass) GetPeak() float64 {
	return track.peak
}

func (track *TrackBass) GetLevelCombined() float64 {
	return (track.leftChannel + track.rightChannel) / 2
}

func (track *TrackBass) GetLeftLevel() float64 {
	return track.leftChannel
}

func (track *TrackBass) GetRightLevel() float64 {
	return track.rightChannel
}

func (track *TrackBass) GetBoost() float64 {
	return track.boost
}

func (track *TrackBass) GetBeat() float64 {
	return track.lowMax
}
