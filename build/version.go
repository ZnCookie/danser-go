package build

import (
	"runtime/debug"
)

var ProgramName = "danser-go"

var CommitHash = "Unknown"

var VERSION = "dev"

var Stream = "Dev"

var DanserExec = "danser-cli"

// Version bounds enforced by the updater in app/utils/update.go. The release
// scripts share the same limits through scripts/release-version.sh, and
// scripts/releasebounds cross-checks these constants against the release
// scripts and workflow.
const (
	MaxVersionPart = 4095  // 12 bits (0xFFF)
	MaxSnapshot    = 32766 // snapshot + 1 fits in 1..32767 (15 bits); release is 32768 (1 << 15)
)

func init() {
	if bI, ok := debug.ReadBuildInfo(); ok {
		for _, k := range bI.Settings {
			if k.Key == "vcs.revision" {
				CommitHash = k.Value

				break
			}
		}
	}

	if VERSION == "dev" {
		VERSION += "-" + CommitHash[:min(7, len(CommitHash))]
	}
}
