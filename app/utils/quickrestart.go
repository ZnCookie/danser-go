package utils

import (
	"github.com/wieku/danser-go/framework/goroutines"
	"github.com/wieku/danser-go/framework/platform/gcontext"

	"os"
	"os/exec"
	"runtime"
	"strings"
)

// These mirror app/lazer.EnvSessionCacheDir and EnvSessionCacheToken without
// importing app/lazer (which transitively imports app/utils).
const (
	lazerSessionCacheDirEnv   = "DANSER_LAZER_CACHE_DIR"
	lazerSessionCacheTokenEnv = "DANSER_LAZER_CACHE_TOKEN"
)

func QuickRestart() {
	danserPath := os.Args[0]

	arguments := make([]string, 0)

	noDbCheck := false
	quickStart := false

	for _, arg := range os.Args[1:] {
		if arg == "-nodbcheck" {
			noDbCheck = true
		}

		if arg == "-quickstart" {
			quickStart = true
		}

		arguments = append(arguments, arg)
	}

	if !noDbCheck {
		arguments = append(arguments, "-nodbcheck")
	}

	if !quickStart {
		arguments = append(arguments, "-quickstart")
	}

	cmd := exec.Command(danserPath, arguments...)
	// Inheriting the launcher-owned Lazer session cache dir/token would cause
	// this exiting process and the launcher's Wait cleanup to delete the
	// replacement instance's materialized files. Let it create its own session.
	cmd.Env = quickRestartEnv(os.Environ())
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	if isPipeFile(os.Stdout) {
		// When launched by the launcher, os.Stdout is the launcher's pipe write
		// end. Passing it to the replacement instance would keep the launcher's
		// exec pipe open after this instance exits, and once the launcher's
		// WaitDelay expires that pipe closes and kills/truncates the replacement's
		// logging. The replacement still logs to danser.log via StartLogging.
		cmd.Stdout = nil
	} else {
		cmd.Stdout = os.Stdout
	}
	cmd.Start()

	goroutines.CallNonBlockMain(func() {
		gcontext.SetShouldClose(true)
	})
}

func quickRestartEnv(environ []string) []string {
	return stripEnvVars(environ, runtime.GOOS == "windows", lazerSessionCacheDirEnv, lazerSessionCacheTokenEnv)
}

// stripEnvVars returns a non-nil copy of environ omitting entries whose key
// (before the first '=') matches any of keys. Entries without '=' are kept.
func stripEnvVars(environ []string, caseInsensitive bool, keys ...string) []string {
	out := make([]string, 0, len(environ))
	for _, entry := range environ {
		key, _, hasEq := strings.Cut(entry, "=")
		if hasEq && matchesEnvKey(key, caseInsensitive, keys) {
			continue
		}
		out = append(out, entry)
	}
	return out
}

func matchesEnvKey(key string, caseInsensitive bool, keys []string) bool {
	for _, target := range keys {
		if caseInsensitive {
			if strings.EqualFold(key, target) {
				return true
			}
		} else if key == target {
			return true
		}
	}
	return false
}

// isPipeFile reports whether f is backed by a pipe/FIFO rather than a terminal
// character device or a regular file.
func isPipeFile(f *os.File) bool {
	if f == nil {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeNamedPipe != 0
}
