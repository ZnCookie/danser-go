package ffmpeg

import (
	"errors"
	"os/exec"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestParseFFmpegEncoders(t *testing.T) {
	base := `Encoders:
 V..... = Video
 A..... = Audio
 ------
 V....D libx264              libx264 H.264 / AVC / MPEG-4 AVC / MPEG-4 part 10 (codec h264)
 A....D aac                  AAC (Advanced Audio Coding)
`

	tests := []struct {
		name           string
		out            string
		vcodec, acodec string
		wantV, wantA   bool
		wantParsedOK   bool
	}{
		{
			name: "case insensitive match", out: base, vcodec: "LIBX264", acodec: "AAC",
			wantV: true, wantA: true, wantParsedOK: true,
		},
		{
			name: "header without encoder rows is unparsable", out: "Encoders:\n------", vcodec: "libx264", acodec: "aac",
			wantV: false, wantA: false, wantParsedOK: false,
		},
		{
			name: "last encoder without trailing newline", out: "------\nV....D libx264 libx264\nA....D aac AAC", vcodec: "libx264", acodec: "aac",
			wantV: true, wantA: true, wantParsedOK: true,
		},
		{
			name: "experimental encoders are skipped", out: "------\nV..X.. libx264 experimental\nA..X.. aac experimental", vcodec: "libx264", acodec: "aac",
			wantV: false, wantA: false, wantParsedOK: true,
		},
		{
			name: "malformed and short lines are skipped", out: "------\n\nbad\nV...\nVx\nA....D aac AAC", vcodec: "libx264", acodec: "aac",
			wantV: false, wantA: true, wantParsedOK: true,
		},
		{
			name: "missing encoders", out: base, vcodec: "nonexistent", acodec: "nonexistent",
			wantV: false, wantA: false, wantParsedOK: true,
		},
		{
			// A wrapper script or a changed output format must be reported as an
			// unparsable table, not as the configured codec being absent.
			name: "missing separator is reported as unparsable", out: "Encoders:\n V..... libx264 Video\n A..... aac Audio\n", vcodec: "libx264", acodec: "aac",
			wantV: false, wantA: false, wantParsedOK: false,
		},
		{
			name: "multiple spaces and tabs", out: "------\n V....D   libx264\tH.264\n A....D\t\taac   AAC\n", vcodec: "libx264", acodec: "aac",
			wantV: true, wantA: true, wantParsedOK: true,
		},
		{
			name: "plain text after separator is not an encoder row", out: "------\nsome error text\n", vcodec: "libx264", acodec: "aac",
			wantV: false, wantA: false, wantParsedOK: false,
		},
		{
			name: "warning text after separator is not an encoder row", out: "------\nwarning: unsupported format\n", vcodec: "libx264", acodec: "aac",
			wantV: false, wantA: false, wantParsedOK: false,
		},
		{
			name: "legend lines after separator are not encoder rows", out: "------\n V..... = Video\n A..... = Audio\n", vcodec: "libx264", acodec: "aac",
			wantV: false, wantA: false, wantParsedOK: false,
		},
		{
			// Uppercase error text must not be mistaken for an encoder row: the
			// flag column has a fixed ffmpeg alphabet, not arbitrary letters.
			name: "uppercase error text is not an encoder row", out: "------\nSOME ERROR\n", vcodec: "libx264", acodec: "aac",
			wantV: false, wantA: false, wantParsedOK: false,
		},
		{
			name: "uppercase version mismatch is not an encoder row", out: "------\nVERSION MISMATCH\n", vcodec: "libx264", acodec: "aac",
			wantV: false, wantA: false, wantParsedOK: false,
		},
		{
			name: "short flag column is not an encoder row", out: "------\nV... libx264\n", vcodec: "libx264", acodec: "aac",
			wantV: false, wantA: false, wantParsedOK: false,
		},
		{
			name: "future uppercase flag letter is accepted as encoder row", out: "------\nV....Z libx264\n", vcodec: "libx264", acodec: "aac",
			wantV: true, wantA: false, wantParsedOK: true,
		},
		{
			name: "non-letter flag character is not an encoder row", out: "------\nV....1 libx264\n", vcodec: "libx264", acodec: "aac",
			wantV: false, wantA: false, wantParsedOK: false,
		},
		{
			name: "subtitle rows count as table rows", out: "------\nS....D subrip Text\nV....D libx264 H.264\nA....D aac AAC", vcodec: "libx264", acodec: "aac",
			wantV: true, wantA: true, wantParsedOK: true,
		},
		{
			name: "wider flag column from a future ffmpeg", out: "Encoders:\n V...... = Video\n -------\n V.....D libx264 H.264\n A.....D aac AAC\n", vcodec: "libx264", acodec: "aac",
			wantV: true, wantA: true, wantParsedOK: true,
		},
		{
			name: "experimental flag at a shifted column is still skipped", out: "-------\n V..X... libx264 experimental\n A...X.. aac experimental\n", vcodec: "libx264", acodec: "aac",
			wantV: false, wantA: false, wantParsedOK: true,
		},
		{
			name: "flag column narrower than the separator is not an encoder row", out: "-------\n V....D libx264 H.264\n", vcodec: "libx264", acodec: "aac",
			wantV: false, wantA: false, wantParsedOK: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v, a, parsed := parseFFmpegEncoders(tt.out, tt.vcodec, tt.acodec)
			if v != tt.wantV || a != tt.wantA || parsed != tt.wantParsedOK {
				t.Fatalf("parseFFmpegEncoders() = (%v, %v, %v), want (%v, %v, %v)",
					v, a, parsed, tt.wantV, tt.wantA, tt.wantParsedOK)
			}
		})
	}
}

