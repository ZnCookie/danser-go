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

func TestPackDirDereferencesSymlinkToFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks may require elevated privileges on Windows")
	}

	tmp := t.TempDir()
	targetData := []byte("real-library-bytes")
	targetPath := filepath.Join(tmp, "libreal.so.1.0")
	if err := os.WriteFile(targetPath, targetData, 0755); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	srcDir := filepath.Join(tmp, "src")
	if err := os.MkdirAll(srcDir, 0755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	linkPath := filepath.Join(srcDir, "libreal.so.1")
	if err := os.Symlink(targetPath, linkPath); err != nil {
		t.Fatalf("Symlink failed: %v", err)
	}

	dstZip := filepath.Join(tmp, "out.zip")
	if err := packDir(dstZip, srcDir); err != nil {
		t.Fatalf("packDir failed: %v", err)
	}

	zr, err := zip.OpenReader(dstZip)
	if err != nil {
		t.Fatalf("zip.OpenReader failed: %v", err)
	}
	defer zr.Close()

	if len(zr.File) != 1 {
		t.Fatalf("zip entry count = %d, want 1", len(zr.File))
	}
	f := zr.File[0]
	if f.Name != "libreal.so.1" {
		t.Errorf("entry name = %q, want %q", f.Name, "libreal.so.1")
	}
	if f.Mode()&os.ModeSymlink != 0 {
		t.Errorf("entry %q should be dereferenced regular file, got mode %v", f.Name, f.Mode())
	}
	if !f.Mode().IsRegular() {
		t.Errorf("entry %q mode = %v, want regular file", f.Name, f.Mode())
	}

	rc, err := f.Open()
	if err != nil {
		t.Fatalf("open entry failed: %v", err)
	}
	got, err := io.ReadAll(rc)
	rc.Close()
	if err != nil {
		t.Fatalf("read entry failed: %v", err)
	}
	if !bytes.Equal(got, targetData) {
		t.Errorf("entry content = %q, want %q", got, targetData)
	}
}

func TestPackDirRejectsBadSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks may require elevated privileges on Windows")
	}

	t.Run("broken symlink", func(t *testing.T) {
		tmp := t.TempDir()
		srcDir := filepath.Join(tmp, "src")
		if err := os.MkdirAll(srcDir, 0755); err != nil {
			t.Fatalf("MkdirAll failed: %v", err)
		}
		if err := os.Symlink(filepath.Join(tmp, "missing-target"), filepath.Join(srcDir, "broken")); err != nil {
			t.Fatalf("Symlink failed: %v", err)
		}

		dstZip := filepath.Join(tmp, "out.zip")
		if err := packDir(dstZip, srcDir); err == nil {
			t.Fatal("packDir expected error for broken symlink, got nil")
		}
		if _, statErr := os.Stat(dstZip); !os.IsNotExist(statErr) {
			t.Errorf("expected partial zip %q to be removed, stat err = %v", dstZip, statErr)
		}
	})

	t.Run("symlink to directory", func(t *testing.T) {
		tmp := t.TempDir()
		extDir := filepath.Join(tmp, "extdir")
		srcDir := filepath.Join(tmp, "src")
		if err := os.MkdirAll(extDir, 0755); err != nil {
			t.Fatalf("MkdirAll failed: %v", err)
		}
		if err := os.MkdirAll(srcDir, 0755); err != nil {
			t.Fatalf("MkdirAll failed: %v", err)
		}
		if err := os.Symlink(extDir, filepath.Join(srcDir, "dirlink")); err != nil {
			t.Fatalf("Symlink failed: %v", err)
		}

		dstZip := filepath.Join(tmp, "out.zip")
		if err := packDir(dstZip, srcDir); err == nil {
			t.Fatal("packDir expected error for symlink to directory, got nil")
		}
		if _, statErr := os.Stat(dstZip); !os.IsNotExist(statErr) {
			t.Errorf("expected partial zip %q to be removed, stat err = %v", dstZip, statErr)
		}
	})
}

func TestPackDirRejectsOutputInsideSource(t *testing.T) {
	tmp := t.TempDir()
	srcDir := filepath.Join(tmp, "src")
	nestedDir := filepath.Join(srcDir, "sub")
	if err := os.MkdirAll(nestedDir, 0755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "a.txt"), []byte("hello"), 0644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	cases := []struct {
		name string
		dst  string
	}{
		{name: "equal to source dir", dst: srcDir},
		{name: "direct child", dst: filepath.Join(srcDir, "out.zip")},
		{name: "nested child", dst: filepath.Join(nestedDir, "out.zip")},
	}

	if runtime.GOOS != "windows" {
		linkToSrc := filepath.Join(tmp, "src-link")
		if err := os.Symlink(srcDir, linkToSrc); err == nil {
			cases = append(cases, struct {
				name string
				dst  string
			}{name: "via symlink parent", dst: filepath.Join(linkToSrc, "via-link.zip")})
		}
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := packDir(tc.dst, srcDir); err == nil {
				t.Fatalf("packDir(%q, %q) expected error, got nil", tc.dst, srcDir)
			}
			if tc.dst != srcDir {
				if _, statErr := os.Stat(tc.dst); !os.IsNotExist(statErr) {
					t.Errorf("expected output %q not to be created, stat err = %v", tc.dst, statErr)
				}
			}
		})
	}
}
