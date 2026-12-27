package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type testZipEntry struct {
	name    string
	content string
	mode    os.FileMode
}

func buildTestZipEntries(t *testing.T, entries []testZipEntry) *zip.Reader {
	t.Helper()

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, entry := range entries {
		var (
			w   io.Writer
			err error
		)
		if entry.mode != 0 {
			hdr := &zip.FileHeader{Name: entry.name}
			hdr.SetMode(entry.mode)
			w, err = zw.CreateHeader(hdr)
		} else {
			w, err = zw.Create(entry.name)
		}
		if err != nil {
			t.Fatalf("Create(%s): %v", entry.name, err)
		}
		if !strings.HasSuffix(entry.name, "/") {
			if _, err := io.WriteString(w, entry.content); err != nil {
				t.Fatalf("Write(%s): %v", entry.name, err)
			}
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("Close zip: %v", err)
	}

	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatalf("NewReader: %v", err)
	}
	return zr
}

func buildTestZip(t *testing.T, entries map[string]string) *zip.Reader {
	t.Helper()

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("Create(%s): %v", name, err)
		}
		if !strings.HasSuffix(name, "/") {
			if _, err := io.WriteString(w, content); err != nil {
				t.Fatalf("Write(%s): %v", name, err)
			}
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("Close zip: %v", err)
	}

	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatalf("NewReader: %v", err)
	}
	return zr
}

func assertDirEntries(t *testing.T, dir string, want ...string) {
	t.Helper()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", dir, err)
	}
	got := make([]string, 0, len(entries))
	for _, entry := range entries {
		got = append(got, entry.Name())
	}
	if len(got) != len(want) {
		t.Fatalf("ReadDir(%s) = %v, want %v", dir, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ReadDir(%s) = %v, want %v", dir, got, want)
		}
	}
}

func assertNoInstallTempDirs(t *testing.T, targetDir string) {
	t.Helper()

	entries, err := os.ReadDir(targetDir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", targetDir, err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, "ffmpeg-staging-") || strings.HasPrefix(name, "ffmpeg-backup-") {
			t.Errorf("unexpected temporary install directory %q left in %s", name, targetDir)
		}
	}
}

func TestArchiveNameForOS(t *testing.T) {
	if got := archiveNameForOS("linux"); got != "ffmpeg-n8.1-latest-linux64-gpl-shared-8.1" {
		t.Errorf("archiveNameForOS(linux) = %q", got)
	}
	if got := archiveNameForOS("windows"); got != "ffmpeg-n8.1-latest-win64-gpl-shared-8.1" {
		t.Errorf("archiveNameForOS(windows) = %q", got)
	}
}

func TestDownloadStatusCheck(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("zip-bytes"))
		default:
			http.Error(w, "Not Found", http.StatusNotFound)
		}
	}))
	defer srv.Close()

	if f, err := download(srv.URL + "/missing"); err == nil {
		f.Close()
		os.Remove(f.Name())
		t.Fatal("expected error for HTTP 404, got nil")
	} else if !strings.Contains(err.Error(), "404") {
		t.Errorf("expected 404 in error, got %v", err)
	}

	f, err := download(srv.URL + "/ok")
	if err != nil {
		t.Fatalf("download(/ok) unexpected error: %v", err)
	}
	defer func() {
		f.Close()
		os.Remove(f.Name())
	}()

	got, err := io.ReadAll(f)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if string(got) != "zip-bytes" {
		t.Errorf("downloaded %q, want %q", string(got), "zip-bytes")
	}
}

func TestDownloadTimeout(t *testing.T) {
	orig := downloadTimeout
	downloadTimeout = 50 * time.Millisecond
	t.Cleanup(func() { downloadTimeout = orig })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()

	f, err := download(srv.URL + "/slow")
	if err == nil {
		f.Close()
		os.Remove(f.Name())
		t.Fatal("expected timeout error from download, got nil")
	}
}

