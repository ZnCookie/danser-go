package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// These tests invoke the Python helper directly (it is stdlib-only and runs on
// every CI platform), verifying the license manifest and source archive helpers
// without needing macOS or network access.

var (
	pythonLookPath = exec.LookPath
	pythonProbe    = probePythonExecutable
)

// probePythonExecutable runs a short smoke command to reject broken launchers
// and Windows Store app-execution-alias stubs (which exit non-zero).
func probePythonExecutable(path string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "-c", "import sys; sys.exit(0 if sys.version_info >= (3, 8) else 1)")
	return cmd.Run() == nil
}

func findPythonExecutable(lookPath func(string) (string, error), probe func(string) bool) (string, error) {
	for _, name := range []string{"python3", "python"} {
		path, err := lookPath(name)
		if err != nil {
			continue
		}
		if probe(path) {
			return path, nil
		}
	}
	return "", errors.New("no usable python3 or python interpreter found")
}

func requirePython(t *testing.T) string {
	t.Helper()
	python, err := findPythonExecutable(pythonLookPath, pythonProbe)
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("Python is required in CI but none worked: %v", err)
		}
		t.Skipf("Python not available: %v", err)
	}
	return python
}

func runPythonWith(t *testing.T, python string, args ...string) (string, error) {
	t.Helper()
	script := filepath.Join("..", "licenses", "ffmpeg_licenses.py")
	cmd := exec.Command(python, append([]string{script}, args...)...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func runPython(t *testing.T, args ...string) (string, error) {
	t.Helper()
	return runPythonWith(t, requirePython(t), args...)
}

func TestFindPythonExecutable(t *testing.T) {
	errMissing := errors.New("executable file not found in PATH")
	cases := []struct {
		name      string
		paths     map[string]string
		probeOK   map[string]bool
		want      string
		wantFound bool
	}{
		{
			name:      "prefers working python3",
			paths:     map[string]string{"python3": "/bin/python3", "python": "/bin/python"},
			probeOK:   map[string]bool{"/bin/python3": true, "/bin/python": true},
			want:      "/bin/python3",
			wantFound: true,
		},
		{
			name:      "skips python3 stub failing probe and falls back to python",
			paths:     map[string]string{"python3": "C:/WindowsApps/python3.exe", "python": "C:/Python/python.exe"},
			probeOK:   map[string]bool{"C:/WindowsApps/python3.exe": false, "C:/Python/python.exe": true},
			want:      "C:/Python/python.exe",
			wantFound: true,
		},
		{
			name:      "falls back to python when python3 not in PATH",
			paths:     map[string]string{"python": "/usr/bin/python"},
			probeOK:   map[string]bool{"/usr/bin/python": true},
			want:      "/usr/bin/python",
			wantFound: true,
		},
		{
			name:      "errors when all candidates fail probe",
			paths:     map[string]string{"python3": "/stub/python3", "python": "/stub/python"},
			probeOK:   map[string]bool{"/stub/python3": false, "/stub/python": false},
			wantFound: false,
		},
		{
			name:      "errors when no candidates exist",
			paths:     map[string]string{},
			probeOK:   map[string]bool{},
			wantFound: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lookPath := func(name string) (string, error) {
				p, ok := tc.paths[name]
				if !ok {
					return "", errMissing
				}
				return p, nil
			}
			got, err := findPythonExecutable(lookPath, func(p string) bool { return tc.probeOK[p] })
			if tc.wantFound {
				if err != nil || got != tc.want {
					t.Fatalf("findPythonExecutable() = (%q, %v), want (%q, nil)", got, err, tc.want)
				}
			} else if err == nil {
				t.Fatalf("findPythonExecutable() = (%q, nil), want error", got)
			}
		})
	}
}

func TestProbePythonExecutable(t *testing.T) {
	python := requirePython(t)
	if !probePythonExecutable(python) {
		t.Fatalf("probePythonExecutable(%q) = false, want true", python)
	}
	// The Go test binary rejects the unknown -c flag, so it must fail the probe.
	if probePythonExecutable(os.Args[0]) {
		t.Fatalf("probePythonExecutable(test binary) = true, want false")
	}
	// A non-existent path must also fail cleanly.
	if probePythonExecutable(filepath.Join(t.TempDir(), "missing-python")) {
		t.Fatalf("probePythonExecutable(missing path) = true, want false")
	}
}

func TestRepositoryScriptsHaveValidSyntax(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	root := filepath.Join("..", "..")
	scripts := []string{
		filepath.Join(root, "dist-macos.sh"),
		filepath.Join(root, "scripts", "build-deps-macos-arm64.sh"),
		filepath.Join(root, "scripts", "fetch-macos-source-archives.sh"),
	}
	for _, script := range scripts {
		cmd := exec.Command(bash, "-n", script)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("bash -n %s failed: %v\n%s", script, err, out)
		}
	}
}

func TestSourceArchiveListHasUniqueNamesAndURLs(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "scripts", "macos-source-archives.txt"))
	if err != nil {
		t.Fatalf("read source list: %v", err)
	}
	seen := map[string]bool{}
	entries := 0
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "|", 2)
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			t.Fatalf("malformed source list entry: %q", line)
		}
		fields := strings.Split(line, "|")
		if len(fields) != 3 {
			t.Fatalf("source list entry must have 3 pipe-separated fields: %q", line)
		}
		sha := fields[2]
		if strings.HasPrefix(parts[1], "svn:") {
			if sha != "-" {
				t.Errorf("svn source %q must use '-' in sha256 column, got %q", parts[0], sha)
			}
		} else if strings.HasPrefix(fields[1], "git:") {
			if sha != "-" {
				t.Errorf("git source %q must use '-' in sha256 column, got %q", parts[0], sha)
			}
			target := strings.TrimPrefix(fields[1], "git:")
			_, rev, ok := strings.Cut(target, "@")
			if !ok || len(rev) != 40 || strings.ToLower(rev) != rev || strings.Trim(rev, "0123456789abcdef") != "" {
				t.Errorf("git source %q must pin a 40-char lowercase hex commit, got %q", parts[0], fields[1])
			}
		} else {
			if len(sha) != 64 || strings.ToLower(sha) != sha || strings.Trim(sha, "0123456789abcdef") != "" {
				t.Errorf("source %q sha256 must be 64 lowercase hex chars, got %q", parts[0], sha)
			}
		}
		if seen[parts[0]] {
			t.Errorf("duplicate source archive name %q", parts[0])
		}
		seen[parts[0]] = true
		if !strings.HasPrefix(parts[1], "https://") && !strings.HasPrefix(parts[1], "svn:https://") && !strings.HasPrefix(parts[1], "git:https://") {
			t.Errorf("source archive %q URL must be https, svn:https, or git:https, got %q", parts[0], parts[1])
		}
		entries++
	}
	if entries == 0 {
		t.Fatal("source archive list is empty")
	}

	required := []string{"jellyfin-ffmpeg", "x264", "x265", "libvpx", "opus", "zlib"}
	for _, name := range required {
		if !seen[name] {
			t.Errorf("source archive list missing required entry %q", name)
		}
	}
}

