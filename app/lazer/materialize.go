package lazer

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
)

const (
	cacheMarkerVersion = 2
	cacheMarkerName    = ".lazer-cache.json"
	beatmapSetsDirName = "beatmap-sets"
	skinsDirName       = "skins"
)

// CacheRoot returns the shared cache root directory for materialized osu!lazer
// beatmap sets and skins under dataDir.
func CacheRoot(dataDir string) string {
	return filepath.Join(dataDir, "lazer-cache")
}

// SkinsCacheDir returns the directory holding materialized osu!lazer skins
// under dataDir.
func SkinsCacheDir(dataDir string) string {
	return filepath.Join(CacheRoot(dataDir), skinsDirName)
}

// linkFile is os.Link; overridden in unit tests to exercise the copy fallback.
var linkFile = os.Link

type targetLockEntry struct {
	mu   sync.Mutex
	refs int
}

var (
	targetLocksMu sync.Mutex
	targetLocks   = make(map[string]*targetLockEntry)
)

// lockTarget serializes in-process materialization per target directory and
// drops the map entry once the last waiter unlocks so the map stays bounded.
func lockTarget(target string) func() {
	key := sessionRegistryKey(target)
	targetLocksMu.Lock()
	entry := targetLocks[key]
	if entry == nil {
		entry = &targetLockEntry{}
		targetLocks[key] = entry
	}
	entry.refs++
	targetLocksMu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		targetLocksMu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(targetLocks, key)
		}
		targetLocksMu.Unlock()
	}
}

// MaterializedCache describes a materialized directory ready for read-only use.
type MaterializedCache struct {
	Root       string   // absolute path to the materialized directory
	Kind       string   // "beatmap-set" or "skin"
	Key        string   // validated cache key (SHA256 or safe ID)
	SourceHash string   // source hash recorded in the marker
	Files      []string // relative filenames materialized
	SkinINI    string   // relative skin.ini path (skins only, if present)
	Reused     bool     // true when an existing valid cache was reused
	Linked     int      // number of files hardlinked
	Copied     int      // number of files copied
}

type cacheMarker struct {
	Version    int    `json:"version"`
	Kind       string `json:"kind"`
	Key        string `json:"key"`
	SourceHash string `json:"sourceHash"`
	FileCount  int    `json:"fileCount"`
	ListHash   string `json:"listHash"`
}

// cacheKey validates a cache key: a lowercase SHA256 hash is preferred,
// otherwise a lowercased safe single path segment (e.g. a UUID) is accepted.
func cacheKey(hash, id string) (string, error) {
	if hash != "" {
		if err := ValidateSHA256(hash); err == nil {
			return strings.ToLower(hash), nil
		}
		// A non-SHA256 hash is not trusted as a directory name.
		return "", fmt.Errorf("invalid source hash %q", hash)
	}
	if id == "" {
		return "", errors.New("both hash and ID are empty; cannot derive cache key")
	}
	id = strings.ToLower(id)
	if strings.ContainsAny(id, "/\\") || len(id) > 128 {
		return "", fmt.Errorf("unsafe cache ID %q", id)
	}
	if err := ValidateSafeSegment(id); err != nil {
		return "", fmt.Errorf("unsafe cache ID %q: %w", id, err)
	}
	for _, r := range id {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_') {
			return "", fmt.Errorf("unsafe cache ID %q", id)
		}
	}
	return id, nil
}

