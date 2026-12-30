package lazer

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// EnvSessionCacheDir optionally passes a temporary per-session lazer cache
// directory from the launcher to a spawned danser-cli process.
const EnvSessionCacheDir = "DANSER_LAZER_CACHE_DIR"

// EnvSessionCacheToken passes the ownership token for the directory named by
// EnvSessionCacheDir. A child process must present a non-empty matching token
// before adopting (and later cleaning up) an existing session directory.
const EnvSessionCacheToken = "DANSER_LAZER_CACHE_TOKEN"

const sessionOwnerMarkerName = ".lazer-session-owner.json"

type sessionOwnerMarker struct {
	Version    int    `json:"version"`
	Token      string `json:"token"`
	PID        int    `json:"pid"`
	StartToken string `json:"startToken,omitempty"`
}

// ErrSessionClosed is returned when attempting to materialize files into a
// SessionCache whose Cleanup has started or completed.
var ErrSessionClosed = errors.New("lazer session cache is closed")

const maxClosedSessionRoots = 1024

var (
	sessionRegistryMu sync.Mutex
	sessionRegistry   = make(map[string][]*SessionCache)
	closedRootSet     = make(map[string]struct{})
	closedRootRing    []string
)

// SessionCache owns a temporary session-scoped directory under
// <dataDir>/lazer-cache for on-demand materialized beatmap sets and skins.
// No directories are created until a caller materializes content into Root().
type SessionCache struct {
	opMu       sync.RWMutex
	ctx        context.Context
	cancel     context.CancelFunc
	parentRoot string
	root       string
	token      string
	ownerMu    sync.Mutex
	ownerDone  bool
	closed     bool
	cleaned    bool
}

func normalizeDirPath(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	if abs, err := filepath.Abs(trimmed); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(trimmed)
}

func sessionRegistryKey(p string) string {
	norm := normalizeDirPath(p)
	if runtime.GOOS == "windows" {
		return strings.ToLower(norm)
	}
	return norm
}

func registerSession(s *SessionCache) {
	if s == nil || s.root == "" {
		return
	}
	key := sessionRegistryKey(s.root)
	sessionRegistryMu.Lock()
	if _, exists := closedRootSet[key]; exists {
		delete(closedRootSet, key)
		closedRootRing = slices.DeleteFunc(closedRootRing, func(k string) bool {
			return k == key
		})
	}
	sessionRegistry[key] = append(sessionRegistry[key], s)
	sessionRegistryMu.Unlock()
}

func unregisterSessionLocked(s *SessionCache, markClosed bool) {
	if s == nil || s.root == "" {
		return
	}
	key := sessionRegistryKey(s.root)
	sessionRegistryMu.Lock()
	defer sessionRegistryMu.Unlock()
	entries := sessionRegistry[key]
	if len(entries) > 0 {
		out := entries[:0]
		for _, e := range entries {
			if e != s {
				out = append(out, e)
			}
		}
		if len(out) == 0 {
			delete(sessionRegistry, key)
		} else {
			sessionRegistry[key] = out
		}
	}
	if markClosed && len(sessionRegistry[key]) == 0 {
		if _, exists := closedRootSet[key]; !exists {
			if len(closedRootRing) >= maxClosedSessionRoots {
				oldest := closedRootRing[0]
				closedRootRing = closedRootRing[1:]
				delete(closedRootSet, oldest)
			}
			closedRootRing = append(closedRootRing, key)
			closedRootSet[key] = struct{}{}
		}
	}
}

