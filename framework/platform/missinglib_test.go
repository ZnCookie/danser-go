package platform

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"
)

// TestHelperProcess is invoked as a subprocess by tests that need a real
// *exec.ExitError with a specific exit code.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}
	code := 127
	switch os.Getenv("GO_HELPER_EXIT_CODE") {
	case "0":
		code = 0
	case "1":
		code = 1
	}
	os.Exit(code)
}

func helperExitError(t *testing.T, code string) error {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
	cmd.Env = append(os.Environ(), "GO_WANT_HELPER_PROCESS=1", "GO_HELPER_EXIT_CODE="+code)
	err := cmd.Run()
	if err == nil {
		t.Fatalf("helper process with code %s exited successfully", code)
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("helper error %v is not *exec.ExitError", err)
	}
	return err
}

func TestIsMissingSharedLibraryError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil error", err: nil, want: false},
		{name: "linux exit status 127", err: errors.New("exit status 127"), want: runtime.GOOS != "darwin" && runtime.GOOS != "windows"},
		{name: "windows missing dll exit code", err: errors.New("exit status 0xc0000135"), want: true},
		{name: "wrapped exit status 127", err: errors.New("failed to start: exit status 127"), want: runtime.GOOS != "darwin" && runtime.GOOS != "windows"},
		{
			name: "macos dyld library not loaded",
			err:  &exec.ExitError{Stderr: []byte("dyld[123]: Library not loaded: @rpath/libbass.dylib\n  Referenced from: /usr/local/bin/ffmpeg\n")},
			want: true,
		},
		{
			name: "macos image not found",
			err:  &exec.ExitError{Stderr: []byte("Library not loaded: libSDL3.dylib\nReason: image not found\n")},
			want: true,
		},
		{
			name: "macos launch failure signal",
			err:  &exec.ExitError{Stderr: []byte("dyld: launch, loading dependent libraries\n")},
			want: true,
		},
		{
			name: "macos 12+ dyld symbol not found",
			err:  &exec.ExitError{Stderr: []byte("dyld[12345]: Symbol not found: _avcodec_open2\n")},
			want: true,
		},
		{
			name: "linux ld.so error",
			err:  &exec.ExitError{Stderr: []byte("ffmpeg: error while loading shared libraries: libavcodec.so.61: cannot open shared object file: No such file or directory\n")},
			want: true,
		},
		{
			name: "path containing 127 is not a match",
			err:  errors.New("fork/exec /opt/ffmpeg-127/ffmpeg: no such file or directory"),
			want: false,
		},
		{
			name: "path containing 127 without separator is not a match",
			err:  errors.New("fork/exec /opt/ffmpeg127: permission denied"),
			want: false,
		},
		{name: "exit status 1270 is not a match", err: errors.New("exit status 1270"), want: false},
		{name: "plain error", err: errors.New("exit status 1"), want: false},
		{name: "wrapped plain error", err: errors.New("failed to run: permission denied"), want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsMissingSharedLibraryError(tc.err); got != tc.want {
				t.Errorf("IsMissingSharedLibraryError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestIsMissingSharedLibraryErrorDarwinExitCodeSemantics(t *testing.T) {
	if isMissingSharedLibraryErrorForOS("darwin", errors.New("exit status 127")) {
		t.Error("darwin must not treat exit status 127 as a missing shared library")
	}
	if isMissingSharedLibraryErrorForOS("windows", errors.New("exit status 127")) {
		t.Error("windows must not treat exit status 127 as a missing shared library")
	}
	if isMissingSharedLibraryErrorForOS("linux", errors.New("exit status 127")) != true {
		t.Error("linux must treat exit status 127 as a missing shared library")
	}
	if !isMissingSharedLibraryErrorForOS("darwin", &exec.ExitError{Stderr: []byte("dyld[1]: Library not loaded: libbass.dylib\n")}) {
		t.Error("darwin dyld diagnostic must still match")
	}
	if !isMissingSharedLibraryErrorForOS("windows", errors.New("exit status 0xc0000135")) {
		t.Error("windows 0xc0000135 must still match")
	}
}

func TestIsMissingSharedLibraryErrorRealSubprocess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") == "1" {
		t.Skip("helper process")
	}

	err127 := helperExitError(t, "127")
	want127 := runtime.GOOS != "darwin" && runtime.GOOS != "windows"
	if IsMissingSharedLibraryError(err127) != want127 {
		t.Errorf("IsMissingSharedLibraryError(real exit 127 %v) = %v, want %v", err127, !want127, want127)
	}
	if got := MissingLibraryErrorDetail(err127); got != "" {
		t.Errorf("MissingLibraryErrorDetail(real exit 127 without stderr) = %q, want empty", got)
	}

	err1 := helperExitError(t, "1")
	if IsMissingSharedLibraryError(err1) {
		t.Errorf("IsMissingSharedLibraryError(real exit 1 %v) = true, want false", err1)
	}
}