func TestEncoderCheckFailure(t *testing.T) {
	const (
		okOut     = "------\nV....D libx264 libx264\nA....D aac AAC\n"
		badOut    = "Encoders:\n V..... libx264 Video\n A..... aac Audio\n"
		badTable  = "Failed to parse the output of `ffmpeg -encoders`; cannot verify that the configured encoders exist"
		badDetail = "output "
	)

	tests := []struct {
		name     string
		out      string
		vcodec   string
		acodec   string
		want     string
		wantAlso string
	}{
		{
			name: "both encoders available", out: okOut, vcodec: "libx264", acodec: "aac", want: "",
		},
		{
			name: "unparsable table is reported before missing codecs", out: badOut, vcodec: "libx264", acodec: "aac",
			want: badTable, wantAlso: badDetail,
		},
		{
			name: "empty encoder table is reported as unparsable", out: "", vcodec: "libx264", acodec: "aac",
			want: badTable, wantAlso: badDetail,
		},
		{
			name: "header without encoder rows is reported as unparsable", out: "Encoders:\n------\n", vcodec: "libx264", acodec: "aac",
			want: badTable, wantAlso: badDetail,
		},
		{
			name: "plain text after separator is reported as unparsable", out: "------\nsome error text\n", vcodec: "libx264", acodec: "aac",
			want: badTable, wantAlso: "some error text",
		},
		{
			name: "missing video codec", out: "------\nA....D aac AAC\n", vcodec: "libx264", acodec: "aac",
			want: `Video codec "libx264" does not exist`,
		},
		{
			name: "missing audio codec", out: "------\nV....D libx264 libx264\n", vcodec: "libx264", acodec: "aac",
			want: `Audio codec "aac" does not exist`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := encoderCheckFailure(tt.out, tt.vcodec, tt.acodec)

			if tt.want == "" {
				if got != "" {
					t.Fatalf("encoderCheckFailure() = %q, want no failure", got)
				}
				return
			}

			if !strings.Contains(got, tt.want) {
				t.Fatalf("encoderCheckFailure() = %q, want it to contain %q", got, tt.want)
			}
			if tt.wantAlso != "" && !strings.Contains(got, tt.wantAlso) {
				t.Fatalf("encoderCheckFailure() = %q, want it to contain %q", got, tt.wantAlso)
			}
		})
	}
}

func TestEncoderTableSummaryDescribesOutput(t *testing.T) {
	if got := encoderTableSummary(""); !strings.Contains(got, "output 0 bytes") {
		t.Fatalf("encoderTableSummary(\"\") = %q, want the output size", got)
	}

	long := strings.Repeat("x", 200)
	if got := encoderTableSummary(long); strings.Contains(got, long) {
		t.Fatalf("encoderTableSummary() did not truncate the line: %q", got)
	}

	if got := encoderTableSummary("\n\n  first line  \nsecond\n"); !strings.Contains(got, "first line") {
		t.Fatalf("encoderTableSummary() = %q, want the first non-empty line", got)
	}

	if got := encoderTableSummary("Encoders:\n unexpected table row\n"); !strings.Contains(got, "unexpected table row") {
		t.Fatalf("encoderTableSummary(missing separator) = %q, want body line past Encoders: header", got)
	}

	if !isEncoderTableRow(strings.Fields("V....N newcodec New Codec"), 6) {
		t.Fatal("isEncoderTableRow rejected future uppercase flag letter")
	}

	multibyte := "------\n" + strings.Repeat("中", 40)
	if got := encoderTableSummary(multibyte); !utf8.ValidString(got) {
		t.Fatalf("encoderTableSummary() produced invalid UTF-8: %q", got)
	}
}

