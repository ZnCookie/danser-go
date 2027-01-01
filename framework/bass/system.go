package bass

/*
// Go's cgo flag safelist rejects -Wl,-rpath,@loader_path and
// -Wl,-rpath,@executable_path (CVE-2025-22867, golang/go#70923), so the
// development build points rpath at the module root and native/darwin-arm64.
// For isolated smoke tests and packaging add -ldflags "-extldflags '-Wl,-rpath,@loader_path
// -Wl,-rpath,@executable_path'" (not checked by the cgo safelist) or use
// install_name_tool -add_rpath @loader_path.
#cgo !darwin CFLAGS: -I/usr/include -I.
#cgo darwin CFLAGS: -I.
#cgo !darwin LDFLAGS: -Wl,-rpath,$ORIGIN -L${SRCDIR} -L${SRCDIR}/../../ -L/usr/lib/danser -L/usr/lib -lbass -lbass_fx -lbassmix
// Search native/darwin-arm64 before the module root so stale .dylib files at the
// repo root cannot shadow the packaged macOS arm64 native libraries.
#cgo darwin LDFLAGS: -L${SRCDIR}/../../native/darwin-arm64 -L${SRCDIR} -L${SRCDIR}/../../ -Wl,-rpath,${SRCDIR}/../../native/darwin-arm64 -Wl,-rpath,${SRCDIR}/../../ -lbass -lbass_fx -lbassmix
#include "bass.h"
#include "bass_fx.h"
#include "bassmix.h"
*/
import "C"

import (
	"fmt"
	"log"
	"runtime"
	"sync"

	"github.com/wieku/danser-go/app/settings"
)

var (
	bassMu      sync.RWMutex
	initialized bool
	masterMixer C.HSTREAM
	// bassEpoch is protected by bassMu and incremented whenever Close releases
	// the BASS instance. Sample channels remember the epoch they were created
	// in so handles from a previous Init/Close cycle are never reused.
	bassEpoch uint64
)

// withMixerRLock invokes fn with the active master mixer while holding bassMu
// read-locked so Close() cannot invoke BASS_Free concurrently. Callers must
// not nest withMixerRLock or withInitRLock inside fn.
func withMixerRLock(fn func(mixer C.HSTREAM)) bool {
	bassMu.RLock()
	defer bassMu.RUnlock()
	if !initialized || masterMixer == 0 {
		return false
	}
	fn(masterMixer)
	return true
}

// withInitRLock invokes fn while BASS is initialized and read-locked so
// Close() cannot invoke BASS_Free concurrently. Callers must not nest
// withMixerRLock or withInitRLock inside fn.
func withInitRLock(fn func()) bool {
	bassMu.RLock()
	defer bassMu.RUnlock()
	if !initialized {
		return false
	}
	fn()
	return true
}

var sampleRate = 44100

// Init initializes BASS. For offscreen runs a failed master mixer is fatal,
// because recording and audio-rendering runs exist to render audio; interactive
// playback keeps running without sound.
func Init(offscreen bool) {
	initBass(offscreen, offscreen)
}

// InitAllowMissingMixer is like Init but treats a failed master mixer as a
// warning. It is used by offscreen modes that do not render audio, such as -ss
// screenshots.
func InitAllowMissingMixer(offscreen bool) {
	initBass(offscreen, false)
}

func initBass(offscreen, requireMixer bool) {
	bassMu.Lock()
	defer bassMu.Unlock()

	// BASS error codes are per-thread; keep initialization on one OS thread so
	// GetError() reports the error from the BASS call that just failed.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if initialized {
		panic("Failed to run BASS, error id: 14, message: BASS_ERROR_ALREADY")
	}

	log.Println("Initializing BASS...")

	playbackBufferLength := 100
	deviceBufferLength := 10
	updatePeriod := 5
	devUpdatePeriod := 10

	if runtime.GOOS != "windows" {
		playbackBufferLength = int(settings.Audio.NonWindows.BassPlaybackBufferLength)
		deviceBufferLength = int(settings.Audio.NonWindows.BassDeviceBufferLength)
		updatePeriod = int(settings.Audio.NonWindows.BassUpdatePeriod)
		devUpdatePeriod = int(settings.Audio.NonWindows.BassDeviceUpdatePeriod)
	}

	// Output data regardless if audio is playing
	C.BASS_SetConfig(C.BASS_CONFIG_DEV_NONSTOP, C.DWORD(1))

	// Worse time resolution but lower latency with DirectSound
	// BASS_CONFIG_VISTA_TRUEPOS
	C.BASS_SetConfig(C.DWORD(30), C.DWORD(0))

	// Smaller stream buffer length, reduces latency
	C.BASS_SetConfig(C.BASS_CONFIG_BUFFER, C.DWORD(playbackBufferLength))

	// Update BASS stream buffer more frequently
	C.BASS_SetConfig(C.BASS_CONFIG_UPDATEPERIOD, C.DWORD(updatePeriod))

	// Smaller device buffer length, reduces latency
	C.BASS_SetConfig(C.BASS_CONFIG_DEV_BUFFER, C.DWORD(deviceBufferLength))

	// Update BASS device buffer more frequently
	C.BASS_SetConfig(C.BASS_CONFIG_DEV_PERIOD, C.DWORD(devUpdatePeriod))

	// BASS_CONFIG_MP3_OLDGAPS
	C.BASS_SetConfig(C.DWORD(68), C.DWORD(1))

	deviceId := -1 //default audio device
	mixerFlags := C.BASS_MIXER_NONSTOP

	targetRate := 44100
	if offscreen {
		targetRate = 48000
		deviceId = 0 //If we're rendering, we don't want BASS to be tied to specific device, especially in headless system
		mixerFlags |= C.BASS_SAMPLE_FLOAT | C.BASS_STREAM_DECODE
	}

	if C.BASS_Init(C.int(deviceId), C.DWORD(targetRate), C.DWORD(0), nil, nil) != 0 {
		sampleRate = targetRate
		log.Println("BASS Initialized!")
		log.Println("BASS Version:       ", parseVersion(int(C.BASS_GetVersion())))
		log.Println("BASS FX Version:    ", parseVersion(int(C.BASS_FX_GetVersion())))
		log.Println("BASS Mix Version:   ", parseVersion(int(C.BASS_Mixer_GetVersion())))

		// We're not interested in BASSEnc in onscreen mode, show audio device instead
		if !offscreen {
			log.Println("BASS Audio Device:  ", getDeviceName())
			log.Println("BASS Audio Latency: ", fmt.Sprintf("%dms", getLatency()))
		}

		var mixer C.HSTREAM
		func() {
			defer func() {
				if r := recover(); r != nil {
					freeBASSResourcesLocked()
					panic(r)
				}
			}()
			mixer = C.HSTREAM(createMasterMixer(sampleRate, offscreen, requireMixer, uint32(mixerFlags)))
		}()

		masterMixer = mixer
		initialized = true
	} else {
		err := GetError()
		panic(fmt.Sprintf("Failed to run BASS, error id: %d, message: %s", err, err.Message()))
	}
}

