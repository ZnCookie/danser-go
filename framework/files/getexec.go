package files

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"

	"github.com/wieku/danser-go/framework/env"
)

func GetCommandExec(pkg, cmd string) (string, error) {
	for _, path := range localCommandCandidatesForArch(env.LibDir(), runtime.GOOS, runtime.GOARCH, pkg, cmd) {
		if ex, err := getLocalExec(path); err == nil {
			return ex, nil
		}
	}

	return exec.LookPath(cmd)
}

// localCommandCandidates lists local executable paths in priority order before
// falling back to PATH: bundled candidates under libDir first, then the macOS
// arm64 Dev-build fallback under libDir/native/darwin-arm64.
func localCommandCandidates(libDir, goos, pkg, cmd string) []string {
	goarch := runtime.GOARCH
	if goos == "darwin" {
		goarch = "arm64"
	}
	return localCommandCandidatesForArch(libDir, goos, goarch, pkg, cmd)
}

func localCommandCandidatesForArch(libDir, goos, goarch, pkg, cmd string) []string {
	if libDir == "" || !filepath.IsAbs(libDir) {
		return nil
	}
	candidates := make([]string, 0, 4)
	if pkg != "" {
		candidates = append(candidates,
			filepath.Join(libDir, pkg, "bin", cmd),
			filepath.Join(libDir, pkg, cmd),
		)
	}
	candidates = append(candidates, filepath.Join(libDir, cmd))
	if pkg != "" && goos == "darwin" && goarch == "arm64" {
		candidates = append(candidates, filepath.Join(libDir, "native", "darwin-arm64", pkg, "bin", cmd))
	}
	return candidates
}

func getLocalExec(path string) (string, error) {
	return getLocalExecForOS(runtime.GOOS, path)
}

// getLocalExecForOS validates a local executable candidate for goos.
func getLocalExecForOS(goos, path string) (string, error) {
	if goos == "windows" {
		return exec.LookPath(path)
	}

	// On macOS, reject non-regular files and candidates the current user cannot
	// execute so a stale or non-executable file cannot shadow a valid fallback
	// candidate (such as native/darwin-arm64/...).
	if goos == "darwin" {
		if hasExecPermission(path) {
			return path, nil
		}
		return "", syscall.EACCES
	}

	// For linux we're not using LookPath because it checks for execute permissions

	d, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	m := d.Mode()
	if m.IsDir() {
		return "", syscall.EISDIR
	}

	return path, nil
}
