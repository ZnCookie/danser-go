package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const (
	ffmpegVersion       = "8.1"
	maxSymlinkHops      = 16
	maxSymlinkTargetLen = 4096
)

var (
	downloadTimeout           = 10 * time.Minute
	maxDownloadBytes    int64 = 512 << 20
	maxUnpackEntryBytes int64 = 256 << 20
	linuxSonameRe             = regexp.MustCompile(`^lib[^/]+\.so\.\d+$`)
)

func isLinuxSonameLib(base string) bool {
	return linuxSonameRe.MatchString(base)
}

func archiveNameForOS(goos string) string {
	if goos == "windows" {
		return fmt.Sprintf("ffmpeg-n%s-latest-win64-gpl-shared-%s", ffmpegVersion, ffmpegVersion)
	}
	return fmt.Sprintf("ffmpeg-n%s-latest-linux64-gpl-shared-%s", ffmpegVersion, ffmpegVersion)
}

func stripTopDir(name string) string {
	idx := strings.IndexByte(name, '/')
	if idx < 0 {
		return name
	}
	return name[idx+1:]
}

func isSafeFlatName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, `/\`)
}

func normalizeZipPath(name string) string {
	return strings.ReplaceAll(name, "\\", "/")
}

func isValidZipPath(p string) bool {
	return p != "" && p != "." && p != ".." && !strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "../")
}

func readSymlinkTarget(f *zip.File) (string, error) {
	r, err := f.Open()
	if err != nil {
		return "", err
	}
	defer r.Close()

	data, err := io.ReadAll(io.LimitReader(r, maxSymlinkTargetLen+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxSymlinkTargetLen {
		return "", fmt.Errorf("symlink target exceeds %d bytes", maxSymlinkTargetLen)
	}
	return string(data), nil
}

func resolveSymlinkPath(curPath, target string) (string, error) {
	if target == "" {
		return "", fmt.Errorf("empty symlink target")
	}
	if strings.ContainsRune(target, 0) {
		return "", fmt.Errorf("symlink target contains NUL byte")
	}

	norm := normalizeZipPath(target)
	if strings.HasPrefix(norm, "/") {
		return "", fmt.Errorf("absolute symlink target is not allowed")
	}

	var parts []string
	if dir := path.Dir(curPath); dir != "." && dir != "" {
		parts = strings.Split(dir, "/")
	}

	for _, seg := range strings.Split(norm, "/") {
		switch seg {
		case "", ".":
			continue
		case "..":
			if len(parts) == 0 {
				return "", fmt.Errorf("symlink target escapes archive root")
			}
			parts = parts[:len(parts)-1]
		default:
			parts = append(parts, seg)
		}
	}

	if len(parts) == 0 {
		return "", fmt.Errorf("symlink target resolves to archive root")
	}
	return strings.Join(parts, "/"), nil
}

func resolveZipEntry(f *zip.File, entries map[string]*zip.File) (*zip.File, error) {
	curPath := path.Clean(normalizeZipPath(f.Name))
	if !isValidZipPath(curPath) {
		return nil, fmt.Errorf("invalid archive entry path %q", f.Name)
	}

	cur := f
	seen := make(map[string]bool)

	for hops := 0; ; hops++ {
		mode := cur.Mode()
		if mode&os.ModeSymlink == 0 {
			if !mode.IsRegular() {
				return nil, fmt.Errorf("archive entry %q is not a regular file (mode %v)", cur.Name, mode)
			}
			return cur, nil
		}

		if seen[curPath] {
			return nil, fmt.Errorf("symlink loop detected resolving %q at %q", f.Name, curPath)
		}
		if hops >= maxSymlinkHops {
			return nil, fmt.Errorf("too many symlink hops resolving %q (max %d)", f.Name, maxSymlinkHops)
		}
		seen[curPath] = true

		target, err := readSymlinkTarget(cur)
		if err != nil {
			return nil, fmt.Errorf("reading symlink %q: %w", cur.Name, err)
		}

		nextPath, err := resolveSymlinkPath(curPath, target)
		if err != nil {
			return nil, fmt.Errorf("resolving symlink %q -> %q: %w", cur.Name, target, err)
		}

		next, ok := entries[nextPath]
		if !ok {
			return nil, fmt.Errorf("symlink %q target %q (%q) not found in archive", cur.Name, target, nextPath)
		}

		cur = next
		curPath = nextPath
	}
}

func unpackArchive(zipFile *zip.Reader, targetDir, goos string) error {
	if err := os.MkdirAll(filepath.Join(targetDir, "ffmpeg"), 0755); err != nil {
		return err
	}

	if goos == "linux" {
		if err := os.MkdirAll(filepath.Join(targetDir, "ffmpeg", "bin"), 0755); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Join(targetDir, "ffmpeg", "lib"), 0755); err != nil {
			return err
		}
	}

	entries := make(map[string]*zip.File, len(zipFile.File))
	for _, f := range zipFile.File {
		key := path.Clean(normalizeZipPath(f.Name))
		if !isValidZipPath(key) {
			continue
		}
		entries[key] = f
	}

	log.Println("Starting unpacking...")

	unpackedBins := 0
	unpackedWinExe := false
	unpackedLibs := 0

	for _, f := range zipFile.File {
		if f.FileInfo().IsDir() {
			continue
		}

		cleanName := path.Clean(normalizeZipPath(f.Name))
		if !isValidZipPath(cleanName) {
			continue
		}
		strName := stripTopDir(cleanName)

		if strings.HasPrefix(strName, "bin/") {
			base := strings.TrimPrefix(strName, "bin/")
			if !isSafeFlatName(base) {
				continue
			}

			dst := filepath.Join(targetDir, "ffmpeg", base)
			if goos == "linux" {
				dst = filepath.Join(targetDir, "ffmpeg", "bin", base)
			}

			target, err := resolveZipEntry(f, entries)
			if err != nil {
				return err
			}
			if err := unpack(target, dst); err != nil {
				return err
			}
			unpackedBins++
			if goos == "windows" && strings.HasSuffix(strings.ToLower(base), ".exe") {
				unpackedWinExe = true
			}
		}

		if goos == "linux" && strings.HasPrefix(strName, "lib/lib") {
			base := strings.TrimPrefix(strName, "lib/")
			if !isSafeFlatName(base) {
				continue
			}

			if isLinuxSonameLib(base) {
				target, err := resolveZipEntry(f, entries)
				if err != nil {
					return err
				}
				if err := unpack(target, filepath.Join(targetDir, "ffmpeg", "lib", base)); err != nil {
					return err
				}
				unpackedLibs++
			}
		}
	}

	if unpackedBins == 0 {
		return fmt.Errorf("no ffmpeg binaries unpacked from archive")
	}
	if goos == "windows" && !unpackedWinExe {
		return fmt.Errorf("no ffmpeg executable unpacked from archive")
	}
	if goos == "linux" && unpackedLibs == 0 {
		return fmt.Errorf("no ffmpeg shared libraries unpacked from archive")
	}

	return nil
}

func main() {
	if len(os.Args) < 2 {
		log.Fatalf("Usage: %s <target-dir>", os.Args[0])
	}

	targetDir, err := filepath.Abs(os.Args[1])
	if err != nil {
		panic(err)
	}

	archiveName := archiveNameForOS(runtime.GOOS)
	downloadUrl := "https://github.com/Wieku/FFmpeg-Builds/releases/download/latest/" + archiveName + ".zip"

	file, err := download(downloadUrl)
	if err != nil {
		panic(err)
	}
	defer func() {
		file.Close()
		os.Remove(file.Name())
	}()

	info, err := file.Stat()
	if err != nil {
		panic(err)
	}

	zipFile, err := zip.NewReader(file, info.Size())
	if err != nil {
		panic(err)
	}

	if err := unpackArchive(zipFile, targetDir, runtime.GOOS); err != nil {
		panic(err)
	}

	log.Println("Finished.")
}

func unpack(f *zip.File, s string) error {
	log.Printf("Unpacking \"%s\" to \"%s\"...", f.Name, s)
	out, err := os.OpenFile(s, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0755)
	if err != nil {
		return err
	}

	zEntry, err := f.Open()
	if err != nil {
		_ = out.Close()
		_ = os.Remove(s)
		return err
	}

	written, copyErr := io.Copy(out, io.LimitReader(zEntry, maxUnpackEntryBytes+1))
	closeEntryErr := zEntry.Close()
	closeOutErr := out.Close()

	if copyErr != nil {
		_ = os.Remove(s)
		return copyErr
	}
	if written > maxUnpackEntryBytes {
		_ = os.Remove(s)
		return fmt.Errorf("archive entry %q exceeds maximum unpacked size of %d bytes", f.Name, maxUnpackEntryBytes)
	}
	if closeEntryErr != nil {
		_ = os.Remove(s)
		return closeEntryErr
	}
	if closeOutErr != nil {
		_ = os.Remove(s)
		return closeOutErr
	}
	if err := os.Chmod(s, 0755); err != nil {
		_ = os.Remove(s)
		return err
	}
	return nil
}

func download(url string) (*os.File, error) {
	log.Println("Downloading ffmpeg:", url)

	client := &http.Client{Timeout: downloadTimeout}
	resp, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s failed: HTTP %s", url, resp.Status)
	}

	out, err := os.CreateTemp("", "ffmpeg-dist")
	if err != nil {
		return nil, err
	}

	hasher := sha256.New()
	written, err := io.Copy(io.MultiWriter(out, hasher), io.LimitReader(resp.Body, maxDownloadBytes+1))
	if err != nil {
		_ = out.Close()
		_ = os.Remove(out.Name())
		return nil, err
	}
	if written > maxDownloadBytes {
		_ = out.Close()
		_ = os.Remove(out.Name())
		return nil, fmt.Errorf("download %s exceeds maximum size of %d bytes", url, maxDownloadBytes)
	}

	if expected := strings.TrimSpace(os.Getenv("FFMPEG_ARCHIVE_SHA256")); expected != "" {
		actual := hex.EncodeToString(hasher.Sum(nil))
		if !strings.EqualFold(actual, expected) {
			_ = out.Close()
			_ = os.Remove(out.Name())
			return nil, fmt.Errorf("download %s sha256 mismatch: got %s, want %s", url, actual, expected)
		}
	}

	if _, err = out.Seek(0, 0); err != nil {
		_ = out.Close()
		_ = os.Remove(out.Name())
		return nil, err
	}

	log.Println("Download complete.")

	return out, nil
}
