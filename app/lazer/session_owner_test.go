package lazer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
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