func TestUnpackArchiveLinuxDottedSoname(t *testing.T) {
	zr := buildTestZip(t, map[string]string{
		"ffmpeg-n8.1-latest-linux64-gpl-shared-8.1/bin/ffmpeg":              "ffmpeg-bin",
		"ffmpeg-n8.1-latest-linux64-gpl-shared-8.1/lib/libfoo.bar.so":       "skip-unversioned",
		"ffmpeg-n8.1-latest-linux64-gpl-shared-8.1/lib/libfoo.bar.so.1":     "keep-dotted-soname",
		"ffmpeg-n8.1-latest-linux64-gpl-shared-8.1/lib/libfoo.bar.so.1.2.3": "skip-fullver",
	})

	tmp := t.TempDir()
	if err := unpackArchive(zr, tmp, "linux"); err != nil {
		t.Fatalf("unpackArchive(linux): %v", err)
	}

	got, err := os.ReadFile(filepath.Join(tmp, "ffmpeg", "lib", "libfoo.bar.so.1"))
	if err != nil {
		t.Fatalf("expected libfoo.bar.so.1 to be unpacked: %v", err)
	}
	if string(got) != "keep-dotted-soname" {
		t.Errorf("libfoo.bar.so.1 = %q, want %q", string(got), "keep-dotted-soname")
	}

	for _, skipped := range []string{
		"ffmpeg/lib/libfoo.bar.so",
		"ffmpeg/lib/libfoo.bar.so.1.2.3",
	} {
		if _, err := os.Stat(filepath.Join(tmp, filepath.FromSlash(skipped))); !os.IsNotExist(err) {
			t.Errorf("expected %s to be skipped, stat err = %v", skipped, err)
		}
	}
}