// beginSessionOp acquires a read-lock on every registered SessionCache matching
// absRoot, returning ErrSessionClosed if any matching session is closed or was
// recently cleaned up. The returned context is cancelled when ctx is cancelled
// or when any matching session starts Cleanup. Callers must invoke the returned
// release function.
func beginSessionOp(ctx context.Context, absRoot string) (context.Context, func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	key := sessionRegistryKey(absRoot)
	sessionRegistryMu.Lock()
	entries := sessionRegistry[key]
	var snapshot []*SessionCache
	if len(entries) > 0 {
		snapshot = append([]*SessionCache(nil), entries...)
	} else if _, isClosed := closedRootSet[key]; isClosed {
		sessionRegistryMu.Unlock()
		return nil, nil, ErrSessionClosed
	}
	sessionRegistryMu.Unlock()

	if len(snapshot) == 0 {
		return ctx, func() {}, nil
	}
	acquired := make([]*SessionCache, 0, len(snapshot))
	for _, s := range snapshot {
		s.opMu.RLock()
		if s.closed || (s.ctx != nil && s.ctx.Err() != nil) {
			s.opMu.RUnlock()
			for i := len(acquired) - 1; i >= 0; i-- {
				acquired[i].opMu.RUnlock()
			}
			return nil, nil, ErrSessionClosed
		}
		acquired = append(acquired, s)
	}
	opCtx, opCancel := context.WithCancel(ctx)
	stops := make([]func() bool, 0, len(acquired))
	for _, s := range acquired {
		if s.ctx != nil {
			stops = append(stops, context.AfterFunc(s.ctx, opCancel))
			// Close the small window between the s.ctx.Err() check above and
			// AfterFunc registration so a cancelled session cannot leave opCtx
			// briefly uncancelled.
			if s.ctx.Err() != nil {
				opCancel()
			}
		}
	}
	var once sync.Once
	release := func() {
		once.Do(func() {
			for _, stop := range stops {
				stop()
			}
			opCancel()
			for i := len(acquired) - 1; i >= 0; i-- {
				acquired[i].opMu.RUnlock()
			}
		})
	}
	return opCtx, release, nil
}

func rawSessionBase(path string) string {
	parts := strings.FieldsFunc(path, func(r rune) bool {
		return r == '/' || r == '\\'
	})
	for i := len(parts) - 1; i >= 0; i-- {
		if parts[i] == "." {
			continue
		}
		return parts[i]
	}
	return ""
}

// ValidateSessionCacheDir checks that sessionDir is a safe, direct child of
// <dataDir>/lazer-cache whose base name starts with "session-" and passes
// ValidateSafeSegment. If sessionDir (or its parent lazer-cache directory)
// already exists on disk, it must be a real directory and not a symlink.
// It returns the normalized absolute session directory path on success.
func ValidateSessionCacheDir(dataDir, sessionDir string) (string, error) {
	trimmedData := strings.TrimSpace(dataDir)
	trimmedSession := strings.TrimSpace(sessionDir)
	if trimmedData == "" {
		return "", errors.New("data directory is empty")
	}
	if trimmedSession == "" {
		return "", errors.New("session cache directory is empty")
	}
	absParent, err := filepath.Abs(CacheRoot(trimmedData))
	if err != nil {
		return "", fmt.Errorf("resolve cache root: %w", err)
	}
	absParent = filepath.Clean(absParent)
	if filepath.Dir(absParent) == absParent {
		return "", fmt.Errorf("cache root %q is a filesystem root", absParent)
	}
	absSession, err := filepath.Abs(trimmedSession)
	if err != nil {
		return "", fmt.Errorf("resolve session cache dir: %w", err)
	}
	absSession = filepath.Clean(absSession)
	if filepath.Dir(absSession) == absSession {
		return "", fmt.Errorf("session cache dir %q is a filesystem root", absSession)
	}
	samePath := absSession == absParent
	if runtime.GOOS == "windows" {
		samePath = strings.EqualFold(absSession, absParent)
	}
	if samePath {
		return "", fmt.Errorf("session cache dir %q must not equal cache root %q", absSession, absParent)
	}
	sessionParent := filepath.Dir(absSession)
	parentMatch := sessionParent == absParent
	if runtime.GOOS == "windows" {
		parentMatch = strings.EqualFold(sessionParent, absParent)
	}
	if !parentMatch {
		return "", fmt.Errorf("session cache dir %q must be a direct child of %q", absSession, absParent)
	}
	base := filepath.Base(absSession)
	if !strings.HasPrefix(base, "session-") || len(base) <= len("session-") {
		return "", fmt.Errorf("session cache dir name %q must start with %q", base, "session-")
	}
	if err := ValidateSafeSegment(base); err != nil {
		return "", fmt.Errorf("unsafe session cache dir name %q: %w", base, err)
	}
	if rawBase := rawSessionBase(trimmedSession); rawBase != "" && rawBase != ".." && rawBase != base {
		if err := ValidateSafeSegment(rawBase); err != nil {
			return "", fmt.Errorf("unsafe session cache dir name %q: %w", rawBase, err)
		}
	}
	if err := retryCachePathOp(context.Background(), 12, func() error {
		pinfo, err := os.Lstat(absParent)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return fmt.Errorf("stat cache root %q: %w", absParent, err)
		}
		if pinfo.Mode()&os.ModeSymlink != 0 || !pinfo.IsDir() {
			return fmt.Errorf("cache root %q is not a real directory", absParent)
		}
		return nil
	}); err != nil {
		return "", err
	}
	if err := retryCachePathOp(context.Background(), 12, func() error {
		info, err := os.Lstat(absSession)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return fmt.Errorf("stat session cache dir %q: %w", absSession, err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("session cache dir %q is not a real directory", absSession)
		}
		return nil
	}); err != nil {
		return "", err
	}
	return absSession, nil
}