// listDigest hashes the sorted (relative filename, content SHA256) pairs so
// that changing a file's content hash invalidates the cache even when the
// source set/skin hash and filenames stay the same.
func listDigest(files []FileRef) string {
	sorted := append([]FileRef(nil), files...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Filename != sorted[j].Filename {
			return sorted[i].Filename < sorted[j].Filename
		}
		return sorted[i].Hash < sorted[j].Hash
	})
	h := sha256.New()
	for _, f := range sorted {
		h.Write([]byte(f.Filename))
		h.Write([]byte{0})
		h.Write([]byte(strings.ToLower(f.Hash)))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// prepareFiles validates all relative filenames and source paths, deduplicating
// case-insensitively by filename while rejecting conflicting duplicates,
// case-insensitive file-vs-directory collisions, and entries reserved for
// cache metadata.
func prepareFiles(ctx context.Context, files []FileRef) ([]FileRef, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	seen := make(map[string]string, len(files))
	filePaths := make(map[string]string, len(files))
	dirPaths := make(map[string]string)
	dirCanon := make(map[string]string)
	out := make([]FileRef, 0, len(files))
	for i, f := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, err := SafeFileName(f.Filename); err != nil {
			return nil, fmt.Errorf("file[%d]: %w", i, err)
		}
		if strings.EqualFold(f.Filename, cacheMarkerName) {
			return nil, fmt.Errorf("file[%d]: filename %q is reserved for cache metadata", i, f.Filename)
		}
		if err := ValidateSHA256(f.Hash); err != nil {
			return nil, fmt.Errorf("file[%d] %q: %w", i, f.Filename, err)
		}
		if f.Path == "" {
			return nil, fmt.Errorf("file[%d] %q: empty source path", i, f.Filename)
		}
		info, err := os.Lstat(f.Path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				log.Printf("WARNING: skipping missing osu!lazer source file %q (%s): %v", f.Filename, f.Hash, err)
				continue
			}
			return nil, fmt.Errorf("file[%d] %q source: %w", i, f.Filename, err)
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("file[%d] %q source is not a regular file", i, f.Filename)
		}
		normName := strings.ToLower(f.Filename)
		normHash := strings.ToLower(f.Hash)
		if conflict, ok := dirPaths[normName]; ok {
			return nil, fmt.Errorf("file[%d] %q conflicts with directory prefix of %q", i, f.Filename, conflict)
		}
		canonFilename := f.Filename
		if slash := strings.LastIndexByte(f.Filename, '/'); slash >= 0 {
			segs := strings.Split(f.Filename[:slash], "/")
			baseName := f.Filename[slash+1:]
			prefixLow := ""
			prefixCanon := ""
			for idx, seg := range segs {
				if idx > 0 {
					prefixLow += "/"
				}
				prefixLow += strings.ToLower(seg)
				if conflict, ok := filePaths[prefixLow]; ok {
					return nil, fmt.Errorf("file[%d] %q conflicts with file %q", i, f.Filename, conflict)
				}
				if _, exists := dirPaths[prefixLow]; !exists {
					dirPaths[prefixLow] = f.Filename
				}
				if existing, ok := dirCanon[prefixLow]; ok {
					prefixCanon = existing
				} else {
					if idx > 0 {
						prefixCanon += "/" + seg
					} else {
						prefixCanon = seg
					}
					dirCanon[prefixLow] = prefixCanon
				}
			}
			canonFilename = prefixCanon + "/" + baseName
		}
		if prev, ok := seen[normName]; ok {
			if prev != normHash {
				return nil, fmt.Errorf("conflicting duplicate filename %q", f.Filename)
			}
			continue
		}
		seen[normName] = normHash
		filePaths[normName] = canonFilename
		ref := f
		ref.Filename = canonFilename
		ref.Hash = normHash
		ref.Exists = true
		out = append(out, ref)
	}
	return out, nil
}

// MaterializeBeatmapSet materializes all files of a BeatmapSet into
// <cacheRoot>/beatmap-sets/<setHash-or-ID>/ using hardlinks with copy fallback.
func MaterializeBeatmapSet(cacheRoot string, set BeatmapSet) (MaterializedCache, error) {
	return MaterializeBeatmapSetContext(context.Background(), cacheRoot, set)
}

