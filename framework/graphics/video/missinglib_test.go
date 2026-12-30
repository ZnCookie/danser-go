package video

import (
	"errors"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/wieku/danser-go/framework/platform"
)

func TestIsMissingSharedLibraryError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil error", err: nil, want: false},
		{name: "linux exit status 127", err: errors.New("exit status 127"), want: runtime.GOOS != "darwin" && runtime.GOOS != "windows"},
		{name: "windows missing dll exit code", err: errors.New("exit status 0xc0000135"), want: true},
		{
			name: "macos dyld library not loaded",
			err:  &exec.ExitError{Stderr: []byte("dyld[123]: Library not loaded: @rpath/libbass.dylib\n")},
			want: true,
		},
		{
			name: "macos image not found",
			err:  &exec.ExitError{Stderr: []byte("Reason: image not found\n")},
			want: true,
		},
		{name: "path containing 127 is not a match", err: errors.New("fork/exec /opt/ffmpeg-127/ffmpeg: no such file or directory"), want: false},
		{name: "plain error", err: errors.New("exit status 1"), want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isMissingSharedLibraryError(tc.err); got != tc.want {
				t.Errorf("isMissingSharedLibraryError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestMissingLibraryErrorDetail(t *testing.T) {
	err := &exec.ExitError{Stderr: []byte("\n dyld[123]: Library not loaded: libbass.dylib\n Reason: image not found \n")}

	got := missingLibraryErrorDetail(err)
	if got != "dyld[123]: Library not loaded: libbass.dylib Reason: image not found" {
		t.Errorf("missingLibraryErrorDetail() = %q, want single-line stderr snippet", got)
	}

	if got := missingLibraryErrorDetail(errors.New("signal: abort trap")); got != "" {
		t.Errorf("missingLibraryErrorDetail(plain error) = %q, want empty", got)
	}

	long := &exec.ExitError{Stderr: []byte(strings.Repeat("x", platform.MaxMissingLibraryStderrBytes*2))}
	if got := missingLibraryErrorDetail(long); len(got) != platform.MaxMissingLibraryStderrBytes {
		t.Errorf("missingLibraryErrorDetail(long) length = %d, want %d", len(got), platform.MaxMissingLibraryStderrBytes)
	}

	if got := platform.MissingLibraryErrorDetail(&exec.ExitError{Stderr: []byte(strings.Repeat("中", platform.MaxMissingLibraryStderrBytes))}); len(got) > platform.MaxMissingLibraryStderrBytes || got == "" {
		t.Errorf("platform.MissingLibraryErrorDetail(multibyte) length = %d, want non-empty <= %d", len(got), platform.MaxMissingLibraryStderrBytes)
	}
}

func TestLimitedStderrBufferBoundsAndDrains(t *testing.T) {
	buf := &limitedStderrBuffer{limit: 16}
	payload := "HEAD1234" + strings.Repeat("m", 48) + "TAIL567"
	n, err := buf.Write([]byte(payload))
	if err != nil || n != len(payload) {
		t.Fatalf("Write() = (%d, %v), want (%d, nil) so pipe never blocks", n, err, len(payload))
	}
	got := string(buf.Bytes())
	if len(got) > 16 {
		t.Fatalf("Bytes() length = %d, want <= 16", len(got))
	}
	if !strings.HasPrefix(got, "HEAD1234") || !strings.HasSuffix(got, "TAIL567") {
		t.Fatalf("buffered stderr = %q, want head+tail preserved", got)
	}
}

func TestLimitedStderrBufferMultipleWrites(t *testing.T) {
	buf := &limitedStderrBuffer{limit: 10}
	for _, chunk := range []string{"abc", "defgh", "ijklm", "nop"} {
		if n, err := buf.Write([]byte(chunk)); err != nil || n != len(chunk) {
			t.Fatalf("Write(%q) = (%d, %v), want (%d, nil)", chunk, n, err, len(chunk))
		}
	}
	got := string(buf.Bytes())
	if got != "abcde\nmnop" {
		t.Fatalf("Bytes() = %q, want %q", got, "abcde\\nmnop")
	}
}

func TestLimitedStderrBufferPreservesDyld4Header(t *testing.T) {
	buf := &limitedStderrBuffer{limit: decoderStderrCaptureLimit}
	header := "dyld[999]: Library not loaded: @rpath/libavcodec.dylib\nReason: tried:\n"
	tried := strings.Repeat("  '/usr/local/lib/libavcodec.dylib' (no such file, not in dyld cache)\n", 200)
	stderr := header + tried
	if n, err := buf.Write([]byte(stderr)); err != nil || n != len(stderr) {
		t.Fatalf("Write() = (%d, %v), want (%d, nil)", n, err, len(stderr))
	}
	got := buf.Bytes()
	if len(got) > decoderStderrCaptureLimit {
		t.Fatalf("Bytes() length = %d, want <= %d", len(got), decoderStderrCaptureLimit)
	}
	hint := decoderMissingLibraryHint(errors.New("signal: abort trap"), got, false)
	if !strings.Contains(hint, "Library not loaded: @rpath/libavcodec.dylib") {
		t.Fatalf("decoderMissingLibraryHint() = %q, want dyld4 header preserved", hint)
	}
}

func TestLimitedStderrBufferUTF8Boundary(t *testing.T) {
	buf := &limitedStderrBuffer{limit: 7}
	// "中文" is 6 bytes; with a trailing "!" (7 bytes total) it fits intact.
	// Adding one more byte forces head+tail mode (headCap=3, tailCap=3) where
	// both halves split cleanly on rune boundaries.
	if _, err := buf.Write([]byte("中文ab")); err != nil {
		t.Fatalf("Write() failed: %v", err)
	}
	got := string(buf.Bytes())
	if got != "中\nab" {
		t.Fatalf("Bytes() = %q, want %q", got, "中\\nab")
	}

	split := &limitedStderrBuffer{limit: 5}
	if _, err := split.Write([]byte("a中文b")); err != nil {
		t.Fatalf("Write() failed: %v", err)
	}
	splitBytes := split.Bytes()
	if len(splitBytes) > 5 {
		t.Fatalf("split Bytes() length = %d, want <= 5", len(splitBytes))
	}
	if string(splitBytes) != "a\nb" {
		t.Fatalf("split Bytes() = %q, want %q", string(splitBytes), "a\\nb")
	}
}

func TestLimitedStderrBufferConcurrentWrites(t *testing.T) {
	buf := &limitedStderrBuffer{limit: 64}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 100 {
				if n, err := buf.Write([]byte("abcd")); err != nil || n != 4 {
					t.Errorf("Write() = (%d, %v), want (4, nil)", n, err)
				}
			}
		}()
	}
	wg.Wait()
	if got := buf.Bytes(); len(got) != 64 {
		t.Fatalf("Bytes() length = %d, want 64", len(got))
	}
}