func checkRealDirIfExists(p string) error {
	info, err := os.Lstat(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("stat %q: %w", p, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("%q is not a real directory", p)
	}
	return nil
}

// isTransientCachePathErr reports filesystem errors caused by a concurrent
// removal of a parent directory. On Windows a directory being deleted stays in
// a pending-delete state until all open handles close, so operations under it
// fail with ERROR_ACCESS_DENIED, ERROR_SHARING_VIOLATION, or ERROR_DIR_NOT_EMPTY
// instead of ENOENT.
func isTransientCachePathErr(err error) bool {
	return isTransientCachePathErrForOS(runtime.GOOS, err)
}

func isTransientCachePathErrForOS(goos string, err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	if goos == "windows" {
		// syscall.Errno(32) is ERROR_SHARING_VIOLATION;
		// syscall.Errno(145) is ERROR_DIR_NOT_EMPTY.
		return errors.Is(err, os.ErrPermission) ||
			errors.Is(err, syscall.Errno(32)) ||
			errors.Is(err, syscall.Errno(145))
	}
	return false
}

func waitCachePathRetry(ctx context.Context, attempt int) bool {
	delay := time.Duration(attempt+1) * 5 * time.Millisecond
	if delay > 25*time.Millisecond {
		delay = 25 * time.Millisecond
	}
	if ctx == nil {
		time.Sleep(delay)
		return true
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

type nonRetryableCachePathErr struct {
	err error
}

func (e *nonRetryableCachePathErr) Error() string { return e.err.Error() }
func (e *nonRetryableCachePathErr) Unwrap() error { return e.err }

func retryCachePathOp(ctx context.Context, attempts int, op func() error) error {
	if attempts < 1 {
		attempts = 1
	}
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		err := op()
		if err == nil {
			return nil
		}
		lastErr = err
		var nonRetryable *nonRetryableCachePathErr
		if errors.As(err, &nonRetryable) {
			return err
		}
		if !isTransientCachePathErr(err) || attempt+1 >= attempts {
			return err
		}
		if !waitCachePathRetry(ctx, attempt) {
			if ctx != nil && ctx.Err() != nil {
				return ctx.Err()
			}
			break
		}
	}
	return lastErr
}

func generateSessionToken() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err == nil {
		return hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("%x-%x", time.Now().UnixNano(), os.Getpid())
}

// NewSessionCache creates a lazy session cache at
// <dataDir>/lazer-cache/session-<pid>-<8hex>. If dataDir is empty, it returns
// an unregistered empty SessionCache so it never writes into or deletes CWD.
func NewSessionCache(dataDir string) *SessionCache {
	ctx, cancel := context.WithCancel(context.Background())
	token := generateSessionToken()
	if strings.TrimSpace(dataDir) == "" {
		return &SessionCache{ctx: ctx, cancel: cancel, token: token}
	}
	parent := normalizeDirPath(CacheRoot(dataDir))
	var b [4]byte
	var suffix string
	if _, err := rand.Read(b[:]); err == nil {
		suffix = hex.EncodeToString(b[:])
	} else {
		suffix = fmt.Sprintf("%08x", uint32(time.Now().UnixNano()))
	}
	s := &SessionCache{
		parentRoot: parent,
		root:       filepath.Join(parent, fmt.Sprintf("session-%d-%s", os.Getpid(), suffix)),
		token:      token,
		ctx:        ctx,
		cancel:     cancel,
	}
	registerSession(s)
	return s
}

// NewSessionCacheAt creates a lazy session cache rooted at an explicit
// sessionDir while still tracking CacheRoot(dataDir) as the parent directory
// to remove when empty during Cleanup. token must be non-empty. If sessionDir
// already exists on disk, it must contain a valid owner marker whose token
// matches token; otherwise (including missing or corrupt marker) it falls back
// to a fresh session without adopting, registering, or deleting sessionDir.
// Only a non-existent sessionDir may be adopted for lazy creation with token.
func NewSessionCacheAt(dataDir, sessionDir, token string) *SessionCache {
	token = strings.TrimSpace(token)
	validRoot, err := ValidateSessionCacheDir(dataDir, sessionDir)
	if err != nil {
		log.Printf("WARNING: ignoring invalid lazer session cache dir %q (data dir %q): %v; falling back to a new session cache", sessionDir, dataDir, err)
		return NewSessionCache(dataDir)
	}
	if token == "" {
		log.Printf("WARNING: missing ownership token for lazer session cache dir %q; falling back to a new session cache", sessionDir)
		return NewSessionCache(dataDir)
	}
	var existed bool
	var marker sessionOwnerMarker
	var ok bool
	_, readFn := getOwnerMarkerHooks()
	if checkErr := retryCachePathOp(context.Background(), 12, func() error {
		existed = false
		marker = sessionOwnerMarker{}
		ok = false
		if _, statErr := os.Lstat(validRoot); statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				return nil
			}
			return statErr
		}
		existed = true
		m, _, found, mErr := readFn(validRoot)
		if mErr != nil {
			return mErr
		}
		if !found {
			// A missing marker Lstat returns found=false even when validRoot
			// itself was removed between the two Lstat calls. Only accept
			// "existing dir without marker" when validRoot is still present;
			// otherwise return the transient stat error so retryCachePathOp
			// retries instead of immediately falling back to a new session.
			if _, statErr := os.Lstat(validRoot); statErr != nil {
				return statErr
			}
		}
		marker = m
		ok = found
		return nil
	}); checkErr != nil {
		log.Printf("WARNING: lazer session cache dir %q check failed: %v; falling back to a new session cache", sessionDir, checkErr)
		return NewSessionCache(dataDir)
	}
	if existed && (!ok || marker.Token != token) {
		log.Printf("WARNING: lazer session cache dir %q lacks a matching owner marker (marker found=%v); falling back to a new session cache", sessionDir, ok)
		return NewSessionCache(dataDir)
	}
	s := &SessionCache{
		parentRoot: normalizeDirPath(CacheRoot(dataDir)),
		root:       validRoot,
		token:      token,
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	registerSession(s)
	return s
}

// Token returns this session's random ownership token.
func (s *SessionCache) Token() string {
	if s == nil {
		return ""
	}
	return s.token
}

// Root returns the session cache directory path.
func (s *SessionCache) Root() string {
	if s == nil {
		return ""
	}
	return s.root
}

func readSessionOwnerMarker(root string) (sessionOwnerMarker, bool, error) {
	m, _, ok, err := readSessionOwnerMarkerRaw(root)
	return m, ok, err
}

func readSessionOwnerMarkerRaw(root string) (sessionOwnerMarker, []byte, bool, error) {
	path := filepath.Join(root, sessionOwnerMarkerName)
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return sessionOwnerMarker{}, nil, false, nil
		}
		return sessionOwnerMarker{}, nil, false, err
	}
	if !info.Mode().IsRegular() {
		return sessionOwnerMarker{}, nil, false, fmt.Errorf("owner marker %q is not a regular file", path)
	}
	var m sessionOwnerMarker
	data, err := os.ReadFile(path)
	if err != nil {
		return sessionOwnerMarker{}, nil, false, err
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return sessionOwnerMarker{}, nil, false, fmt.Errorf("decode owner marker: %w", err)
	}
	if strings.TrimSpace(m.Token) == "" || m.PID <= 0 {
		return sessionOwnerMarker{}, nil, false, errors.New("owner marker has empty token or invalid pid")
	}
	return m, data, true, nil
}

