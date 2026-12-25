package lazer

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
	explicitDir := filepath.Join(CacheRoot(dataDir), "session-custom")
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

func TestValidateSessionCacheDirAndFallback(t *testing.T) {
	dataDir := t.TempDir()
	cacheRoot := CacheRoot(dataDir)
	validDir := filepath.Join(cacheRoot, "session-12345-deadbeef")

	got, err := ValidateSessionCacheDir(dataDir, validDir)
	if err != nil {
		t.Fatalf("expected valid dir %q, got err=%v", validDir, err)
	}
	if got != validDir {
		t.Fatalf("ValidateSessionCacheDir = %q, want %q", got, validDir)
	}

	// Create an innocent directory outside lazer-cache to ensure fallback never deletes it.
	innocentDir := filepath.Join(t.TempDir(), "keep-me")
	if err := os.MkdirAll(innocentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	innocentFile := filepath.Join(innocentDir, "important.txt")
	if err := os.WriteFile(innocentFile, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		dir  string
	}{
		{"empty", ""},
		{"whitespace", "   "},
		{"fs root", string(filepath.Separator)},
		{"dataDir", dataDir},
		{"cacheRoot", cacheRoot},
		{"wrong prefix", filepath.Join(cacheRoot, "custom-session")},
		{"bare prefix", filepath.Join(cacheRoot, "session-")},
		{"nested child", filepath.Join(cacheRoot, "session-a", "session-b")},
		{"outside cacheRoot", innocentDir},
		{"trailing dot", filepath.Join(cacheRoot, "session-abc.")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ValidateSessionCacheDir(dataDir, tc.dir); err == nil {
				t.Fatalf("ValidateSessionCacheDir(%q) unexpectedly succeeded", tc.dir)
			}
			s := NewSessionCacheAt(dataDir, tc.dir)
			t.Cleanup(func() { _ = s.Cleanup() })
			if s.Root() == tc.dir || filepath.Dir(s.Root()) != cacheRoot || !strings.HasPrefix(filepath.Base(s.Root()), "session-") {
				t.Fatalf("NewSessionCacheAt(%q) did not fall back safely: got %q", tc.dir, s.Root())
			}
		})
	}

	t.Run("symlink session", func(t *testing.T) {
		targetOutside := t.TempDir()
		if err := os.MkdirAll(cacheRoot, 0o755); err != nil {
			t.Fatal(err)
		}
		symlinkSession := filepath.Join(cacheRoot, "session-symlink")
		if err := os.Symlink(targetOutside, symlinkSession); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		t.Cleanup(func() { _ = os.Remove(symlinkSession) })

		if _, err := ValidateSessionCacheDir(dataDir, symlinkSession); err == nil {
			t.Fatalf("ValidateSessionCacheDir(%q) unexpectedly succeeded", symlinkSession)
		}
		s := NewSessionCacheAt(dataDir, symlinkSession)
		if s.Root() == symlinkSession || filepath.Dir(s.Root()) != cacheRoot || !strings.HasPrefix(filepath.Base(s.Root()), "session-") {
			t.Fatalf("NewSessionCacheAt(%q) did not fall back safely: got %q", symlinkSession, s.Root())
		}
		_ = s.Cleanup()
		if _, err := os.Stat(targetOutside); err != nil {
			t.Fatalf("symlink target removed: %v", err)
		}
	})

	// Verify cleanup of fallback sessions left innocent directory intact.
	if _, err := os.Stat(innocentFile); err != nil {
		t.Fatalf("innocent file removed: %v", err)
	}
}

func TestSessionCacheCleanupRaceWithMaterialize(t *testing.T) {
	srcRoot := t.TempDir()
	f := makeSourceFile(t, srcRoot, "song.osu", "osu race content")
	set := testSet([]FileRef{f})

	for iter := 0; iter < 20; iter++ {
		dataDir := t.TempDir()
		s := NewSessionCache(dataDir)
		root := s.Root()

		var wg sync.WaitGroup
		const workers = 6
		start := make(chan struct{})
		errs := make(chan error, workers+1)

		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, err := MaterializeBeatmapSet(root, set)
				if err != nil && !errors.Is(err, ErrSessionClosed) {
					errs <- err
				}
			}()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if err := s.Cleanup(); err != nil {
				errs <- err
			}
		}()
		close(start)
		wg.Wait()
		close(errs)

		for err := range errs {
			t.Fatalf("iter %d unexpected error: %v", iter, err)
		}
		if _, err := os.Stat(root); !os.IsNotExist(err) {
			t.Fatalf("iter %d: session root %q still exists after concurrent Cleanup (err=%v)", iter, root, err)
		}
		// Materializing strictly after Cleanup must fail with ErrSessionClosed and not recreate root.
		if _, err := MaterializeBeatmapSet(root, set); !errors.Is(err, ErrSessionClosed) {
			t.Fatalf("iter %d: post-Cleanup MaterializeBeatmapSet err = %v, want ErrSessionClosed", iter, err)
		}
		if _, err := os.Stat(root); !os.IsNotExist(err) {
			t.Fatalf("iter %d: post-Cleanup MaterializeBeatmapSet recreated %q", iter, root)
		}
	}
}

func TestNewSessionCacheEmptyDataDirAndSymlinkParent(t *testing.T) {
	t.Run("empty dataDir never touches CWD", func(t *testing.T) {
		origWD, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		tmpWD := t.TempDir()
		if err := os.Chdir(tmpWD); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chdir(origWD) })

		s1 := NewSessionCache("")
		s2 := NewSessionCacheAt("   ", filepath.Join(tmpWD, "lazer-cache", "session-abc"))
		if s1.Root() != "" || s2.Root() != "" {
			t.Fatalf("expected empty roots for blank dataDir, got %q and %q", s1.Root(), s2.Root())
		}
		if err := s1.Cleanup(); err != nil {
			t.Fatalf("empty session Cleanup: %v", err)
		}
		if _, err := os.Stat(filepath.Join(tmpWD, "lazer-cache")); !os.IsNotExist(err) {
			t.Fatalf("lazer-cache created in CWD: err=%v", err)
		}
	})

	t.Run("symlinked lazer-cache parent rejected by Materialize and Cleanup", func(t *testing.T) {
		dataDir := t.TempDir()
		outside := t.TempDir()
		cacheRoot := CacheRoot(dataDir)
		s := NewSessionCache(dataDir)

		if err := os.Symlink(outside, cacheRoot); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		outsideSession := filepath.Join(outside, filepath.Base(s.Root()))
		if err := os.MkdirAll(outsideSession, 0o755); err != nil {
			t.Fatal(err)
		}
		sentinel := filepath.Join(outsideSession, "keep.txt")
		if err := os.WriteFile(sentinel, []byte("keep"), 0o644); err != nil {
			t.Fatal(err)
		}

		srcRoot := t.TempDir()
		f := makeSourceFile(t, srcRoot, "song.osu", "osu content")
		if _, err := MaterializeBeatmapSet(s.Root(), testSet([]FileRef{f})); err == nil {
			t.Fatal("MaterializeBeatmapSet succeeded through symlinked lazer-cache parent")
		}
		if err := s.Cleanup(); err == nil {
			t.Fatal("Cleanup succeeded through symlinked lazer-cache parent")
		}
		if _, err := os.Stat(sentinel); err != nil {
			t.Fatalf("Cleanup deleted outside sentinel file: %v", err)
		}
	})
}
