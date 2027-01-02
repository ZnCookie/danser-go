package app

import (
	"errors"
	"testing"
)

func TestFormatPanicLogLine(t *testing.T) {
	err := errors.New("boom")

	t.Setenv("DANSER_OPEN_SETTINGS_TOKEN", "")
	if got := formatPanicLogLine(err); got != "panic: boom" {
		t.Fatalf("formatPanicLogLine without token = %q, want %q", got, "panic: boom")
	}

	t.Setenv("DANSER_OPEN_SETTINGS_TOKEN", " child-token ")
	if got := formatPanicLogLine(err); got != "panic: token=child-token boom" {
		t.Fatalf("formatPanicLogLine with token = %q, want %q", got, "panic: token=child-token boom")
	}
}
