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

func Init(offscreen bool) {
	bassMu.Lock()
	defer bassMu.Unlock()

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

		mixer := C.BASS_Mixer_StreamCreate(C.DWORD(sampleRate), 2, C.DWORD(mixerFlags))
		C.BASS_ChannelSetAttribute(mixer, C.BASS_ATTRIB_BUFFER, 0)
		C.BASS_ChannelSetDevice(mixer, C.BASS_GetDevice())

		if !offscreen {
			C.BASS_ChannelPlay(mixer, 0)
		}

		masterMixer = mixer
		initialized = true
	} else {
		err := GetError()
		panic(fmt.Sprintf("Failed to run BASS, error id: %d, message: %s", err, err.Message()))
	}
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
