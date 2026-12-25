package lazer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSessionCacheLazyAndCleanup(t *testing.T) {
	dataDir := t.TempDir()
	session := NewSessionCache(dataDir)

	if got, want := session.SkinsDir(), filepath.Join(session.Root(), skinsDirName); got != want {
		t.Fatalf("SkinsDir() = %q, want %q", got, want)
	}
	if !strings.HasPrefix(filepath.Base(session.Root()), "session-") {
		t.Fatalf("unexpected session dir name: %q", session.Root())
	}

	// Lazy creation: nothing should exist on disk yet.
	cacheRoot := CacheRoot(dataDir)
	if _, err := os.Stat(cacheRoot); !os.IsNotExist(err) {
		t.Fatalf("NewSessionCache must not create %q, stat err=%v", cacheRoot, err)
	}
	if _, err := os.Stat(session.Root()); !os.IsNotExist(err) {
		t.Fatalf("NewSessionCache must not create %q, stat err=%v", session.Root(), err)
	}

	srcRoot := t.TempDir()
	f := makeSourceFile(t, srcRoot, "song.osu", "osu content")
	if _, err := MaterializeBeatmapSet(session.Root(), testSet([]FileRef{f})); err != nil {
		t.Fatalf("MaterializeBeatmapSet: %v", err)
	}
	if _, err := os.Stat(session.Root()); err != nil {
		t.Fatalf("expected session dir to exist after materialize: %v", err)
	}

	if err := session.Cleanup(); err != nil {
		t.Fatalf("Cleanup() error = %v", err)
	}
	if _, err := os.Stat(session.Root()); !os.IsNotExist(err) {
		t.Fatalf("session dir still exists after Cleanup: err=%v", err)
	}
	if _, err := os.Stat(cacheRoot); !os.IsNotExist(err) {
		t.Fatalf("empty lazer-cache dir still exists after Cleanup: err=%v", err)
	}

	// Cleanup must be idempotent.
	if err := session.Cleanup(); err != nil {
		t.Fatalf("second Cleanup() error = %v", err)
	}
}

func TestSessionCacheConcurrentSessions(t *testing.T) {
	dataDir := t.TempDir()
	s1 := NewSessionCache(dataDir)
	s2 := NewSessionCache(dataDir)
	if s1.Root() == s2.Root() {
		t.Fatalf("concurrent sessions must get distinct dirs: %q", s1.Root())
	}

	srcRoot := t.TempDir()
	f := makeSourceFile(t, srcRoot, "song.osu", "osu content")
	set := testSet([]FileRef{f})
	if _, err := MaterializeBeatmapSet(s1.Root(), set); err != nil {
		t.Fatal(err)
	}
	if _, err := MaterializeBeatmapSet(s2.Root(), set); err != nil {
		t.Fatal(err)
	}

	if err := s1.Cleanup(); err != nil {
		t.Fatalf("s1.Cleanup() error = %v", err)
	}
	if _, err := os.Stat(s1.Root()); !os.IsNotExist(err) {
		t.Fatalf("s1 dir still exists after s1.Cleanup: err=%v", err)
	}
	if _, err := os.Stat(s2.Root()); err != nil {
		t.Fatalf("s2 dir must remain intact after s1.Cleanup: %v", err)
	}
	if _, err := os.Stat(CacheRoot(dataDir)); err != nil {
		t.Fatalf("lazer-cache parent must remain while s2 exists: %v", err)
	}

	if err := s2.Cleanup(); err != nil {
		t.Fatalf("s2.Cleanup() error = %v", err)
	}
	if _, err := os.Stat(s2.Root()); !os.IsNotExist(err) {
		t.Fatalf("s2 dir still exists after s2.Cleanup: err=%v", err)
	}
	if _, err := os.Stat(CacheRoot(dataDir)); !os.IsNotExist(err) {
		t.Fatalf("empty lazer-cache dir still exists after final Cleanup: err=%v", err)
	}
}

func TestNewSessionCacheAt(t *testing.T) {
	dataDir := t.TempDir()
	explicitDir := filepath.Join(CacheRoot(dataDir), "custom-session")
	s := NewSessionCacheAt(dataDir, explicitDir)
	if s.Root() != explicitDir {
		t.Fatalf("Root() = %q, want %q", s.Root(), explicitDir)
	}
	if err := os.MkdirAll(explicitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := s.Cleanup(); err != nil {
		t.Fatalf("Cleanup() error = %v", err)
	}
	if _, err := os.Stat(explicitDir); !os.IsNotExist(err) {
		t.Fatalf("explicit dir still exists: err=%v", err)
	}
	if _, err := os.Stat(CacheRoot(dataDir)); !os.IsNotExist(err) {
		t.Fatalf("empty lazer-cache dir still exists: err=%v", err)
	}
}
