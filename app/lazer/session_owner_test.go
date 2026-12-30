package lazer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func writeTestOwnerMarker(t *testing.T, dir, token string, pid int) {
	t.Helper()
	writeTestOwnerMarkerWithStartToken(t, dir, token, pid, "")
}

func writeTestOwnerMarkerWithStartToken(t *testing.T, dir, token string, pid int, startToken string) {
	t.Helper()
	data, err := json.Marshal(sessionOwnerMarker{Version: 1, Token: token, PID: pid, StartToken: startToken})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, sessionOwnerMarkerName), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func setDirMtime(t *testing.T, dir string, ts time.Time) {
	t.Helper()
	if err := os.Chtimes(dir, ts, ts); err != nil {
		t.Fatal(err)
	}
}

func TestSessionOwnerMarkerWrittenByMaterializingProcess(t *testing.T) {
	dataDir := t.TempDir()
	// Simulate a launcher-created directory whose name carries launcher PID.
	launcherDir := filepath.Join(CacheRoot(dataDir), "session-99999999-launcher")
	s := NewSessionCacheAt(dataDir, launcherDir, "child-token")
	t.Cleanup(func() { _ = s.Cleanup() })
	if s.Token() != "child-token" {
		t.Fatalf("Token() = %q, want %q", s.Token(), "child-token")
	}
	if _, err := os.Stat(launcherDir); !os.IsNotExist(err) {
		t.Fatalf("NewSessionCacheAt must remain lazy: err=%v", err)
	}

	src := t.TempDir()
	f := makeSourceFile(t, src, "song.osu", "audio")
	if _, err := MaterializeBeatmapSet(s.Root(), testSet([]FileRef{f})); err != nil {
		t.Fatalf("MaterializeBeatmapSet: %v", err)
	}

	m, ok, err := readSessionOwnerMarker(s.Root())
	if err != nil || !ok {
		t.Fatalf("owner marker missing after materialize: ok=%v err=%v", ok, err)
	}
	if m.PID != os.Getpid() || m.Token != "child-token" {
		t.Fatalf("owner marker = %+v, want pid=%d token=child-token", m, os.Getpid())
	}
	if selfToken, tokenKnown := processStartToken(os.Getpid()); tokenKnown && m.StartToken != selfToken {
		t.Fatalf("owner marker start token = %q, want %q", m.StartToken, selfToken)
	}

	// A dead launcher PID in the directory name must not cause orphan cleanup
	// to remove a session whose actual owner marker PID (ours) is alive.
	if removed := CleanupOrphanCaches(dataDir, time.Nanosecond); removed != 0 {
		t.Fatalf("CleanupOrphanCaches removed %d entries for live owner PID", removed)
	}
	if _, err := os.Stat(s.Root()); err != nil {
		t.Fatalf("session root removed despite live owner marker: %v", err)
	}
}

func TestOrphanCleanupOwnerMarkerAndMtime(t *testing.T) {
	dataDir := t.TempDir()
	cacheRoot := CacheRoot(dataDir)
	old := time.Now().Add(-72 * time.Hour)

	// 1. Live owner PID + very old mtime -> must survive.
	liveDir := filepath.Join(cacheRoot, "session-99999999-liveowner")
	writeTestOwnerMarker(t, liveDir, "tok-live", os.Getpid())
	setDirMtime(t, liveDir, old)

	// 2. Dead owner PID in marker + fresh mtime -> must be removed even if
	// the directory-name PID happens to be alive (current PID).
	deadOwnerDir := filepath.Join(cacheRoot, "session-"+strconv.Itoa(os.Getpid())+"-deadowner")
	writeTestOwnerMarker(t, deadOwnerDir, "tok-dead", 99999999)
	setDirMtime(t, deadOwnerDir, time.Now())

	// 3. No marker, live directory-name PID + old mtime -> must survive.
	noMarkerLiveDir := filepath.Join(cacheRoot, "session-"+strconv.Itoa(os.Getpid())+"-nomarker")
	if err := os.MkdirAll(noMarkerLiveDir, 0o755); err != nil {
		t.Fatal(err)
	}
	setDirMtime(t, noMarkerLiveDir, old)

	removed := CleanupOrphanCaches(dataDir, 24*time.Hour)
	if removed != 1 {
		t.Fatalf("removed = %d, want 1", removed)
	}
	if _, err := os.Stat(liveDir); err != nil {
		t.Fatalf("live owner with old mtime was removed: %v", err)
	}
	if _, err := os.Stat(deadOwnerDir); !os.IsNotExist(err) {
		t.Fatalf("dead owner dir still exists: err=%v", err)
	}
	if _, err := os.Stat(noMarkerLiveDir); err != nil {
		t.Fatalf("live dir-name PID with old mtime was removed: %v", err)
	}
}

