// Package lazer provides a read-only query layer over osu!lazer's client.realm
// and its files/ content store. It never writes to the lazer installation.
package lazer

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/wieku/danser-go/app/lazer/realm"
)

// Store is a read-only view of an osu!lazer data directory.
type Store struct {
	RealmPath string
	FilesDir  string
	db        *realm.File
	parsedAt  time.Duration

	rulesetMu sync.RWMutex
	rulesets  map[uint64]string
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
		rulesets:  make(map[uint64]string),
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

// Stats computes non-deleted object counts in a single pass per table without
// resolving or statting files on disk.
func (s *Store) Stats() (Stats, error) {
	return s.StatsWithOptions(false)
}

// StatsWithOptions computes object counts in a single pass per table without
// resolving or statting files on disk.
func (s *Store) StatsWithOptions(includeDeleted bool) (Stats, error) {
	setsT, err := s.table("class_BeatmapSet")
	if err != nil {
		return Stats{}, err
	}
	beatmapsT := s.db.Table("class_Beatmap")

	var stats Stats
	stats.Tables = len(s.db.Tables())
	for i := 0; i < setsT.RowCount(); i++ {
		r, err := setsT.Row(i)
		if err != nil {
			return Stats{}, fmt.Errorf("BeatmapSet[%d]: %w", i, err)
		}
		deleted, err := r.Bool("DeletePending")
		if err != nil {
			return Stats{}, fmt.Errorf("BeatmapSet[%d] DeletePending: %w", i, err)
		}
		if deleted && !includeDeleted {
			continue
		}
		stats.BeatmapSetsAll++
		bmRefs, err := beatmapSetRefs(r)
		if err != nil {
			return Stats{}, fmt.Errorf("BeatmapSet[%d] Beatmaps: %w", i, err)
		}
		osuCount := 0
		if beatmapsT != nil {
			for _, bmRef := range bmRefs {
				br, err := beatmapsT.RowByKey(bmRef)
				if err != nil {
					return Stats{}, fmt.Errorf("BeatmapSet[%d] Beatmap key %d: %w", i, bmRef, err)
				}
				if s.isOsuBeatmap(br, includeDeleted) {
					osuCount++
				}
			}
		}
		if osuCount > 0 {
			stats.BeatmapSets++
			stats.Beatmaps += osuCount
		}
	}

	skins, err := s.countSkins(includeDeleted)
	if err != nil {
		return Stats{}, err
	}
	scores, err := s.countScores(includeDeleted)
	if err != nil {
		return Stats{}, err
	}
	stats.Skins = skins
	stats.Scores = scores
	stats.Files = s.countTable("class_File")
	stats.NamedFiles = s.countTable("class_RealmNamedFileUsage")
	return stats, nil
}

// countSkins counts Skin rows without resolving file usages or statting files.
func (s *Store) countSkins(includeDeleted bool) (int, error) {
	t, err := s.table("class_Skin")
	if err != nil {
		return 0, err
	}
	count := 0
	for i := 0; i < t.RowCount(); i++ {
		r, err := t.Row(i)
		if err != nil {
			return 0, fmt.Errorf("Skin[%d]: %w", i, err)
		}
		deleted, err := r.Bool("DeletePending")
		if err != nil {
			return 0, fmt.Errorf("Skin[%d] DeletePending: %w", i, err)
		}
		if !deleted || includeDeleted {
			count++
		}
	}
	return count, nil
}

func (s *Store) rulesetShortNameByRef(ref uint64) string {
	if s.rulesets != nil {
		s.rulesetMu.RLock()
		name, ok := s.rulesets[ref]
		s.rulesetMu.RUnlock()
		if ok {
			return name
		}
	}
	rulesetsT := s.db.Table("class_Ruleset")
	if rulesetsT == nil {
		return ""
	}
	var name string
	if rr, err := rulesetsT.RowByKey(ref); err == nil {
		name, _ = rr.String("ShortName")
	}
	if s.rulesets != nil {
		s.rulesetMu.Lock()
		s.rulesets[ref] = name
		s.rulesetMu.Unlock()
	}
	return name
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
