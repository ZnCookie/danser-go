package lazer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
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
	s := NewSessionCacheAt(dataDir, explicitDir, "explicit-token")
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
		{"trailing dot slash", filepath.Join(cacheRoot, "session-abc.") + string(filepath.Separator)},
		{"trailing dot dot-segment", filepath.Join(cacheRoot, "session-abc.") + string(filepath.Separator) + "."},
		{"trailing space slash", filepath.Join(cacheRoot, "session-abc ") + string(filepath.Separator)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ValidateSessionCacheDir(dataDir, tc.dir); err == nil {
				t.Fatalf("ValidateSessionCacheDir(%q) unexpectedly succeeded", tc.dir)
			}
			s := NewSessionCacheAt(dataDir, tc.dir, "explicit-token")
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
		s := NewSessionCacheAt(dataDir, symlinkSession, "explicit-token")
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
		s2 := NewSessionCacheAt("   ", filepath.Join(tmpWD, "lazer-cache", "session-abc"), "explicit-token")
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

func TestSessionCleanupCancelsInFlightOpBeforeWriteLock(t *testing.T) {
	dataDir := t.TempDir()
	s := NewSessionCache(dataDir)

	opCtx, release, err := beginSessionOp(context.Background(), s.Root())
	if err != nil {
		t.Fatalf("beginSessionOp: %v", err)
	}
	if err := opCtx.Err(); err != nil {
		t.Fatalf("opCtx already cancelled before Cleanup: %v", err)
	}

	cleanupDone := make(chan error, 1)
	go func() { cleanupDone <- s.Cleanup() }()

	// opCtx must be cancelled by Cleanup while release() (and therefore
	// opMu.RUnlock) has NOT been called yet.
	select {
	case <-opCtx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("opCtx was not cancelled by Cleanup before RLock release")
	}
	select {
	case err := <-cleanupDone:
		t.Fatalf("Cleanup returned before RLock was released: %v", err)
	case <-time.After(20 * time.Millisecond):
	}

	// release is idempotent and must unblock Cleanup cleanly.
	release()
	release()

	select {
	case err := <-cleanupDone:
		if err != nil {
			t.Fatalf("Cleanup() error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Cleanup did not finish after release()")
	}
}

func TestSessionMaterializeCancelledByCleanup(t *testing.T) {
	origLink := linkFile
	t.Cleanup(func() { linkFile = origLink })

	dataDir := t.TempDir()
	s := NewSessionCache(dataDir)

	srcRoot := t.TempDir()
	f1 := makeSourceFile(t, srcRoot, "first.mp3", "audio one")
	f2 := makeSourceFile(t, srcRoot, "second.mp3", "audio two")
	set := testSet([]FileRef{f1, f2})

	started := make(chan struct{})
	proceed := make(chan struct{})
	var once sync.Once
	linkFile = func(_, _ string) error {
		once.Do(func() { close(started) })
		select {
		case <-proceed:
		case <-time.After(3 * time.Second):
		}
		return errors.New("EXDEV")
	}

	matDone := make(chan error, 1)
	go func() {
		_, err := MaterializeBeatmapSet(s.Root(), set)
		matDone <- err
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("materialize did not reach linkFile")
	}

	cleanupDone := make(chan error, 1)
	go func() { cleanupDone <- s.Cleanup() }()

	// Give Cleanup a moment to cancel the session context while linkFile blocks,
	// then let the copy branch proceed: it must abort instead of committing.
	time.Sleep(20 * time.Millisecond)
	close(proceed)

	select {
	case err := <-matDone:
		if err == nil || (!errors.Is(err, ErrSessionClosed) && !errors.Is(err, context.Canceled)) {
			t.Fatalf("in-flight materialize error = %v, want session closed/canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("materialize did not abort after Cleanup cancellation")
	}
	select {
	case err := <-cleanupDone:
		if err != nil {
			t.Fatalf("Cleanup() error = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Cleanup blocked after materialize abort")
	}
	if _, err := os.Stat(s.Root()); !os.IsNotExist(err) {
		t.Fatalf("session root still exists after cleanup: %v", err)
	}
}

func TestMaterializeContextCancelledVariants(t *testing.T) {
	srcRoot := t.TempDir()
	f := makeSourceFile(t, srcRoot, "song.osu", "osu content")
	set := testSet([]FileRef{f})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	cacheRoot := filepath.Join(t.TempDir(), "must-not-exist")
	if _, err := MaterializeBeatmapSetContext(ctx, cacheRoot, set); !errors.Is(err, context.Canceled) {
		t.Fatalf("MaterializeBeatmapSetContext err = %v, want context.Canceled", err)
	}
	if _, err := os.Stat(cacheRoot); !os.IsNotExist(err) {
		t.Fatalf("cancelled MaterializeBeatmapSetContext created cacheRoot: err=%v", err)
	}

	skin := Skin{ID: "skin-ctx", Kind: SkinLegacy, FileCount: 1, Files: []FileRef{f}}
	if _, err := MaterializeSkinContext(ctx, cacheRoot, skin); !errors.Is(err, context.Canceled) {
		t.Fatalf("MaterializeSkinContext err = %v, want context.Canceled", err)
	}

	bm := Beatmap{
		SetID: "set-ctx", SetHash: set.Hash, SetFiles: set.Files,
		RulesetShort: "osu", OSU: f, MD5Hash: f.Hash,
	}
	if _, err := LoadBeatmapContext(ctx, cacheRoot, bm); !errors.Is(err, context.Canceled) {
		t.Fatalf("LoadBeatmapContext err = %v, want context.Canceled", err)
	}
	if _, err := os.Stat(cacheRoot); !os.IsNotExist(err) {
		t.Fatalf("cancelled context variants created cacheRoot: err=%v", err)
	}

	// nil ctx behaves as context.Background().
	if _, err := MaterializeBeatmapSetContext(nil, t.TempDir(), set); err != nil {
		t.Fatalf("nil ctx MaterializeBeatmapSetContext: %v", err)
	}
}

func TestBeginSessionOpCallerContextAndMultiSession(t *testing.T) {
	dataDir := t.TempDir()
	shared := filepath.Join(CacheRoot(dataDir), "session-shared-ctx")
	s1 := NewSessionCacheAt(dataDir, shared, "shared-token")
	s2 := NewSessionCacheAt(dataDir, shared, "shared-token")
	t.Cleanup(func() { _ = s2.Cleanup() })

	ctx, cancel := context.WithCancel(context.Background())
	opCtx, release, err := beginSessionOp(ctx, shared)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case <-opCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("opCtx not cancelled when caller ctx cancelled")
	}
	release()

	// Closing only s1 must cancel ops bound to the shared root (both sessions).
	opCtx2, release2, err := beginSessionOp(context.Background(), shared)
	if err != nil {
		t.Fatal(err)
	}
	defer release2()
	c1Done := make(chan error, 1)
	go func() { c1Done <- s1.Cleanup() }()
	select {
	case <-opCtx2.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("s1.Cleanup did not cancel shared opCtx")
	}
	release2()
	select {
	case err := <-c1Done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("s1.Cleanup did not complete")
	}
}

func TestConcurrentSessionParentRemoveRecreateNoENOENT(t *testing.T) {
	dataDir := t.TempDir()
	srcRoot := t.TempDir()
	f := makeSourceFile(t, srcRoot, "song.osu", "shared song content")
	set := testSet([]FileRef{f})

	const workers = 6
	const rounds = 25
	var wg sync.WaitGroup
	errs := make(chan error, workers*rounds)
	start := make(chan struct{})

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for r := 0; r < rounds; r++ {
				s := NewSessionCache(dataDir)
				_, err := MaterializeBeatmapSet(s.Root(), set)
				cerr := s.Cleanup()
				if err != nil && !errors.Is(err, ErrSessionClosed) && !errors.Is(err, context.Canceled) {
					errs <- err
				}
				if cerr != nil {
					errs <- cerr
				}
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("unexpected error during concurrent session create/cleanup: %v", err)
	}
}

func TestCleanupOrphanCachesAndPID(t *testing.T) {
	if alive, known := isProcessAlive(0); alive || known {
		t.Fatalf("isProcessAlive(0) = (%v, %v), want (false, false)", alive, known)
	}
	if alive, known := isProcessAlive(-42); alive || known {
		t.Fatalf("isProcessAlive(-42) = (%v, %v), want (false, false)", alive, known)
	}
	if alive, known := isProcessAlive(os.Getpid()); !alive || !known {
		t.Fatalf("isProcessAlive(self) = (%v, %v), want (true, true)", alive, known)
	}
	if alive, known := isProcessAlive(99999999); alive || !known {
		t.Fatalf("isProcessAlive(dead pid) = (%v, %v), want (false, true)", alive, known)
	}

	if got := CleanupOrphanCaches("", time.Hour); got != 0 {
		t.Fatalf("empty dataDir CleanupOrphanCaches = %d, want 0", got)
	}
	if got := CleanupOrphanCaches(filepath.Join(t.TempDir(), "missing"), time.Hour); got != 0 {
		t.Fatalf("missing cache root CleanupOrphanCaches = %d, want 0", got)
	}

	dataDir := t.TempDir()
	cacheRoot := CacheRoot(dataDir)
	if err := os.MkdirAll(cacheRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	// Active registered session must never be removed, even with old mtime.
	active := NewSessionCache(dataDir)
	t.Cleanup(func() { _ = active.Cleanup() })
	if err := os.MkdirAll(active.Root(), 0o755); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(active.Root(), oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	// Dead PID session with fresh mtime -> removed.
	deadDir := filepath.Join(cacheRoot, "session-99999999-deadbeef")
	if err := os.MkdirAll(deadDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deadDir, "marker.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Live session owned by current PID (not in registry) survives; its stale
	// staging dirs inside beatmap-sets/skins are cleaned, fresh and symlinks kept.
	liveDir := filepath.Join(cacheRoot, "session-"+strconv.Itoa(os.Getpid())+"-abcdef01")
	liveSetTmp := filepath.Join(liveDir, beatmapSetsDirName, ".tmp-stale")
	liveSkinOld := filepath.Join(liveDir, skinsDirName, ".old-stale")
	liveFreshTmp := filepath.Join(liveDir, beatmapSetsDirName, ".tmp-fresh")
	for _, d := range []string{liveSetTmp, liveSkinOld, liveFreshTmp} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{liveSetTmp, liveSkinOld} {
		if err := os.Chtimes(d, oldTime, oldTime); err != nil {
			t.Fatal(err)
		}
	}

	// Stale direct .tmp-/.old- under cacheRoot removed; stale session-* with
	// unparseable PID removed by mtime only.
	rootTmp := filepath.Join(cacheRoot, ".tmp-root")
	rootOld := filepath.Join(cacheRoot, ".old-root")
	customOld := filepath.Join(cacheRoot, "session-custom")
	for _, d := range []string{rootTmp, rootOld, customOld} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(d, oldTime, oldTime); err != nil {
			t.Fatal(err)
		}
	}
	freshRootTmp := filepath.Join(cacheRoot, ".tmp-fresh-root")
	if err := os.MkdirAll(freshRootTmp, 0o755); err != nil {
		t.Fatal(err)
	}

	// Symlinks at every level are skipped and their targets remain untouched.
	outside := t.TempDir()
	sentinel := filepath.Join(outside, "sentinel.txt")
	if err := os.WriteFile(sentinel, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	symSession := filepath.Join(cacheRoot, "session-symlink")
	symTmp := filepath.Join(liveDir, beatmapSetsDirName, ".tmp-symlink")
	for linkPath, target := range map[string]string{symSession: outside, symTmp: outside} {
		if err := os.Symlink(target, linkPath); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
	}

	removed := CleanupOrphanCaches(dataDir, 24*time.Hour)
	if removed < 5 {
		t.Errorf("CleanupOrphanCaches removed = %d, want at least 5", removed)
	}

	for _, p := range []string{deadDir, liveSetTmp, liveSkinOld, rootTmp, rootOld, customOld} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Errorf("expected %q removed, stat err = %v", p, err)
		}
	}
	for _, p := range []string{active.Root(), liveDir, liveFreshTmp, freshRootTmp, symSession, symTmp, sentinel} {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("expected %q preserved, stat err = %v", p, err)
		}
	}

	// A cacheRoot symlink itself must be rejected without touching its target.
	symDataDir := t.TempDir()
	outsideCache := t.TempDir()
	outsideSub := filepath.Join(outsideCache, "session-99999999-deadbeef")
	if err := os.MkdirAll(outsideSub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideCache, CacheRoot(symDataDir)); err != nil {
		t.Fatal(err)
	}
	if got := CleanupOrphanCaches(symDataDir, time.Hour); got != 0 {
		t.Fatalf("symlink cacheRoot removed %d entries, want 0", got)
	}
	if _, err := os.Stat(outsideSub); err != nil {
		t.Fatalf("symlink cacheRoot target modified: %v", err)
	}
}

func TestCleanupOrphanCachesSkipsSymlinkedMaterializationDirs(t *testing.T) {
	dataDir := t.TempDir()
	cacheRoot := CacheRoot(dataDir)
	liveDir := filepath.Join(cacheRoot, "session-"+strconv.Itoa(os.Getpid())+"-symsub")
	if err := os.MkdirAll(liveDir, 0o755); err != nil {
		t.Fatal(err)
	}

	oldTime := time.Now().Add(-48 * time.Hour)
	outsideSets := t.TempDir()
	outsideSkins := t.TempDir()
	staleSet := filepath.Join(outsideSets, ".tmp-stale-set")
	staleSkin := filepath.Join(outsideSkins, ".old-stale-skin")
	for _, d := range []string{staleSet, staleSkin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(d, oldTime, oldTime); err != nil {
			t.Fatal(err)
		}
	}

	links := map[string]string{
		filepath.Join(liveDir, beatmapSetsDirName): outsideSets,
		filepath.Join(liveDir, skinsDirName):       outsideSkins,
	}
	for link, target := range links {
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
	}

	if removed := CleanupOrphanCaches(dataDir, 24*time.Hour); removed != 0 {
		t.Fatalf("CleanupOrphanCaches removed %d entries through symlinked materialization dirs, want 0", removed)
	}
	for _, p := range []string{staleSet, staleSkin} {
		if _, err := os.Lstat(p); err != nil {
			t.Fatalf("symlinked materialization target %q was modified: %v", p, err)
		}
	}
}

func TestRawSessionBase(t *testing.T) {
	cases := []struct {
		path string
		want string
	}{
		{"", ""},
		{".", ""},
		{"/", ""},
		{"/cache/lazer-cache/session-abc", "session-abc"},
		{"/cache/lazer-cache/session-abc/", "session-abc"},
		{"/cache/lazer-cache/session-abc./.", "session-abc."},
		{`C:\cache\lazer-cache\session-abc.`, "session-abc."},
		{`C:\cache\lazer-cache\session-abc.\.`, "session-abc."},
		{`C:\cache\lazer-cache\session-abc \`, "session-abc "},
		{`C:\cache\lazer-cache\session-abc\..`, ".."},
	}
	for _, tc := range cases {
		if got := rawSessionBase(tc.path); got != tc.want {
			t.Errorf("rawSessionBase(%q) = %q, want %q", tc.path, got, tc.want)
		}
	}
}
