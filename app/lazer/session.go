package lazer

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// EnvSessionCacheDir optionally passes a temporary per-session lazer cache
// directory from the launcher to a spawned danser-cli process.
const EnvSessionCacheDir = "DANSER_LAZER_CACHE_DIR"

// SessionCache owns a temporary session-scoped directory under
// <dataDir>/lazer-cache for on-demand materialized beatmap sets and skins.
// No directories are created until a caller materializes content into Root().
type SessionCache struct {
	mu         sync.Mutex
	parentRoot string
	root       string
	cleaned    bool
}

// NewSessionCache creates a lazy session cache at
// <dataDir>/lazer-cache/session-<pid>-<8hex>.
func NewSessionCache(dataDir string) *SessionCache {
	parent := CacheRoot(dataDir)
	var b [4]byte
	var suffix string
	if _, err := rand.Read(b[:]); err == nil {
		suffix = hex.EncodeToString(b[:])
	} else {
		suffix = fmt.Sprintf("%08x", uint32(time.Now().UnixNano()))
	}
	return &SessionCache{
		parentRoot: parent,
		root:       filepath.Join(parent, fmt.Sprintf("session-%d-%s", os.Getpid(), suffix)),
	}
}

// NewSessionCacheAt creates a lazy session cache rooted at an explicit
// sessionDir while still tracking CacheRoot(dataDir) as the parent directory
// to remove when empty during Cleanup.
func NewSessionCacheAt(dataDir, sessionDir string) *SessionCache {
	root := strings.TrimSpace(sessionDir)
	if root != "" {
		if abs, err := filepath.Abs(root); err == nil {
			root = abs
		}
	}
	return &SessionCache{
		parentRoot: CacheRoot(dataDir),
		root:       root,
	}
}

// Root returns the session cache directory path.
func (s *SessionCache) Root() string {
	if s == nil {
		return ""
	}
	return s.root
}

// SkinsDir returns the directory for materialized skins inside this session.
func (s *SessionCache) SkinsDir() string {
	if s == nil || s.root == "" {
		return ""
	}
	return filepath.Join(s.root, skinsDirName)
}

// Cleanup removes the session directory and attempts a non-recursive remove of
// the parent lazer-cache directory so it disappears once the last session exits.
// It is thread-safe and idempotent.
func (s *SessionCache) Cleanup() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cleaned {
		return nil
	}
	var err error
	if s.root != "" {
		err = os.RemoveAll(s.root)
	}
	if err == nil {
		s.cleaned = true
	}
	if s.parentRoot != "" {
		// Non-recursive remove leaves lazer-cache intact while other sessions exist.
		_ = os.Remove(s.parentRoot)
	}
	return err
}
