//go:build !windows

package files

import (
	"os"
	"path/filepath"
	"testing"
	"time"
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

func TestNamedPipeCloseUnblocksBlockedWrite(t *testing.T) {
	pipeDir := t.TempDir()

	pipe, err := NewNamedPipe(pipeDir, "")
	if err != nil {
		t.Fatalf("NewNamedPipe failed: %v", err)
	}

	pipePath := pipe.Path()
	type writeResult struct {
		n   int
		err error
	}
	writeDone := make(chan writeResult, 1)
	go func() {
		buf := make([]byte, 1024*1024)
		n, werr := pipe.Write(buf)
		writeDone <- writeResult{n: n, err: werr}
	}()

	// Give the writer time to fill the pipe buffer and block before Close so
	// the n > 0 assertion below tests an actually blocked writer.
	time.Sleep(300 * time.Millisecond)

	if err := pipe.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	select {
	case res := <-writeDone:
		if res.err == nil {
			t.Fatal("Write succeeded unexpectedly after pipe Close")
		}
		// The writer must have filled the pipe and blocked in Poll before
		// Close ran. A scheduling delay that lets Close win first would make
		// Write fail immediately with n == 0 and falsely pass.
		if res.n <= 0 {
			t.Fatalf("Write returned n=%d, want > 0; Close likely ran before the pipe filled", res.n)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Write remained blocked after NamedPipe.Close")
	}

	if _, err := os.Stat(pipePath); !os.IsNotExist(err) {
		t.Errorf("named pipe %q still exists after Close: err=%v", pipePath, err)
	}
}