func TestSourceArchiveListMatchesFFmpegLicenses(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "scripts", "macos-source-archives.txt"))
	if err != nil {
		t.Fatalf("read source list: %v", err)
	}
	out, err := runPython(t, "list-cache-names")
	if err != nil {
		t.Fatalf("list-cache-names failed: %v\n%s", err, out)
	}
	normalize := func(s string) string {
		s = strings.ToLower(s)
		s = strings.ReplaceAll(s, "-", "")
		s = strings.ReplaceAll(s, "_", "")
		return s
	}
	licensePrefixes := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		prefix, _, _ := strings.Cut(line, "-")
		licensePrefixes[normalize(prefix)] = true
	}

	// Entries handled outside THIRD_PARTY_LICENSES (FFmpeg itself and non-FFmpeg
	// native libraries whose licenses are bundled by dist-macos.sh), plus
	// version-pinned Homebrew packages validated separately.
	nonThirdPartyFFmpeg := map[string]bool{
		"jellyfin-ffmpeg":           true,
		"mesa":                      true,
		"SDL3":                      true,
		"Vulkan-Headers":            true,
		"Vulkan-Loader":             true,
		"libyuv":                    true,
		"MoltenVK-MoltenVK_headers": true,
	}

	sourceNames := map[string]bool{}
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, _, _ := strings.Cut(line, "|")
		if strings.HasPrefix(name, "homebrew-") {
			continue
		}
		if nonThirdPartyFFmpeg[name] {
			continue
		}
		sourceNames[normalize(name)] = true
		if !licensePrefixes[normalize(name)] {
			t.Errorf("FFmpeg dependency %q in scripts/macos-source-archives.txt has no matching entry in tools/licenses/ffmpeg_licenses.py", name)
		}
	}
	for prefix := range licensePrefixes {
		if !sourceNames[prefix] {
			t.Errorf("third-party license prefix %q in tools/licenses/ffmpeg_licenses.py has no matching entry in scripts/macos-source-archives.txt", prefix)
		}
	}
}