// ensureOwnerMarker records the actual current process PID and session token
// inside root before materializing content, so orphan cleanup tracks the real
// owner rather than the launcher PID embedded in the directory name.
func (s *SessionCache) ensureOwnerMarker() error {
	if s == nil || s.root == "" {
		return nil
	}
	// Concurrent session Cleanup calls perform a non-recursive os.Remove of
	// parentRoot (lazer-cache) once empty, which can remove parentRoot between
	// our checks and MkdirAll / marker writes and produce ENOENT (or transient
	// ACCESS_DENIED on Windows while deletion is pending). Retry the whole
	// prepare+write sequence on transient path errors.
	var lastErr error
	for attempt := 0; attempt < 12; attempt++ {
		if s.ctx != nil && s.ctx.Err() != nil {
			if attempt > 0 {
				s.cleanupEmptyRootIfPending()
			}
			return errors.Join(ErrSessionClosed, s.ctx.Err())
		}
		retry, err := s.ensureOwnerMarkerOnce()
		if err == nil {
			return nil
		}
		lastErr = err
		if !retry {
			return err
		}
		if attempt+1 >= 12 {
			break
		}
		if !waitCachePathRetry(s.ctx, attempt) {
			if s.ctx != nil && s.ctx.Err() != nil {
				s.cleanupEmptyRootIfPending()
				return errors.Join(ErrSessionClosed, s.ctx.Err())
			}
			break
		}
	}
	s.cleanupEmptyRootIfPending()
	return fmt.Errorf("write owner marker under %q: parent kept disappearing or was locked: %w", s.root, lastErr)
}

