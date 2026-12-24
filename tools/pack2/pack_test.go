package main

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestPackDirPreservesModesAndUsesDeflate(t *testing.T) {
	tmp := t.TempDir()
	srcDir := filepath.Join(tmp, "src")
	nestedDir := filepath.Join(srcDir, "ffmpeg", "bin")
	if err := os.MkdirAll(nestedDir, 0755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}

	type fileSpec struct {
		rel  string
		mode os.FileMode
		data []byte
	}
	specs := []fileSpec{
		{
			rel:  "danser",
			mode: 0755,
			data: bytes.Repeat([]byte("executable-launcher-binary-"), 64),
		},
		{
			rel:  "assets.dpak",
			mode: 0644,
			data: bytes.Repeat([]byte("packed-asset-data-"), 64),
		},
		{
			rel:  "ffmpeg/bin/ffmpeg",
			mode: 0755,
			data: bytes.Repeat([]byte("ffmpeg-binary-"), 64),
		},
	}

	wantByName := make(map[string]fileSpec, len(specs))
	for _, spec := range specs {
		p := filepath.Join(srcDir, filepath.FromSlash(spec.rel))
		if err := os.WriteFile(p, spec.data, spec.mode); err != nil {
			t.Fatalf("WriteFile(%s) failed: %v", spec.rel, err)
		}
		if err := os.Chmod(p, spec.mode); err != nil {
			t.Fatalf("Chmod(%s) failed: %v", spec.rel, err)
		}
		wantByName[spec.rel] = spec
	}

	dstZip := filepath.Join(tmp, "out.zip")
	if err := packDir(dstZip, srcDir+string(filepath.Separator)); err != nil {
		t.Fatalf("packDir failed: %v", err)
	}

	zr, err := zip.OpenReader(dstZip)
	if err != nil {
		t.Fatalf("zip.OpenReader failed: %v", err)
	}
	defer zr.Close()

	if len(zr.File) != len(specs) {
		t.Fatalf("zip entry count = %d, want %d", len(zr.File), len(specs))
	}

	for _, f := range zr.File {
		spec, ok := wantByName[f.Name]
		if !ok {
			t.Fatalf("unexpected zip entry %q", f.Name)
		}

		if f.Method != zip.Deflate {
			t.Errorf("entry %q compression method = %d, want Deflate (%d)", f.Name, f.Method, zip.Deflate)
		}

		if runtime.GOOS != "windows" {
			if gotPerm := f.Mode().Perm(); gotPerm != spec.mode {
				t.Errorf("entry %q mode perm = %#o, want %#o", f.Name, gotPerm, spec.mode)
			}
		}

		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open entry %q failed: %v", f.Name, err)
		}
		gotData, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatalf("read entry %q failed: %v", f.Name, err)
		}
		if !bytes.Equal(gotData, spec.data) {
			t.Errorf("entry %q content mismatch", f.Name)
		}
	}
}

func TestPackDirMissingSourceRemovesPartialZip(t *testing.T) {
	tmp := t.TempDir()
	dstZip := filepath.Join(tmp, "out.zip")

	err := packDir(dstZip, filepath.Join(tmp, "does-not-exist"))
	if err == nil {
		t.Fatal("packDir expected error for missing source dir, got nil")
	}

	if _, statErr := os.Stat(dstZip); !os.IsNotExist(statErr) {
		t.Errorf("expected partial zip %q to be removed, stat err = %v", dstZip, statErr)
	}
}