// MaterializeBeatmapSetContext is like MaterializeBeatmapSet but aborts copying
// and removes any temporary directory when ctx is cancelled.
func MaterializeBeatmapSetContext(ctx context.Context, cacheRoot string, set BeatmapSet) (MaterializedCache, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return MaterializedCache{}, err
	}
	key, err := cacheKey(set.Hash, set.ID)
	if err != nil {
		return MaterializedCache{}, fmt.Errorf("beatmap set cache key: %w", err)
	}
	files, err := prepareFiles(ctx, set.Files)
	if err != nil {
		return MaterializedCache{}, fmt.Errorf("beatmap set %s: %w", key, err)
	}
	if err := ctx.Err(); err != nil {
		return MaterializedCache{}, err
	}
	if len(files) == 0 {
		return MaterializedCache{}, fmt.Errorf("beatmap set %s has no files", key)
	}
	return materialize(ctx, cacheRoot, beatmapSetsDirName, "beatmap-set", key, set.Hash, files)
}

// MaterializeSkin materializes a user legacy skin into
// <cacheRoot>/skins/<ID>/. The skin ID is the stable cache key so that
// settings values of the form "lazer:<ID>" address the materialized directory
// directly; Hash and file fingerprints still drive cache invalidation.
// Built-in / partial / new-layout skins are rejected explicitly rather than
// pretending to be supported.
func MaterializeSkin(cacheRoot string, skin Skin) (MaterializedCache, error) {
	return MaterializeSkinContext(context.Background(), cacheRoot, skin)
}

// MaterializeSkinContext is like MaterializeSkin but aborts copying and removes
// any temporary directory when ctx is cancelled.
func MaterializeSkinContext(ctx context.Context, cacheRoot string, skin Skin) (MaterializedCache, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return MaterializedCache{}, err
	}
	switch skin.Kind {
	case SkinOther:
		return MaterializedCache{}, fmt.Errorf("skin %q uses unsupported skin class %q (new layout)", skin.Name, skin.InstantiationInfo)
	case SkinLegacyPartial:
		return MaterializedCache{}, fmt.Errorf("skin %q uses %q which depends on lazer built-in resources; not supported", skin.Name, skin.InstantiationInfo)
	case SkinLegacy:
	default:
		return MaterializedCache{}, fmt.Errorf("skin %q has unknown classification %q", skin.Name, skin.Kind)
	}
	if skin.Protected {
		return MaterializedCache{}, fmt.Errorf("skin %q is protected (built-in) and cannot be materialized", skin.Name)
	}
	if skin.FileCount > 0 && skin.FileCount != len(skin.Files) {
		return MaterializedCache{}, fmt.Errorf("skin %q file count mismatch (%d vs %d)", skin.Name, skin.FileCount, len(skin.Files))
	}
	if len(skin.Files) == 0 {
		return MaterializedCache{}, fmt.Errorf("skin %q has no files (built-in/protected skin cannot be materialized)", skin.Name)
	}
	key, err := cacheKey("", strings.ToLower(skin.ID))
	if err != nil {
		return MaterializedCache{}, fmt.Errorf("skin %q cache ID: %w", skin.Name, err)
	}
	files, err := prepareFiles(ctx, skin.Files)
	if err != nil {
		return MaterializedCache{}, fmt.Errorf("skin %q: %w", skin.Name, err)
	}
	if err := ctx.Err(); err != nil {
		return MaterializedCache{}, err
	}
	if len(files) == 0 {
		return MaterializedCache{}, fmt.Errorf("skin %q has no available files on disk", skin.Name)
	}
	res, err := materialize(ctx, cacheRoot, skinsDirName, "skin", key, skin.Hash, files)
	if err != nil {
		return MaterializedCache{}, err
	}
	for _, f := range files {
		if strings.EqualFold(f.Filename, "skin.ini") {
			res.SkinINI = f.Filename
			break
		}
	}
	return res, nil
}