// mixerStreamCreate creates the master mixer stream. It is a variable so tests
// can inject a creation failure without an audio device.
var mixerStreamCreate = func(rate, channels int, flags uint32) uint32 {
	return uint32(C.BASS_Mixer_StreamCreate(C.DWORD(rate), C.DWORD(channels), C.DWORD(flags)))
}

// createMasterMixer creates and configures the master mixer stream. A zero
// handle turns every later BASS call into a silent no-op, so it is fatal when
// requireMixer is true (recording/audio-rendering runs would otherwise finish
// without audio while reporting a healthy initialization). Otherwise it is
// logged as a warning and playback continues without sound. The warning and
// panic include the BASS error from the failed creation call.
func createMasterMixer(rate int, offscreen, requireMixer bool, flags uint32) uint32 {
	mixer := mixerStreamCreate(rate, 2, flags)
	if mixer == 0 {
		err := GetError()
		if requireMixer {
			panic(fmt.Sprintf("Failed to run BASS, error id: %d, message: %s", err, err.Message()))
		}

		log.Printf("WARNING: failed to create the BASS mixer stream, error id: %d, message: %s", err, err.Message())
		return 0
	}

	C.BASS_ChannelSetAttribute(C.HSTREAM(mixer), C.BASS_ATTRIB_BUFFER, 0)
	C.BASS_ChannelSetDevice(C.HSTREAM(mixer), C.BASS_GetDevice())

	if !offscreen {
		C.BASS_ChannelPlay(C.HSTREAM(mixer), 0)
	}

	return mixer
}

// freeBASSResourcesLocked releases the BASS instance and invalidates the
// sample-channel bookkeeping that references it. The caller must hold bassMu.
// It is shared by Close and the mixer-creation panic path so a failed Init
// still advances the epoch and marks tracked loops freed before BASS_Free.
func freeBASSResourcesLocked() {
	bassEpoch++

	// BASS_Free below releases every stream. Mark tracked loop channels freed
	// so StopLoops/StopSample never pass their stale handles to BASS after a
	// later Init. Lock ordering: always bassMu -> loopMu.
	loopMu.Lock()
	for channel := range loopingStreams {
		channel.freed = true
	}
	clear(loopingStreams)
	loopMu.Unlock()

	C.BASS_Free()
}

// Close frees BASS resources and open file handles if Init succeeded.
// Calling Close when BASS is not initialized or multiple times is a no-op.
func Close() {
	bassMu.Lock()
	defer bassMu.Unlock()
	if !initialized {
		return
	}
	initialized = false
	masterMixer = 0
	// Invalidates every SampleChannel from this BASS instance, including
	// untracked non-loop channels.
	freeBASSResourcesLocked()
}

func parseVersion(version int) string {
	main := version >> 24 & 0xFF
	revision0 := version >> 16 & 0xFF
	revision1 := version >> 8 & 0xFF
	revision2 := version & 0xFF

	return fmt.Sprintf("%d.%d.%d.%d", main, revision0, revision1, revision2)
}

func getDeviceName() string {
	var info C.BASS_DEVICEINFO

	C.BASS_GetDeviceInfo(C.BASS_GetDevice(), &info)

	return C.GoString(info.name)
}

func getLatency() int {
	var info C.BASS_INFO

	C.BASS_GetInfo(&info)

	return int(info.latency)
}
