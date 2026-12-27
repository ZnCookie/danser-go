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
	srcDir := filepath.Join(tmp, "src")
	if err := os.MkdirAll(srcDir, 0755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	targetPath := filepath.Join(srcDir, "libreal.so.1.0")
	if err := os.WriteFile(targetPath, targetData, 0755); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	linkPath := filepath.Join(srcDir, "libreal.so.1")
	if err := os.Symlink("libreal.so.1.0", linkPath); err != nil {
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

	if len(zr.File) != 2 {
		t.Fatalf("zip entry count = %d, want 2", len(zr.File))
	}
	entries := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		entries[f.Name] = f
	}
	f, ok := entries["libreal.so.1"]
	if !ok {
		t.Fatalf("zip entries %v do not include symlink entry %q", zr.File, "libreal.so.1")
	}
	if f.Mode()&os.ModeSymlink != 0 {
		t.Errorf("entry %q should be dereferenced regular file, got mode %v", f.Name, f.Mode())
	}
	if !f.Mode().IsRegular() {
		t.Errorf("entry %q mode = %v, want regular file", f.Name, f.Mode())
	}
	if _, ok := entries["libreal.so.1.0"]; !ok {
		t.Errorf("zip entries %v do not include regular target file %q", zr.File, "libreal.so.1.0")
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

	t.Run("symlink to file outside source", func(t *testing.T) {
		tmp := t.TempDir()
		outside := filepath.Join(tmp, "outside.txt")
		if err := os.WriteFile(outside, []byte("external-secret"), 0644); err != nil {
			t.Fatalf("WriteFile outside failed: %v", err)
		}
		srcDir := filepath.Join(tmp, "src")
		if err := os.MkdirAll(srcDir, 0755); err != nil {
			t.Fatalf("MkdirAll failed: %v", err)
		}
		if err := os.Symlink(outside, filepath.Join(srcDir, "leak")); err != nil {
			t.Fatalf("Symlink failed: %v", err)
		}

		dstZip := filepath.Join(tmp, "out.zip")
		if err := packDir(dstZip, srcDir); err == nil {
			t.Fatal("packDir expected error for symlink pointing outside source, got nil")
		}
		if _, statErr := os.Stat(dstZip); !os.IsNotExist(statErr) {
			t.Errorf("expected partial zip %q to be removed, stat err = %v", dstZip, statErr)
		}
	})

	t.Run("relative symlink escaping source via intermediate link", func(t *testing.T) {
		tmp := t.TempDir()
		realDir := filepath.Join(tmp, "real")
		srcDir := filepath.Join(tmp, "src")
		if err := os.MkdirAll(realDir, 0755); err != nil {
			t.Fatalf("MkdirAll realDir failed: %v", err)
		}
		if err := os.MkdirAll(srcDir, 0755); err != nil {
			t.Fatalf("MkdirAll srcDir failed: %v", err)
		}
		if err := os.WriteFile(filepath.Join(realDir, "target.txt"), []byte("external-secret"), 0644); err != nil {
			t.Fatalf("WriteFile target failed: %v", err)
		}
		if err := os.Symlink(filepath.Join(realDir, "target.txt"), filepath.Join(srcDir, "indirect")); err != nil {
			t.Fatalf("Symlink indirect failed: %v", err)
		}
		if err := os.Symlink("indirect", filepath.Join(srcDir, "escape")); err != nil {
			t.Fatalf("Symlink escape failed: %v", err)
		}

		dstZip := filepath.Join(tmp, "out.zip")
		if err := packDir(dstZip, srcDir); err == nil {
			t.Fatal("packDir expected error for chained symlink escaping source, got nil")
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

func TestPackDirHardeningRegressions(t *testing.T) {
	t.Run("missing source does not clobber existing dst", func(t *testing.T) {
		tmp := t.TempDir()
		dstZip := filepath.Join(tmp, "existing.zip")
		want := []byte("keep-me")
		if err := os.WriteFile(dstZip, want, 0644); err != nil {
			t.Fatalf("WriteFile failed: %v", err)
		}

		if err := packDir(dstZip, filepath.Join(tmp, "missing")); err == nil {
			t.Fatal("expected error for missing source")
		}
		got, err := os.ReadFile(dstZip)
		if err != nil {
			t.Fatalf("existing dst was removed or unreadable: %v", err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("existing dst = %q, want %q", got, want)
		}
	})

	t.Run("regular file source is rejected", func(t *testing.T) {
		tmp := t.TempDir()
		srcFile := filepath.Join(tmp, "single.txt")
		if err := os.WriteFile(srcFile, []byte("hi"), 0644); err != nil {
			t.Fatalf("WriteFile failed: %v", err)
		}
		dstZip := filepath.Join(tmp, "out.zip")
		if err := packDir(dstZip, srcFile); err == nil {
			t.Fatal("expected error when srcDir is a regular file")
		}
		if _, statErr := os.Stat(dstZip); !os.IsNotExist(statErr) {
			t.Errorf("expected output zip not to be created, stat err = %v", statErr)
		}
	})

	if runtime.GOOS == "windows" {
		return
	}

	t.Run("dangling symlink dst pointing inside source is rejected", func(t *testing.T) {
		tmp := t.TempDir()
		srcDir := filepath.Join(tmp, "src")
		if err := os.MkdirAll(srcDir, 0755); err != nil {
			t.Fatalf("MkdirAll failed: %v", err)
		}
		targetInside := filepath.Join(srcDir, "new.zip")
		dstLink := filepath.Join(tmp, "dangling.zip")
		if err := os.Symlink(targetInside, dstLink); err != nil {
			t.Fatalf("Symlink failed: %v", err)
		}
		if err := packDir(dstLink, srcDir); err == nil {
			t.Fatal("expected error for dangling symlink dst targeting inside srcDir")
		}
		if _, statErr := os.Stat(targetInside); !os.IsNotExist(statErr) {
			t.Errorf("expected target inside srcDir not to be created, stat err = %v", statErr)
		}
	})

	t.Run("relative dangling symlink inside symlinked dir resolves against physical parent", func(t *testing.T) {
		tmp := t.TempDir()
		realDir := filepath.Join(tmp, "sub", "real_dir")
		srcDir := filepath.Join(tmp, "sub", "src")
		if err := os.MkdirAll(realDir, 0755); err != nil {
			t.Fatalf("MkdirAll realDir failed: %v", err)
		}
		if err := os.MkdirAll(srcDir, 0755); err != nil {
			t.Fatalf("MkdirAll srcDir failed: %v", err)
		}
		linkDir := filepath.Join(tmp, "link_dir")
		if err := os.Symlink(realDir, linkDir); err != nil {
			t.Fatalf("Symlink linkDir failed: %v", err)
		}
		dstLink := filepath.Join(linkDir, "dangling.zip")
		if err := os.Symlink(filepath.Join("..", "src", "out.zip"), dstLink); err != nil {
			t.Fatalf("Symlink dstLink failed: %v", err)
		}

		wantTarget := filepath.Join(srcDir, "out.zip")
		gotTarget, ok := resolvePathWithSymlinks(dstLink)
		if !ok {
			t.Fatalf("resolvePathWithSymlinks(%q) returned ok=false", dstLink)
		}
		if realWant, err := filepath.EvalSymlinks(srcDir); err == nil {
			wantTarget = filepath.Join(realWant, "out.zip")
		}
		if gotTarget != wantTarget {
			t.Fatalf("resolvePathWithSymlinks(%q) = %q, want %q", dstLink, gotTarget, wantTarget)
		}
		if err := packDir(dstLink, srcDir); err == nil {
			t.Fatal("expected error for relative dangling symlink resolving physically inside srcDir")
		}
		if _, statErr := os.Stat(filepath.Join(srcDir, "out.zip")); !os.IsNotExist(statErr) {
			t.Errorf("expected target inside srcDir not to be created, stat err = %v", statErr)
		}
	})

	t.Run("symlink inside source pointing to external dst is rejected", func(t *testing.T) {
		tmp := t.TempDir()
		srcDir := filepath.Join(tmp, "src")
		if err := os.MkdirAll(srcDir, 0755); err != nil {
			t.Fatalf("MkdirAll failed: %v", err)
		}
		dstZip := filepath.Join(tmp, "out.zip")
		if err := os.Symlink(dstZip, filepath.Join(srcDir, "self.zip")); err != nil {
			t.Fatalf("Symlink failed: %v", err)
		}
		if err := packDir(dstZip, srcDir); err == nil {
			t.Fatal("expected error when symlink inside srcDir points to dstFile")
		}
		if _, statErr := os.Stat(dstZip); !os.IsNotExist(statErr) {
			t.Errorf("expected partial zip to be removed, stat err = %v", statErr)
		}
	})

	t.Run("symlink loop inside source is rejected", func(t *testing.T) {
		tmp := t.TempDir()
		srcDir := filepath.Join(tmp, "src")
		if err := os.MkdirAll(srcDir, 0755); err != nil {
			t.Fatalf("MkdirAll failed: %v", err)
		}
		if err := os.Symlink(filepath.Join(srcDir, "b"), filepath.Join(srcDir, "a")); err != nil {
			t.Fatalf("Symlink a failed: %v", err)
		}
		if err := os.Symlink(filepath.Join(srcDir, "a"), filepath.Join(srcDir, "b")); err != nil {
			t.Fatalf("Symlink b failed: %v", err)
		}
		dstZip := filepath.Join(tmp, "out.zip")
		if err := packDir(dstZip, srcDir); err == nil {
			t.Fatal("expected error for symlink loop")
		}
	})

	t.Run("symlink to directory as srcDir succeeds", func(t *testing.T) {
		tmp := t.TempDir()
		realSrc := filepath.Join(tmp, "real-src")
		if err := os.MkdirAll(realSrc, 0755); err != nil {
			t.Fatalf("MkdirAll failed: %v", err)
		}
		if err := os.WriteFile(filepath.Join(realSrc, "hello.txt"), []byte("world"), 0644); err != nil {
			t.Fatalf("WriteFile failed: %v", err)
		}
		linkSrc := filepath.Join(tmp, "link-src")
		if err := os.Symlink(realSrc, linkSrc); err != nil {
			t.Fatalf("Symlink failed: %v", err)
		}
		dstZip := filepath.Join(tmp, "out.zip")
		if err := packDir(dstZip, linkSrc); err != nil {
			t.Fatalf("packDir on symlink-to-directory failed: %v", err)
		}
		zr, err := zip.OpenReader(dstZip)
		if err != nil {
			t.Fatalf("OpenReader failed: %v", err)
		}
		defer zr.Close()
		if len(zr.File) != 1 || zr.File[0].Name != "hello.txt" {
			t.Fatalf("unexpected zip entries: %+v", zr.File)
		}
	})
}