func (s *SessionCache) cleanupEmptyRootIfPending() {
	if s == nil || s.root == "" {
		return
	}
	s.ownerMu.Lock()
	if !s.ownerDone {
		removeEmptyRealDir(s.root)
	}
	s.ownerMu.Unlock()
}

// ensureOwnerMarkerOnce performs one attempt of ensureOwnerMarker. Callers that
// already retry the operation (such as materialize's retryCachePathOp wrapper)
// must use this single-attempt helper to avoid nested retry loops.
func (s *SessionCache) ensureOwnerMarkerOnce() (retry bool, err error) {
	if s == nil || s.root == "" {
		return false, nil
	}
	s.ownerMu.Lock()
	defer s.ownerMu.Unlock()
	if s.ownerDone {
		return false, nil
	}
	retry, err = s.writeOwnerMarkerOnce()
	if err == nil {
		s.ownerDone = true
		return false, nil
	}
	if !retry {
		// Best-effort non-recursive cleanup of an empty root we may have just
		// created; never removes a symlink, regular file, or non-empty directory.
		removeEmptyRealDir(s.root)
	}
	return retry, err
}

// removeEmptyRealDir removes path only when it is a real directory (not a
// symlink or regular file) and is empty. os.Remove is non-recursive, so a
// non-empty directory is left untouched.
func removeEmptyRealDir(path string) {
	if path == "" {
		return
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return
	}
	_ = os.Remove(path)
}

// File operation seams for testing transient vs permanent owner-marker errors.
// Access is guarded by ownerMarkerHooksMu.
var (
	ownerMarkerHooksMu sync.RWMutex
	renameOwnerMarker  = os.Rename
	readOwnerMarkerRaw = readSessionOwnerMarkerRaw
)

func getOwnerMarkerHooks() (renameFn func(string, string) error, readFn func(string) (sessionOwnerMarker, []byte, bool, error)) {
	ownerMarkerHooksMu.RLock()
	defer ownerMarkerHooksMu.RUnlock()
	return renameOwnerMarker, readOwnerMarkerRaw
}

// setOwnerMarkerHooks overrides the owner-marker file operation seams and
// restores the previous hooks when the test finishes.
func setOwnerMarkerHooks(t interface{ Cleanup(func()) }, renameFn func(string, string) error, readFn func(string) (sessionOwnerMarker, bool, error)) {
	ownerMarkerHooksMu.Lock()
	oldRename, oldRead := renameOwnerMarker, readOwnerMarkerRaw
	if renameFn != nil {
		renameOwnerMarker = renameFn
	}
	if readFn != nil {
		readOwnerMarkerRaw = func(root string) (sessionOwnerMarker, []byte, bool, error) {
			m, ok, err := readFn(root)
			return m, nil, ok, err
		}
	}
	ownerMarkerHooksMu.Unlock()
	t.Cleanup(func() {
		ownerMarkerHooksMu.Lock()
		renameOwnerMarker = oldRename
		readOwnerMarkerRaw = oldRead
		ownerMarkerHooksMu.Unlock()
	})
}

