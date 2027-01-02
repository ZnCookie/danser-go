package releasebounds

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/wieku/danser-go/build"
)

var (
	sharedPartConstRe = regexp.MustCompile(`(?m)^RELEASE_MAX_VERSION_PART=([0-9]+)$`)
	sharedSnapConstRe = regexp.MustCompile(`(?m)^RELEASE_MAX_SNAPSHOT=([0-9]+)$`)

	sourceHelperRe     = regexp.MustCompile(`(?m)^source "\$SCRIPT_DIR/scripts/release-version\.sh"$`)
	parseHelperCallRe  = regexp.MustCompile(`(?m)^parse_release_version "\$@"$`)
	rawBoundLiteralRe  = regexp.MustCompile(`\b(?:4095|32766)\b`)
	circleciDelegateRe = regexp.MustCompile(`(?m)^[ \t]*[^\n]*\./dist-macos\.sh[ \t]`)

	ymlPartCallRe = regexp.MustCompile(`(?m)^[ \t]*if ! check_version_bound "\$seg" ([0-9]+); then$`)
	ymlSnapCallRe = regexp.MustCompile(`(?m)^[ \t]*if \[\[ \$\{#parts\[@\]\} -eq 2 \]\] && ! check_version_bound "\$\{parts\[1\]\}" ([0-9]+); then$`)
	ymlFourPartRe = regexp.MustCompile(`(?m)^[ \t]*if \[\[ \$\{#parts\[@\]\} -eq 2 && \$\{#ver_parts\[@\]\} -ge 4 \]\]; then$`)
	ymlPartHintRe = regexp.MustCompile(fmt.Sprintf(`Error: version segment '\$seg' out of range \(0\.\.%d\)`, build.MaxVersionPart))
	ymlSnapHintRe = regexp.MustCompile(fmt.Sprintf(`Error: snapshot number '\$\{parts\[1\]\}' out of range \(0\.\.%d\)`, build.MaxSnapshot))

	ffmpegToolLineRe     = regexp.MustCompile(`(?m)^[ \t]*(?:[^#\n]*?[ \t])?go[ \t]+run[ \t]+tools/ffmpeg/ffmpeg\.go\b.*$`)
	strictFfmpegPrefixRe = regexp.MustCompile(`^[ \t]*FFMPEG_ARCHIVE_REQUIRE_CHECKSUM=(?:1|true|yes|on)[ \t]+go[ \t]+run[ \t]+tools/ffmpeg/ffmpeg\.go\b`)
)

func repoRoot(t *testing.T) string {
	t.Helper()
	if _, file, _, ok := runtime.Caller(0); ok {
		root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
		if _, err := os.Stat(filepath.Join(root, "go.mod")); err == nil {
			return root
		}
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for dir := wd; ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		if filepath.Dir(dir) == dir {
			t.Fatalf("could not locate repo root from %q", wd)
		}
	}
}

