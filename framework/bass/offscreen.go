package bass

/*
#include <stdint.h>
#include "bass.h"
#include "bassmix.h"
*/
import "C"
import (
	"unsafe"
)

func GetMixerRequiredBufferSize(seconds float64) int {
	var size int
	withMixerRLock(func(mixer C.HSTREAM) {
		size = int(C.BASS_ChannelSeconds2Bytes(mixer, C.double(seconds)))
	})
	return size
}

func ProcessMixer(buffer []byte) {
	if len(buffer) == 0 {
		return
	}
	withMixerRLock(func(mixer C.HSTREAM) {
		C.BASS_ChannelGetData(mixer, unsafe.Pointer(&buffer[0]), C.DWORD(len(buffer)))
	})
}
