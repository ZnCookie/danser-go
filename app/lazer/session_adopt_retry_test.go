package lazer

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func writeSessionTestMarker(t *testing.T, root, token string) {
	t.Helper()
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(sessionOwnerMarker{Version: 1, Token: token, PID: os.Getpid()})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, sessionOwnerMarkerName), append(data, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestNewSessionCacheAtRetriesWhenSessionRootVanishesDuringMarkerRead(t *testing.T) {
	dataDir := t.TempDir()
	sessionDir := filepath.Join(CacheRoot(dataDir), "session-424242-a1b2c3d4")
	const token = "adopt-retry-token"
	writeSessionTestMarker(t, sessionDir, token)

	readCalls := 0
	setOwnerMarkerHooks(t, nil, func(root string) (sessionOwnerMarker, bool, error) {
		readCalls++
		if readCalls == 1 {
			// Simulate concurrent removal of validRoot right after the outer
			// Lstat(validRoot) succeeded: marker Lstat then hits ENOENT and
			// readSessionOwnerMarkerRaw reports (found=false, err=nil).
			if err := os.RemoveAll(root); err != nil {
				t.Errorf("remove session root in hook: %v", err)
			}
		}
		m, _, ok, err := readSessionOwnerMarkerRaw(root)
		return m, ok, err
	})

	s := NewSessionCacheAt(dataDir, sessionDir, token)
	t.Cleanup(func() { _ = s.Cleanup() })

	if s.Root() != sessionDir {
		t.Fatalf("Root() = %q, want adopted %q after retry instead of fallback to a new session", s.Root(), sessionDir)
	}
	if s.Token() != token {
		t.Fatalf("Token() = %q, want %q (fallback NewSessionCache generates a different token)", s.Token(), token)
	}
	if readCalls != 1 {
		t.Fatalf("marker read calls = %d, want 1 (second attempt saw dir absent and skipped marker read)", readCalls)
	}

	// Adopted session must still materialize its owner marker and clean up normally.
	if err := s.ensureOwnerMarker(); err != nil {
		t.Fatalf("ensureOwnerMarker() on adopted session failed: %v", err)
	}
	m, ok, err := readSessionOwnerMarker(sessionDir)
	if err != nil || !ok || m.Token != token || m.PID != os.Getpid() {
		t.Fatalf("owner marker after materialization = (%+v, %v, %v), want matching token/pid", m, ok, err)
	}
	if err := s.Cleanup(); err != nil {
		t.Fatalf("Cleanup() error = %v", err)
	}
	if _, err := os.Stat(sessionDir); !os.IsNotExist(err) {
		t.Fatalf("session dir still exists after Cleanup: err=%v", err)
	}
}

func TestNewSessionCacheAtStableDirWithoutMarkerDoesNotRetryOrAdopt(t *testing.T) {
	dataDir := t.TempDir()
	sessionDir := filepath.Join(CacheRoot(dataDir), "session-424243-b2c3d4e5")
	if err := os.MkdirAll(sessionDir, 0o755); err != nil {
		t.Fatal(err)
	}

	readCalls := 0
	setOwnerMarkerHooks(t, nil, func(root string) (sessionOwnerMarker, bool, error) {
		readCalls++
		m, _, ok, err := readSessionOwnerMarkerRaw(root)
		return m, ok, err
	})

	s := NewSessionCacheAt(dataDir, sessionDir, "caller-token")
	t.Cleanup(func() { _ = s.Cleanup() })

	if s.Root() == sessionDir {
		t.Fatalf("Root() adopted %q despite stable missing owner marker, want fallback", s.Root())
	}
	if readCalls != 1 {
		t.Fatalf("marker read calls = %d, want 1 (stable missing marker must not be retried)", readCalls)
	}
	if info, err := os.Stat(sessionDir); err != nil || !info.IsDir() {
		t.Fatalf("pre-existing sessionDir was removed by fallback: info=%v err=%v", info, err)
	}
}