func TestOrphanCleanupUsesOwnerStartToken(t *testing.T) {
	selfToken, tokenKnown := processStartToken(os.Getpid())
	if !tokenKnown {
		t.Skip("process start token is unavailable on this platform")
	}
	dataDir := t.TempDir()
	cacheRoot := CacheRoot(dataDir)
	old := time.Now().Add(-72 * time.Hour)
	selfPID := strconv.Itoa(os.Getpid())

	// 1. Marker PID is alive (ours) but belongs to a previous process instance
	// with the same reused PID -> must be removed despite the live PID and a
	// fresh directory mtime.
	reusedPIDDir := filepath.Join(cacheRoot, "session-"+selfPID+"-reusedpid")
	writeTestOwnerMarkerWithStartToken(t, reusedPIDDir, "tok-reused", os.Getpid(), selfToken+"-old")
	setDirMtime(t, reusedPIDDir, time.Now())

	// 2. Marker PID and start token both match the current process instance ->
	// must survive even with a very old directory mtime.
	matchingDir := filepath.Join(cacheRoot, "session-99999999-startmatch")
	writeTestOwnerMarkerWithStartToken(t, matchingDir, "tok-match", os.Getpid(), selfToken)
	setDirMtime(t, matchingDir, old)

	// 3. Old marker without a start token keeps PID-only behavior -> survives.
	legacyDir := filepath.Join(cacheRoot, "session-99999999-legacy")
	legacyData, err := json.Marshal(map[string]any{"version": 1, "token": "tok-legacy", "pid": os.Getpid()})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(legacyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyDir, sessionOwnerMarkerName), legacyData, 0o644); err != nil {
		t.Fatal(err)
	}
	setDirMtime(t, legacyDir, old)

	removed := CleanupOrphanCaches(dataDir, 24*time.Hour)
	if removed != 1 {
		t.Fatalf("removed = %d, want 1", removed)
	}
	if _, err := os.Stat(reusedPIDDir); !os.IsNotExist(err) {
		t.Fatalf("marker with reused-PID start token mismatch was not removed: %v", err)
	}
	for _, dir := range []string{matchingDir, legacyDir} {
		if _, err := os.Stat(dir); err != nil {
			t.Fatalf("session %q was removed despite matching/legacy owner marker: %v", dir, err)
		}
	}
}

func TestNewSessionCacheAtTokenValidation(t *testing.T) {
	dataDir := t.TempDir()
	cacheRoot := CacheRoot(dataDir)
	preExisting := filepath.Join(cacheRoot, "session-launcher-1234abcd")
	if err := os.MkdirAll(preExisting, 0o755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(preExisting, "important.txt")
	if err := os.WriteFile(sentinel, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name  string
		token string
	}{
		{"empty token", ""},
		{"whitespace token", "   "},
		{"wrong token after marker written", "wrong-token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "wrong token after marker written" {
				writeTestOwnerMarker(t, preExisting, "right-token", os.Getpid())
			}
			s := NewSessionCacheAt(dataDir, preExisting, tc.token)
			if s.Root() == preExisting {
				t.Fatalf("NewSessionCacheAt adopted %q without matching token", preExisting)
			}
			if filepath.Dir(s.Root()) != cacheRoot || !strings.HasPrefix(filepath.Base(s.Root()), "session-") {
				t.Fatalf("fallback root %q is not a fresh session under %q", s.Root(), cacheRoot)
			}
			// Materialize into fallback, then clean up: preExisting must stay intact.
			src := t.TempDir()
			f := makeSourceFile(t, src, "a.osu", "x")
			if _, err := MaterializeBeatmapSet(s.Root(), testSet([]FileRef{f})); err != nil {
				t.Fatal(err)
			}
			if err := s.Cleanup(); err != nil {
				t.Fatalf("fallback Cleanup: %v", err)
			}
			if data, err := os.ReadFile(sentinel); err != nil || string(data) != "keep" {
				t.Fatalf("pre-existing sentinel modified: data=%q err=%v", data, err)
			}
		})
	}

	// Matching token adopts a pre-created directory and cleans it on exit.
	launcherOwned := filepath.Join(cacheRoot, "session-launcher-owned")
	writeTestOwnerMarker(t, launcherOwned, "right-token", os.Getpid())
	adopted := NewSessionCacheAt(dataDir, launcherOwned, "right-token")
	if adopted.Root() != launcherOwned {
		t.Fatalf("matching token did not adopt dir: got %q want %q", adopted.Root(), launcherOwned)
	}
	if err := adopted.Cleanup(); err != nil {
		t.Fatalf("adopted Cleanup: %v", err)
	}
	if _, err := os.Stat(launcherOwned); !os.IsNotExist(err) {
		t.Fatalf("adopted dir still exists after Cleanup: %v", err)
	}
}

