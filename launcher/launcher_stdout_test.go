package launcher

import (
	"io"
	"strings"
	"testing"
	"time"
)

func TestReadDanserOutputAcceptsLinesOver64KiB(t *testing.T) {
	longLine := strings.Repeat("a", 128*1024)
	input := longLine + "\nnext\n"

	var lines []string
	readDanserOutput(strings.NewReader(input), func(line string) {
		lines = append(lines, line)
	})

	if len(lines) != 2 {
		t.Fatalf("readDanserOutput returned %d lines, want 2", len(lines))
	}
	if lines[0] != longLine {
		t.Errorf("first line length = %d, want %d", len(lines[0]), len(longLine))
	}
	if lines[1] != "next" {
		t.Errorf("second line = %q, want %q", lines[1], "next")
	}
}

func TestReadDanserOutputDiscardsOversizedLineAndContinues(t *testing.T) {
	pr, pw := io.Pipe()

	oversized := strings.Repeat("b", 4*1024*1024+1024)
	progressLine := "Progress: 50%, Speed: 1.5x, ETA: 00:10"
	go func() {
		_, _ = pw.Write([]byte("before\n"))
		_, _ = pw.Write([]byte(oversized + "\n"))
		_, _ = pw.Write([]byte(progressLine + "\n"))
		_, _ = pw.Write([]byte("after\n"))
		_ = pw.Close()
	}()

	var lines []string
	finished := make(chan struct{})
	go func() {
		readDanserOutput(pr, func(line string) {
			lines = append(lines, line)
		})
		close(finished)
	}()

	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		_ = pr.Close()
		t.Fatal("readDanserOutput blocked instead of discarding an oversized line")
	}

	want := []string{"before", progressLine, "after"}
	if len(lines) != len(want) {
		t.Fatalf("lines = %q, want %q", lines, want)
	}
	for i := range want {
		if lines[i] != want[i] {
			t.Errorf("lines[%d] = %q, want %q", i, lines[i], want[i])
		}
	}
}

func TestReadDanserOutputDiscardsOversizedFinalLine(t *testing.T) {
	input := "before\n" + strings.Repeat("z", 4*1024*1024+1)

	var lines []string
	readDanserOutput(strings.NewReader(input), func(line string) {
		lines = append(lines, line)
	})

	if len(lines) != 1 || lines[0] != "before" {
		t.Fatalf("lines = %q, want [before]", lines)
	}
}

func TestReadDanserOutputAcceptsLineAtSizeLimit(t *testing.T) {
	line := strings.Repeat("a", 4*1024*1024)
	input := line + "\nnext\n"

	var lines []string
	readDanserOutput(strings.NewReader(input), func(l string) {
		lines = append(lines, l)
	})

	if len(lines) != 2 {
		t.Fatalf("readDanserOutput returned %d lines, want 2", len(lines))
	}
	if lines[0] != line {
		t.Errorf("first line length = %d, want %d", len(lines[0]), len(line))
	}
	if lines[1] != "next" {
		t.Errorf("second line = %q, want %q", lines[1], "next")
	}
}

func TestReadDanserOutputHandlesCRLFAtSizeLimit(t *testing.T) {
	atLimit := strings.Repeat("a", 4*1024*1024)
	nearLimit := strings.Repeat("b", 4*1024*1024-1)
	overLimit := strings.Repeat("c", 4*1024*1024+1)

	cases := []struct {
		name  string
		input string
		want  []string
	}{
		{"CRLF line at size limit", atLimit + "\r\nnext\r\n", []string{atLimit, "next"}},
		{"CRLF line over size limit", overLimit + "\r\nnext\r\n", []string{"next"}},
		{"CR split across reader chunks", nearLimit + "\r\nnext\n", []string{nearLimit, "next"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var lines []string
			readDanserOutput(strings.NewReader(tc.input), func(line string) {
				lines = append(lines, line)
			})

			if len(lines) != len(tc.want) {
				t.Fatalf("lines = %q, want %q", lines, tc.want)
			}
			for i := range tc.want {
				if lines[i] != tc.want[i] {
					t.Errorf("lines[%d] = %q, want %q", i, lines[i], tc.want[i])
				}
			}
		})
	}
}
