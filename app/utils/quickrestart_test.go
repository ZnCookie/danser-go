package utils

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func TestIsPipeFile(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe failed: %v", err)
	}
	defer r.Close()
	defer w.Close()
	if !isPipeFile(r) || !isPipeFile(w) {
		t.Fatal("isPipeFile reported false for os.Pipe endpoints, want true")
	}

	regularPath := filepath.Join(t.TempDir(), "stdout.log")
	regular, err := os.Create(regularPath)
	if err != nil {
		t.Fatalf("creating regular file failed: %v", err)
	}
	defer regular.Close()
	if isPipeFile(regular) {
		t.Fatal("isPipeFile reported true for regular file, want false")
	}

	if isPipeFile(nil) {
		t.Fatal("isPipeFile reported true for nil, want false")
	}
}

func TestStripEnvVars(t *testing.T) {
	base := []string{
		"PATH=/usr/bin",
		"DANSER_LAZER_CACHE_DIR=/tmp/s1",
		"DANSER_LAZER_CACHE_DIR_EXTRA=keep",
		"DANSER_LAZER_CACHE_TOKEN=tok1",
		"NO_EQUALS_ENTRY",
		"danser_lazer_cache_dir=/tmp/lower",
		"Danser_Lazer_Cache_Token=tokLower",
		"DANSER_LAZER_CACHE_DIR=/tmp/dup",
		"LANG=zh_CN.UTF-8",
	}

	gotSensitive := stripEnvVars(base, false, lazerSessionCacheDirEnv, lazerSessionCacheTokenEnv)
	wantSensitive := []string{
		"PATH=/usr/bin",
		"DANSER_LAZER_CACHE_DIR_EXTRA=keep",
		"NO_EQUALS_ENTRY",
		"danser_lazer_cache_dir=/tmp/lower",
		"Danser_Lazer_Cache_Token=tokLower",
		"LANG=zh_CN.UTF-8",
	}
	if !slices.Equal(gotSensitive, wantSensitive) {
		t.Errorf("stripEnvVars(caseInsensitive=false) = %v, want %v", gotSensitive, wantSensitive)
	}

	gotInsensitive := stripEnvVars(base, true, lazerSessionCacheDirEnv, lazerSessionCacheTokenEnv)
	wantInsensitive := []string{
		"PATH=/usr/bin",
		"DANSER_LAZER_CACHE_DIR_EXTRA=keep",
		"NO_EQUALS_ENTRY",
		"LANG=zh_CN.UTF-8",
	}
	if !slices.Equal(gotInsensitive, wantInsensitive) {
		t.Errorf("stripEnvVars(caseInsensitive=true) = %v, want %v", gotInsensitive, wantInsensitive)
	}

	onlyRemoved := []string{
		"DANSER_LAZER_CACHE_DIR=/tmp/s1",
		"DANSER_LAZER_CACHE_TOKEN=tok1",
	}
	gotEmpty := stripEnvVars(onlyRemoved, false, lazerSessionCacheDirEnv, lazerSessionCacheTokenEnv)
	if gotEmpty == nil {
		t.Fatal("stripEnvVars returned nil slice when all entries were stripped; exec.Cmd.Env would inherit parent env")
	}
	if len(gotEmpty) != 0 {
		t.Errorf("stripEnvVars returned %v, want empty non-nil slice", gotEmpty)
	}
}

func TestQuickRestartEnv(t *testing.T) {
	in := []string{
		"FOO=bar",
		lazerSessionCacheDirEnv + "=/tmp/session-123",
		lazerSessionCacheTokenEnv + "=secret",
		"danser_lazer_cache_dir=/tmp/lower",
		"DANSER_LAZER_CACHE_DIR_OTHER=1",
		"BAZ=qux",
	}

	got := quickRestartEnv(in)
	want := []string{"FOO=bar", "danser_lazer_cache_dir=/tmp/lower", "DANSER_LAZER_CACHE_DIR_OTHER=1", "BAZ=qux"}
	if runtime.GOOS == "windows" {
		want = []string{"FOO=bar", "DANSER_LAZER_CACHE_DIR_OTHER=1", "BAZ=qux"}
	}
	if !slices.Equal(got, want) {
		t.Errorf("quickRestartEnv = %v, want %v", got, want)
	}
}