func materialize(ctx context.Context, cacheRoot, subDir, kind, key, sourceHash string, files []FileRef) (MaterializedCache, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return MaterializedCache{}, err
	}
	if strings.TrimSpace(cacheRoot) == "" {
		return MaterializedCache{}, errors.New("cache root is empty")
	}
	absRoot, err := filepath.Abs(cacheRoot)
	if err != nil {
		return MaterializedCache{}, err
	}
	absRoot = filepath.Clean(absRoot)
	opCtx, releaseOp, err := beginSessionOp(ctx, absRoot)
	if err != nil {
		return MaterializedCache{}, err
	}
	defer releaseOp()
	if err := materializeContextErr(ctx, opCtx); err != nil {
		return MaterializedCache{}, err
	}

	parent := filepath.Join(absRoot, subDir)
	attemptedOwnerMarker := false
	if err := retryCachePathOp(opCtx, 12, func() error {
		if rootParent := filepath.Dir(absRoot); rootParent != absRoot {
			if err := checkRealDirIfExists(rootParent); err != nil {
				return fmt.Errorf("unsafe cache ancestor: %w", err)
			}
		}
		if err := checkRealDirIfExists(absRoot); err != nil {
			return fmt.Errorf("unsafe cache root: %w", err)
		}
		attemptedOwnerMarker = true
		if err := ensureSessionOwnerMarkersOnce(absRoot); err != nil {
			return fmt.Errorf("write session owner marker: %w", err)
		}
		if err := checkRealDirIfExists(parent); err != nil {
			return fmt.Errorf("unsafe cache parent: %w", err)
		}
		return nil
	}); err != nil {
		if attemptedOwnerMarker {
			cleanupSessionOwnerMarkersOnce(absRoot)
		}
		if ctxErr := materializeContextErr(ctx, opCtx); ctxErr != nil {
			return MaterializedCache{}, ctxErr
		}
		return MaterializedCache{}, err
	}
	if err := materializeContextErr(ctx, opCtx); err != nil {
		return MaterializedCache{}, err
	}
	target := filepath.Join(parent, key)
	unlock := lockTarget(target)
	defer unlock()
	if err := materializeContextErr(ctx, opCtx); err != nil {
		return MaterializedCache{}, err
	}

	names := make([]string, 0, len(files))
	for _, f := range files {
		names = append(names, f.Filename)
	}
	want := cacheMarker{
		Version:    cacheMarkerVersion,
		Kind:       kind,
		Key:        key,
		SourceHash: strings.ToLower(sourceHash),
		FileCount:  len(files),
		ListHash:   listDigest(files),
	}
	if reused, err := validateCacheDir(target, files, want); err == nil && reused {
		if err := materializeContextErr(ctx, opCtx); err != nil {
			return MaterializedCache{}, err
		}
		return MaterializedCache{Root: target, Kind: kind, Key: key, SourceHash: want.SourceHash, Files: names, Reused: true}, nil
	}

	tmp, err := createTempCacheDir(opCtx, absRoot, parent, key)
	if err != nil {
		if ctxErr := materializeContextErr(ctx, opCtx); ctxErr != nil {
			return MaterializedCache{}, ctxErr
		}
		return MaterializedCache{}, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(tmp)
		}
	}()

	linked, copied := 0, 0
	for _, f := range files {
		if err := materializeContextErr(ctx, opCtx); err != nil {
			return MaterializedCache{}, err
		}
		dst := filepath.Join(tmp, filepath.FromSlash(f.Filename))
		rel, err := filepath.Rel(tmp, dst)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return MaterializedCache{}, fmt.Errorf("materialized path escapes cache: %q", f.Filename)
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return MaterializedCache{}, fmt.Errorf("create %q: %w", rel, err)
		}
		forceCopy := shouldForceCopy(f.Filename)
		wasLinked, err := linkOrCopy(opCtx, f.Path, dst, forceCopy)
		if err != nil {
			if ctxErr := materializeContextErr(ctx, opCtx); ctxErr != nil {
				return MaterializedCache{}, ctxErr
			}
			return MaterializedCache{}, fmt.Errorf("materialize %q: %w", rel, err)
		}
		if forceCopy {
			if err := materializeContextErr(ctx, opCtx); err != nil {
				return MaterializedCache{}, err
			}
			if err := verifyFileSHA256(dst, f.Hash); err != nil {
				return MaterializedCache{}, fmt.Errorf("verify materialized %q: %w", rel, err)
			}
		}
		if wasLinked {
			linked++
		} else {
			copied++
		}
	}
	if err := materializeContextErr(ctx, opCtx); err != nil {
		return MaterializedCache{}, err
	}
	if err := writeMarker(filepath.Join(tmp, cacheMarkerName), want); err != nil {
		return MaterializedCache{}, err
	}
	if err := materializeContextErr(ctx, opCtx); err != nil {
		return MaterializedCache{}, err
	}
	if err := commitDir(tmp, target); err != nil {
		// Another goroutine or process may have committed the same valid cache
		// directory concurrently; reuse it instead of failing.
		if reused, verr := validateCacheDir(target, files, want); verr == nil && reused {
			return MaterializedCache{
				Root:       target,
				Kind:       kind,
				Key:        key,
				SourceHash: want.SourceHash,
				Files:      names,
				Reused:     true,
			}, nil
		}
		return MaterializedCache{}, err
	}
	committed = true
	return MaterializedCache{
		Root:       target,
		Kind:       kind,
		Key:        key,
		SourceHash: want.SourceHash,
		Files:      names,
		Linked:     linked,
		Copied:     copied,
	}, nil
}