func TestHasMissingLibraryStderr(t *testing.T) {
	tests := []struct {
		name   string
		stderr string
		want   bool
	}{
		{name: "empty", stderr: "", want: false},
		{name: "macos dyld", stderr: "dyld[1]: Library not loaded: libbass.dylib\n", want: true},
		{name: "macos image not found", stderr: "Reason: image not found\n", want: true},
		{name: "macos dyld prefix", stderr: "dyld: Symbol not found\n", want: true},
		{name: "macos 12+ dyld pid prefix", stderr: "dyld[12345]: Symbol not found: _avcodec_open2\n", want: true},
		{name: "symbol not found", stderr: "Symbol not found: _avcodec_open2\n", want: true},
		{name: "linux ld.so", stderr: "ffmpeg: error while loading shared libraries: libx.so\n", want: true},
		{name: "linux cannot open", stderr: "cannot open shared object file\n", want: true},
		{name: "case insensitive", stderr: "LIBRARY NOT LOADED\n", want: true},
		{name: "unrelated", stderr: "Invalid data found when processing input\n", want: false},
		{name: "filename containing image not found", stderr: "/tmp/image not found.mp4: Invalid data found when processing input\n", want: false},
		{name: "symbol not found phrase mid-line", stderr: "Demuxer metadata: symbol not found: _x\n", want: false},
		{name: "line-start symbol not found without colon not matched", stderr: "symbol not found in subtitle stream\n", want: false},
		{name: "mid-line dyld reference", stderr: "Demuxer warning mentioning dyld[1] in metadata\n", want: false},
		{name: "mid-line symbol not found in message", stderr: "OpenType parser: optional symbol not found in font\n", want: false},
		{name: "dyld print libraries trace", stderr: "dyld[123]: <11111111-2222-3333-4444-555555555555> /usr/lib/libSystem.B.dylib\n", want: false},
		{name: "dyld loaded trace", stderr: "dyld: loaded: /usr/lib/libSystem.B.dylib\n", want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := HasMissingLibraryStderr([]byte(tc.stderr)); got != tc.want {
				t.Errorf("HasMissingLibraryStderr(%q) = %v, want %v", tc.stderr, got, tc.want)
			}
		})
	}
}

func TestMissingLibraryErrorDetail(t *testing.T) {
	err := &exec.ExitError{Stderr: []byte("\n  dyld[123]: Library not loaded: libbass.dylib\n  Reason: image not found\n")}
	if got := MissingLibraryErrorDetail(err); got != "dyld[123]: Library not loaded: libbass.dylib Reason: image not found" {
		t.Errorf("MissingLibraryErrorDetail() = %q, want single-line stderr snippet", got)
	}

	empty := &exec.ExitError{Stderr: []byte(" \n\t ")}
	if got := MissingLibraryErrorDetail(empty); got != "" {
		t.Errorf("MissingLibraryErrorDetail(whitespace) = %q, want empty", got)
	}

	plain := errors.New("signal: abort trap")
	if got := MissingLibraryErrorDetail(plain); got != "" {
		t.Errorf("MissingLibraryErrorDetail(plain error) = %q, want empty", got)
	}

	t.Run("multibyte rune cut at limit stays valid", func(t *testing.T) {
		// Each '中' is 3 bytes; fill so a rune straddles the 1024-byte cut.
		stderr := strings.Repeat("中", MaxMissingLibraryStderrBytes)
		got := MissingLibraryErrorDetail(&exec.ExitError{Stderr: []byte(stderr)})
		if !utf8.ValidString(got) {
			t.Errorf("MissingLibraryErrorDetail() produced invalid UTF-8")
		}
		if len(got) > MaxMissingLibraryStderrBytes {
			t.Errorf("MissingLibraryErrorDetail() length = %d, want <= %d", len(got), MaxMissingLibraryStderrBytes)
		}
		if got == "" {
			t.Error("MissingLibraryErrorDetail() = empty, want truncated content")
		}
	})

	t.Run("long ascii input truncated to limit", func(t *testing.T) {
		long := &exec.ExitError{Stderr: []byte(strings.Repeat("x", MaxMissingLibraryStderrBytes*2))}
		if got := MissingLibraryErrorDetail(long); len(got) != MaxMissingLibraryStderrBytes {
			t.Errorf("MissingLibraryErrorDetail(long) length = %d, want %d", len(got), MaxMissingLibraryStderrBytes)
		}
	})

	t.Run("all continuation bytes does not loop forever", func(t *testing.T) {
		stderr := append([]byte(nil), make([]byte, MaxMissingLibraryStderrBytes*2)...)
		for i := range stderr {
			stderr[i] = 0x80 // invalid standalone continuation byte
		}
		got := MissingLibraryErrorDetail(&exec.ExitError{Stderr: stderr})
		if len(got) > MaxMissingLibraryStderrBytes {
			t.Errorf("MissingLibraryErrorDetail() length = %d, want <= %d", len(got), MaxMissingLibraryStderrBytes)
		}
	})
}
