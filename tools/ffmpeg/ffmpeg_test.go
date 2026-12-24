package main

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