func TestTruncateUTF8(t *testing.T) {
	if got := truncateUTF8("short", 10); got != "short" {
		t.Fatalf("truncateUTF8(short) = %q, want unchanged", got)
	}
	if got := truncateUTF8("abcdef", 3); got != "abc" || len(got) > 3 {
		t.Fatalf("truncateUTF8(abcdef, 3) = %q, want abc (<= 3 bytes)", got)
	}
	if got := truncateUTF8("abcdef", 5); got != "ab..." || len(got) > 5 {
		t.Fatalf("truncateUTF8(abcdef, 5) = %q, want ab... (<= 5 bytes)", got)
	}

	// Byte 7 with 3-byte ellipsis leaves 4 bytes for prefix; the second 3-byte
	// rune starts at byte 3 so cut backs off to 3 bytes ("中" + "..." = 6 bytes).
	if got := truncateUTF8("中文中文", 7); got != "中..." || !utf8.ValidString(got) || len(got) > 7 {
		t.Fatalf("truncateUTF8(中文中文, 7) = %q, want 中... (<= 7 bytes)", got)
	}
}

func TestTailUTF8(t *testing.T) {
	if got := tailUTF8("short", 10); got != "short" {
		t.Fatalf("tailUTF8(short, 10) = %q, want unchanged", got)
	}
	if got := tailUTF8("abcdef", 3); got != "def" {
		t.Fatalf("tailUTF8(abcdef, 3) = %q, want def", got)
	}
	if got := tailUTF8("abcdef", 0); got != "" {
		t.Fatalf("tailUTF8(abcdef, 0) = %q, want empty", got)
	}
	if got := tailUTF8("abcdef", -5); got != "" {
		t.Fatalf("tailUTF8(abcdef, -5) = %q, want empty", got)
	}

	// Byte 7 is inside the third 3-byte rune; the cut must advance to the next
	// rune boundary rather than starting mid-rune.
	if got := tailUTF8("中文中文", 5); got != "文" || !utf8.ValidString(got) {
		t.Fatalf("tailUTF8(中文中文, 5) = %q, want 文", got)
	}
	if got := tailUTF8("中文中文", 6); got != "中文" || !utf8.ValidString(got) {
		t.Fatalf("tailUTF8(中文中文, 6) = %q, want 中文", got)
	}

	// A rune straddling the cut all the way to the end must not run start past
	// len(s) or panic.
	if got := tailUTF8("a"+"中", 2); !utf8.ValidString(got) || len(got) > 2 {
		t.Fatalf("tailUTF8(a中, 2) = %q, want a short valid UTF-8 tail", got)
	}

	// Invalid UTF-8 bytes in the tail are stripped rather than propagated.
	if got := tailUTF8(strings.Repeat("x", 10)+"\xff\xfe", 6); !utf8.ValidString(got) || len(got) > 6 {
		t.Fatalf("tailUTF8(invalid bytes, 6) = %q, want valid UTF-8 within 6 bytes", got)
	}
}

