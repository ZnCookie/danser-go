package utils

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIsPipeFile(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe failed: %v", err)
	}
	defer r.Close()
	defer w.Close()
	if !isPipeFile(r) || !isPipeFile(w) {
		t.Fatal("isPipeFile reported false for os.Pipe endpoints, want true")
	}

	regularPath := filepath.Join(t.TempDir(), "stdout.log")
	regular, err := os.Create(regularPath)
	if err != nil {
		t.Fatalf("creating regular file failed: %v", err)
	}
	defer regular.Close()
	if isPipeFile(regular) {
		t.Fatal("isPipeFile reported true for regular file, want false")
	}

	if isPipeFile(nil) {
		t.Fatal("isPipeFile reported true for nil, want false")
	}
}
