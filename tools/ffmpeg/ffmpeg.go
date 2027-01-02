package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const (
	ffmpegVersion           = "8.1"
	maxSymlinkHops          = 16
	maxSymlinkTargetLen     = 4096
	archiveDownloadAttempts = 2
)

var (
	downloadTimeout           = 10 * time.Minute
	checksumTimeout           = 30 * time.Second
	maxDownloadBytes    int64 = 512 << 20
	maxUnpackEntryBytes int64 = 256 << 20
	linuxSonameRe             = regexp.MustCompile(`^lib[^/]+\.so\.\d+$`)
	renameInstallPath         = os.Rename
	removeBackupDir           = os.RemoveAll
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
	if err := os.MkdirAll(targetDir, 0755); err != nil {
		return err
	}

	stageDir, err := os.MkdirTemp(targetDir, "ffmpeg-staging-*")
	if err != nil {
		return err
	}
	defer func() {
		_ = os.RemoveAll(stageDir)
	}()
	if err := os.Chmod(stageDir, 0755); err != nil {
		return err
	}

	if goos == "linux" {
		if err := os.MkdirAll(filepath.Join(stageDir, "bin"), 0755); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Join(stageDir, "lib"), 0755); err != nil {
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

			dst := filepath.Join(stageDir, base)
			if goos == "linux" {
				dst = filepath.Join(stageDir, "bin", base)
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
				if err := unpack(target, filepath.Join(stageDir, "lib", base)); err != nil {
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

	return installUnpackedDir(stageDir, targetDir)
}

// installUnpackedDir replaces targetDir/ffmpeg with the fully unpacked
// staging directory. The previous installation is moved aside first and
// restored if the replacement fails, so failures never leave a partially
// updated installation behind.
func installUnpackedDir(stageDir, targetDir string) error {
	targetRoot := filepath.Join(targetDir, "ffmpeg")

	info, err := os.Lstat(targetRoot)
	if err != nil {
		if !os.IsNotExist(err) {
			return err
		}
		if err := renameInstallPath(stageDir, targetRoot); err != nil {
			return fmt.Errorf("installing ffmpeg directory: %w", err)
		}
		return nil
	}
	if !info.IsDir() {
		return fmt.Errorf("existing ffmpeg path %q is not a directory", targetRoot)
	}

	backupDir, err := os.MkdirTemp(targetDir, "ffmpeg-backup-*")
	if err != nil {
		return err
	}
	if err := os.Remove(backupDir); err != nil {
		_ = os.RemoveAll(backupDir)
		return err
	}

	if err := renameInstallPath(targetRoot, backupDir); err != nil {
		// On Windows an open ffmpeg executable or library can block moving the
		// existing directory. Leave the installation untouched and let the
		// caller clean up the staging directory.
		return fmt.Errorf("moving existing ffmpeg directory %q aside: %w", targetRoot, err)
	}

	if err := renameInstallPath(stageDir, targetRoot); err != nil {
		if restoreErr := renameInstallPath(backupDir, targetRoot); restoreErr != nil {
			return fmt.Errorf("installing ffmpeg directory: %w (restoring backup %q failed: %v)", err, backupDir, restoreErr)
		}
		return fmt.Errorf("installing ffmpeg directory: %w", err)
	}

	if err := removeBackupDir(backupDir); err != nil {
		// The staged directory is already installed at targetRoot. A locked or
		// undeletable backup must not report a successful install as a failure.
		log.Printf("WARNING: failed to remove backup ffmpeg directory %q: %v", backupDir, err)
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
	// The published checksum comes from the same mutable "latest" release tag
	// as the archive, so it detects corruption or an asset/checksum mismatch
	// but not a compromised upstream release. FFMPEG_ARCHIVE_SHA256 can supply
	// an independent digest when one is available. A stronger pin is possible:
	// upstream also publishes immutable "autobuild-<timestamp>" tags with
	// their own checksums.sha256, so reproducible builds could pin that tag,
	// the versioned asset name, and the digest. Relying on the mutable "latest"
	// tag and its published checksum is a policy choice, not a technical
	// limitation.
	archiveURL := "https://github.com/Wieku/FFmpeg-Builds/releases/download/latest/" + archiveName + ".zip"

	file, err := downloadVerifiedArchive(archiveURL, archiveName+".zip")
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

	zEntry, err := f.Open()
	if err != nil {
		return err
	}

	tmp, err := os.CreateTemp(filepath.Dir(s), "ffmpeg-unpack-*")
	if err != nil {
		_ = zEntry.Close()
		return err
	}
	tmpName := tmp.Name()
	removeTmp := true
	defer func() {
		if removeTmp {
			_ = os.Remove(tmpName)
		}
	}()

	written, copyErr := io.Copy(tmp, io.LimitReader(zEntry, maxUnpackEntryBytes+1))
	closeEntryErr := zEntry.Close()
	closeTmpErr := tmp.Close()

	if copyErr != nil {
		return copyErr
	}
	if written > maxUnpackEntryBytes {
		return fmt.Errorf("archive entry %q exceeds maximum unpacked size of %d bytes", f.Name, maxUnpackEntryBytes)
	}
	if closeEntryErr != nil {
		return closeEntryErr
	}
	if closeTmpErr != nil {
		return closeTmpErr
	}
	if err := os.Chmod(tmpName, 0755); err != nil {
		return err
	}
	if err := os.Rename(tmpName, s); err != nil {
		return err
	}
	removeTmp = false
	return nil
}

const maxChecksumsBytes int64 = 1 << 20

var (
	errConflictingChecksums = errors.New("conflicting checksums")
	errChecksumMismatch     = errors.New("sha256 mismatch")
)

func releaseChecksumURL(archiveURL, assetName string) (string, error) {
	u, err := url.Parse(archiveURL)
	if err != nil {
		return "", fmt.Errorf("parse archive url %q: %w", archiveURL, err)
	}

	suffix := "/" + assetName
	if !strings.HasSuffix(u.Path, suffix) {
		return "", fmt.Errorf("archive url %q does not end with %q", archiveURL, suffix)
	}

	u.Path = strings.TrimSuffix(u.Path, suffix) + "/checksums.sha256"
	u.Fragment = ""

	return u.String(), nil
}

// lookupReleaseChecksum fetches the release checksum file and returns the
// digest for assetName together with the checksum URL it was read from.
func lookupReleaseChecksum(archiveURL, assetName string) (string, string, error) {
	sumsURL, err := releaseChecksumURL(archiveURL, assetName)
	if err != nil {
		return "", "", err
	}

	sums, err := fetchChecksums(sumsURL)
	if err != nil {
		return "", "", fmt.Errorf("fetching %s: %w", sumsURL, err)
	}

	sum, err := parseArchiveChecksum(sums, assetName)
	if err != nil {
		return "", "", fmt.Errorf("%s: %w", sumsURL, err)
	}
	if sum == "" {
		return "", "", fmt.Errorf("%s does not list %s", sumsURL, assetName)
	}

	return sum, sumsURL, nil
}

// archiveChecksumFor returns the expected SHA-256 for the archive. An explicit
// FFMPEG_ARCHIVE_SHA256 takes precedence over the digest published with the
// release and must be a 64-character hex digest. Conflicting checksum entries
// are always an error. Missing checksum data degrades to no verification with
// a warning, unless
// FFMPEG_ARCHIVE_REQUIRE_CHECKSUM is truthy (1, true, yes, or on), which turns
// it into an error. The digest source is logged before returning.
func archiveChecksumFor(archiveURL, assetName string) (string, error) {
	return archiveChecksumForAttempt(archiveURL, assetName, false)
}

// archiveChecksumForAttempt resolves the expected digest for one download
// attempt. When mustVerify is true (a retry after an observed checksum
// mismatch), missing checksum data is an error even without
// FFMPEG_ARCHIVE_REQUIRE_CHECKSUM, so a retry can never silently download
// unverified bytes after a mismatch.
func archiveChecksumForAttempt(archiveURL, assetName string, mustVerify bool) (string, error) {
	requireChecksum, envErr := requireChecksumEnv()
	if envErr != nil {
		return "", envErr
	}

	if override := strings.TrimSpace(os.Getenv("FFMPEG_ARCHIVE_SHA256")); override != "" {
		if err := validateArchiveDigest(override); err != nil {
			return "", fmt.Errorf("invalid FFMPEG_ARCHIVE_SHA256 for %s: %w", assetName, err)
		}
		log.Printf("Verifying %s using FFMPEG_ARCHIVE_SHA256", assetName)
		return override, nil
	}

	sum, sumsURL, err := lookupReleaseChecksum(archiveURL, assetName)
	if err != nil {
		if errors.Is(err, errConflictingChecksums) {
			return "", fmt.Errorf("invalid checksum data for %s: %w", assetName, err)
		}

		if requireChecksum {
			return "", fmt.Errorf("no checksum available for %s and FFMPEG_ARCHIVE_REQUIRE_CHECKSUM is enabled: %w", assetName, err)
		}

		if mustVerify {
			return "", fmt.Errorf("no checksum available for %s to verify the retried download after a checksum mismatch: %w", assetName, err)
		}

		log.Printf("WARNING: %v; continuing without archive checksum verification", err)

		return "", nil
	}

	log.Printf("Verifying %s using the published checksum from %s", assetName, sumsURL)

	return sum, nil
}

// validateArchiveDigest rejects malformed FFMPEG_ARCHIVE_SHA256 overrides up
// front so a typo cannot surface later as a misleading download mismatch.
func validateArchiveDigest(digest string) error {
	if len(digest) != sha256.Size*2 {
		return fmt.Errorf("digest must be %d hex characters, got %d", sha256.Size*2, len(digest))
	}
	if _, err := hex.DecodeString(digest); err != nil {
		return fmt.Errorf("digest is not hexadecimal: %w", err)
	}
	return nil
}

func requireChecksumEnv() (bool, error) {
	raw := strings.TrimSpace(os.Getenv("FFMPEG_ARCHIVE_REQUIRE_CHECKSUM"))
	switch strings.ToLower(raw) {
	case "", "0", "false", "no", "off":
		return false, nil
	case "1", "true", "yes", "on":
		return true, nil
	default:
		return false, fmt.Errorf("invalid FFMPEG_ARCHIVE_REQUIRE_CHECKSUM value %q (expected 1/true/yes/on or 0/false/no/off)", raw)
	}
}

func fetchChecksums(sumsURL string) (string, error) {
	client := &http.Client{Timeout: checksumTimeout}

	resp, err := client.Get(sumsURL)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %s", resp.Status)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxChecksumsBytes+1))
	if err != nil {
		return "", err
	}
	if int64(len(body)) > maxChecksumsBytes {
		return "", fmt.Errorf("response exceeds maximum size of %d bytes", maxChecksumsBytes)
	}

	return string(body), nil
}

// parseArchiveChecksum returns the lowercase hex digest of assetName from a
// GNU sha256sum-style checksum file: "<hex>  <name>" or "<hex> *<name>",
// optionally prefixed with "./" (repeated "./" prefixes are stripped), or ""
// when the asset is not listed or the line is malformed. Only that format is
// accepted: BSD/macOS style lines ("SHA256 (<name>) = <hex>") and
// "sha256sum --tag" output are not recognized, so the asset looks unlisted and
// strict mode fails (the safe failure direction). It returns an error when
// matching lines disagree about the digest.
func parseArchiveChecksum(contents, assetName string) (string, error) {
	var found string

	for _, line := range strings.Split(contents, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}

		name := strings.TrimPrefix(fields[1], "*")
		for strings.HasPrefix(name, "./") {
			name = strings.TrimPrefix(name, "./")
		}
		if name != assetName {
			continue
		}
		if len(fields[0]) != sha256.Size*2 {
			return "", fmt.Errorf("malformed sha256 digest for %s: got %d hex chars", assetName, len(fields[0]))
		}

		if _, err := hex.DecodeString(fields[0]); err != nil {
			return "", fmt.Errorf("malformed sha256 digest for %s: %w", assetName, err)
		}

		digest := strings.ToLower(fields[0])
		if found != "" && found != digest {
			return "", fmt.Errorf("%w for %s", errConflictingChecksums, assetName)
		}
		found = digest
	}

	return found, nil
}

// downloadVerifiedArchive resolves the expected digest for assetName, downloads
// the archive and verifies it. The published checksum and the archive come from
// the same mutable release tag, so a release republished between the two
// requests can make the first attempt fail. When the digest came from the
// release rather than FFMPEG_ARCHIVE_SHA256, the checksum is fetched again and
// the download retried once before giving up.
func downloadVerifiedArchive(archiveURL, assetName string) (*os.File, error) {
	var lastErr error

	for attempt := 0; attempt < archiveDownloadAttempts; attempt++ {
		if attempt > 0 {
			log.Printf("WARNING: %v; retrying the ffmpeg archive download (%d/%d)", lastErr, attempt+1, archiveDownloadAttempts)
		}

		expected, err := archiveChecksumForAttempt(archiveURL, assetName, attempt > 0)
		if err != nil {
			if lastErr != nil {
				return nil, fmt.Errorf("%w; re-fetching the release checksum failed: %v", lastErr, err)
			}
			return nil, err
		}

		file, err := download(archiveURL, expected)
		if err == nil {
			return file, nil
		}

		// A digest from FFMPEG_ARCHIVE_SHA256 is independent of the release tag,
		// so a mismatch is a real failure worth reporting at once. Any other
		// download error is not a stale-checksum problem either.
		if expected == "" || strings.TrimSpace(os.Getenv("FFMPEG_ARCHIVE_SHA256")) != "" || !errors.Is(err, errChecksumMismatch) {
			return nil, err
		}

		lastErr = err
	}

	return nil, lastErr
}

func download(archiveURL, expectedSHA string) (*os.File, error) {
	log.Println("Downloading ffmpeg:", archiveURL)

	client := &http.Client{Timeout: downloadTimeout}
	resp, err := client.Get(archiveURL)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s failed: HTTP %s", archiveURL, resp.Status)
	}

	out, err := os.CreateTemp("", "ffmpeg-dist")
	if err != nil {
		return nil, err
	}

	written, err := io.Copy(out, io.LimitReader(resp.Body, maxDownloadBytes+1))
	if err != nil {
		_ = out.Close()
		_ = os.Remove(out.Name())
		return nil, err
	}
	if written > maxDownloadBytes {
		_ = out.Close()
		_ = os.Remove(out.Name())
		return nil, fmt.Errorf("download %s exceeds maximum size of %d bytes", archiveURL, maxDownloadBytes)
	}

	if expected := strings.TrimSpace(expectedSHA); expected != "" {
		actual, err := hashArchiveFile(out)
		if err != nil {
			_ = out.Close()
			_ = os.Remove(out.Name())
			return nil, err
		}

		if !strings.EqualFold(actual, expected) {
			_ = out.Close()
			_ = os.Remove(out.Name())
			return nil, fmt.Errorf("download %s %w: got %s, want %s", archiveURL, errChecksumMismatch, actual, expected)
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

// hashArchiveFile syncs the temporary archive and hashes the bytes that were
// actually written to disk, so what gets verified is what gets unpacked. The
// file offset is rewound to the start on return.
func hashArchiveFile(f *os.File) (string, error) {
	if err := f.Sync(); err != nil {
		return "", err
	}

	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", err
	}

	hasher := sha256.New()
	if _, err := io.Copy(hasher, f); err != nil {
		return "", err
	}

	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", err
	}

	return hex.EncodeToString(hasher.Sum(nil)), nil
}
