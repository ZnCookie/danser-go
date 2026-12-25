// Package lazer provides a read-only query layer over osu!lazer's client.realm
// and its files/ content store. It never writes to the lazer installation.
package lazer

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/wieku/danser-go/app/lazer/realm"
)

// Store is a read-only view of an osu!lazer data directory.
type Store struct {
	RealmPath string
	FilesDir  string
	db        *realm.File
	parsedAt  time.Duration
}

// Open opens client.realm at realmPath read-only. If filesDir is empty it is
// derived as <dir(realmPath)>/files; the directory must exist.
func Open(realmPath, filesDir string) (*Store, error) {
	if realmPath == "" {
		return nil, fmt.Errorf("realm path is empty")
	}
	absRealm, err := filepath.Abs(realmPath)
	if err != nil {
		return nil, err
	}
	if filesDir == "" {
		filesDir = filepath.Join(filepath.Dir(absRealm), "files")
	}
	absFiles, err := filepath.Abs(filesDir)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(absFiles)
	if err != nil {
		return nil, fmt.Errorf("files directory %q: %w", absFiles, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("files path %q is not a directory", absFiles)
	}
	start := time.Now()
	db, err := realm.Open(absRealm)
	if err != nil {
		return nil, fmt.Errorf("parse %q: %w", absRealm, err)
	}
	return &Store{
		RealmPath: absRealm,
		FilesDir:  absFiles,
		db:        db,
		parsedAt:  time.Since(start),
	}, nil
}

// ParseDuration returns the time spent parsing the Realm file.
func (s *Store) ParseDuration() time.Duration { return s.parsedAt }

// Realm returns the low-level read-only parser for advanced access.
func (s *Store) Realm() *realm.File { return s.db }

// Stats holds counts of all relevant objects.
type Stats struct {
	Tables         int
	BeatmapSetsAll int // all non-deleted BeatmapSet rows (any ruleset)
	BeatmapSets    int // sets containing at least one non-hidden osu!standard beatmap
	Beatmaps       int // osu!standard, non-hidden, non-deleted sets
	Skins          int
	Scores         int
	Files          int
	NamedFiles     int
}

// Stats computes object counts in the opened store.
func (s *Store) Stats() (Stats, error) {
	allSets, err := s.BeatmapSets(false)
	if err != nil {
		return Stats{}, err
	}
	sets, err := s.OsuBeatmapSets(false)
	if err != nil {
		return Stats{}, err
	}
	maps, err := s.Beatmaps(true, false)
	if err != nil {
		return Stats{}, err
	}
	skins, err := s.Skins(false)
	if err != nil {
		return Stats{}, err
	}
	scores, err := s.countScores(false)
	if err != nil {
		return Stats{}, err
	}
	return Stats{
		Tables:         len(s.db.Tables()),
		BeatmapSetsAll: len(allSets),
		BeatmapSets:    len(sets),
		Beatmaps:       len(maps),
		Skins:          len(skins),
		Scores:         scores,
		Files:          s.countTable("class_File"),
		NamedFiles:     s.countTable("class_RealmNamedFileUsage"),
	}, nil
}

// countScores counts Score rows without resolving links or parsing .osr files.
func (s *Store) countScores(includeDeleted bool) (int, error) {
	t, err := s.table("class_Score")
	if err != nil {
		return 0, err
	}
	count := 0
	for i := 0; i < t.RowCount(); i++ {
		r, err := t.Row(i)
		if err != nil {
			return 0, fmt.Errorf("Score[%d]: %w", i, err)
		}
		deleted, err := r.Bool("DeletePending")
		if err != nil {
			return 0, fmt.Errorf("Score[%d] DeletePending: %w", i, err)
		}
		if !deleted || includeDeleted {
			count++
		}
	}
	return count, nil
}

func (s *Store) countTable(name string) int {
	if t := s.db.Table(name); t != nil {
		return t.RowCount()
	}
	return 0
}

func (s *Store) table(name string) (*realm.Table, error) {
	t := s.db.Table(name)
	if t == nil {
		return nil, fmt.Errorf("Realm table %q not found", name)
	}
	return t, nil
}

func (s *Store) row(tableName string, ref uint64) (realm.Row, error) {
	return s.db.ResolveLink(tableName, ref)
}