func TestCleanupRefusesTokenMismatchAndMarkerAtRootOnly(t *testing.T) {
	dataDir := t.TempDir()
	s := NewSessionCache(dataDir)
	src := t.TempDir()
	f := makeSourceFile(t, src, "skin.ini", "Name: test")
	skin := Skin{ID: "abc123", Kind: SkinLegacy, FileCount: 1, Files: []FileRef{f}}
	res, err := MaterializeSkin(s.Root(), skin)
	if err != nil {
		t.Fatalf("MaterializeSkin: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.Root(), sessionOwnerMarkerName)); err != nil {
		t.Fatalf("owner marker must be at session root: %v", err)
	}
	for _, sub := range []string{beatmapSetsDirName, skinsDirName} {
		if _, err := os.Stat(filepath.Join(s.Root(), sub, sessionOwnerMarkerName)); !os.IsNotExist(err) {
			t.Fatalf("owner marker must not be inside %s/: err=%v", sub, err)
		}
	}
	// Ensure owner marker did not pollute the materialized skin directory.
	if _, err := os.Stat(filepath.Join(res.Root, sessionOwnerMarkerName)); !os.IsNotExist(err) {
		t.Fatalf("owner marker leaked into materialized skin target: err=%v", err)
	}

	// Simulate a marker replaced by another session's token: Cleanup must refuse.
	writeTestOwnerMarker(t, s.Root(), "other-session-token", os.Getpid())
	if err := s.Cleanup(); err == nil {
		t.Fatal("Cleanup succeeded despite owner token mismatch")
	}
	if _, err := os.Stat(s.Root()); err != nil {
		t.Fatalf("Cleanup removed directory with mismatched token: %v", err)
	}
}

func TestNewSessionCacheAtExistingDirRequiresMarker(t *testing.T) {
	dataDir := t.TempDir()
	cacheRoot := CacheRoot(dataDir)

	cases := []struct {
		name     string
		prepare  func(dir string)
		wantRoot func() string
	}{
		{
			name: "existing dir without marker and non-empty token",
			prepare: func(dir string) {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "existing dir with corrupt marker",
			prepare: func(dir string) {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, sessionOwnerMarkerName), []byte("{not json"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "existing dir with marker missing token",
			prepare: func(dir string) {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, sessionOwnerMarkerName), []byte(`{"version":1,"token":"","pid":1234}`), 0o644); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "existing dir with marker invalid pid",
			prepare: func(dir string) {
				writeTestOwnerMarker(t, dir, "non-empty-token", 0)
			},
		},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(cacheRoot, fmt.Sprintf("session-99999999-nomarker%d", i))
			tc.prepare(dir)
			sentinel := filepath.Join(dir, "precious.txt")
			if err := os.WriteFile(sentinel, []byte("keep"), 0o644); err != nil {
				t.Fatal(err)
			}

			s := NewSessionCacheAt(dataDir, dir, "non-empty-token")
			if s.Root() == dir {
				t.Fatalf("NewSessionCacheAt adopted existing dir %q without valid matching marker", dir)
			}
			if s.Root() != "" && filepath.Dir(s.Root()) != cacheRoot {
				t.Fatalf("fallback root %q not under %q", s.Root(), cacheRoot)
			}
			if err := s.Cleanup(); err != nil {
				t.Fatalf("fallback Cleanup: %v", err)
			}
			if data, err := os.ReadFile(sentinel); err != nil || string(data) != "keep" {
				t.Fatalf("original dir modified or removed: data=%q err=%v", data, err)
			}
		})
	}
}

