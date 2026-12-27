//go:build !windows

package files

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNamedPipeCloseRemovesPipeInOwnDirectory(t *testing.T) {
	pipeDir := t.TempDir()
	otherDir := t.TempDir()

	pipe, err := NewNamedPipe(pipeDir, "")
	if err != nil {
		t.Fatalf("NewNamedPipe failed: %v", err)
	}

	pipePath := pipe.Path()
	if _, err := os.Stat(pipePath); err != nil {
		t.Fatalf("named pipe was not created: %v", err)
	}

	// Run Close from a different working directory: it must still remove the
	// FIFO inside pipeDir instead of resolving the name relative to the cwd.
	t.Chdir(otherDir)

	if err := pipe.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	if _, err := os.Stat(pipePath); !os.IsNotExist(err) {
		t.Errorf("named pipe %q still exists after Close: err=%v", pipePath, err)
	}

	entries, err := os.ReadDir(pipeDir)
	if err != nil {
		t.Fatalf("failed to read pipe dir: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("pipe dir still contains %d entry/entries after Close", len(entries))
	}

	if _, err := os.Stat(filepath.Join(otherDir, pipe.Name())); !os.IsNotExist(err) {
		t.Errorf("Close created/removed a file in the unrelated cwd: err=%v", err)
	}
}