func TestLimitedStderrBufferZeroLimit(t *testing.T) {
	buf := &limitedStderrBuffer{limit: 0}
	if n, err := buf.Write([]byte("abc")); err != nil || n != 3 {
		t.Fatalf("Write() = (%d, %v), want (3, nil)", n, err)
	}
	if got := buf.Bytes(); len(got) != 0 {
		t.Fatalf("Bytes() = %q, want empty", got)
	}
}

func TestLimitedStderrBufferInvalidUTF8InHeadAndLimitTwo(t *testing.T) {
	buf := &limitedStderrBuffer{limit: decoderStderrCaptureLimit}
	payload := "\xffdyld[999]: Library not loaded: @rpath/libavcodec.dylib\n" + strings.Repeat("reason line\n", 1000)
	if _, err := buf.Write([]byte(payload)); err != nil {
		t.Fatalf("Write() failed: %v", err)
	}
	got := buf.Bytes()
	if !strings.Contains(string(got), "Library not loaded: @rpath/libavcodec.dylib") {
		t.Fatalf("early invalid UTF-8 wiped diagnostic header from head: %q", string(got[:min(len(got), 128)]))
	}

	tiny := &limitedStderrBuffer{limit: 2}
	if _, err := tiny.Write([]byte("abcd")); err != nil {
		t.Fatalf("Write() failed: %v", err)
	}
	if gotTiny := tiny.Bytes(); len(gotTiny) > 2 || string(gotTiny) != "cd" {
		t.Fatalf("limit=2 Bytes() = %q (len %d), want %q (len <= 2)", string(gotTiny), len(gotTiny), "cd")
	}
}