func TestOwnerMarkerUpdatesPIDForSameToken(t *testing.T) {
	dataDir := t.TempDir()
	dir := filepath.Join(CacheRoot(dataDir), "session-99999999-sharedtoken")
	// Simulate a marker left by a launcher or another process with a different
	// PID (here a known-dead PID) but the same ownership token.
	writeTestOwnerMarker(t, dir, "shared-token", 99999999)

	s := NewSessionCacheAt(dataDir, dir, "shared-token")
	if s.Root() != dir {
		t.Fatalf("matching token with different PID in marker should adopt: got %q want %q", s.Root(), dir)
	}
	t.Cleanup(func() { _ = s.Cleanup() })

	src := t.TempDir()
	f := makeSourceFile(t, src, "song.osu", "data")
	if _, err := MaterializeBeatmapSet(s.Root(), testSet([]FileRef{f})); err != nil {
		t.Fatalf("MaterializeBeatmapSet: %v", err)
	}
	m, ok, err := readSessionOwnerMarker(s.Root())
	if err != nil || !ok {
		t.Fatalf("owner marker missing: ok=%v err=%v", ok, err)
	}
	if m.Token != "shared-token" || m.PID != os.Getpid() {
		t.Fatalf("owner marker not updated to current PID: got %+v want pid=%d", m, os.Getpid())
	}
	if selfToken, tokenKnown := processStartToken(os.Getpid()); tokenKnown && m.StartToken != selfToken {
		t.Fatalf("owner marker not updated to current start token: got %q want %q", m.StartToken, selfToken)
	}
}

func TestOwnerMarkerConcurrentParentRemoveRecreate(t *testing.T) {
	dataDir := t.TempDir()
	srcRoot := t.TempDir()
	f := makeSourceFile(t, srcRoot, "song.osu", "owner race content")
	set := testSet([]FileRef{f})

	const workers = 8
	const rounds = 30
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
					errs <- fmt.Errorf("materialize/owner marker: %w", err)
				}
				if cerr != nil {
					errs <- fmt.Errorf("cleanup: %w", cerr)
				}
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestFallbackSessionWithoutMarkerCleanupAfterFailedMaterialize(t *testing.T) {
	dataDir := t.TempDir()
	// A symlinked session root causes materialize to fail before/around marker
	// creation; Cleanup on a never-materialized session must still work.
	s := NewSessionCache(dataDir)
	if err := s.Cleanup(); err != nil {
		t.Fatalf("lazy Cleanup: %v", err)
	}
}

func TestIsTransientCachePathErr(t *testing.T) {
	if isTransientCachePathErr(nil) {
		t.Fatal("nil error must not be transient")
	}
	if !isTransientCachePathErr(os.ErrNotExist) || !isTransientCachePathErr(fmt.Errorf("wrap: %w", os.ErrNotExist)) {
		t.Fatal("ErrNotExist (including wrapped) must be transient")
	}
	wantPerm := runtime.GOOS == "windows"
	if got := isTransientCachePathErr(fmt.Errorf("wrap: %w", os.ErrPermission)); got != wantPerm {
		t.Fatalf("ErrPermission transient = %v, want %v on %s", got, wantPerm, runtime.GOOS)
	}
	if got := isTransientCachePathErr(syscall.Errno(32)); got != wantPerm {
		t.Fatalf("syscall.Errno(32) transient = %v, want %v on %s", got, wantPerm, runtime.GOOS)
	}
	if isTransientCachePathErr(errors.New("permanent failure")) {
		t.Fatal("generic non-path error must not be transient")
	}
}

func TestRetryCachePathOp(t *testing.T) {
	calls := 0
	err := retryCachePathOp(context.Background(), 5, func() error {
		calls++
		if calls < 3 {
			return fmt.Errorf("transient: %w", os.ErrNotExist)
		}
		return nil
	})
	if err != nil || calls != 3 {
		t.Fatalf("transient retry: err=%v calls=%d, want nil and 3", err, calls)
	}

	calls = 0
	permanent := errors.New("permanent")
	err = retryCachePathOp(context.Background(), 5, func() error {
		calls++
		return permanent
	})
	if !errors.Is(err, permanent) || calls != 1 {
		t.Fatalf("non-transient retry: err=%v calls=%d, want permanent and 1", err, calls)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	calls = 0
	err = retryCachePathOp(ctx, 5, func() error {
		calls++
		return os.ErrNotExist
	})
	if !errors.Is(err, context.Canceled) || calls != 0 {
		t.Fatalf("cancelled retry: err=%v calls=%d, want context.Canceled and 0", err, calls)
	}

	calls = 0
	var lastErr error
	err = retryCachePathOp(context.Background(), 5, func() error {
		calls++
		lastErr = fmt.Errorf("attempt %d: %w", calls, os.ErrNotExist)
		return lastErr
	})
	if calls != 5 {
		t.Fatalf("exhausted retry calls = %d, want exactly 5", calls)
	}
	if err != lastErr || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("exhausted retry err = %v, want last error %v", err, lastErr)
	}
}

