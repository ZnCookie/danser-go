//go:build darwin

package gcontext

import (
	"log"
	"os"
	"runtime"
)

// configureGraphicsRuntime prepares the Zink/KosmicKrisp environment before
// SDL3 and the Mesa libraries are loaded. Explicit user environment values are
// never overwritten.
func configureGraphicsRuntime(libDir string, offscreen bool) {
	for _, setting := range planGraphicsRuntimeEnv(libDir, runtime.GOOS, offscreen, os.LookupEnv, os.Stat) {
		if err := os.Setenv(setting.name, setting.value); err != nil {
			log.Printf("Failed to set %s=%s: %v", setting.name, setting.value, err)
		}
	}
}