func TestDecoderMissingLibraryHint(t *testing.T) {
	cases := []struct {
		name             string
		waitErr          error
		stderr           string
		stoppedBeforeEOF bool
		wantLog          bool
		wantKey          string
	}{
		{name: "clean exit", waitErr: nil, stoppedBeforeEOF: false, wantLog: false},
		{name: "stopped by caller", waitErr: errors.New("signal: killed"), stoppedBeforeEOF: true, wantLog: false},
		{name: "macOS dyld failure on exit status 1", waitErr: errors.New("exit status 1"), stderr: "dyld[42]: Library not loaded: @rpath/libavcodec.dylib\nReason: image not found\n", wantLog: true, wantKey: "Library not loaded: @rpath/libavcodec.dylib"},
		{name: "macOS 12+ dyld symbol not found", waitErr: errors.New("signal: abort trap"), stderr: "dyld[12345]: Symbol not found: _avcodec_open2\n", wantLog: true, wantKey: "Symbol not found: _avcodec_open2"},
		{name: "Linux ld.so missing library", waitErr: errors.New("exit status 127"), stderr: "ffmpeg: error while loading shared libraries: libavcodec.so.61: cannot open shared object file\n", wantLog: true, wantKey: "error while loading shared libraries: libavcodec.so.61"},
		{name: "empty stderr exit 127 includes waitErr", waitErr: errors.New("exit status 127"), wantLog: runtime.GOOS != "darwin" && runtime.GOOS != "windows", wantKey: "Error: exit status 127"},
		{name: "empty stderr windows 0xc0000135 includes waitErr", waitErr: errors.New("exit status 0xc0000135"), wantLog: true, wantKey: "Error: exit status 0xc0000135"},
		{name: "unrelated decoder error", waitErr: errors.New("exit status 1"), stderr: "Invalid data found when processing input\n", wantLog: false},
		{name: "filename with image not found does not trigger missing lib", waitErr: errors.New("exit status 1"), stderr: "/media/image not found.mp4: Invalid data found when processing input\n", wantLog: false},
		{name: "metadata mentioning dyld mid-line does not trigger missing lib", waitErr: errors.New("exit status 1"), stderr: "Metadata title: dyld[42] symbol tests\n", wantLog: false},
		{name: "dyld print libraries trace does not trigger missing lib", waitErr: errors.New("exit status 1"), stderr: "dyld[123]: <uuid> /usr/lib/libSystem.B.dylib\n", wantLog: false},
		{name: "dyld loaded trace does not trigger missing lib", waitErr: errors.New("exit status 1"), stderr: "dyld: loaded: /usr/lib/libSystem.B.dylib\n", wantLog: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := decoderMissingLibraryHint(tc.waitErr, []byte(tc.stderr), tc.stoppedBeforeEOF)
			if (got != "") != tc.wantLog {
				t.Fatalf("decoderMissingLibraryHint() = %q, wantLog=%v", got, tc.wantLog)
			}
			if tc.wantLog && tc.wantKey != "" && !strings.Contains(got, tc.wantKey) {
				t.Errorf("hint %q is missing expected detail %q", got, tc.wantKey)
			}
		})
	}
}
