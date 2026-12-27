//go:build !linux && !windows

package lazer

// processStartToken is unavailable on this platform; callers fall back to the
// existing PID-only liveness checks.
func processStartToken(pid int) (token string, ok bool) {
	return "", false
}
