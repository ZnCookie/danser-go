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
	mixer := getMasterMixer()
	if mixer == 0 {
		return 0
	}

	return int(C.BASS_ChannelSeconds2Bytes(mixer, C.double(seconds)))
}

func ProcessMixer(buffer []byte) {
	mixer := getMasterMixer()
	if mixer == 0 || len(buffer) == 0 {
		return
	}

	C.BASS_ChannelGetData(mixer, unsafe.Pointer(&buffer[0]), C.DWORD(len(buffer)))
}