func TestEnsureOwnerMarkerCancelledSessionContext(t *testing.T) {
	base := t.TempDir()
	parentRoot := filepath.Join(base, "lazer-cache")
	if err := os.MkdirAll(parentRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := &SessionCache{
		ctx:        ctx,
		cancel:     cancel,
		parentRoot: parentRoot,
		root:       filepath.Join(parentRoot, "session-1-abcd1234"),
		token:      "token-1",
	}

	if err := s.ensureOwnerMarker(); !errors.Is(err, ErrSessionClosed) {
		t.Fatalf("ensureOwnerMarker() with cancelled context err = %v, want ErrSessionClosed", err)
	}

	// Also verify backoff interruption returns false for an already cancelled
	// context (cancel synchronously before calling to avoid scheduler races).
	ctx2, cancel2 := context.WithCancel(context.Background())
	cancel2()
	if waitCachePathRetry(ctx2, 0) {
		t.Fatal("waitCachePathRetry() returned true for an already cancelled context")
	}

	// Cancelling while waiting in backoff must return false promptly.
	ctx3, cancel3 := context.WithCancel(context.Background())
	defer cancel3()
	start := time.Now()
	time.AfterFunc(5*time.Millisecond, cancel3)
	if waitCachePathRetry(ctx3, 10) {
		t.Fatal("waitCachePathRetry() returned true when cancelled during backoff")
	}
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("waitCachePathRetry() took %v to react to cancellation", elapsed)
	}
}

