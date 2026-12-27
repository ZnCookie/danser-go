package lazer

import (
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/wieku/danser-go/app/lazer/realm"
)

// FileRef describes a file referenced by a RealmNamedFileUsage row.
type FileRef struct {
	Filename string
	Hash     string
	Path     string
	Exists   bool
}

// ValidateSHA256 checks that hash is a 64-character lowercase/uppercase hex SHA256.
func ValidateSHA256(hash string) error {
	if len(hash) != 64 {
		return fmt.Errorf("invalid SHA256 %q: expected 64 hex characters", hash)
	}
	if _, err := hex.DecodeString(hash); err != nil {
		return fmt.Errorf("invalid SHA256 %q: %w", hash, err)
	}
	return nil
}

func isWindowsReservedName(seg string) bool {
	stem, _, _ := strings.Cut(seg, ".")
	stem = strings.ToUpper(strings.TrimRight(stem, " "))
	switch stem {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$", "CLOCK$",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	}
	return false
}

// ValidateSafeSegment validates a single path segment for cross-platform safety
// (including Windows reserved device names, illegal characters, ASCII control
// bytes, and trailing dots/spaces).
func ValidateSafeSegment(seg string) error {
	if seg == "" || seg == "." || seg == ".." || !utf8.ValidString(seg) {
		return fmt.Errorf("unsafe path segment %q", seg)
	}
	if strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " ") {
		return fmt.Errorf("unsafe path segment %q: trailing dot or space", seg)
	}
	for i := 0; i < len(seg); i++ {
		c := seg[i]
		if c < 0x20 {
			return fmt.Errorf("unsafe path segment %q: control byte", seg)
		}
		switch c {
		case '<', '>', '"', '|', '?', '*', ':', '\\', '/':
			return fmt.Errorf("unsafe path segment %q: illegal character %q", seg, c)
		}
	}
	if isWindowsReservedName(seg) {
		return fmt.Errorf("unsafe path segment %q: reserved Windows device name", seg)
	}
	return nil
}

// SafeFileName validates a relative archive filename (which may contain '/'
// segments such as "SB/background.png") and rejects anything that could
// escape the files directory or violate Windows/POSIX naming rules.
func SafeFileName(name string) (string, error) {
	if name == "" || !utf8.ValidString(name) {
		return "", fmt.Errorf("invalid filename %q", name)
	}
	// Reject NUL, backslashes, colons (drive prefixes / NTFS ADS), and leading/trailing slashes.
	if strings.ContainsAny(name, "\x00\\:") || strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") {
		return "", fmt.Errorf("unsafe filename %q", name)
	}
	for _, seg := range strings.Split(name, "/") {
		if err := ValidateSafeSegment(seg); err != nil {
			return "", fmt.Errorf("unsafe filename %q: %w", name, err)
		}
	}
	return name, nil
}

func normalizeRelPath(name string) string {
	n := strings.ReplaceAll(strings.TrimSpace(name), "\\", "/")
	for strings.HasPrefix(n, "./") {
		n = strings.TrimPrefix(n, "./")
	}
	return n
}

// FilePath maps a SHA256 hash to <filesDir>/<h[0]>/<h[0:2]>/<h>.
func (s *Store) FilePath(hash string) (string, error) {
	if strings.TrimSpace(s.FilesDir) == "" {
		return "", fmt.Errorf("files directory is empty")
	}
	lower := strings.ToLower(hash)
	if err := ValidateSHA256(lower); err != nil {
		return "", err
	}
	p := filepath.Join(s.FilesDir, lower[:1], lower[:2], lower)
	// Double-check containment even though hash is validated.
	rel, err := filepath.Rel(s.FilesDir, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("file path escapes files directory: %q", p)
	}
	return p, nil
}

// resolveUsage resolves a class_RealmNamedFileUsage row into a FileRef.
// When statFiles is false, os.Lstat is skipped and Exists is left false.
func (s *Store) resolveUsage(row realm.Row, statFiles bool) (FileRef, error) {
	name, err := row.String("Filename")
	if err != nil {
		return FileRef{}, err
	}
	if _, err := SafeFileName(name); err != nil {
		return FileRef{}, err
	}
	fileVal, err := row.Get("File")
	if err != nil {
		return FileRef{}, err
	}
	if fileVal.IsNull() {
		// Legal null File link: Filename without a linked blob is not usable.
		return FileRef{Filename: name}, nil
	}
	fileRef, ok := fileVal.Link()
	if !ok {
		return FileRef{}, fmt.Errorf("usage %q: File value is not a link", name)
	}
	fileRow, err := s.row("class_File", fileRef)
	if err != nil {
		return FileRef{}, fmt.Errorf("usage %q -> File: %w", name, err)
	}
	hash, err := fileRow.String("Hash")
	if err != nil {
		return FileRef{}, fmt.Errorf("usage %q Hash: %w", name, err)
	}
	p, err := s.FilePath(hash)
	if err != nil {
		return FileRef{}, fmt.Errorf("usage %q: %w", name, err)
	}
	exists := false
	if statFiles {
		st, statErr := os.Lstat(p)
		exists = statErr == nil && st.Mode().IsRegular()
	}
	return FileRef{Filename: name, Hash: strings.ToLower(hash), Path: p, Exists: exists}, nil
}