func TestFetchMacOSSourceArchivesChecksHashesAndInnerFormat(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bash source-archive integration test is run on POSIX CI")
	}
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(root, "scripts", "fetch-macos-source-archives.sh")

	srcDir := t.TempDir()
	innerDir := filepath.Join(srcDir, "pkg")
	if err := os.MkdirAll(innerDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(innerDir, "README.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	innerTar := filepath.Join(srcDir, "pkg.tar.gz")
	out, err := exec.Command("tar", "-czf", innerTar, "-C", srcDir, "pkg").CombinedOutput()
	if err != nil {
		t.Fatalf("create inner tar.gz: %v\n%s", err, out)
	}
	shaOf := func(path string) string {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		return hex.EncodeToString(sum[:])
	}
	goodSha := shaOf(innerTar)

	runFetch := func(allowFile bool, extraEnv []string, outPath, listPath string) (string, error) {
		cmd := exec.Command("bash", script, outPath, listPath)
		cmd.Env = append(os.Environ(), extraEnv...)
		if allowFile {
			cmd.Env = append(cmd.Env, "ALLOW_FILE_URLS=1")
		}
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	// 1) Wrong SHA256 must fail with mismatch error.
	listBadSha := filepath.Join(srcDir, "badsha.txt")
	writeList := func(path, sha string) {
		if err := os.WriteFile(path, []byte("pkg|file://"+filepath.ToSlash(innerTar)+"|"+sha+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeList(listBadSha, strings.Repeat("0", 64))
	if out, err := runFetch(true, nil, filepath.Join(srcDir, "out-bad.tar.gz"), listBadSha); err == nil || !strings.Contains(out, "SHA256 mismatch") {
		t.Fatalf("expected SHA256 mismatch failure, got err=%v out=%s", err, out)
	}

	// 1b) file:// URL must be rejected at runtime without ALLOW_FILE_URLS=1.
	if out, err := runFetch(false, nil, filepath.Join(srcDir, "out-scheme.tar.gz"), listBadSha); err == nil || !strings.Contains(out, "must use https://") {
		t.Fatalf("expected https scheme rejection for file://, got err=%v out=%s", err, out)
	}

	// 1c) Invalid archive names (., .., leading '-') must be rejected.
	for _, badName := range []string{".", "..", "-bad"} {
		listBadName := filepath.Join(srcDir, "badname.txt")
		if err := os.WriteFile(listBadName, []byte(badName+"|https://example.com/a.tar.gz|"+goodSha+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if out, err := runFetch(false, nil, filepath.Join(srcDir, "out-badname.tar.gz"), listBadName); err == nil || !strings.Contains(out, "invalid source archive name") {
			t.Fatalf("expected invalid name error for %q, got err=%v out=%s", badName, err, out)
		}
	}

	// 2) Valid archive with matching SHA256 must succeed and package SOURCES.txt + inner raw tar.
	listGood := filepath.Join(srcDir, "good.txt")
	writeList(listGood, goodSha)
	goodOut := filepath.Join(srcDir, "out-good.tar.xz")
	if out, err := runFetch(true, []string{
		"SOURCE_REPO_URL=https://example.com/danser-go",
		"SOURCE_VERSION=0.12.0",
		"SOURCE_REF=v0.12.0",
		"SOURCE_COMMIT=0123456789abcdef0123456789abcdef01234567",
	}, goodOut, listGood); err != nil {
		t.Fatalf("fetch script failed on valid archive: %v\n%s", err, out)
	}
	listing, err := exec.Command("tar", "-tJf", goodOut).Output()
	if err != nil {
		t.Fatalf("list outer tar.xz: %v", err)
	}
	if !strings.Contains(string(listing), "SOURCES.txt") || !strings.Contains(string(listing), "pkg.tar") {
		t.Fatalf("outer archive missing expected entries: %s", listing)
	}
	sourcesTxt, err := exec.Command("tar", "-xOJf", goodOut, "SOURCES.txt").Output()
	if err != nil {
		t.Fatalf("read SOURCES.txt: %v", err)
	}
	for _, want := range []string{
		"Repository: https://example.com/danser-go",
		"Version: 0.12.0",
		"Ref: v0.12.0",
		"Commit: 0123456789abcdef0123456789abcdef01234567",
		"pkg.tar.gz",
		goodSha,
		"|pkg.tar",
	} {
		if !strings.Contains(string(sourcesTxt), want) {
			t.Errorf("SOURCES.txt missing %q:\n%s", want, sourcesTxt)
		}
	}

	// 3) Non-archive payload with matching SHA256 must fail inner archive validation.
	fakeTar := filepath.Join(srcDir, "fake.tar.gz")
	if err := os.WriteFile(fakeTar, []byte("<html>not a tarball</html>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fakeSum := shaOf(fakeTar)
	listFake := filepath.Join(srcDir, "fake.txt")
	listFakeContent := "pkg|file://" + filepath.ToSlash(fakeTar) + "|" + fakeSum + "\n"
	if err := os.WriteFile(listFake, []byte(listFakeContent), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := runFetch(true, nil, filepath.Join(srcDir, "out-fake.tar.gz"), listFake); err == nil || !strings.Contains(out, "not a readable non-empty archive") {
		t.Fatalf("expected inner archive validation failure, got err=%v out=%s", err, out)
	}
}

const fakeSVNScript = `#!/bin/bash
set -euo pipefail
log="${FAKE_SVN_LOG:?FAKE_SVN_LOG must be set}"
{
  printf '%s\n' "$#"
  for arg in "$@"; do
    printf '%s\n' "$arg"
  done
} >> "$log"
dest="${!#}"
url=""
prev=""
for arg in "$@"; do
  if [[ "$prev" == "--" ]]; then
    url="$arg"
    break
  fi
  prev="$arg"
done
# Strip the peg revision so a local source path can be recovered if needed.
base_url="${url%@*}"
mkdir -p "$dest"
printf 'source-url=%s\n' "$base_url" > "$dest/README.txt"
printf 'requested-url=%s\n' "$url" >> "$dest/README.txt"
`

func TestFetchMacOSSourceArchivesPinsSVNPegRevision(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bash source-archive integration test is run on POSIX CI")
	}
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(root, "scripts", "fetch-macos-source-archives.sh")

	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(tmp, "svn-argv.log")
	if err := os.WriteFile(filepath.Join(binDir, "svn"), []byte(fakeSVNScript), 0o755); err != nil {
		t.Fatal(err)
	}
	// Include an '@' inside the URL path to verify only the trailing @rev is
	// split off and peg is appended without duplicating or truncating '@'.
	const svnURL = "https://example.com/svn/mirror@example/lame/trunk/lame"
	const svnRev = "6531"
	listPath := filepath.Join(tmp, "list.txt")
	if err := os.WriteFile(listPath, []byte("lame|svn:"+svnURL+"@"+svnRev+"|-\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outPath := filepath.Join(tmp, "sources.tar.gz")

	cmd := exec.Command("bash", script, outPath, listPath)
	cmd.Env = append(os.Environ(),
		"PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"FAKE_SVN_LOG="+logPath,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fetch script failed for svn source: %v\n%s", err, out)
	}

	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("fake svn was not invoked: %v", err)
	}
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	if len(lines) < 2 {
		t.Fatalf("unexpected fake svn log: %q", raw)
	}
	argc, err := strconv.Atoi(lines[0])
	if err != nil {
		t.Fatalf("parse fake svn argc %q: %v", lines[0], err)
	}
	if len(lines) != argc+1 {
		t.Fatalf("fake svn logged %d args, want %d: %q", len(lines)-1, argc, raw)
	}
	args := lines[1:]
	if len(args) == 0 || args[0] != "export" {
		t.Fatalf("expected svn export, got args %q", args)
	}
	revIdx, sepIdx := -1, -1
	for i, arg := range args {
		switch arg {
		case "-r":
			revIdx = i
		case "--":
			sepIdx = i
		}
	}
	if revIdx < 0 || revIdx+1 >= len(args) {
		t.Fatalf("svn export missing -r revision: %q", args)
	}
	if got := args[revIdx+1]; got != svnRev || strings.Trim(got, "0123456789") != "" {
		t.Fatalf("svn export operative revision = %q, want numeric %q", got, svnRev)
	}
	if sepIdx < 0 || revIdx > sepIdx || sepIdx+2 >= len(args) {
		t.Fatalf("svn export missing -- URL PATH sequence: %q", args)
	}
	urlArg := args[sepIdx+1]
	if want := svnURL + "@" + svnRev; urlArg != want {
		t.Fatalf("svn export URL = %q, want %q", urlArg, want)
	}
	if !strings.HasSuffix(urlArg, "@"+svnRev) {
		t.Fatalf("svn export URL %q does not pin peg revision @%s", urlArg, svnRev)
	}

	listing, err := exec.Command("tar", "-tzf", outPath).Output()
	if err != nil {
		t.Fatalf("list outer archive: %v", err)
	}
	if !strings.Contains(string(listing), "lame.tar") {
		t.Fatalf("outer archive missing lame.tar: %s", listing)
	}
	sourcesTxt, err := exec.Command("tar", "-xzOf", outPath, "SOURCES.txt").Output()
	if err != nil {
		t.Fatalf("read SOURCES.txt: %v", err)
	}
	if !strings.Contains(string(sourcesTxt), "lame|svn:"+svnURL+"@"+svnRev+"|lame.tar|") {
		t.Errorf("SOURCES.txt missing pinned svn entry:\n%s", sourcesTxt)
	}
}

func TestFetchMacOSSourceArchivesProjectOnlyReferencesExternalDeps(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bash source-archive integration test is run on POSIX CI")
	}
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(root, "scripts", "fetch-macos-source-archives.sh")
	tmp := t.TempDir()
	outPath := filepath.Join(tmp, "project-only.tar.xz")
	depsSHA := strings.Repeat("a", 64)
	listSHA := strings.Repeat("b", 64)
	depsURL := "https://example.com/danser-go/releases/download/macos-deps-source-bbbbbbbbbbbb/danser-macos-arm64-deps-source-bbbbbbbbbbbb.tar.xz"

	run := func(extraEnv []string, dst string) (string, error) {
		cmd := exec.Command("bash", script, dst)
		cmd.Env = append(os.Environ(), extraEnv...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	if out, err := run([]string{"INCLUDE_DEPS=0", "INCLUDE_PROJECT_SOURCE=0"}, outPath); err == nil || !strings.Contains(out, "requires INCLUDE_PROJECT_SOURCE=1") {
		t.Fatalf("expected INCLUDE_DEPS=0 without project source to fail, got err=%v out=%s", err, out)
	}
	if out, err := run([]string{
		"INCLUDE_DEPS=0",
		"INCLUDE_PROJECT_SOURCE=1",
		"EXTERNAL_DEPS_ARCHIVE_URL=http://example.com/deps.tar.xz",
		"EXTERNAL_DEPS_ARCHIVE_SHA256=" + depsSHA,
	}, outPath); err == nil || !strings.Contains(out, "must use https://") {
		t.Fatalf("expected non-https EXTERNAL_DEPS_ARCHIVE_URL to fail, got err=%v out=%s", err, out)
	}
	if out, err := run([]string{
		"INCLUDE_DEPS=0",
		"INCLUDE_PROJECT_SOURCE=1",
		"EXTERNAL_DEPS_ARCHIVE_URL=" + depsURL,
		"EXTERNAL_DEPS_ARCHIVE_SHA256=bad",
	}, outPath); err == nil || !strings.Contains(out, "64-character hex SHA") {
		t.Fatalf("expected invalid EXTERNAL_DEPS_ARCHIVE_SHA256 to fail, got err=%v out=%s", err, out)
	}

	if out, err := run([]string{
		"INCLUDE_DEPS=0",
		"INCLUDE_PROJECT_SOURCE=1",
		"SOURCE_REPO_URL=https://example.com/danser-go",
		"SOURCE_VERSION=0.12.1.2",
		"SOURCE_REF=feat/macos-arm64-zink-kosmickrisp",
		"EXTERNAL_DEPS_TAG=macos-deps-source-bbbbbbbbbbbb",
		"EXTERNAL_DEPS_ARCHIVE_NAME=danser-macos-arm64-deps-source-bbbbbbbbbbbb.tar.xz",
		"EXTERNAL_DEPS_ARCHIVE_URL=" + depsURL,
		"EXTERNAL_DEPS_ARCHIVE_SHA256=" + depsSHA,
		"EXTERNAL_DEPS_LIST_SHA256=" + listSHA,
	}, outPath); err != nil {
		t.Fatalf("project-only archive failed: %v\n%s", err, out)
	}

	listing, err := exec.Command("tar", "-tJf", outPath).Output()
	if err != nil {
		t.Fatalf("list project-only tar.xz: %v", err)
	}
	gotEntries := strings.TrimSpace(string(listing))
	if !strings.Contains(gotEntries, "SOURCES.txt") || !strings.Contains(gotEntries, "danser-go-source.tar") {
		t.Fatalf("unexpected entries in project-only archive: %s", gotEntries)
	}
	sourcesTxt, err := exec.Command("tar", "-xOJf", outPath, "SOURCES.txt").Output()
	if err != nil {
		t.Fatalf("read SOURCES.txt: %v", err)
	}
	for _, want := range []string{
		"Deps-Tag: macos-deps-source-bbbbbbbbbbbb",
		"Deps-URL: " + depsURL,
		"Deps-SHA256: " + depsSHA,
		"Deps-List-SHA256: " + listSHA,
		"danser-go-source.tar",
	} {
		if !strings.Contains(string(sourcesTxt), want) {
			t.Errorf("SOURCES.txt missing %q:\n%s", want, sourcesTxt)
		}
	}
}

func TestDistMacOSLicenseAuditAcceptsUpstreamFiles(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "dist-macos.sh"))
	if err != nil {
		t.Fatalf("read dist-macos.sh: %v", err)
	}
	script := string(data)
	// When Mesa-MIT.txt exists, dist-macos.sh deletes MIT-Mesa-KosmicKrisp.txt;
	// the audit must accept Mesa-MIT.txt instead of unconditionally requiring
	// the deleted fallback file.
	if strings.Contains(script, `"LICENSES/MIT-Mesa-KosmicKrisp.txt",`) {
		t.Fatal("dist-macos.sh audit unconditionally requires LICENSES/MIT-Mesa-KosmicKrisp.txt which is removed when Mesa-MIT.txt is present")
	}
	for _, want := range []string{
		`("LICENSES/Mesa-MIT.txt", "LICENSES/MIT-Mesa-KosmicKrisp.txt")`,
		`("LICENSES/SDL3-LICENSE.txt", "LICENSES/zlib-SDL3.txt")`,
		`("LICENSES/Vulkan-Loader-LICENSE.txt", "LICENSES/Apache-2.0-Vulkan-Loader.txt")`,
		`("LICENSES/libyuv-LICENSE.txt", "LICENSES/BSD-3-Clause-libyuv.txt")`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("dist-macos.sh audit missing alternative license check %s", want)
		}
	}

	releaseData, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatalf("read release.yml: %v", err)
	}
	requiredLicenses := []string{
		`"LICENSES/Vulkan-Headers-LICENSE.md",`,
		`"LICENSES/MoltenVK-LICENSE.txt",`,
	}
	for _, audit := range []struct {
		name    string
		content string
	}{
		{"dist-macos.sh", script},
		{"release.yml", string(releaseData)},
	} {
		altIdx := strings.Index(audit.content, `("Vulkan-Loader license"`)
		if altIdx < 0 {
			t.Errorf("%s audit missing Vulkan-Loader alternative check", audit.name)
			continue
		}
		for _, want := range requiredLicenses {
			idx := strings.Index(audit.content, want)
			if idx < 0 || idx > altIdx {
				t.Errorf("%s audit required list missing unconditional entry %s", audit.name, want)
			}
		}
	}
}

func TestBuildDepsRejectsPartialFFmpegVersionOverride(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bash script test runs on POSIX")
	}
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(root, "scripts", "build-deps-macos-arm64.sh")
	cmd := exec.Command("bash", script, t.TempDir())
	cmd.Env = append(os.Environ(), "FFMPEG_VERSION=9.0.0-1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected build-deps-macos-arm64.sh to reject partial FFMPEG_VERSION override, output:\n%s", out)
	}
	// On Linux the OS check may run before FFMPEG_VERSION validation; verify either
	// the OS guard or the override guard triggered cleanly (never continue).
	outStr := string(out)
	if !strings.Contains(outStr, "requires explicit FFMPEG_SHA256") && !strings.Contains(outStr, "must run on Apple Silicon macOS") {
		t.Fatalf("unexpected error output:\n%s", outStr)
	}
}

func TestBuildDepsHomebrewLicenseCollectionNames(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bash script python extraction test runs on POSIX")
	}
	python := requirePython(t)
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	scriptPath := filepath.Join(root, "scripts", "build-deps-macos-arm64.sh")
	data, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatal(err)
	}
	script := string(data)
	// Extract the homebrew license collector from the embedded Python block in
	// build-deps-macos-arm64.sh and run it against a synthetic Cellar package.
	const startMarker = "\ndef homebrew_cellar_package(real_src):\n"
	const endMarker = "\ndef copy_dep(resolved, basename):\n"
	start := strings.Index(script, startMarker)
	end := strings.Index(script, endMarker)
	if start < 0 || end < 0 || end <= start {
		t.Fatalf("cannot extract homebrew license collector from %s", scriptPath)
	}
	collector := script[start:end]

	cellar := filepath.Join(t.TempDir(), "Cellar")
	pkgPrefix := filepath.Join(cellar, "pkg", "1.0")
	docDir := filepath.Join(pkgPrefix, "share", "doc", "pkg")
	if err := os.MkdirAll(docDir, 0o755); err != nil {
		t.Fatal(err)
	}
	const topLevelText = "top-level license text\n"
	const docText = "share/doc license text\n"
	if err := os.WriteFile(filepath.Join(pkgPrefix, "LICENSE"), []byte(topLevelText), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docDir, "LICENSE"), []byte(docText), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../../LICENSE", filepath.Join(docDir, "NOTICE")); err != nil {
		t.Skipf("cannot create symlink on this platform: %v", err)
	}

	outDir := filepath.Join(t.TempDir(), "out")
	harness := fmt.Sprintf(`import os
import shutil
import sys

out_dir = sys.argv[1]
LICENSE_PREFIXES = ("license", "copying", "copyright", "notice")
collected_homebrew_licenses = {}
%s
collect_homebrew_licenses(os.path.join(sys.argv[2], "pkg", "1.0", "lib", "libpkg.dylib"))
for name in sorted(collected_homebrew_licenses.get("pkg", [])):
    print(name)
`, collector)
	pyPath := filepath.Join(t.TempDir(), "collect_homebrew_test.py")
	if err := os.WriteFile(pyPath, []byte(harness), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(python, "-B", pyPath, outDir, cellar)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("homebrew license collector failed: %v\n%s", err, out)
	}

	licDir := filepath.Join(outDir, "LICENSES")
	wantTop := "homebrew-pkg-LICENSE"
	wantDoc := "homebrew-pkg-share-doc-pkg-LICENSE"
	entries, err := os.ReadDir(licDir)
	if err != nil {
		t.Fatalf("read generated LICENSES dir: %v\n%s", err, out)
	}
	names := map[string]bool{}
	for _, entry := range entries {
		name := entry.Name()
		names[name] = true
		if strings.Contains(name, "..") {
			t.Errorf("generated license name must not contain '..': %q", name)
		}
	}
	if !names[wantTop] {
		t.Errorf("missing top-level license %q; got %v", wantTop, names)
	}
	if !names[wantDoc] {
		t.Errorf("missing share/doc license %q; got %v", wantDoc, names)
	}
	if len(names) != 2 {
		t.Errorf("expected exactly 2 deduplicated license files, got %v", names)
	}
	for name, want := range map[string]string{wantTop: topLevelText, wantDoc: docText} {
		got, err := os.ReadFile(filepath.Join(licDir, name))
		if err != nil {
			t.Errorf("read %s: %v", name, err)
			continue
		}
		if string(got) != want {
			t.Errorf("%s content = %q, want %q", name, got, want)
		}
	}
	if strings.Contains(string(out), "NOTICE") {
		t.Errorf("symlink to already-recorded license should be deduplicated, output:\n%s", out)
	}
}

func TestHomebrewSourceAndLicensePins(t *testing.T) {
	python := requirePython(t)
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}

	// Parse ALLOWED_HOMEBREW_PACKAGES directly from the build script so the
	// source/license pins can never drift from the bundling allowlist.
	buildData, err := os.ReadFile(filepath.Join(root, "scripts", "build-deps-macos-arm64.sh"))
	if err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{}
	inAllow := false
	for _, line := range strings.Split(strings.ReplaceAll(string(buildData), "\r\n", "\n"), "\n") {
		if strings.Contains(line, "ALLOWED_HOMEBREW_PACKAGES = {") {
			inAllow = true
			continue
		}
		if inAllow {
			if strings.HasPrefix(line, "}") {
				break
			}
			pkg := strings.Trim(strings.TrimSpace(line), "\",")
			if pkg != "" {
				allowed[pkg] = true
			}
		}
	}
	if len(allowed) == 0 {
		t.Fatal("failed to parse ALLOWED_HOMEBREW_PACKAGES")
	}

	sourceData, err := os.ReadFile(filepath.Join(root, "scripts", "macos-source-archives.txt"))
	if err != nil {
		t.Fatal(err)
	}
	pinnedVersions := map[string]string{}
	seenNames := map[string]bool{}
	for _, line := range strings.Split(strings.ReplaceAll(string(sourceData), "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, "|")
		if len(fields) != 3 {
			t.Fatalf("malformed source list entry: %q", line)
		}
		name, url, sha := fields[0], fields[1], fields[2]
		if seenNames[name] {
			t.Errorf("duplicate source archive name %q", name)
		}
		seenNames[name] = true
		if !strings.HasPrefix(name, "homebrew-") {
			continue
		}
		if !strings.HasPrefix(url, "https://") {
			t.Errorf("Homebrew source %q URL must be https: %q", name, url)
		}
		if len(sha) != 64 || strings.ToLower(sha) != sha || strings.Trim(sha, "0123456789abcdef") != "" {
			t.Errorf("Homebrew source %q sha256 must be 64 lowercase hex chars, got %q", name, sha)
		}
		for pkg := range allowed {
			prefix := "homebrew-" + pkg + "-"
			if strings.HasPrefix(name, prefix) {
				if prev, ok := pinnedVersions[pkg]; ok {
					t.Errorf("duplicate Homebrew source pins for %q: %q and %q", pkg, prev, name)
				}
				pinnedVersions[pkg] = strings.TrimPrefix(name, prefix)
			}
		}
	}
	for pkg := range allowed {
		ver := pinnedVersions[pkg]
		if ver == "" {
			t.Errorf("Homebrew package %q has no homebrew-<pkg>-<version> pin in scripts/macos-source-archives.txt", pkg)
			continue
		}
		if !seenNames["homebrew-"+pkg+"-"+ver] {
			t.Errorf("missing source archive entry for Homebrew package %q version %q", pkg, ver)
		}
	}

	// Inspect the Python module's pinned Homebrew license table and verify the
	// checked-in license texts match their pinned SHA-256 digests.
	licenseDir := filepath.Join(root, "scripts", "macos-homebrew-licenses")
	entries, err := os.ReadDir(licenseDir)
	if err != nil {
		t.Fatal(err)
	}
	checkedIn := map[string]bool{}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		checkedIn[entry.Name()] = true
	}
	pyCheck := fmt.Sprintf(`import json, sys
sys.path.insert(0, %q)
import ffmpeg_licenses as m
print(json.dumps({"pairs": m.HOMEBREW_LICENSES, "sha": m.HOMEBREW_LICENSE_SHA256, "bad": m.verify_homebrew_licenses(sys.argv[1])}))`, filepath.Join(root, "tools", "licenses"))
	cmd := exec.Command(python, "-B", "-c", pyCheck, licenseDir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("verify_homebrew_licenses failed: %v\n%s", err, out)
	}
	var report struct {
		Pairs [][2]string       `json:"pairs"`
		SHA   map[string]string `json:"sha"`
		Bad   []string          `json:"bad"`
	}
	if err := json.Unmarshal(out, &report); err != nil {
		t.Fatalf("unmarshal license report: %v\n%s", err, out)
	}
	if len(report.Bad) != 0 {
		t.Fatalf("checked-in Homebrew license files failed verification: %v", report.Bad)
	}
	if len(report.Pairs) != len(report.SHA) {
		t.Fatalf("HOMEBREW_LICENSES (%d) and HOMEBREW_LICENSE_SHA256 (%d) differ", len(report.Pairs), len(report.SHA))
	}
	covered := map[string]bool{}
	for _, pair := range report.Pairs {
		name, url := pair[0], pair[1]
		if report.SHA[name] == "" || len(report.SHA[name]) != 64 {
			t.Errorf("Homebrew license %q missing 64-char SHA-256 pin", name)
		}
		if !strings.HasPrefix(url, "https://") {
			t.Errorf("Homebrew license %q URL must be https: %q", name, url)
		}
		if !checkedIn[name] {
			t.Errorf("Homebrew license %q is pinned but missing from scripts/macos-homebrew-licenses", name)
		}
		for pkg := range allowed {
			if strings.HasPrefix(name, "homebrew-"+pkg+"-") {
				covered[pkg] = true
			}
		}
	}
	for pkg := range allowed {
		if !covered[pkg] {
			t.Errorf("Homebrew package %q has no pinned license file", pkg)
		}
	}

	// Tampering or adding an unpinned Homebrew license must be rejected.
	tmp := t.TempDir()
	for name := range checkedIn {
		data, err := os.ReadFile(filepath.Join(licenseDir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runBad := func() string {
		t.Helper()
		cmd := exec.Command(python, "-B", "-c", pyCheck, tmp)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("verify_homebrew_licenses failed: %v\n%s", err, out)
		}
		var r struct {
			Bad []string `json:"bad"`
		}
		if err := json.Unmarshal(out, &r); err != nil {
			t.Fatalf("unmarshal bad report: %v\n%s", err, out)
		}
		return strings.Join(r.Bad, "\n")
	}
	if bad := runBad(); bad != "" {
		t.Fatalf("clean Homebrew license dir reported bad: %s", bad)
	}
	if err := os.WriteFile(filepath.Join(tmp, "homebrew-unreviewed-LICENSE"), []byte("unpinned\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if bad := runBad(); !strings.Contains(bad, "unpinned Homebrew license") {
		t.Errorf("unpinned Homebrew license was not rejected: %q", bad)
	}
	if err := os.Remove(filepath.Join(tmp, "homebrew-unreviewed-LICENSE")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "homebrew-z3-LICENSE.txt"), []byte("tampered\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if bad := runBad(); !strings.Contains(bad, "sha256 mismatch") {
		t.Errorf("tampered Homebrew license was not rejected: %q", bad)
	}

	distData, err := os.ReadFile(filepath.Join(root, "dist-macos.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(distData), "verify --require-homebrew") {
		t.Error("dist-macos.sh does not run ffmpeg_licenses.py verify --require-homebrew")
	}
	if !strings.Contains(string(distData), "scripts/macos-homebrew-licenses") {
		t.Error("dist-macos.sh does not bundle scripts/macos-homebrew-licenses")
	}
}

func TestRepositoryEmbeddedPythonBlocksParse(t *testing.T) {
	python := requirePython(t)
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"scripts/build-deps-macos-arm64.sh", "dist-macos.sh"} {
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatal(err)
		}
		script := string(data)
		const marker = "<<'PY'\n"
		for offset := 0; ; {
			start := strings.Index(script[offset:], marker)
			if start < 0 {
				break
			}
			start += offset + len(marker)
			end := strings.Index(script[start:], "\nPY")
			if end < 0 {
				t.Fatalf("%s: unterminated Python heredoc", rel)
			}
			block := script[start : start+end]
			cmd := exec.Command(python, "-c", "import ast,sys; ast.parse(sys.stdin.read())")
			cmd.Stdin = strings.NewReader(block)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("%s: embedded Python block failed to parse: %v\n%s", rel, err, out)
			}
			offset = start + end + 3
		}
	}
}

func TestLicenseScriptRejectsHTMLRetriesAndRefreshesBadCache(t *testing.T) {
	python := requirePython(t)
	script, err := filepath.Abs("ffmpeg_licenses.py")
	if err != nil {
		t.Fatal(err)
	}
	code := `
import importlib.util, sys, tempfile, os
sys.dont_write_bytecode = True
spec = importlib.util.spec_from_file_location("fl", sys.argv[1])
fl = importlib.util.module_from_spec(spec)
spec.loader.exec_module(fl)

assert not fl.is_valid_license_data(b"")
assert not fl.is_valid_license_data(b"   \n\t")
assert not fl.is_valid_license_data(b"\xef\xbb\xbf")
assert not fl.is_valid_license_data(b"\xef\xbb\xbf  \n")
assert not fl.is_valid_license_data(b"<html>error</html>")
assert not fl.is_valid_license_data(b"  <!DOCTYPE html><html>")
assert not fl.is_valid_license_data(b"<?xml version=\"1.0\"?><error/>")
assert not fl.is_valid_license_data(b"{\"error\": \"rate limited\"}")
assert not fl.is_valid_license_data(b"[\"error\"]")
assert not fl.is_valid_license_data(b"404: Not Found")
assert fl.is_valid_license_data(b"MIT License\n\nCopyright")
assert fl.is_valid_license_data(b"\xef\xbb\xbfMIT License\n")

fl.time.sleep = lambda s: None
class Resp:
    def __init__(self, body): self.body = body
    def __enter__(self): return self
    def __exit__(self, *a): return False
    def read(self, amt=-1): return self.body if amt < 0 else self.body[:amt]

calls = []
orig_open = fl.urllib.request.urlopen
def flaky_open(req, timeout=60):
    calls.append(1)
    if len(calls) < 3:
        raise OSError("temporary network error")
    return Resp(b"MIT License\n")
fl.urllib.request.urlopen = flaky_open
good_sha = fl.sha256_bytes(b"MIT License\n")
assert fl.fetch("https://example.invalid/license", retries=3, expected_sha256=good_sha) == b"MIT License\n"
assert len(calls) == 3, calls

calls.clear()
fl.urllib.request.urlopen = lambda req, timeout=60: Resp(b"<html>proxy</html>")
try:
    fl.fetch("https://example.invalid/license", retries=3)
    raise AssertionError("fetch accepted HTML body")
except RuntimeError:
    pass

fl.urllib.request.urlopen = lambda req, timeout=60: Resp(b"MIT License\n")
try:
    fl.fetch("https://example.invalid/license", retries=2, expected_sha256="0" * 64)
    raise AssertionError("fetch accepted mismatched sha256")
except RuntimeError:
    pass
fl.urllib.request.urlopen = orig_open

# Every pinned THIRD_PARTY_LICENSES entry must have a 64-hex SHA-256 digest.
for name, _ in fl.THIRD_PARTY_LICENSES:
    digest = fl.THIRD_PARTY_LICENSE_SHA256.get(name, "")
    assert len(digest) == 64 and all(c in "0123456789abcdef" for c in digest), (name, digest)

# Cache pollution: a poisoned cache entry must be refreshed via fetch.
with tempfile.TemporaryDirectory() as tmp:
    src = os.path.join(tmp, "src")
    os.makedirs(src)
    for n in fl.FFMPEG_SOURCE_LICENSES:
        open(os.path.join(src, n), "wb").write(b"text for " + n.encode())
    cache = os.path.join(tmp, "cache")
    os.makedirs(cache)
    fl.THIRD_PARTY_LICENSE_SHA256.clear()
    for name, _ in fl.THIRD_PARTY_LICENSES:
        data = b"cached " + name.encode()
        open(os.path.join(cache, name), "wb").write(data)
        fl.THIRD_PARTY_LICENSE_SHA256[name] = fl.sha256_bytes(data)
    bad_name = fl.THIRD_PARTY_LICENSES[0][0]
    open(os.path.join(cache, bad_name), "wb").write(b"<html>poison</html>")
    fresh = b"fresh license\n"
    fl.THIRD_PARTY_LICENSE_SHA256[bad_name] = fl.sha256_bytes(fresh)
    fetched = []
    orig_fetch = fl.fetch
    fl.fetch = lambda url, timeout=60, retries=3, expected_sha256=None: (fetched.append((url, expected_sha256)), fresh)[1]
    out = os.path.join(tmp, "out")
    fl.collect(out, src, cache)
    assert len(fetched) == 1, fetched
    assert fetched[0][1] == fl.sha256_bytes(fresh)
    assert open(os.path.join(out, bad_name), "rb").read() == fresh
    assert open(os.path.join(cache, bad_name), "rb").read() == fresh

    # Writing MANIFEST.txt twice into the same dir must not hash itself.
    mf = os.path.join(out, "MANIFEST.txt")
    fl.manifest(mf, out)
    fl.manifest(mf, out)
    mf_text = open(mf, "r", encoding="utf-8").read()
    assert "MANIFEST.txt" not in mf_text, mf_text
    assert fl.verify(out) == 0

    # Tampering with a licensed file must fail verify via MANIFEST.txt.
    open(os.path.join(out, bad_name), "wb").write(b"tampered license\n")
    assert fl.verify(out) != 0

    # Restoring the file and inserting HTML must fail verify.
    open(os.path.join(out, bad_name), "wb").write(b"<!doctype html>")
    assert fl.verify(out) != 0

    # Invalid FFmpeg source license must be rejected by collect.
    open(os.path.join(src, fl.FFMPEG_SOURCE_LICENSES[0]), "wb").write(b"<html>bad</html>")
    try:
        fl.collect(out, src, cache)
        raise AssertionError("collect accepted HTML FFmpeg license")
    except ValueError:
        pass

    # Restore valid FFmpeg license and verify tamper detection even without MANIFEST.txt.
    open(os.path.join(src, fl.FFMPEG_SOURCE_LICENSES[0]), "wb").write(b"text for " + fl.FFMPEG_SOURCE_LICENSES[0].encode())
    os.remove(mf)
    open(os.path.join(out, bad_name), "wb").write(b"tampered without manifest\n")
    assert fl.verify(out) != 0, "verify missed tampered pinned file when MANIFEST.txt was removed"
    open(os.path.join(out, bad_name), "wb").write(fresh)
    assert fl.verify(out) == 0

    # Empty and incomplete MANIFEST.txt must fail verify.
    open(mf, "w", encoding="utf-8").write("header only\n")
    assert fl.verify(out) != 0, "verify accepted empty MANIFEST.txt"
    open(mf, "w", encoding="utf-8").write(f"header\n  {bad_name} sha256={fl.sha256_bytes(fresh)}\n")
    assert fl.verify(out) != 0, "verify accepted incomplete MANIFEST.txt"

    # Missing pinned SHA-256 must fail closed.
    saved_pin = fl.THIRD_PARTY_LICENSE_SHA256.pop(bad_name)
    try:
        try:
            fl.matches_expected_sha256(bad_name, fresh)
            raise AssertionError("matches_expected_sha256 failed open without pin")
        except KeyError:
            pass
    finally:
        fl.THIRD_PARTY_LICENSE_SHA256[bad_name] = saved_pin

    # Non-https URL must be rejected.
    try:
        orig_fetch("http://example.com/LICENSE", retries=1)
        raise AssertionError("fetch accepted http:// URL")
    except ValueError:
        pass
`
	cmd := exec.Command(python, "-c", code, script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("python license validation test failed: %v\n%s", err, out)
	}
}

func TestLicenseCollectAndVerifyWithLocalCache(t *testing.T) {
	python := requirePython(t)

	out, err := runPythonWith(t, python, "list-cache-names")
	if err != nil {
		t.Fatalf("list-cache-names failed: %v\n%s", err, out)
	}
	var names []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			names = append(names, line)
		}
	}
	if len(names) == 0 {
		t.Fatal("expected third-party license names")
	}

	// Write synthetic license texts directly into licenseDir to exercise the
	// manifest CLI subcommand without network access. Verify against real CLI
	// rejects unpinned synthetic content (tamper protection).
	licenseDir := t.TempDir()
	for _, name := range []string{
		"FFmpeg-COPYING.GPLv2", "FFmpeg-COPYING.GPLv3", "FFmpeg-COPYING.LGPLv2.1", "FFmpeg-COPYING.LGPLv3", "FFmpeg-LICENSE.md", "FFmpeg-CREDITS",
	} {
		if err := os.WriteFile(filepath.Join(licenseDir, name), []byte("license text for "+name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(licenseDir, name), []byte("cached license for "+name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := runPythonWith(t, python, "verify", licenseDir); err == nil {
		t.Fatal("verify CLI accepted synthetic unpinned license contents")
	}

	manifestPath := filepath.Join(licenseDir, "MANIFEST.txt")
	if out, err := runPythonWith(t, python, "manifest", "--header", "Bundled licenses:", manifestPath, licenseDir); err != nil {
		t.Fatalf("manifest failed: %v\n%s", err, out)
	}
	manifest, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Bundled licenses:", "FFmpeg-COPYING.GPLv3", "x264-COPYING.txt", "sha256="} {
		if !strings.Contains(string(manifest), want) {
			t.Errorf("manifest missing %q:\n%s", want, manifest)
		}
	}
	if strings.Contains(string(manifest), "MANIFEST.txt") {
		t.Errorf("manifest must not hash itself:\n%s", manifest)
	}
}

func TestFFmpegLicensesVerifyManifestSymlinkDotAndBOM(t *testing.T) {
	python := requirePython(t)
	script, err := filepath.Abs(filepath.Join("..", "licenses", "ffmpeg_licenses.py"))
	if err != nil {
		t.Fatal(err)
	}

	t.Run("rejects symlinked MANIFEST.txt", func(t *testing.T) {
		licenseDir := t.TempDir()
		target := filepath.Join(t.TempDir(), "real-manifest.txt")
		if err := os.WriteFile(target, []byte("header:\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(licenseDir, "MANIFEST.txt")); err != nil {
			t.Skipf("cannot create symlink on this platform: %v", err)
		}
		pyCode := fmt.Sprintf(`import importlib.util, sys
spec = importlib.util.spec_from_file_location("fl", %q)
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)
mod.FFMPEG_SOURCE_LICENSES = ["COPYING.GPLv3"]
mod.THIRD_PARTY_LICENSES = []
mod.THIRD_PARTY_LICENSE_SHA256 = {}
sys.exit(mod.verify(%q))
`, script, licenseDir)
		if err := os.WriteFile(filepath.Join(licenseDir, "FFmpeg-COPYING.GPLv3"), []byte("GPLv3 text\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(python, "-B", "-c", pyCode)
		if out, err := cmd.CombinedOutput(); err == nil {
			t.Fatalf("verify accepted symlinked MANIFEST.txt:\n%s", out)
		}
	})

	t.Run("rejects dot names in MANIFEST.txt and handles BOM", func(t *testing.T) {
		licenseDir := t.TempDir()
		manifestPath := filepath.Join(licenseDir, "MANIFEST.txt")
		if err := os.WriteFile(manifestPath, []byte("header:\n  . sha256=00\n  .. sha256=00\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyCode := fmt.Sprintf(`import importlib.util
spec = importlib.util.spec_from_file_location("fl", %q)
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)
mod.FFMPEG_SOURCE_LICENSES = ["COPYING.GPLv3"]
mod.THIRD_PARTY_LICENSES = []
mod.THIRD_PARTY_LICENSE_SHA256 = {}
bad = mod.verify_manifest(%q, %q)
assert any(b.startswith(". (invalid name)") for b in bad), bad
assert any(b.startswith(".. (invalid name)") for b in bad), bad
assert not mod.is_valid_license_data(b"\xef\xbb\xbf<html>nope</html>")
assert not mod.is_valid_license_data(b"\xef\xbb\xbf404: Not Found\n")
assert mod.is_valid_license_data(b"\xef\xbb\xbfMIT License\n")
`, script, licenseDir, manifestPath)
		cmd := exec.Command(python, "-B", "-c", pyCode)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("verify_manifest/BOM check failed: %v\n%s", err, out)
		}
	})
}

func TestFFmpegLicensesVerifyRejectsNonRegularManifest(t *testing.T) {
	python := requirePython(t)
	script, err := filepath.Abs(filepath.Join("..", "licenses", "ffmpeg_licenses.py"))
	if err != nil {
		t.Fatal(err)
	}
	verifyMinimal := func(t *testing.T, licenseDir string) (string, error) {
		t.Helper()
		pyCode := fmt.Sprintf(`import importlib.util, sys
spec = importlib.util.spec_from_file_location("fl", %q)
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)
mod.FFMPEG_SOURCE_LICENSES = ["COPYING.GPLv3"]
mod.THIRD_PARTY_LICENSES = []
mod.THIRD_PARTY_LICENSE_SHA256 = {}
sys.exit(mod.verify(%q))
`, script, licenseDir)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, python, "-B", "-c", pyCode)
		out, err := cmd.CombinedOutput()
		if ctx.Err() != nil {
			t.Fatalf("verify timed out (must not open a non-regular MANIFEST.txt): %v\n%s", ctx.Err(), out)
		}
		return string(out), err
	}
	writeMinimalLicense := func(t *testing.T, licenseDir string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(licenseDir, "FFmpeg-COPYING.GPLv3"), []byte("GPLv3 text\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("missing MANIFEST.txt with complete licenses passes", func(t *testing.T) {
		licenseDir := t.TempDir()
		writeMinimalLicense(t, licenseDir)
		if out, err := verifyMinimal(t, licenseDir); err != nil {
			t.Fatalf("verify failed without MANIFEST.txt: %v\n%s", err, out)
		}
	})

	t.Run("directory MANIFEST.txt fails", func(t *testing.T) {
		licenseDir := t.TempDir()
		writeMinimalLicense(t, licenseDir)
		if err := os.Mkdir(filepath.Join(licenseDir, "MANIFEST.txt"), 0o755); err != nil {
			t.Fatal(err)
		}
		out, err := verifyMinimal(t, licenseDir)
		if err == nil {
			t.Fatalf("verify accepted directory MANIFEST.txt:\n%s", out)
		}
		if !strings.Contains(out, "regular file") {
			t.Errorf("expected regular-file error, got:\n%s", out)
		}
	})

	t.Run("FIFO MANIFEST.txt fails without blocking", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("FIFO test requires POSIX mkfifo")
		}
		mkfifo, err := exec.LookPath("mkfifo")
		if err != nil {
			t.Skip("mkfifo not available")
		}
		licenseDir := t.TempDir()
		writeMinimalLicense(t, licenseDir)
		if out, err := exec.Command(mkfifo, filepath.Join(licenseDir, "MANIFEST.txt")).CombinedOutput(); err != nil {
			t.Skipf("cannot create FIFO on this platform: %v\n%s", err, out)
		}
		out, err := verifyMinimal(t, licenseDir)
		if err == nil {
			t.Fatalf("verify accepted FIFO MANIFEST.txt:\n%s", out)
		}
		if !strings.Contains(out, "regular file") {
			t.Errorf("expected regular-file error, got:\n%s", out)
		}
	})
}