func TestExitErrorDetail(t *testing.T) {
	if got := exitErrorDetail(errors.New("plain error")); got != "" {
		t.Fatalf("exitErrorDetail(plain) = %q, want empty", got)
	}
	if got := exitErrorDetail(&exec.ExitError{}); got != "" {
		t.Fatalf("exitErrorDetail(no stderr) = %q, want empty", got)
	}
	if got := exitErrorDetail(&exec.ExitError{Stderr: []byte(" \n\t  \r\n")}); got != "" {
		t.Fatalf("exitErrorDetail(whitespace stderr) = %q, want empty", got)
	}
	if got := exitErrorDetail(&exec.ExitError{Stderr: []byte("  fatal: no such file\n")}); got != " (stderr: fatal: no such file)" {
		t.Fatalf("exitErrorDetail(short stderr) = %q, want trimmed stderr", got)
	}

	// ffmpeg writes its banner and huge configuration line before the actual
	// error; exitErrorDetail must keep the tail where that failure lives.
	banner := strings.Repeat("configuration: --enable-libx264 --enable-gpl banner line\n", 80) +
		"ffmpeg version 7.1 Copyright (c) 2000-2024 the FFmpeg developers\n"
	errText := "\nUnrecognized option 'foo_bar'.\nError splitting the argument list: Option not found\n"
	err := &exec.ExitError{Stderr: []byte(banner + errText)}
	detail := exitErrorDetail(err)
	if strings.ContainsAny(detail, "\r\n") {
		t.Fatalf("exitErrorDetail(banner + error) must flatten newlines for single-line panic scanners: %q", detail)
	}
	if !strings.Contains(detail, "Unrecognized option 'foo_bar'.") || !strings.Contains(detail, "Option not found") {
		t.Fatalf("exitErrorDetail(banner + error) = %q, want the trailing error lines", detail)
	}
	if !strings.HasSuffix(detail, "Error splitting the argument list: Option not found)") {
		t.Fatalf("exitErrorDetail(banner + error) = %q, want the end of stderr", detail)
	}
	if len(detail) > 512+len(" (stderr: )") {
		t.Fatalf("exitErrorDetail(long) length = %d, want <= %d", len(detail), 512+len(" (stderr: )"))
	}
	if !utf8.ValidString(detail) {
		t.Fatalf("exitErrorDetail(banner + error) produced invalid UTF-8: %q", detail)
	}

	// Multi-byte runes straddling the exact 512-byte cut offset must not leave
	// an invalid leading byte in the reported detail.
	marker := "Unrecognized option 'x'. | Error: Option not found"
	for _, tc := range []struct {
		name       string
		char       string
		byteOffset int
	}{
		{name: "3-byte rune at second byte", char: "界", byteOffset: 1},
		{name: "3-byte rune at third byte", char: "界", byteOffset: 2},
		{name: "4-byte emoji inside rune", char: "🎬", byteOffset: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			between := 512 + tc.byteOffset - len(tc.char) - len(marker)
			if between <= 0 {
				t.Fatalf("test marker too long to straddle boundary: between=%d", between)
			}
			stderr := strings.Repeat("b", 100) + tc.char + strings.Repeat("x", between) + marker
			trimmed := strings.TrimSpace(stderr)
			cut := len(trimmed) - 512
			if cut <= 0 || cut >= len(trimmed) || utf8.RuneStart(trimmed[cut]) {
				t.Fatalf("test setup did not place cut at continuation byte (cut=%d)", cut)
			}

			detail := exitErrorDetail(&exec.ExitError{Stderr: []byte(trimmed)})
			if !utf8.ValidString(detail) {
				t.Fatalf("exitErrorDetail(straddling %s) produced invalid UTF-8: %q", tc.name, detail)
			}
			if !strings.Contains(detail, marker) {
				t.Fatalf("exitErrorDetail(straddling %s) = %q, want trailing marker %q", tc.name, detail, marker)
			}
			if len(detail) > 512+len(" (stderr: )") {
				t.Fatalf("exitErrorDetail(straddling %s) length = %d, want <= %d", tc.name, len(detail), 512+len(" (stderr: )"))
			}
		})
	}
}

func TestExitErrorDetailRealFFmpeg(t *testing.T) {
	path, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not found in PATH")
	}

	_, runErr := exec.Command(path, "-definitely_invalid_option_revcheck").Output()
	if runErr == nil {
		t.Fatal("ffmpeg unexpectedly succeeded with an invalid option")
	}

	var exitErr *exec.ExitError
	if !errors.As(runErr, &exitErr) || len(strings.TrimSpace(string(exitErr.Stderr))) == 0 {
		t.Skipf("ffmpeg in PATH exited without stderr (e.g. missing DLL): %v", runErr)
	}

	detail := exitErrorDetail(runErr)
	if detail == "" {
		t.Fatal("exitErrorDetail(real ffmpeg failure) is empty")
	}
	if strings.ContainsAny(detail, "\r\n") {
		t.Fatalf("exitErrorDetail(real ffmpeg failure) contained raw newlines: %q", detail)
	}
	if !utf8.ValidString(detail) {
		t.Fatalf("exitErrorDetail(real ffmpeg failure) produced invalid UTF-8: %q", detail)
	}
	// Wrapper is " (stderr: " (10 bytes) plus closing ")" (1 byte), so a full
	// 512-byte tail is at most 512 + len(" (stderr: )") = 523 bytes.
	if maxLen := 512 + len(" (stderr: )"); len(detail) > maxLen {
		t.Fatalf("exitErrorDetail(real ffmpeg failure) length = %d, want <= %d", len(detail), maxLen)
	}
}
