package lazer

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const defaultOrphanStaleAfter = 24 * time.Hour

// CleanupOrphanCaches removes stale or orphaned session-* directories and stale
// .tmp-* / .old-* staging directories under <dataDir>/lazer-cache. Sessions
// actively registered in this process and symlinks are never removed. It returns
// the number of directories removed and never blocks on real user paths.
func CleanupOrphanCaches(dataDir string, staleAfter time.Duration) int {
	trimmedData := strings.TrimSpace(dataDir)
	if trimmedData == "" {
		return 0
	}
	if staleAfter <= 0 {
		staleAfter = defaultOrphanStaleAfter
	}
	cacheRoot, err := filepath.Abs(CacheRoot(trimmedData))
	if err != nil {
		return 0
	}
	rootInfo, err := os.Lstat(cacheRoot)
	if err != nil || rootInfo.Mode()&os.ModeSymlink != 0 || !rootInfo.IsDir() {
		return 0
	}

	sessionRegistryMu.Lock()
	activeRoots := make(map[string]struct{}, len(sessionRegistry))
	for key := range sessionRegistry {
		activeRoots[key] = struct{}{}
	}
	sessionRegistryMu.Unlock()

	now := time.Now()
	removed := 0
	entries, err := os.ReadDir(cacheRoot)
	if err != nil {
		return 0
	}
	for _, entry := range entries {
		name := entry.Name()
		p := filepath.Join(cacheRoot, name)
		info, lerr := os.Lstat(p)
		if lerr != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			continue
		}
		if _, active := activeRoots[sessionRegistryKey(p)]; active {
			continue
		}

		if strings.HasPrefix(name, "session-") {
			staleByAge := now.Sub(info.ModTime()) > staleAfter
			removeSession := staleByAge
			if marker, ok, mErr := readSessionOwnerMarker(p); mErr == nil && ok {
				alive, known := sessionOwnerProcessAlive(marker)
				switch {
				case known && !alive:
					removeSession = true
				case known && alive:
					// Confirmed live owner PID wins over stale directory mtime
					// (a session root's mtime does not update as children are
					// materialized inside beatmap-sets/ or skins/).
					removeSession = false
				default:
					// Liveness unknown: fall back to directory-name PID / age.
					removeSession = removeSessionByDirPID(name, staleByAge)
				}
			} else {
				removeSession = removeSessionByDirPID(name, staleByAge)
			}
			if removeSession {
				if os.RemoveAll(p) == nil {
					removed++
				}
			} else {
				for _, sub := range []string{beatmapSetsDirName, skinsDirName} {
					removed += removeStaleCacheSubdirs(filepath.Join(p, sub), now, staleAfter)
				}
			}
			continue
		}

		if isTempOrBackupDirName(name) {
			if now.Sub(info.ModTime()) > staleAfter {
				if os.RemoveAll(p) == nil {
					removed++
				}
			}
			continue
		}
		// Non-session fixed materialization roots may also accumulate staging dirs.
		if name == beatmapSetsDirName || name == skinsDirName {
			removed += removeStaleCacheSubdirs(p, now, staleAfter)
		}
	}

	// Best-effort non-recursive removal of an empty lazer-cache root.
	_ = os.Remove(cacheRoot)
	return removed
}

// sessionOwnerProcessAlive reports whether the process that wrote marker is
// still the same process instance (not merely the same PID). When the marker
// carries a process start token and the current process with that PID has a
// different start token, the original owner is considered dead. Markers
// written by older versions (no start token) keep the previous PID-only check.
func sessionOwnerProcessAlive(marker sessionOwnerMarker) (alive bool, known bool) {
	if marker.PID <= 0 {
		return false, false
	}
	if marker.StartToken != "" {
		if currentToken, tokenKnown := processStartToken(marker.PID); tokenKnown && currentToken != marker.StartToken {
			return false, true
		}
	}
	if marker.PID == os.Getpid() {
		return true, true
	}
	return isProcessAlive(marker.PID)
}

func removeSessionByDirPID(name string, staleByAge bool) bool {
	if pid, ok := sessionDirPID(name); ok {
		alive, known := isProcessAlive(pid)
		if pid == os.Getpid() {
			alive, known = true, true
		}
		if known && alive {
			return false
		}
		if known && !alive {
			return true
		}
	}
	return staleByAge
}

func sessionDirPID(name string) (int, bool) {
	rest := strings.TrimPrefix(name, "session-")
	dash := strings.IndexByte(rest, '-')
	if dash <= 0 || dash+1 >= len(rest) {
		return 0, false
	}
	pid, err := strconv.Atoi(rest[:dash])
	if err != nil || pid <= 0 {
		return 0, false
	}
	return pid, true
}

func isTempOrBackupDirName(name string) bool {
	return strings.HasPrefix(name, ".tmp-") || strings.HasPrefix(name, ".old-")
}

func removeStaleCacheSubdirs(dir string, now time.Time, staleAfter time.Duration) int {
	dirInfo, err := os.Lstat(dir)
	if err != nil || dirInfo.Mode()&os.ModeSymlink != 0 || !dirInfo.IsDir() {
		return 0
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	removed := 0
	for _, entry := range entries {
		name := entry.Name()
		if !isTempOrBackupDirName(name) {
			continue
		}
		p := filepath.Join(dir, name)
		info, err := os.Lstat(p)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			continue
		}
		if now.Sub(info.ModTime()) <= staleAfter {
			continue
		}
		if os.RemoveAll(p) == nil {
			removed++
		}
	}
	return removed
}
