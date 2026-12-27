package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	defer func() { os.Stdout = orig }()

	fn()

	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestInspectOSRWithBracketsInDirName(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "replays [test]")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.osr", "b.OSR", "ignore.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("bad"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "subdir.osr"), 0o755); err != nil {
		t.Fatal(err)
	}

	var callErr error
	out := captureStdout(t, func() {
		callErr = inspectOSR(dir, 10)
	})
	if callErr != nil {
		t.Fatalf("inspectOSR: %v", callErr)
	}
	if !strings.Contains(out, "(2 found, showing 2)") {
		t.Fatalf("expected 2 .osr files found, got:\n%s", out)
	}
	if !strings.Contains(out, `"a.osr"`) || !strings.Contains(out, `"b.OSR"`) {
		t.Fatalf("expected both .osr and .OSR entries in output, got:\n%s", out)
	}
	if strings.Contains(out, "subdir.osr") || strings.Contains(out, "ignore.txt") {
		t.Fatalf("unexpected entry in output:\n%s", out)
	}
}

func makeReplayWithUsername(username string) []byte {
	var b []byte
	writeStr := func(s string) {
		b = append(b, 11, byte(len(s)))
		b = append(b, s...)
	}
	var tmp [8]byte
	b = append(b, 0) // PlayMode
	binary.LittleEndian.PutUint32(tmp[:4], 30000019)
	b = append(b, tmp[:4]...) // OsuVersion (lazer)
	writeStr("0123456789abcdef0123456789abcdef")
	writeStr(username)
	writeStr("")
	b = append(b, make([]byte, 12)...) // 6 hit counts (uint16)
	binary.LittleEndian.PutUint32(tmp[:4], 123456)
	b = append(b, tmp[:4]...) // Score
	binary.LittleEndian.PutUint16(tmp[:2], 50)
	b = append(b, tmp[:2]...) // MaxCombo
	b = append(b, 1)          // Fullcombo
	b = append(b, 0, 0, 0, 0) // Mods
	writeStr("")              // Lifebar
	binary.LittleEndian.PutUint64(tmp[:8], 638000000000000000)
	b = append(b, tmp[:8]...)         // Timestamp
	b = append(b, 0, 0, 0, 0)         // ReplayData length
	b = append(b, make([]byte, 8)...) // ScoreID
	return b
}

func TestInspectOSRQuotesControlChars(t *testing.T) {
	t.Run("control char filename", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Windows forbids control characters in filenames")
		}
		dir := t.TempDir()
		// Verify control-char filenames are quoted rather than emitted raw.
		name := "evil\x1b[31m.osr"
		if err := os.WriteFile(filepath.Join(dir, name), []byte("bad"), 0o600); err != nil {
			t.Fatal(err)
		}

		var callErr error
		out := captureStdout(t, func() {
			callErr = inspectOSR(dir, 10)
		})
		if callErr != nil {
			t.Fatalf("inspectOSR: %v", callErr)
		}
		if strings.Contains(out, "\x1b[31m") {
			t.Fatalf("raw escape sequence leaked into output: %q", out)
		}
		if !strings.Contains(out, `\x1b[31m`) {
			t.Fatalf("expected escaped sequence in output, got:\n%s", out)
		}
	})

	t.Run("control char replay username", func(t *testing.T) {
		dir := t.TempDir()
		name := "normal replay.osr"
		if err := os.WriteFile(filepath.Join(dir, name), makeReplayWithUsername("evil\x1b[31muser"), 0o600); err != nil {
			t.Fatal(err)
		}

		var callErr error
		out := captureStdout(t, func() {
			callErr = inspectOSR(dir, 10)
		})
		if callErr != nil {
			t.Fatalf("inspectOSR: %v", callErr)
		}
		if !strings.Contains(out, `"normal replay.osr"`) {
			t.Fatalf("expected quoted filename in output, got:\n%s", out)
		}
		if strings.Contains(out, "\x1b[31m") {
			t.Fatalf("raw escape sequence leaked into output: %q", out)
		}
		if !strings.Contains(out, `\x1b[31muser`) {
			t.Fatalf("expected escaped sequence in output, got:\n%s", out)
		}
	})
}

func TestShortHashRuneSafe(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", ""},
		{"short", "abcdef", "abcdef"},
		{"exact 16", "0123456789abcdef", "0123456789abcdef"},
		{"long ascii", "0123456789abcdef01", "0123456789abcdef..."},
		{"16 multibyte runes", strings.Repeat("界", 16), strings.Repeat("界", 16)},
		{"17 multibyte runes", strings.Repeat("界", 17), strings.Repeat("界", 16) + "..."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := shortHash(tc.in)
			if got != tc.want {
				t.Fatalf("shortHash(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if !utf8.ValidString(got) {
				t.Fatalf("shortHash(%q) produced invalid UTF-8: %x", tc.in, []byte(got))
			}
		})
	}
}

func TestMainOutputEscapesControlChars(t *testing.T) {
	err := errors.New("open /tmp/evil\x1b[31m/client.realm\nnext-line")
	var errBuf strings.Builder
	writeMainError(&errBuf, err)
	wantErr := "lazerinspect: " + strconv.Quote(err.Error()) + "\n"
	if got := errBuf.String(); got != wantErr {
		t.Fatalf("writeMainError = %q, want %q", got, wantErr)
	}
	if strings.Contains(errBuf.String(), "\x1b") {
		t.Fatalf("raw escape leaked into main error: %q", errBuf.String())
	}

	var outBuf strings.Builder
	realmPath := "/tmp/realm-\x1b[32m/client.realm"
	filesDir := "/tmp/files\twith-tab"
	writeRealmHeader(&outBuf, realmPath, 24, filesDir)
	wantHeader := fmt.Sprintf("Realm: %q (v24), files: %q\n", realmPath, filesDir)
	if got := outBuf.String(); got != wantHeader {
		t.Fatalf("writeRealmHeader = %q, want %q", got, wantHeader)
	}
	if strings.Contains(outBuf.String(), "\x1b") || strings.Contains(outBuf.String(), "\t") {
		t.Fatalf("raw control characters leaked into header: %q", outBuf.String())
	}
}