func (s *SessionCache) writeOwnerMarkerOnce() (retry bool, err error) {
	if err := checkRealDirIfExists(s.parentRoot); err != nil {
		return isTransientCachePathErr(err), err
	}
	if err := os.MkdirAll(s.root, 0o755); err != nil {
		return isTransientCachePathErr(err), fmt.Errorf("create session root: %w", err)
	}
	if err := checkRealDirIfExists(s.root); err != nil {
		return isTransientCachePathErr(err), err
	}
	existing, ok, err := readSessionOwnerMarker(s.root)
	if err != nil {
		return isTransientCachePathErr(err), err
	}
	if ok && existing.Token != s.token {
		return false, fmt.Errorf("session %q already owned by a different token", s.root)
	}
	currentStartToken, _ := processStartToken(os.Getpid())
	if ok && existing.Token == s.token && existing.PID == os.Getpid() && existing.StartToken == currentStartToken {
		return false, nil
	}
	data, err := json.Marshal(sessionOwnerMarker{Version: 1, Token: s.token, PID: os.Getpid(), StartToken: currentStartToken})
	if err != nil {
		return false, err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(s.root, ".owner-*.tmp")
	if err != nil {
		return isTransientCachePathErr(err), err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return isTransientCachePathErr(err), err
	}
	if err := tmp.Close(); err != nil {
		return isTransientCachePathErr(err), err
	}
	target := filepath.Join(s.root, sessionOwnerMarkerName)
	renameFn, readFn := getOwnerMarkerHooks()
	if err := renameFn(tmpName, target); err != nil {
		// On Windows, renaming over an existing marker can return
		// os.ErrPermission (e.g. read-only marker). Let os.ErrPermission fall
		// through to the existing-marker check and replace fallback; if the
		// parent vanished concurrently, readFn below will return a transient
		// error and retry.
		if isTransientCachePathErr(err) && !errors.Is(err, os.ErrPermission) {
			// Session root (or its parent) disappeared or is locked concurrently.
			return true, err
		}
		// On Windows (and some filesystems) renaming over an existing file
		// fails. Verify the existing marker still carries our token, remove
		// it, and retry; on failure restore the previous marker contents.
		cur, prevData, curOK, readErr := readFn(s.root)
		if readErr != nil {
			if isTransientCachePathErr(readErr) {
				// Wrap readErr so errors.Is(os.ErrNotExist) and retry classification
				// see the transient read failure rather than the non-transient err.
				return true, fmt.Errorf("replace owner marker (%v): %w", err, readErr)
			}
			return false, fmt.Errorf("replace owner marker (%v): %w", err, readErr)
		}
		if curOK && cur.Token != s.token {
			return false, fmt.Errorf("replace owner marker (%v): session %q already owned by a different token", err, s.root)
		}
		if !curOK {
			if isTransientCachePathErr(err) {
				return true, fmt.Errorf("rename owner marker into place: %w", err)
			}
			return false, fmt.Errorf("rename owner marker into place: %w", err)
		}
		if prevData == nil {
			// Custom test hook returned no raw bytes; marshal the validated marker.
			prevData, err = json.Marshal(cur)
			if err != nil {
				return false, fmt.Errorf("marshal existing owner marker before replace: %w", err)
			}
			prevData = append(prevData, '\n')
		}
		if remErr := os.Remove(target); remErr != nil {
			return isTransientCachePathErr(remErr), fmt.Errorf("remove old owner marker for replacement: %w", remErr)
		}
		if renErr := renameFn(tmpName, target); renErr != nil {
			// The old marker was removed above. Always restore its contents
			// before reporting failure, even for transient errors, so a later
			// retry or process exit still sees the previous owner marker. Use
			// O_EXCL so rollback never follows a symlink or clobbers a file
			// created concurrently at target.
			if rf, openErr := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644); openErr == nil {
				_, wErr := rf.Write(prevData)
				cErr := rf.Close()
				if wErr != nil || cErr != nil {
					_ = os.Remove(target)
				}
			}
			if isTransientCachePathErr(renErr) {
				return true, renErr
			}
			return false, fmt.Errorf("rename owner marker into place: %w", renErr)
		}
	}
	return false, nil
}