// materializeContextErr reports the caller's context error if cancelled; if only
// the owning SessionCache cancelled the operation (Cleanup started), the error
// matches both ErrSessionClosed and context.Canceled.
func materializeContextErr(callerCtx, opCtx context.Context) error {
	if callerCtx != nil {
		if err := callerCtx.Err(); err != nil {
			return err
		}
	}
	if opCtx != nil {
		if err := opCtx.Err(); err != nil {
			return errors.Join(ErrSessionClosed, err)
		}
	}
	return nil
}

// createTempCacheDir creates a .tmp-* directory under parent, retrying the whole
// checks + MkdirAll + MkdirTemp sequence when a concurrent non-recursive
// os.Remove of an empty lazer-cache parent causes ENOENT or (on Windows)
// pending-delete ACCESS_DENIED inside directory creation.
func createTempCacheDir(ctx context.Context, absRoot, parent, key string) (string, error) {
	rootParent := filepath.Dir(absRoot)
	var tmp string
	err := retryCachePathOp(ctx, 12, func() error {
		if rootParent != absRoot {
			if err := checkRealDirIfExists(rootParent); err != nil {
				return fmt.Errorf("unsafe cache ancestor: %w", err)
			}
		}
		if err := checkRealDirIfExists(absRoot); err != nil {
			return fmt.Errorf("unsafe cache root: %w", err)
		}
		if err := checkRealDirIfExists(parent); err != nil {
			return fmt.Errorf("unsafe cache parent: %w", err)
		}
		if err := os.MkdirAll(parent, 0o755); err != nil {
			return fmt.Errorf("create cache parent %q: %w", parent, err)
		}
		dir, err := os.MkdirTemp(parent, ".tmp-"+key+"-")
		if err != nil {
			return fmt.Errorf("create temp cache dir: %w", err)
		}
		tmp = dir
		return nil
	})
	if err != nil {
		return "", err
	}
	return tmp, nil
}

// shouldForceCopy returns true for small text files that callers may edit in
// place in the cache (skin.ini and .osu): hardlinking those would write through
// to osu!lazer's shared source inode, so they are copied and SHA256-verified.
func shouldForceCopy(relName string) bool {
	return strings.EqualFold(filepath.Ext(relName), ".osu") ||
		strings.EqualFold(filepath.Base(filepath.FromSlash(relName)), "skin.ini")
}