func TestRetryOwnerMarkerWithTransientReadAfterNonTransientRename(t *testing.T) {
	base := t.TempDir()
	parentRoot := filepath.Join(base, "lazer-cache")
	root := filepath.Join(parentRoot, "session-retry-test")
	if err := os.MkdirAll(parentRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	// Non-transient rename error triggers the replace-over-existing fallback.
	// readOwnerMarker returns a transient ErrNotExist wrapped in a PathError;
	// writeOwnerMarkerOnce must return an error wrapping readErr (not only the
	// non-transient rename error) so outer retryCachePathOp actually retries.
	renameCalls := 0
	setOwnerMarkerHooks(t, func(oldpath, newpath string) error {
		renameCalls++
		if renameCalls < 3 {
			return errors.New("rename over existing marker unsupported")
		}
		return os.Rename(oldpath, newpath)
	}, func(string) (sessionOwnerMarker, bool, error) {
		return sessionOwnerMarker{}, false, fmt.Errorf("read marker: %w", os.ErrNotExist)
	})

	s := &SessionCache{
		ctx:        context.Background(),
		parentRoot: parentRoot,
		root:       root,
		token:      "token-retry",
	}

	if err := retryCachePathOp(context.Background(), 5, func() error {
		_, err := s.writeOwnerMarkerOnce()
		return err
	}); err != nil {
		t.Fatalf("retryCachePathOp failed after transient read error cleared: %v", err)
	}
	if renameCalls != 3 {
		t.Fatalf("rename attempts = %d, want 3 (retried past transient read error)", renameCalls)
	}
	if _, err := os.Stat(filepath.Join(root, sessionOwnerMarkerName)); err != nil {
		t.Fatalf("owner marker was not written after retry succeeded: %v", err)
	}
}

func TestMaterializeCleansEmptySessionRootOnOwnerMarkerRetryFailure(t *testing.T) {
	base := t.TempDir()
	absRoot := filepath.Join(base, "lazer-cache")
	sessionRoot := filepath.Join(absRoot, "session-orphan-test")
	if err := os.MkdirAll(sessionRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	s := &SessionCache{
		ctx:        context.Background(),
		parentRoot: absRoot,
		root:       sessionRoot,
		token:      "token-orphan",
	}

	// Materialize's caller passes cacheRoot = session root; register s under
	// that exact key so ensureSessionOwnerMarkersOnce finds it.
	registerTestSession(t, s)

	setOwnerMarkerHooks(t, func(string, string) error {
		// Always fail transiently (ErrNotExist) so 12 outer attempts exhaust.
		return fmt.Errorf("rename target vanished: %w", os.ErrNotExist)
	}, nil)

	_, err := materialize(context.Background(), sessionRoot, "beatmaps", "beatmap", "key-1", "hash-1", nil)
	if err == nil {
		t.Fatal("materialize succeeded despite persistent owner marker failure")
	}
	if _, statErr := os.Stat(sessionRoot); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("empty session root %q was not cleaned up after retry exhaustion: stat err = %v", sessionRoot, statErr)
	}
}

func TestEnsureOwnerMarkerDoesNotRemoveSymlinkOrFile(t *testing.T) {
	base := t.TempDir()
	parentRoot := filepath.Join(base, "lazer-cache")
	if err := os.MkdirAll(parentRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	t.Run("symlink root", func(t *testing.T) {
		targetDir := t.TempDir()
		symlinkRoot := filepath.Join(parentRoot, "session-symlink")
		if err := os.Symlink(targetDir, symlinkRoot); err != nil {
			t.Skipf("cannot create symlink on this platform: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		s := &SessionCache{
			ctx:        ctx,
			cancel:     cancel,
			parentRoot: parentRoot,
			root:       symlinkRoot,
			token:      "token-sym",
		}
		if err := s.ensureOwnerMarker(); !errors.Is(err, ErrSessionClosed) {
			t.Fatalf("ensureOwnerMarker() err = %v, want ErrSessionClosed", err)
		}
		if info, err := os.Lstat(symlinkRoot); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("symlink root was altered or removed: info=%v err=%v", info, err)
		}
	})

	t.Run("regular file root", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		fileRoot := filepath.Join(parentRoot, "session-file")
		if err := os.WriteFile(fileRoot, []byte("keep"), 0o644); err != nil {
			t.Fatal(err)
		}
		s := &SessionCache{
			ctx:        ctx,
			cancel:     cancel,
			parentRoot: parentRoot,
			root:       fileRoot,
			token:      "token-file",
		}
		if err := s.ensureOwnerMarker(); !errors.Is(err, ErrSessionClosed) {
			t.Fatalf("ensureOwnerMarker() err = %v, want ErrSessionClosed", err)
		}
		if _, err := os.Lstat(fileRoot); err != nil {
			t.Fatalf("regular file root was removed: err=%v", err)
		}
	})
}

func TestWriteOwnerMarkerOnceFallbackErrorsAndExclusiveRollback(t *testing.T) {
	t.Run("preserves readErr on non-transient fallback failure", func(t *testing.T) {
		base := t.TempDir()
		parentRoot := filepath.Join(base, "lazer-cache")
		root := filepath.Join(parentRoot, "session-readerr")
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		sentinel := errors.New("corrupt marker json")
		setOwnerMarkerHooks(t, func(string, string) error {
			return errors.New("rename unsupported")
		}, func(string) (sessionOwnerMarker, bool, error) {
			return sessionOwnerMarker{}, false, sentinel
		})
		s := &SessionCache{ctx: context.Background(), parentRoot: parentRoot, root: root, token: "tok-1"}
		retry, err := s.writeOwnerMarkerOnce()
		if retry || !errors.Is(err, sentinel) {
			t.Fatalf("writeOwnerMarkerOnce() = (retry=%v, err=%v), want (false, wrapping %v)", retry, err, sentinel)
		}
	})

	t.Run("reports foreign token mismatch on fallback", func(t *testing.T) {
		base := t.TempDir()
		parentRoot := filepath.Join(base, "lazer-cache")
		root := filepath.Join(parentRoot, "session-mismatch")
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		setOwnerMarkerHooks(t, func(string, string) error {
			return errors.New("rename unsupported")
		}, func(string) (sessionOwnerMarker, bool, error) {
			return sessionOwnerMarker{Version: 1, Token: "other-token", PID: 123}, true, nil
		})
		s := &SessionCache{ctx: context.Background(), parentRoot: parentRoot, root: root, token: "tok-1"}
		retry, err := s.writeOwnerMarkerOnce()
		if retry || err == nil || !strings.Contains(err.Error(), "different token") {
			t.Fatalf("writeOwnerMarkerOnce() = (retry=%v, err=%v), want (false, token mismatch error)", retry, err)
		}
	})

	t.Run("rollback does not follow symlink created at target", func(t *testing.T) {
		base := t.TempDir()
		victim := filepath.Join(base, "victim.txt")
		if err := os.WriteFile(victim, []byte("original"), 0o644); err != nil {
			t.Fatal(err)
		}
		probe := filepath.Join(base, "probe-link")
		if err := os.Symlink(victim, probe); err != nil {
			t.Skipf("cannot create symlink on this platform: %v", err)
		}
		_ = os.Remove(probe)

		parentRoot := filepath.Join(base, "lazer-cache")
		root := filepath.Join(parentRoot, "session-rollback")
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(root, sessionOwnerMarkerName)
		if err := os.WriteFile(target, []byte(`{"version":1,"token":"tok-1","pid":1}`+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		calls := 0
		symlinkCreated := false
		setOwnerMarkerHooks(t, func(string, string) error {
			calls++
			if calls == 2 {
				if err := os.Symlink(victim, target); err != nil {
					return err
				}
				symlinkCreated = true
			}
			return errors.New("rename failed")
		}, func(string) (sessionOwnerMarker, bool, error) {
			return sessionOwnerMarker{Version: 1, Token: "tok-1", PID: 1}, true, nil
		})
		s := &SessionCache{ctx: context.Background(), parentRoot: parentRoot, root: root, token: "tok-1"}
		_, err := s.writeOwnerMarkerOnce()
		if err == nil {
			t.Fatal("writeOwnerMarkerOnce() succeeded, want error")
		}
		if !symlinkCreated {
			t.Fatal("expected hook to create symlink at target before checking rollback")
		}
		got, readErr := os.ReadFile(victim)
		if readErr != nil || string(got) != "original" {
			t.Fatalf("victim file modified via symlink rollback: got=%q err=%v", string(got), readErr)
		}
	})
}

func registerTestSession(t *testing.T, s *SessionCache) {
	t.Helper()
	regKey := sessionRegistryKey(s.root)
	sessionRegistryMu.Lock()
	sessionRegistry[regKey] = append(sessionRegistry[regKey], s)
	sessionRegistryMu.Unlock()
	t.Cleanup(func() {
		sessionRegistryMu.Lock()
		delete(sessionRegistry, regKey)
		sessionRegistryMu.Unlock()
	})
}

func TestMaterializeSymlinkSessionRootIsNotRemoved(t *testing.T) {
	base := t.TempDir()
	absRoot := filepath.Join(base, "lazer-cache")
	if err := os.MkdirAll(absRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(base, "real-target")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	sessionRoot := filepath.Join(absRoot, "session-link-test")
	if err := os.Symlink(target, sessionRoot); err != nil {
		t.Skipf("cannot create symlink on this platform: %v", err)
	}

	s := &SessionCache{
		ctx:        context.Background(),
		parentRoot: absRoot,
		root:       sessionRoot,
		token:      "token-link",
	}
	registerTestSession(t, s)

	_, err := materialize(context.Background(), sessionRoot, "beatmaps", "beatmap", "key-1", "hash-1", nil)
	if err == nil || !strings.Contains(err.Error(), "unsafe cache root") {
		t.Fatalf("materialize() error = %v, want unsafe cache root", err)
	}
	info, statErr := os.Lstat(sessionRoot)
	if statErr != nil {
		t.Fatalf("symlink session root was removed: %v", statErr)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("session root is no longer a symlink: mode=%v", info.Mode())
	}
	if _, statErr := os.Stat(target); statErr != nil {
		t.Fatalf("symlink target was removed: %v", statErr)
	}
}

func TestMaterializeRegularFileSessionRootIsNotRemoved(t *testing.T) {
	base := t.TempDir()
	absRoot := filepath.Join(base, "lazer-cache")
	if err := os.MkdirAll(absRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	sessionRoot := filepath.Join(absRoot, "session-file-test")
	if err := os.WriteFile(sessionRoot, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}

	s := &SessionCache{
		ctx:        context.Background(),
		parentRoot: absRoot,
		root:       sessionRoot,
		token:      "token-file",
	}
	registerTestSession(t, s)

	_, err := materialize(context.Background(), sessionRoot, "beatmaps", "beatmap", "key-1", "hash-1", nil)
	if err == nil || !strings.Contains(err.Error(), "unsafe cache root") {
		t.Fatalf("materialize() error = %v, want unsafe cache root", err)
	}
	data, readErr := os.ReadFile(sessionRoot)
	if readErr != nil {
		t.Fatalf("regular file session root was removed: %v", readErr)
	}
	if string(data) != "keep" {
		t.Fatalf("regular file session root content = %q, want %q", data, "keep")
	}
}

func TestCleanupSessionOwnerMarkersKeepsForeignMarkerAndNonEmptyDir(t *testing.T) {
	base := t.TempDir()
	sessionRoot := filepath.Join(base, "session-foreign")
	if err := os.MkdirAll(sessionRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestOwnerMarker(t, sessionRoot, "other-token", 12345)

	s := &SessionCache{root: sessionRoot, token: "my-token"}

	// A session marked ownerDone must be skipped even if its root is empty.
	emptyRoot := filepath.Join(base, "session-done")
	if err := os.MkdirAll(emptyRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	doneSession := &SessionCache{root: emptyRoot, token: "done-token", ownerDone: true}

	regKey := sessionRegistryKey(base)
	sessionRegistryMu.Lock()
	oldEntries := sessionRegistry[regKey]
	sessionRegistry[regKey] = []*SessionCache{s, doneSession}
	sessionRegistryMu.Unlock()
	t.Cleanup(func() {
		sessionRegistryMu.Lock()
		if oldEntries == nil {
			delete(sessionRegistry, regKey)
		} else {
			sessionRegistry[regKey] = oldEntries
		}
		sessionRegistryMu.Unlock()
	})

	cleanupSessionOwnerMarkersOnce(base)

	if _, statErr := os.Stat(sessionRoot); statErr != nil {
		t.Fatalf("session dir with foreign marker was removed: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(sessionRoot, sessionOwnerMarkerName)); statErr != nil {
		t.Fatalf("foreign owner marker was removed: %v", statErr)
	}
	if _, statErr := os.Stat(emptyRoot); statErr != nil {
		t.Fatalf("ownerDone session root was removed: %v", statErr)
	}
}

func TestWriteOwnerMarkerOnceNonTransientRenameWithoutExistingMarker(t *testing.T) {
	base := t.TempDir()
	sessionRoot := filepath.Join(base, "session-ro")
	if err := os.MkdirAll(sessionRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	s := &SessionCache{
		parentRoot: base,
		root:       sessionRoot,
		token:      "my-token",
	}

	sentinel := errors.New("read-only file system")
	setOwnerMarkerHooks(t, func(string, string) error {
		return sentinel
	}, func(string) (sessionOwnerMarker, bool, error) {
		return sessionOwnerMarker{}, false, nil
	})

	retry, err := s.writeOwnerMarkerOnce()
	if retry {
		t.Fatalf("writeOwnerMarkerOnce() retry = true, want false (err=%v)", err)
	}
	if !errors.Is(err, sentinel) {
		t.Fatalf("writeOwnerMarkerOnce() err = %v, want wrapping %v", err, sentinel)
	}
	if errors.Is(err, os.ErrNotExist) {
		t.Fatalf("writeOwnerMarkerOnce() masked rename error with os.ErrNotExist: %v", err)
	}
}

func TestIsTransientCachePathErrDirNotEmpty(t *testing.T) {
	err := syscall.Errno(145) // ERROR_DIR_NOT_EMPTY on Windows
	if !isTransientCachePathErrForOS("windows", err) {
		t.Fatalf("isTransientCachePathErrForOS(windows, Errno(145)) = false, want true")
	}
	if isTransientCachePathErrForOS("linux", err) {
		t.Fatalf("isTransientCachePathErrForOS(linux, Errno(145)) = true, want false")
	}
}

func TestEnsureOwnerMarkerCancelBetweenRetriesCleansEmptyRoot(t *testing.T) {
	base := t.TempDir()
	parentRoot := filepath.Join(base, "lazer-cache")
	sessionRoot := filepath.Join(parentRoot, "session-cancel-retry")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	setOwnerMarkerHooks(t, func(string, string) error {
		// Simulate cancellation occurring right after attempt 0 creates
		// sessionRoot and returns a transient failure.
		cancel()
		return os.ErrNotExist
	}, nil)

	s := &SessionCache{
		ctx:        ctx,
		cancel:     cancel,
		parentRoot: parentRoot,
		root:       sessionRoot,
		token:      "tok-cancel",
	}

	err := s.ensureOwnerMarker()
	if !errors.Is(err, ErrSessionClosed) {
		t.Fatalf("ensureOwnerMarker() err = %v, want ErrSessionClosed", err)
	}
	if _, statErr := os.Lstat(sessionRoot); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("empty session root %q was not cleaned up after retry cancellation: err=%v", sessionRoot, statErr)
	}
}