// usageList reads a list of RealmNamedFileUsage links from a row.
// Lists store Realm ObjKeys resolved via RowByKey.
func (s *Store) usageList(row realm.Row, col string) ([]FileRef, error) {
	return s.usageListWithStat(row, col, true)
}

func (s *Store) usageListWithStat(row realm.Row, col string, statFiles bool) ([]FileRef, error) {
	items, err := row.List(col)
	if err != nil {
		return nil, err
	}
	refs := make([]FileRef, 0, len(items))
	for _, item := range items {
		idx, ok := item.Link()
		if !ok || idx == ^uint64(0) {
			continue
		}
		usageRow, err := s.row("class_RealmNamedFileUsage", idx)
		if err != nil {
			log.Printf("WARNING: lazer: skipping unreadable file usage: %v", err)
			continue
		}
		fr, err := s.resolveUsage(usageRow, statFiles)
		if err != nil {
			log.Printf("WARNING: lazer: skipping unreadable file usage: %v", err)
			continue
		}
		if fr.Path == "" {
			continue
		}
		refs = append(refs, fr)
	}
	return refs, nil
}

// usageListFiltered resolves only usages whose normalized lowercase filename is
// in neededNames or whose .osu content hash is in neededHashes, avoiding
// SHA256/FilePath/SafeFileName work on irrelevant storyboard or hitsound assets.
func (s *Store) usageListFiltered(row realm.Row, col string, neededNames, neededHashes map[string]struct{}, statFiles bool) ([]FileRef, error) {
	items, err := row.List(col)
	if err != nil {
		return nil, err
	}
	refs := make([]FileRef, 0, len(neededNames)+len(neededHashes))
	for _, item := range items {
		idx, ok := item.Link()
		if !ok || idx == ^uint64(0) {
			continue
		}
		usageRow, err := s.row("class_RealmNamedFileUsage", idx)
		if err != nil {
			log.Printf("WARNING: lazer: skipping unreadable file usage: %v", err)
			continue
		}
		name, err := usageRow.String("Filename")
		if err != nil {
			log.Printf("WARNING: lazer: skipping unreadable file usage: %v", err)
			continue
		}
		_, nameWanted := neededNames[strings.ToLower(normalizeRelPath(name))]
		isOSU := strings.EqualFold(filepath.Ext(name), ".osu")
		if !nameWanted && !isOSU {
			continue
		}
		if _, err := SafeFileName(name); err != nil {
			continue
		}
		fileVal, err := usageRow.Get("File")
		if err != nil {
			log.Printf("WARNING: lazer: skipping unreadable file usage: %v", err)
			continue
		}
		if fileVal.IsNull() {
			continue
		}
		fileRef, ok := fileVal.Link()
		if !ok {
			err := fmt.Errorf("File value for %q is not a link", name)
			log.Printf("WARNING: lazer: skipping unreadable file usage: %v", err)
			continue
		}
		fileRow, err := s.row("class_File", fileRef)
		if err != nil {
			log.Printf("WARNING: lazer: skipping unreadable file usage: %v", err)
			continue
		}
		hash, err := fileRow.String("Hash")
		if err != nil {
			log.Printf("WARNING: lazer: skipping unreadable file usage: %v", err)
			continue
		}
		lowerHash := strings.ToLower(hash)
		if !nameWanted {
			if _, hashWanted := neededHashes[lowerHash]; !hashWanted {
				continue
			}
		}
		p, err := s.FilePath(lowerHash)
		if err != nil {
			continue
		}
		exists := false
		if statFiles {
			st, statErr := os.Lstat(p)
			exists = statErr == nil && st.Mode().IsRegular()
		}
		refs = append(refs, FileRef{Filename: name, Hash: lowerHash, Path: p, Exists: exists})
	}
	return refs, nil
}

func findByName(files []FileRef, name string) (FileRef, bool) {
	norm := normalizeRelPath(name)
	if norm == "" {
		return FileRef{}, false
	}
	for _, f := range files {
		if normalizeRelPath(f.Filename) == norm {
			return f, true
		}
	}
	for _, f := range files {
		if strings.EqualFold(normalizeRelPath(f.Filename), norm) {
			return f, true
		}
	}
	return FileRef{}, false
}

func findByHashAndExt(files []FileRef, hash, ext string) (FileRef, bool) {
	if hash == "" {
		return FileRef{}, false
	}
	lower := strings.ToLower(hash)
	for _, f := range files {
		if strings.EqualFold(f.Hash, lower) && strings.EqualFold(filepath.Ext(f.Filename), ext) {
			return f, true
		}
	}
	for _, f := range files {
		if strings.EqualFold(f.Hash, lower) {
			return f, true
		}
	}
	return FileRef{}, false
}