func verifyFileSHA256(path, wantHex string) error {
	if err := ValidateSHA256(wantHex); err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, wantHex) {
		return fmt.Errorf("SHA256 mismatch: got %s, want %s", got, strings.ToLower(wantHex))
	}
	return nil
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (r ctxReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func shouldTryHardlink(goos string, mode os.FileMode) bool {
	// On Windows, hardlinking a read-only source file makes cleanup's
	// os.RemoveAll fail with ACCESS_DENIED unless attributes are mutated
	// (which would also alter osu!lazer's files/). Fall back to a writable copy.
	if goos == "windows" && mode&0o200 == 0 {
		return false
	}
	return true
}

func linkOrCopy(ctx context.Context, src, dst string, forceCopy bool) (linked bool, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	info, err := os.Lstat(src)
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("source %q is not a regular file", src)
	}
	if !forceCopy && shouldTryHardlink(runtime.GOOS, info.Mode()) {
		if err := linkFile(src, dst); err == nil {
			return true, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	// Cross-device, read-only Windows source, forceCopy, or permission failure:
	// fall back to an exclusive writable copy without calling os.Chmod (which can
	// fail on FAT32/exFAT/NTFS/SMB mounts).
	in, err := os.Open(src)
	if err != nil {
		return false, err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return false, err
	}
	if _, err := io.Copy(out, ctxReader{ctx: ctx, r: in}); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return false, ctxErr
		}
		return false, err
	}
	if err := ctx.Err(); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return false, err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(dst)
		return false, err
	}
	return false, nil
}

func sameFile(a, b string) bool {
	ai, err := os.Lstat(a)
	if err != nil {
		return false
	}
	bi, err := os.Lstat(b)
	if err != nil {
		return false
	}
	return os.SameFile(ai, bi)
}

func writeMarker(path string, m cacheMarker) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	// Use O_EXCL so writing the marker can never truncate or overwrite an
	// existing or hardlinked file.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

func readMarker(path string) (cacheMarker, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return cacheMarker{}, err
	}
	var m cacheMarker
	if err := json.Unmarshal(data, &m); err != nil {
		return cacheMarker{}, err
	}
	return m, nil
}

func validateCacheDir(target string, files []FileRef, want cacheMarker) (bool, error) {
	info, err := os.Lstat(target)
	if err != nil {
		return false, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return false, fmt.Errorf("cache target %q is not a directory", target)
	}
	markerPath := filepath.Join(target, cacheMarkerName)
	markerInfo, err := os.Lstat(markerPath)
	if err != nil || !markerInfo.Mode().IsRegular() {
		return false, fmt.Errorf("cache marker %q missing or not a regular file", cacheMarkerName)
	}
	got, err := readMarker(markerPath)
	if err != nil {
		return false, err
	}
	if got != want {
		return false, fmt.Errorf("cache marker mismatch")
	}
	checkedDirs := make(map[string]struct{})
	for _, f := range files {
		parts := strings.Split(f.Filename, "/")
		cur := target
		for _, seg := range parts[:len(parts)-1] {
			cur = filepath.Join(cur, seg)
			if _, ok := checkedDirs[cur]; ok {
				continue
			}
			dinfo, err := os.Lstat(cur)
			if err != nil || dinfo.Mode()&os.ModeSymlink != 0 || !dinfo.IsDir() {
				return false, fmt.Errorf("cached directory for %q missing or symlinked", f.Filename)
			}
			checkedDirs[cur] = struct{}{}
		}
		p := filepath.Join(cur, parts[len(parts)-1])
		st, err := os.Lstat(p)
		if err != nil || !st.Mode().IsRegular() {
			return false, fmt.Errorf("cached file %q missing", f.Filename)
		}
	}
	return true, nil
}

// commitDir atomically replaces target with tmp by moving any stale target
// aside first, then renaming tmp into place.
func commitDir(tmp, target string) error {
	backup := ""
	if _, err := os.Lstat(target); err == nil {
		var rnd [8]byte
		if _, rErr := rand.Read(rnd[:]); rErr != nil {
			return fmt.Errorf("generate backup name: %w", rErr)
		}
		backup = filepath.Join(filepath.Dir(target), ".old-"+filepath.Base(target)+"-"+hex.EncodeToString(rnd[:]))
		if err := os.Rename(target, backup); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				// Another process already moved target aside; continue to commit tmp.
				backup = ""
			} else {
				return fmt.Errorf("move stale cache aside: %w", err)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		if backup != "" {
			if restoreErr := os.Rename(backup, target); restoreErr != nil {
				_ = os.RemoveAll(backup)
			}
		}
		return fmt.Errorf("commit cache dir: %w", err)
	}
	if backup != "" {
		_ = os.RemoveAll(backup)
	}
	return nil
}
