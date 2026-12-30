package platform

import (
	"bytes"
	"errors"
	"os/exec"
	"runtime"
	"strings"
	"unicode/utf8"
)

// MaxMissingLibraryStderrBytes bounds the stderr snippet appended to fallback
// errors so a noisy loader message cannot flood logs or panic output.
const MaxMissingLibraryStderrBytes = 1024

// IsMissingSharedLibraryError reports whether err looks like a dynamic loader
// failure: exit status 127 on Linux/POSIX (the dynamic linker exits with 127
// when it cannot exec due to a missing dependency), 0xc0000135
// (STATUS_DLL_NOT_FOUND) on Windows, or dyld/ld.so diagnostics on stderr.
// macOS dyld exits with SIGABRT/status 1 for missing libraries and writes
// diagnostics to stderr, so exit status 127 only applies when
// runtime.GOOS != "darwin".
//
// Text fallback only matches complete exit-status phrases, never bare
// substrings, so paths such as "/opt/ffmpeg-127/ffmpeg" do not match.
func IsMissingSharedLibraryError(err error) bool {
	return isMissingSharedLibraryErrorForOS(runtime.GOOS, err)
}

// isMissingSharedLibraryErrorForOS implements IsMissingSharedLibraryError for
// an explicit GOOS value so tests can exercise every platform's behavior.
func isMissingSharedLibraryErrorForOS(goos string, err error) bool {
	if err == nil {
		return false
	}

	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if exitErr.ProcessState != nil {
			code := exitErr.ExitCode()
			if (goos != "darwin" && goos != "windows" && code == 127) || uint32(code) == 0xc0000135 {
				return true
			}
		}
		if HasMissingLibraryStderr(exitErr.Stderr) {
			return true
		}
	}

	return hasExitStatusPhrase(goos, err.Error())
}

// hasExitStatusPhrase matches "exit status 127" (non-darwin POSIX) or
// "exit status 0xc0000135" as complete phrases (case-insensitive).
func hasExitStatusPhrase(goos, text string) bool {
	lower := strings.ToLower(text)
	phrases := []string{"exit status 0xc0000135"}
	if goos != "darwin" && goos != "windows" {
		phrases = append(phrases, "exit status 127")
	}
	for _, phrase := range phrases {
		idx := 0
		for {
			pos := strings.Index(lower[idx:], phrase)
			if pos < 0 {
				break
			}
			end := idx + pos + len(phrase)
			if end == len(lower) || !isASCIIAlnum(lower[end]) {
				return true
			}
			idx = idx + pos + 1
		}
	}
	return false
}

func isASCIIAlnum(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// isDyldMissingLibraryLine reports whether a lowercased line beginning with
// "dyld:" or "dyld[" describes a missing library or unresolved symbol failure.
// Requiring a loader-failure phrase prevents DYLD_PRINT_* debug lines from
// being misclassified as missing libraries.
func isDyldMissingLibraryLine(line string) bool {
	if !strings.HasPrefix(line, "dyld:") && !strings.HasPrefix(line, "dyld[") {
		return false
	}
	for _, phrase := range []string{
		"library not loaded",
		"symbol not found",
		"image not found",
		"launch, loading dependent libraries",
		"missing symbol",
		"dependent dylib",
		"cannot load",
		"file not found",
	} {
		if strings.Contains(line, phrase) {
			return true
		}
	}
	return false
}

// HasMissingLibraryStderr reports whether stderr contains dynamic loader
// diagnostics for an unresolved shared library (macOS dyld or Linux ld.so).
// dyld markers are matched at line starts together with failure phrases, and
// ld.so markers by their complete loader phrases, so media filenames, demuxer
// metadata, or DYLD_PRINT_* trace lines are not misclassified.
func HasMissingLibraryStderr(stderr []byte) bool {
	if len(stderr) == 0 {
		return false
	}
	for raw := range strings.SplitSeq(string(stderr), "\n") {
		line := strings.ToLower(strings.TrimSpace(raw))
		if line == "" {
			continue
		}
		if isDyldMissingLibraryLine(line) ||
			strings.HasPrefix(line, "library not loaded") ||
			strings.HasPrefix(line, "reason: image not found") ||
			strings.HasPrefix(line, "symbol not found:") ||
			strings.Contains(line, "error while loading shared libraries:") ||
			strings.Contains(line, "cannot open shared object file") {
			return true
		}
	}
	return false
}

// MissingLibraryErrorDetail returns a truncated, single-line stderr snippet
// from exitErr to append to a loader-failure message. It returns "" when there
// is no stderr.
func MissingLibraryErrorDetail(err error) string {
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		return ""
	}

	stderr := bytes.TrimSpace(exitErr.Stderr)
	if len(stderr) == 0 {
		return ""
	}

	if len(stderr) > MaxMissingLibraryStderrBytes {
		cut := MaxMissingLibraryStderrBytes
		// Back up to a rune boundary, but never past the start of the buffer.
		for cut > 0 && !utf8.RuneStart(stderr[cut]) {
			cut--
		}
		stderr = stderr[:cut]
	}

	return strings.Join(strings.Fields(string(stderr)), " ")
}
