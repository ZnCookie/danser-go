package files

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
)

func TestLocalCommandCandidatesOrder(t *testing.T) {
	libDir := filepath.Join(t.TempDir(), "opt", "danser")

	got := localCommandCandidates(libDir, "darwin", "ffmpeg", "ffmpeg")
	want := []string{
		filepath.Join(libDir, "ffmpeg", "bin", "ffmpeg"),
		filepath.Join(libDir, "ffmpeg", "ffmpeg"),
		filepath.Join(libDir, "ffmpeg"),
		filepath.Join(libDir, "native", "darwin-arm64", "ffmpeg", "bin", "ffmpeg"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("darwin candidates = %v, want %v", got, want)
	}

	for _, goos := range []string{"linux", "windows"} {
		got := localCommandCandidates(libDir, goos, "ffmpeg", "ffmpeg")
		want := []string{
			filepath.Join(libDir, "ffmpeg", "bin", "ffmpeg"),
			filepath.Join(libDir, "ffmpeg", "ffmpeg"),
			filepath.Join(libDir, "ffmpeg"),
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s candidates = %v, want %v", goos, got, want)
		}
	}
}

func TestLocalCommandCandidatesWithoutPackage(t *testing.T) {
	libDir := filepath.Join(t.TempDir(), "opt", "danser")
	got := localCommandCandidates(libDir, "darwin", "", "ffmpeg")
	want := []string{filepath.Join(libDir, "ffmpeg")}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("empty pkg candidates = %v, want %v", got, want)
	}
}

func TestLocalCommandCandidatesDevFallbackResolution(t *testing.T) {
	// On Windows exec.LookPath only accepts executable extensions (PATHEXT),
	// so use an explicit .exe suffix in the simulated command names.
	cmdName := "ffmpeg"
	if runtime.GOOS == "windows" {
		cmdName = "ffmpeg.exe"
	}

	libDir := t.TempDir()
	nativeBin := filepath.Join(libDir, "native", "darwin-arm64", "ffmpeg", "bin", cmdName)
	if err := os.MkdirAll(filepath.Dir(nativeBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nativeBin, []byte("native"), 0o755); err != nil {
		t.Fatal(err)
	}

	findFirst := func() string {
		for _, path := range localCommandCandidates(libDir, "darwin", "ffmpeg", cmdName) {
			if ex, err := getLocalExecForOS("darwin", path); err == nil {
				return ex
			}
		}
		return ""
	}

	if runtime.GOOS == "windows" {
		// On Windows getLocalExecForOS delegates to exec.LookPath; keep coverage via getLocalExec.
		findFirst = func() string {
			for _, path := range localCommandCandidates(libDir, "darwin", "ffmpeg", cmdName) {
				if ex, err := getLocalExec(path); err == nil {
					return ex
				}
			}
			return ""
		}
	}

	if got := findFirst(); got != nativeBin {
		t.Fatalf("Dev fallback resolved %q, want %q", got, nativeBin)
	}

	releaseBin := filepath.Join(libDir, "ffmpeg", "bin", cmdName)
	if err := os.MkdirAll(filepath.Dir(releaseBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.WriteFile(releaseBin, []byte("non-exec"), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := findFirst(); got != nativeBin {
			t.Fatalf("non-executable release binary shadowed Dev fallback: got %q, want %q", got, nativeBin)
		}
		if err := os.Chmod(releaseBin, 0o755); err != nil {
			t.Fatal(err)
		}
	} else {
		if err := os.WriteFile(releaseBin, []byte("release"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if got := findFirst(); got != releaseBin {
		t.Fatalf("Release binary resolved %q, want %q", got, releaseBin)
	}
}

func TestLocalCommandCandidatesGuardsArchAndAbsPath(t *testing.T) {
	if got := localCommandCandidatesForArch("", "darwin", "arm64", "ffmpeg", "ffmpeg"); got != nil {
		t.Fatalf("empty libDir candidates = %v, want nil", got)
	}
	if got := localCommandCandidatesForArch("relative/dir", "darwin", "arm64", "ffmpeg", "ffmpeg"); got != nil {
		t.Fatalf("relative libDir candidates = %v, want nil", got)
	}

	libDir := filepath.Join(t.TempDir(), "opt", "danser")
	amd64 := localCommandCandidatesForArch(libDir, "darwin", "amd64", "ffmpeg", "ffmpeg")
	wantAMD64 := []string{
		filepath.Join(libDir, "ffmpeg", "bin", "ffmpeg"),
		filepath.Join(libDir, "ffmpeg", "ffmpeg"),
		filepath.Join(libDir, "ffmpeg"),
	}
	if !reflect.DeepEqual(amd64, wantAMD64) {
		t.Fatalf("darwin/amd64 candidates = %v, want %v", amd64, wantAMD64)
	}
}

func TestHasExecPermission(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX execute permission bits are not supported on Windows")
	}
	dir := t.TempDir()
	execPath := filepath.Join(dir, "ffmpeg")
	if err := os.WriteFile(execPath, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !hasExecPermission(execPath) {
		t.Fatal("hasExecPermission(executable) = false, want true")
	}

	nonExecPath := filepath.Join(dir, "noexec")
	if err := os.WriteFile(nonExecPath, []byte("bin"), 0o644); err != nil {
		t.Fatal(err)
	}
	if hasExecPermission(nonExecPath) {
		t.Fatal("hasExecPermission(non-executable) = true, want false")
	}

	if hasExecPermission(dir) {
		t.Fatal("hasExecPermission(directory) = true, want false")
	}
	if hasExecPermission(filepath.Join(dir, "missing")) {
		t.Fatal("hasExecPermission(missing) = true, want false")
	}
}

func TestGetLocalExecForOSDarwinRequiresExecutableBit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX execute permission bits are not supported on Windows")
	}
	dir := t.TempDir()
	nonExec := filepath.Join(dir, "ffmpeg")
	if err := os.WriteFile(nonExec, []byte("bin"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := getLocalExecForOS("darwin", nonExec); err == nil {
		t.Fatal("getLocalExecForOS(darwin, non-executable) succeeded, want error")
	}
	// Linux keeps the existing stat-only behavior.
	if got, err := getLocalExecForOS("linux", nonExec); err != nil || got != nonExec {
		t.Fatalf("getLocalExecForOS(linux, non-executable) = (%q, %v), want (%q, nil)", got, err, nonExec)
	}

	if err := os.Chmod(nonExec, 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := getLocalExecForOS("darwin", nonExec); err != nil || got != nonExec {
		t.Fatalf("getLocalExecForOS(darwin, executable) = (%q, %v), want (%q, nil)", got, err, nonExec)
	}
}