// ensureSessionOwnerMarkersOnce performs a single attempt of owner-marker
// preparation for every session registered under absRoot. It is meant to be
// called inside a caller-owned retry loop such as materialize's
// retryCachePathOp, which must not retry again here.
func ensureSessionOwnerMarkersOnce(absRoot string) error {
	key := sessionRegistryKey(absRoot)
	sessionRegistryMu.Lock()
	entries := append([]*SessionCache(nil), sessionRegistry[key]...)
	sessionRegistryMu.Unlock()
	for _, s := range entries {
		if retry, err := s.ensureOwnerMarkerOnce(); err != nil {
			if !retry {
				return &nonRetryableCachePathErr{err: err}
			}
			return err
		}
	}
	return nil
}

// cleanupSessionOwnerMarkersOnce removes empty session root directories left
// behind when a caller-owned retry loop around ensureSessionOwnerMarkersOnce
// exhausts its attempts or is cancelled. os.Remove is non-recursive, so only
// directories that contain no materialized files can ever be removed.
func cleanupSessionOwnerMarkersOnce(absRoot string) {
	key := sessionRegistryKey(absRoot)
	sessionRegistryMu.Lock()
	entries := append([]*SessionCache(nil), sessionRegistry[key]...)
	sessionRegistryMu.Unlock()
	for _, s := range entries {
		s.cleanupEmptyRootIfPending()
	}
}

// SkinsDir returns the directory for materialized skins inside this session.
func (s *SessionCache) SkinsDir() string {
	if s == nil || s.root == "" {
		return ""
	}
	return filepath.Join(s.root, skinsDirName)
}

// Cleanup cancels this session's operation context, waits for any in-flight
// materializations to exit, marks the session closed so future materializations
// return ErrSessionClosed, removes the session directory, and attempts a
// non-recursive remove of the parent lazer-cache directory so it disappears once
// the last session exits. It is thread-safe and idempotent.
func (s *SessionCache) Cleanup() error {
	if s == nil {
		return nil
	}
	// Cancel in-flight context-aware operations before waiting on opMu so a
	// slow copy holding opMu.RLock can exit promptly instead of deadlocking.
	if s.cancel != nil {
		s.cancel()
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.closed = true
	if s.cleaned {
		unregisterSessionLocked(s, true)
		return nil
	}
	var err error
	if s.parentRoot != "" {
		if dirErr := retryCachePathOp(context.Background(), 12, func() error {
			return checkRealDirIfExists(s.parentRoot)
		}); dirErr != nil {
			return dirErr
		}
	}
	if s.root != "" {
		if dirErr := retryCachePathOp(context.Background(), 12, func() error {
			return checkRealDirIfExists(s.root)
		}); dirErr != nil {
			return dirErr
		}
		var marker sessionOwnerMarker
		var ok bool
		if mErr := retryCachePathOp(context.Background(), 12, func() error {
			m, found, readErr := readSessionOwnerMarker(s.root)
			if readErr != nil {
				return readErr
			}
			marker = m
			ok = found
			return nil
		}); mErr != nil {
			return fmt.Errorf("refusing to clean session %q with invalid owner marker: %w", s.root, mErr)
		}
		if ok && marker.Token != s.token {
			return fmt.Errorf("refusing to clean session %q: owner token mismatch", s.root)
		}
		err = retryCachePathOp(context.Background(), 12, func() error {
			remErr := os.RemoveAll(s.root)
			if errors.Is(remErr, os.ErrNotExist) {
				return nil
			}
			return remErr
		})
	}
	if s.parentRoot != "" {
		// Non-recursive remove leaves lazer-cache intact while other sessions exist.
		_ = os.Remove(s.parentRoot)
	}
	if err == nil {
		s.cleaned = true
		unregisterSessionLocked(s, true)
	}
	return err
}