func TestUnpackArchiveLinux(t *testing.T) {
	zr := buildTestZip(t, map[string]string{
		"ffmpeg-n8.1-latest-linux64-gpl-shared-8.1/bin/":                     "",
		"ffmpeg-n8.1-latest-linux64-gpl-shared-8.1/bin/ffmpeg":               "ffmpeg-bin",
		"ffmpeg-n8.1-latest-linux64-gpl-shared-8.1/bin/ffprobe":              "ffprobe-bin",
		"ffmpeg-n8.1-latest-linux64-gpl-shared-8.1/lib/libavcodec.so":        "skip-unversioned",
		"ffmpeg-n8.1-latest-linux64-gpl-shared-8.1/lib/libavcodec.so.62":     "keep-soname",
		"ffmpeg-n8.1-latest-linux64-gpl-shared-8.1/lib/libavcodec.so.62.1.0": "skip-fullver",
		"ffmpeg-n8.1-latest-linux64-gpl-shared-8.1/doc/readme.txt":           "skip-doc",
	})

	tmp := t.TempDir()
	if err := unpackArchive(zr, tmp, "linux"); err != nil {
		t.Fatalf("unpackArchive(linux): %v", err)
	}

	for rel, want := range map[string]string{
		"ffmpeg/bin/ffmpeg":           "ffmpeg-bin",
		"ffmpeg/bin/ffprobe":          "ffprobe-bin",
		"ffmpeg/lib/libavcodec.so.62": "keep-soname",
	} {
		data, err := os.ReadFile(filepath.Join(tmp, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("expected unpacked file %s: %v", rel, err)
		}
		if string(data) != want {
			t.Errorf("%s = %q, want %q", rel, string(data), want)
		}
	}

	for _, skipped := range []string{
		"ffmpeg/lib/libavcodec.so",
		"ffmpeg/lib/libavcodec.so.62.1.0",
	} {
		if _, err := os.Stat(filepath.Join(tmp, filepath.FromSlash(skipped))); !os.IsNotExist(err) {
			t.Errorf("expected %s to be skipped, stat err = %v", skipped, err)
		}
	}
}

func TestUnpackArchiveWindows(t *testing.T) {
	zr := buildTestZip(t, map[string]string{
		"ffmpeg-n8.1.3-custom-win64-gpl-shared-8.1/bin/ffmpeg.exe":     "ffmpeg-exe",
		"ffmpeg-n8.1.3-custom-win64-gpl-shared-8.1/bin/avcodec-62.dll": "dll-bytes",
	})

	tmp := t.TempDir()
	if err := unpackArchive(zr, tmp, "windows"); err != nil {
		t.Fatalf("unpackArchive(windows): %v", err)
	}

	for rel, want := range map[string]string{
		"ffmpeg/ffmpeg.exe":     "ffmpeg-exe",
		"ffmpeg/avcodec-62.dll": "dll-bytes",
	} {
		data, err := os.ReadFile(filepath.Join(tmp, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("expected unpacked file %s: %v", rel, err)
		}
		if string(data) != want {
			t.Errorf("%s = %q, want %q", rel, string(data), want)
		}
	}
}

func TestUnpackArchiveEmptyFails(t *testing.T) {
	zr := buildTestZip(t, map[string]string{
		"unexpected/readme.txt": "hello",
	})

	if err := unpackArchive(zr, t.TempDir(), "linux"); err == nil {
		t.Fatal("expected error when no binaries are unpacked, got nil")
	}
}

func TestUnpackArchiveLinuxRequiresLibs(t *testing.T) {
	zr := buildTestZip(t, map[string]string{
		"ffmpeg-n8.1/bin/ffmpeg":               "ffmpeg-bin",
		"ffmpeg-n8.1/lib/libavcodec.so":        "skip-unversioned",
		"ffmpeg-n8.1/lib/libavcodec.so.62.1.0": "skip-fullver",
	})

	err := unpackArchive(zr, t.TempDir(), "linux")
	if err == nil {
		t.Fatal("expected error when no shared libraries are unpacked on linux, got nil")
	}
	if !strings.Contains(err.Error(), "shared libraries") {
		t.Errorf("error = %q, want substring %q", err.Error(), "shared libraries")
	}
}

func TestUnpackArchiveSymlinkResolution(t *testing.T) {
	const top = "ffmpeg-n8.1-latest-linux64-gpl-shared-8.1/"
	tests := []struct {
		name    string
		entries []testZipEntry
		want    map[string]string
		skipped []string
	}{
		{
			name: "single-hop lib symlink before target",
			entries: []testZipEntry{
				{name: top + "lib/libavcodec.so.62", content: "libavcodec.so.62.28.103", mode: os.ModeSymlink | 0777},
				{name: top + "lib/libavcodec.so", content: "broken-skipped-link.so", mode: os.ModeSymlink | 0777},
				{name: top + "lib/libavcodec.so.62.28.103", content: "REAL-ELF-AVCODEC", mode: 0755},
				{name: top + "bin/ffmpeg", content: "ffmpeg-bin", mode: 0755},
			},
			want: map[string]string{
				"ffmpeg/bin/ffmpeg":           "ffmpeg-bin",
				"ffmpeg/lib/libavcodec.so.62": "REAL-ELF-AVCODEC",
			},
			skipped: []string{
				"ffmpeg/lib/libavcodec.so",
				"ffmpeg/lib/libavcodec.so.62.28.103",
			},
		},
		{
			name: "multi-hop lib and bin symlinks before targets",
			entries: []testZipEntry{
				{name: top + "lib/libavutil.so.60", content: "libavutil.so", mode: os.ModeSymlink | 0777},
				{name: top + "lib/libavutil.so", content: "./libavutil.so.60.26.103", mode: os.ModeSymlink | 0777},
				{name: top + "bin/ffprobe", content: "ffprobe-alias", mode: os.ModeSymlink | 0777},
				{name: top + "bin/ffprobe-alias", content: "../share/ffprobe-real", mode: os.ModeSymlink | 0777},
				{name: top + "lib/libavutil.so.60.26.103", content: "REAL-ELF-AVUTIL", mode: 0755},
				{name: top + "share/ffprobe-real", content: "REAL-FFPROBE", mode: 0755},
			},
			want: map[string]string{
				"ffmpeg/bin/ffprobe":         "REAL-FFPROBE",
				"ffmpeg/lib/libavutil.so.60": "REAL-ELF-AVUTIL",
			},
			skipped: []string{
				"ffmpeg/lib/libavutil.so",
				"ffmpeg/lib/libavutil.so.60.26.103",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			zr := buildTestZipEntries(t, tc.entries)
			tmp := t.TempDir()
			if err := unpackArchive(zr, tmp, "linux"); err != nil {
				t.Fatalf("unpackArchive(linux): %v", err)
			}

			for rel, want := range tc.want {
				full := filepath.Join(tmp, filepath.FromSlash(rel))
				info, err := os.Lstat(full)
				if err != nil {
					t.Fatalf("Lstat(%s): %v", rel, err)
				}
				if !info.Mode().IsRegular() {
					t.Fatalf("%s mode = %v, want regular file", rel, info.Mode())
				}
				data, err := os.ReadFile(full)
				if err != nil {
					t.Fatalf("ReadFile(%s): %v", rel, err)
				}
				if string(data) != want {
					t.Errorf("%s = %q, want %q", rel, string(data), want)
				}
			}

			for _, rel := range tc.skipped {
				full := filepath.Join(tmp, filepath.FromSlash(rel))
				if _, err := os.Lstat(full); !os.IsNotExist(err) {
					t.Errorf("expected %s to be skipped, lstat err = %v", rel, err)
				}
			}
		})
	}
}

func TestUnpackArchiveSymlinkRejections(t *testing.T) {
	const top = "ffmpeg-n8.1/"

	chainEntries := func(hops int) []testZipEntry {
		entries := make([]testZipEntry, 0, hops+2)
		entries = append(entries, testZipEntry{name: top + "bin/ffmpeg", content: "ffmpeg-bin", mode: 0755})
		for i := 0; i < hops; i++ {
			name := fmt.Sprintf("%slib/libavcodec.so.%d", top, i)
			if i == 0 {
				name = top + "lib/libavcodec.so.62"
			}
			target := fmt.Sprintf("libavcodec.so.%d", i+1)
			if i == hops-1 {
				target = "libavcodec.so.62.28.103"
			}
			entries = append(entries, testZipEntry{name: name, content: target, mode: os.ModeSymlink | 0777})
		}
		entries = append(entries, testZipEntry{name: top + "lib/libavcodec.so.62.28.103", content: "REAL-ELF", mode: 0755})
		return entries
	}

	tests := []struct {
		name    string
		entries []testZipEntry
		wantErr string
	}{
		{
			name: "missing target",
			entries: []testZipEntry{
				{name: top + "bin/ffmpeg", content: "ffmpeg-bin", mode: 0755},
				{name: top + "lib/libavcodec.so.62", content: "libavcodec.so.62.28.103", mode: os.ModeSymlink | 0777},
			},
			wantErr: "not found",
		},
		{
			name: "absolute posix target",
			entries: []testZipEntry{
				{name: top + "bin/ffmpeg", content: "ffmpeg-bin", mode: 0755},
				{name: top + "lib/libavcodec.so.62", content: "/etc/passwd", mode: os.ModeSymlink | 0777},
			},
			wantErr: "absolute",
		},
		{
			name: "absolute backslash target",
			entries: []testZipEntry{
				{name: top + "bin/ffmpeg", content: "ffmpeg-bin", mode: 0755},
				{name: top + "lib/libavcodec.so.62", content: `\etc\passwd`, mode: os.ModeSymlink | 0777},
			},
			wantErr: "absolute",
		},
		{
			name: "escaping archive root from lib",
			entries: []testZipEntry{
				{name: top + "bin/ffmpeg", content: "ffmpeg-bin", mode: 0755},
				{name: top + "lib/libavcodec.so.62", content: "../../../etc/passwd", mode: os.ModeSymlink | 0777},
			},
			wantErr: "escapes archive root",
		},
		{
			name: "escaping archive root from bin",
			entries: []testZipEntry{
				{name: top + "bin/ffmpeg", content: "../../../bin/sh", mode: os.ModeSymlink | 0777},
			},
			wantErr: "escapes archive root",
		},
		{
			name: "self loop",
			entries: []testZipEntry{
				{name: top + "bin/ffmpeg", content: "ffmpeg-bin", mode: 0755},
				{name: top + "lib/libavcodec.so.62", content: "libavcodec.so.62", mode: os.ModeSymlink | 0777},
			},
			wantErr: "loop",
		},
		{
			name: "two-node loop",
			entries: []testZipEntry{
				{name: top + "bin/ffmpeg", content: "ffmpeg-bin", mode: 0755},
				{name: top + "lib/libavcodec.so.62", content: "libavcodec.so", mode: os.ModeSymlink | 0777},
				{name: top + "lib/libavcodec.so", content: "libavcodec.so.62", mode: os.ModeSymlink | 0777},
			},
			wantErr: "loop",
		},
		{
			name:    "too many symlink hops",
			entries: chainEntries(maxSymlinkHops + 1),
			wantErr: "too many symlink hops",
		},
		{
			name: "empty target",
			entries: []testZipEntry{
				{name: top + "bin/ffmpeg", content: "ffmpeg-bin", mode: 0755},
				{name: top + "lib/libavcodec.so.62", content: "", mode: os.ModeSymlink | 0777},
			},
			wantErr: "empty symlink target",
		},
		{
			name: "nul byte in target",
			entries: []testZipEntry{
				{name: top + "bin/ffmpeg", content: "ffmpeg-bin", mode: 0755},
				{name: top + "lib/libavcodec.so.62", content: "libavcodec.so.62.28.103\x00evil", mode: os.ModeSymlink | 0777},
			},
			wantErr: "NUL byte",
		},
		{
			name: "oversized target",
			entries: []testZipEntry{
				{name: top + "bin/ffmpeg", content: "ffmpeg-bin", mode: 0755},
				{name: top + "lib/libavcodec.so.62", content: strings.Repeat("a", maxSymlinkTargetLen+1), mode: os.ModeSymlink | 0777},
			},
			wantErr: "exceeds",
		},
		{
			name: "symlink to directory",
			entries: []testZipEntry{
				{name: top + "bin/ffmpeg", content: "ffmpeg-bin", mode: 0755},
				{name: top + "lib/subdir/", content: "", mode: os.ModeDir | 0755},
				{name: top + "lib/libavcodec.so.62", content: "subdir", mode: os.ModeSymlink | 0777},
			},
			wantErr: "not a regular file",
		},
		{
			name: "symlink to named pipe",
			entries: []testZipEntry{
				{name: top + "bin/ffmpeg", content: "ffmpeg-bin", mode: 0755},
				{name: top + "lib/libavcodec.so.62.28.103", content: "", mode: os.ModeNamedPipe | 0644},
				{name: top + "lib/libavcodec.so.62", content: "libavcodec.so.62.28.103", mode: os.ModeSymlink | 0777},
			},
			wantErr: "not a regular file",
		},
		{
			name: "direct non-regular bin entry",
			entries: []testZipEntry{
				{name: top + "bin/ffmpeg", content: "", mode: os.ModeNamedPipe | 0644},
			},
			wantErr: "not a regular file",
		},
		{
			name: "direct non-regular lib entry",
			entries: []testZipEntry{
				{name: top + "bin/ffmpeg", content: "ffmpeg-bin", mode: 0755},
				{name: top + "lib/libavcodec.so.62", content: "", mode: os.ModeNamedPipe | 0644},
			},
			wantErr: "not a regular file",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			zr := buildTestZipEntries(t, tc.entries)
			err := unpackArchive(zr, t.TempDir(), "linux")
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error = %q, want substring %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestDownloadSizeLimitAndSHA256(t *testing.T) {
	payload := []byte("0123456789abcdef")
	sum := sha256.Sum256(payload)
	wantHex := hex.EncodeToString(sum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	t.Run("exceeding maxDownloadBytes fails", func(t *testing.T) {
		orig := maxDownloadBytes
		maxDownloadBytes = 8
		t.Cleanup(func() { maxDownloadBytes = orig })
		t.Setenv("FFMPEG_ARCHIVE_SHA256", "")

		if _, err := download(srv.URL); err == nil || !strings.Contains(err.Error(), "exceeds maximum size") {
			t.Fatalf("download error = %v, want size limit error", err)
		}
	})

	t.Run("matching sha256 succeeds", func(t *testing.T) {
		t.Setenv("FFMPEG_ARCHIVE_SHA256", strings.ToUpper(wantHex))

		f, err := download(srv.URL)
		if err != nil {
			t.Fatalf("download failed: %v", err)
		}
		defer func() {
			_ = f.Close()
			_ = os.Remove(f.Name())
		}()
		got, err := io.ReadAll(f)
		if err != nil {
			t.Fatalf("ReadAll failed: %v", err)
		}
		if !bytes.Equal(got, payload) {
			t.Errorf("downloaded = %q, want %q", got, payload)
		}
	})

	t.Run("mismatched sha256 fails", func(t *testing.T) {
		t.Setenv("FFMPEG_ARCHIVE_SHA256", "deadbeef")

		if _, err := download(srv.URL); err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
			t.Fatalf("download error = %v, want sha256 mismatch error", err)
		}
	})
}

func TestUnpackHardening(t *testing.T) {
	t.Run("cleans leading dot-slash and duplicate slashes", func(t *testing.T) {
		zr := buildTestZip(t, map[string]string{
			"./ffmpeg-n8.1//bin/ffmpeg":           "ffmpeg-bin",
			"./ffmpeg-n8.1//lib/libavcodec.so.62": "avcodec-bytes",
		})
		tmp := t.TempDir()
		if err := unpackArchive(zr, tmp, "linux"); err != nil {
			t.Fatalf("unpackArchive failed: %v", err)
		}
		if data, err := os.ReadFile(filepath.Join(tmp, "ffmpeg", "bin", "ffmpeg")); err != nil || string(data) != "ffmpeg-bin" {
			t.Fatalf("unexpected ffmpeg binary: data=%q err=%v", data, err)
		}
	})

	t.Run("windows requires at least one exe", func(t *testing.T) {
		zr := buildTestZip(t, map[string]string{
			"ffmpeg-n8.1/bin/avcodec-62.dll": "dll-only",
		})
		if err := unpackArchive(zr, t.TempDir(), "windows"); err == nil || !strings.Contains(err.Error(), "executable") {
			t.Fatalf("expected missing executable error, got %v", err)
		}
	})

	t.Run("exceeding maxUnpackEntryBytes removes partial file", func(t *testing.T) {
		orig := maxUnpackEntryBytes
		maxUnpackEntryBytes = 4
		t.Cleanup(func() { maxUnpackEntryBytes = orig })

		zr := buildTestZip(t, map[string]string{
			"ffmpeg-n8.1/bin/ffmpeg":           "0123456789",
			"ffmpeg-n8.1/lib/libavcodec.so.62": "ok",
		})
		tmp := t.TempDir()
		if err := unpackArchive(zr, tmp, "linux"); err == nil || !strings.Contains(err.Error(), "exceeds maximum unpacked size") {
			t.Fatalf("expected unpacked size limit error, got %v", err)
		}
		dst := filepath.Join(tmp, "ffmpeg", "bin", "ffmpeg")
		if _, statErr := os.Stat(dst); !os.IsNotExist(statErr) {
			t.Errorf("expected partial file %q to be removed, stat err = %v", dst, statErr)
		}
		assertNoInstallTempDirs(t, tmp)
	})
}

func TestUnpackArchiveReplacesExistingTarget(t *testing.T) {
	zr := buildTestZip(t, map[string]string{
		"ffmpeg-n8.1/bin/ffmpeg":           "new-ffmpeg",
		"ffmpeg-n8.1/lib/libavcodec.so.62": "new-libavcodec",
	})

	tmp := t.TempDir()
	rootDir := filepath.Join(tmp, "ffmpeg")
	binDir := filepath.Join(rootDir, "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	dst := filepath.Join(binDir, "ffmpeg")
	if err := os.WriteFile(dst, []byte("old-ffmpeg"), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := os.WriteFile(filepath.Join(rootDir, "stale.txt"), []byte("stale"), 0644); err != nil {
		t.Fatalf("WriteFile stale: %v", err)
	}

	if err := unpackArchive(zr, tmp, "linux"); err != nil {
		t.Fatalf("unpackArchive(linux): %v", err)
	}

	data, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", dst, err)
	}
	if string(data) != "new-ffmpeg" {
		t.Errorf("ffmpeg content = %q, want %q", string(data), "new-ffmpeg")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(dst)
		if err != nil {
			t.Fatalf("Stat(%s): %v", dst, err)
		}
		if perm := info.Mode().Perm(); perm != 0755 {
			t.Errorf("ffmpeg mode = %o, want %o", perm, 0755)
		}
	}

	assertDirEntries(t, tmp, "ffmpeg")
	assertDirEntries(t, rootDir, "bin", "lib")
	assertDirEntries(t, binDir, "ffmpeg")
	assertDirEntries(t, filepath.Join(tmp, "ffmpeg", "lib"), "libavcodec.so.62")
}

func TestUnpackArchiveFailurePreservesExistingTarget(t *testing.T) {
	orig := maxUnpackEntryBytes
	maxUnpackEntryBytes = 4
	t.Cleanup(func() { maxUnpackEntryBytes = orig })

	zr := buildTestZipEntries(t, []testZipEntry{
		{name: "ffmpeg-n8.1/bin/ffmpeg", content: "new!", mode: 0755},
		{name: "ffmpeg-n8.1/lib/libavcodec.so.62", content: "0123456789", mode: 0755},
	})

	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "ffmpeg", "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	libDir := filepath.Join(tmp, "ffmpeg", "lib")
	if err := os.MkdirAll(libDir, 0755); err != nil {
		t.Fatalf("MkdirAll lib: %v", err)
	}
	dst := filepath.Join(binDir, "ffmpeg")
	if err := os.WriteFile(dst, []byte("old-ffmpeg"), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	oldLib := filepath.Join(libDir, "libavcodec.so.62")
	if err := os.WriteFile(oldLib, []byte("old-lib"), 0644); err != nil {
		t.Fatalf("WriteFile oldLib: %v", err)
	}

	err := unpackArchive(zr, tmp, "linux")
	if err == nil {
		t.Fatal("expected unpacked size limit error, got nil")
	}
	if !strings.Contains(err.Error(), "exceeds maximum unpacked size") {
		t.Errorf("error = %q, want substring %q", err.Error(), "exceeds maximum unpacked size")
	}

	data, readErr := os.ReadFile(dst)
	if readErr != nil {
		t.Fatalf("ReadFile(%s): %v", dst, readErr)
	}
	if string(data) != "old-ffmpeg" {
		t.Errorf("existing file content = %q, want %q", string(data), "old-ffmpeg")
	}
	if runtime.GOOS != "windows" {
		info, statErr := os.Stat(dst)
		if statErr != nil {
			t.Fatalf("Stat(%s): %v", dst, statErr)
		}
		if perm := info.Mode().Perm(); perm != 0644 {
			t.Errorf("existing file mode = %o, want %o", perm, 0644)
		}
	}
	libData, readErr := os.ReadFile(oldLib)
	if readErr != nil {
		t.Fatalf("ReadFile(%s): %v", oldLib, readErr)
	}
	if string(libData) != "old-lib" {
		t.Errorf("existing lib content = %q, want %q", string(libData), "old-lib")
	}
	assertDirEntries(t, binDir, "ffmpeg")
	assertDirEntries(t, libDir, "libavcodec.so.62")
	assertDirEntries(t, tmp, "ffmpeg")
	assertNoInstallTempDirs(t, tmp)
}

func TestUnpackArchiveInstallFailureKeepsExistingTarget(t *testing.T) {
	zr := buildTestZip(t, map[string]string{
		"ffmpeg-n8.1/bin/ffmpeg":           "new-ffmpeg",
		"ffmpeg-n8.1/lib/libavcodec.so.62": "new-libavcodec",
	})

	tests := []struct {
		name string
		fail func(targetRoot, oldPath, newPath string) bool
	}{
		{
			name: "occupied existing directory",
			fail: func(targetRoot, oldPath, _ string) bool {
				return oldPath == targetRoot
			},
		},
		{
			name: "staged directory rename fails",
			fail: func(_, oldPath, _ string) bool {
				return strings.HasPrefix(filepath.Base(oldPath), "ffmpeg-staging-")
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			targetRoot := filepath.Join(tmp, "ffmpeg")
			binDir := filepath.Join(targetRoot, "bin")
			libDir := filepath.Join(targetRoot, "lib")
			if err := os.MkdirAll(binDir, 0755); err != nil {
				t.Fatalf("MkdirAll: %v", err)
			}
			if err := os.MkdirAll(libDir, 0755); err != nil {
				t.Fatalf("MkdirAll lib: %v", err)
			}
			oldBin := filepath.Join(binDir, "ffmpeg")
			oldLib := filepath.Join(libDir, "libavcodec.so.62")
			if err := os.WriteFile(oldBin, []byte("old-ffmpeg"), 0644); err != nil {
				t.Fatalf("WriteFile: %v", err)
			}
			if err := os.WriteFile(oldLib, []byte("old-lib"), 0644); err != nil {
				t.Fatalf("WriteFile: %v", err)
			}

			orig := renameInstallPath
			renameInstallPath = func(oldPath, newPath string) error {
				if tc.fail(targetRoot, oldPath, newPath) {
					return fmt.Errorf("simulated rename failure")
				}
				return orig(oldPath, newPath)
			}
			t.Cleanup(func() { renameInstallPath = orig })

			err := unpackArchive(zr, tmp, "linux")
			if err == nil {
				t.Fatal("expected install failure, got nil")
			}
			if !strings.Contains(err.Error(), "simulated rename failure") {
				t.Errorf("error = %q, want substring %q", err.Error(), "simulated rename failure")
			}

			for path, want := range map[string]string{
				oldBin: "old-ffmpeg",
				oldLib: "old-lib",
			} {
				data, readErr := os.ReadFile(path)
				if readErr != nil {
					t.Fatalf("ReadFile(%s): %v", path, readErr)
				}
				if string(data) != want {
					t.Errorf("%s content = %q, want %q", path, string(data), want)
				}
			}
			assertDirEntries(t, tmp, "ffmpeg")
			assertDirEntries(t, binDir, "ffmpeg")
			assertDirEntries(t, libDir, "libavcodec.so.62")
			assertNoInstallTempDirs(t, tmp)
		})
	}
}

func TestUnpackArchiveBackupRemoveFailureStillSucceeds(t *testing.T) {
	zr := buildTestZip(t, map[string]string{
		"ffmpeg-n8.1/bin/ffmpeg":           "new-ffmpeg",
		"ffmpeg-n8.1/lib/libavcodec.so.62": "new-libavcodec",
	})

	tmp := t.TempDir()
	rootDir := filepath.Join(tmp, "ffmpeg")
	binDir := filepath.Join(rootDir, "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "ffmpeg"), []byte("old-ffmpeg"), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	origRemove := removeBackupDir
	removeBackupDir = func(path string) error {
		if !strings.HasPrefix(filepath.Base(path), "ffmpeg-backup-") {
			return fmt.Errorf("unexpected backup path %q", path)
		}
		return fmt.Errorf("simulated backup removal failure")
	}
	t.Cleanup(func() { removeBackupDir = origRemove })

	if err := unpackArchive(zr, tmp, "linux"); err != nil {
		t.Fatalf("unpackArchive returned error after successful install due to backup cleanup: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(binDir, "ffmpeg"))
	if err != nil {
		t.Fatalf("ReadFile new ffmpeg: %v", err)
	}
	if string(data) != "new-ffmpeg" {
		t.Errorf("installed ffmpeg content = %q, want %q", string(data), "new-ffmpeg")
	}

	// unpackArchive's staging cleanup should still run, while only the
	// simulated undeletable backup remains beside ffmpeg/.
	backupName := mustSingleBackupDir(t, tmp)
	assertDirEntries(t, tmp, "ffmpeg", backupName)
}

func mustSingleBackupDir(t *testing.T, targetDir string) string {
	t.Helper()
	entries, err := os.ReadDir(targetDir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	backups := 0
	name := ""
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "ffmpeg-backup-") {
			backups++
			name = entry.Name()
		}
	}
	if backups != 1 {
		t.Fatalf("expected 1 leftover backup dir, got %d (%v)", backups, entries)
	}
	return name
}
