package app

import (
	"fmt"
	"os"
	"strings"
)

// formatPanicLogLine formats the crash marker emitted to the launcher. The
// per-child token prevents untrusted newline-injected stdout from spoofing a
// panic dialog; the launcher strips it before displaying the message.
func formatPanicLogLine(err any) string {
	if token := strings.TrimSpace(os.Getenv("DANSER_OPEN_SETTINGS_TOKEN")); token != "" {
		return fmt.Sprintf("panic: token=%s %v", token, err)
	}

	return fmt.Sprintf("panic: %v", err)
}
