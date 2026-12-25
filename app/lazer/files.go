package lazer

import (
	"encoding/hex"
	"fmt"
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

// SafeFileName validates a relative archive filename (which may contain '/'
// segments such as "SB/background.png") and rejects anything that could
// escape the files directory.
func SafeFileName(name string) (string, error) {
	if name == "" || !utf8.ValidString(name) {
		return "", fmt.Errorf("invalid filename %q", name)
	}
	// Reject NUL, backslashes, colons (drive prefixes / NTFS ADS), and leading/trailing slashes.
	if strings.ContainsAny(name, "\x00\\:") || strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") {
		return "", fmt.Errorf("unsafe filename %q", name)
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("unsafe filename %q", name)
		}
	}
	return name, nil
}

// FilePath maps a SHA256 hash to <filesDir>/<h[0]>/<h[0:2]>/<h>.
func (s *Store) FilePath(hash string) (string, error) {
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
// When statFiles is false, os.Stat is skipped and Exists is left false.
func (s *Store) resolveUsage(row realm.Row, statFiles bool) (FileRef, error) {
	name, err := row.String("Filename")
	if err != nil {
		return FileRef{}, err
	}
	if _, err := SafeFileName(name); err != nil {
		return FileRef{}, err
	}
	fileRef, err := row.Link("File")
	if err != nil {
		// Filename without a File link is not usable.
		return FileRef{Filename: name}, nil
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
		_, statErr := os.Stat(p)
		exists = statErr == nil
	}
	return FileRef{Filename: name, Hash: strings.ToLower(hash), Path: p, Exists: exists}, nil
}

// usageList reads a list of RealmNamedFileUsage links from a row.
// Embedded-object lists store 0-based row indices directly.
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
			return refs, fmt.Errorf("%s usage[%d]: %w", col, idx, err)
		}
		fr, err := s.resolveUsage(usageRow, statFiles)
		if err != nil {
			return refs, fmt.Errorf("%s usage[%d]: %w", col, idx, err)
		}
		refs = append(refs, fr)
	}
	return refs, nil
}

func findByName(files []FileRef, name string) (FileRef, bool) {
	for _, f := range files {
		if f.Filename == name {
			return f, true
		}
	}
	for _, f := range files {
		if strings.EqualFold(f.Filename, name) {
			return f, true
		}
	}
	return FileRef{}, false
}

func findByHashAndExt(files []FileRef, hash, ext string) (FileRef, bool) {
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
