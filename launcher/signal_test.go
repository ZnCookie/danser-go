package launcher

import (
	"os"
	"testing"
)

func TestLauncherSignalKillsChildBeforeTerminating(t *testing.T) {
	var events []string
	var got os.Signal

	handleLauncherSignal(os.Interrupt,
		func() {
			events = append(events, "kill")
		},
		func(sig os.Signal) {
			got = sig
			events = append(events, "terminate")
		},
	)

	if got != os.Interrupt {
		t.Fatalf("terminate signal = %v, want %v", got, os.Interrupt)
	}
	if len(events) != 2 || events[0] != "kill" || events[1] != "terminate" {
		t.Fatalf("signal callbacks = %v, want [kill terminate]", events)
	}
}