func readNormalized(t *testing.T, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot(t), rel))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	s := strings.ReplaceAll(string(data), "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

func TestSharedVersionHelperMatchesBuildConstants(t *testing.T) {
	content := readNormalized(t, filepath.Join("scripts", "release-version.sh"))

	checkConst := func(name string, re *regexp.Regexp, want uint64) {
		t.Helper()
		m := re.FindStringSubmatch(content)
		if len(m) != 2 {
			t.Fatalf("scripts/release-version.sh missing %s", name)
		}
		got, err := strconv.ParseUint(m[1], 10, 64)
		if err != nil {
			t.Fatalf("parse %s=%q: %v", name, m[1], err)
		}
		if got != want {
			t.Fatalf("scripts/release-version.sh %s = %d, want %d", name, got, want)
		}
	}

	checkConst("RELEASE_MAX_VERSION_PART", sharedPartConstRe, build.MaxVersionPart)
	checkConst("RELEASE_MAX_SNAPSHOT", sharedSnapConstRe, build.MaxSnapshot)
}

func TestDistScriptsDelegateToSharedVersionHelper(t *testing.T) {
	for _, script := range []string{"dist-linux.sh", "dist-win.sh", "dist-macos.sh"} {
		content := readNormalized(t, script)
		if !sourceHelperRe.MatchString(content) {
			t.Errorf("%s does not source scripts/release-version.sh", script)
		}
		if !parseHelperCallRe.MatchString(content) {
			t.Errorf("%s does not call parse_release_version \"$@\"", script)
		}
		if rawBoundLiteralRe.MatchString(content) {
			t.Errorf("%s repeats raw version bound literals instead of relying on scripts/release-version.sh", script)
		}
	}
}

func TestReleaseWorkflowsStayAlignedWithVersionBounds(t *testing.T) {
	releaseYML := readNormalized(t, filepath.Join(".github", "workflows", "release.yml"))

	checkMatches := func(label string, re *regexp.Regexp, wantVal uint64, wantCount int) {
		t.Helper()
		matches := re.FindAllStringSubmatch(releaseYML, -1)
		if len(matches) != wantCount {
			t.Fatalf("release.yml %s: got %d matches, want %d", label, len(matches), wantCount)
		}
		for _, m := range matches {
			got, err := strconv.ParseUint(m[1], 10, 64)
			if err != nil || got != wantVal {
				t.Fatalf("release.yml %s: got %q, want %d", label, m[1], wantVal)
			}
		}
	}

	checkMatches("version segment bound", ymlPartCallRe, build.MaxVersionPart, 2)
	checkMatches("snapshot bound", ymlSnapCallRe, build.MaxSnapshot, 2)

	if got := len(ymlFourPartRe.FindAllString(releaseYML, -1)); got != 2 {
		t.Fatalf("release.yml 4-part + snapshot guard count = %d, want 2", got)
	}
	if got := len(ymlPartHintRe.FindAllString(releaseYML, -1)); got != 2 {
		t.Fatalf("release.yml version segment hint count = %d, want 2", got)
	}
	if got := len(ymlSnapHintRe.FindAllString(releaseYML, -1)); got != 2 {
		t.Fatalf("release.yml snapshot hint count = %d, want 2", got)
	}

	circleYML := readNormalized(t, filepath.Join(".circleci", "config.yml"))
	if !circleciDelegateRe.MatchString(circleYML) {
		t.Errorf(".circleci/config.yml does not delegate version validation to ./dist-macos.sh")
	}
	if rawBoundLiteralRe.MatchString(circleYML) {
		t.Errorf(".circleci/config.yml repeats version bound literals instead of delegating to dist-macos.sh")
	}
}

func TestReleaseScriptsRequireFFmpegChecksums(t *testing.T) {
	for _, script := range []string{"dist-linux.sh", "dist-win.sh"} {
		content := readNormalized(t, script)
		lines := ffmpegToolLineRe.FindAllString(content, -1)
		if len(lines) == 0 {
			t.Fatalf("%s does not invoke tools/ffmpeg/ffmpeg.go", script)
		}
		for _, line := range lines {
			if !strictFfmpegPrefixRe.MatchString(line) {
				t.Errorf("%s invokes tools/ffmpeg without FFMPEG_ARCHIVE_REQUIRE_CHECKSUM=1: %q", script, strings.TrimSpace(line))
			}
		}
	}
}

func TestSharedVersionHelperBehaviorInBash(t *testing.T) {
	bashPath, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}

	// Windows checkouts with core.autocrlf=true can turn the workspace script
	// into CRLF, which Bash rejects when sourced. Source a normalized LF copy
	// in a temp directory instead of the workspace file directly.
	helperSrc := readNormalized(t, filepath.Join("scripts", "release-version.sh"))
	helperPath := filepath.Join(t.TempDir(), "release-version.sh")
	if err := os.WriteFile(helperPath, []byte(helperSrc), 0o600); err != nil {
		t.Fatalf("write normalized release-version.sh: %v", err)
	}

	cases := []struct {
		name      string
		args      []string
		wantOK    bool
		wantExec  string
		wantBuild string
		wantVer   string
	}{
		{"three-part release", []string{"1.2.3"}, true, "1.2.3", "1.2.3", "1,2,3,0"},
		{"four-part release at max", []string{"4095.4095.4095.4095"}, true, "4095.4095.4095.4095", "4095.4095.4095.4095", "4095,4095,4095,4095"},
		{"snapshot at max", []string{"0.10.0", "32766"}, true, "0.10.0-s32766", "0.10.0-snapshot32766", "0,10,0,32766"},
		{"leading zeros octal-safe", []string{"0008.0009", "0008"}, true, "0008.0009-s0008", "0008.0009-snapshot0008", "8,9,0,8"},
		{"zero version", []string{"0"}, true, "0", "0", "0,0,0,0"},
		{"part above max", []string{"4096.0.0"}, false, "", "", ""},
		{"snapshot above max", []string{"1.0.0", "32767"}, false, "", "", ""},
		{"four-part with snapshot", []string{"1.2.3.4", "1"}, false, "", "", ""},
		{"five-part version", []string{"1.2.3.4.5"}, false, "", "", ""},
		{"non-numeric part", []string{"1.2.a"}, false, "", "", ""},
		{"non-numeric snapshot", []string{"1.2.3", "abc"}, false, "", "", ""},
		{"no args", nil, false, "", "", ""},
		{"too many args", []string{"1.2.3", "1", "extra"}, false, "", "", ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			script := `set -euo pipefail; source "$1"; shift; parse_release_version "$@"; printf '%s|%s|%s\n' "$exec" "$build" "$ver"`
			cmdArgs := append([]string{"-c", script, "release-version-test", helperPath}, tc.args...)
			cmd := exec.CommandContext(ctx, bashPath, cmdArgs...)
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C"}

			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr

			runErr := cmd.Run()
			if tc.wantOK {
				if runErr != nil {
					t.Fatalf("expected success for %v, got %v (stderr: %s)", tc.args, runErr, stderr.String())
				}
				want := fmt.Sprintf("%s|%s|%s", tc.wantExec, tc.wantBuild, tc.wantVer)
				if got := strings.TrimSpace(stdout.String()); got != want {
					t.Fatalf("output = %q, want %q", got, want)
				}
			} else if runErr == nil {
				t.Fatalf("expected failure for %v, but succeeded with output %q", tc.args, stdout.String())
			}
		})
	}
}
