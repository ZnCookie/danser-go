package lazer

import (
	"fmt"
	"strings"
	"time"

	"github.com/wieku/danser-go/app/lazer/realm"
)

// BeatmapSet is a read-only summary of a lazer BeatmapSetInfo.
type BeatmapSet struct {
	ID            string
	OnlineID      int64
	Hash          string
	DateAdded     time.Time
	DeletePending bool
	BeatmapRefs   []uint64 // ObjKeys into class_Beatmap
	// HasOsuBeatmap is true when this set contains at least one non-hidden
	// osu!standard (Ruleset.ShortName == "osu") beatmap.
	HasOsuBeatmap   bool
	OsuBeatmapCount int
	Files           []FileRef
}

// Beatmap is a read-only summary of a lazer BeatmapInfo with resolved files.
type Beatmap struct {
	SetID          string
	SetOnlineID    int64
	SetHash        string
	SetDateAdded   time.Time
	SetFiles       []FileRef // all files of the owning BeatmapSet (for materialization)
	ID             string
	RulesetShort   string
	DifficultyName string
	Title          string
	TitleUnicode   string
	Artist         string
	ArtistUnicode  string
	Author         string
	AudioFile      string
	BackgroundFile string
	MD5Hash        string
	Hash           string
	OnlineID       int64
	StarRating     float64
	BPM            float64
	Length         float64
	Hidden         bool
	OSU            FileRef
	Audio          FileRef
	Background     FileRef
}

// BeatmapSets returns all BeatmapSet rows, optionally including soft-deleted ones.
func (s *Store) BeatmapSets(includeDeleted bool) ([]BeatmapSet, error) {
	t, err := s.table("class_BeatmapSet")
	if err != nil {
		return nil, err
	}
	result := make([]BeatmapSet, 0, t.RowCount())
	for i := 0; i < t.RowCount(); i++ {
		r, err := t.Row(i)
		if err != nil {
			return nil, fmt.Errorf("BeatmapSet[%d]: %w", i, err)
		}
		deleted, err := r.Bool("DeletePending")
		if err != nil {
			return nil, fmt.Errorf("BeatmapSet[%d] DeletePending: %w", i, err)
		}
		if deleted && !includeDeleted {
			continue
		}
		id, _ := r.String("ID")
		hash, _ := r.String("Hash")
		onlineID, _ := r.Int64("OnlineID")
		added, _, _ := r.Timestamp("DateAdded")

		bmRefs, err := beatmapSetRefs(r)
		if err != nil {
			return nil, fmt.Errorf("BeatmapSet[%d] Beatmaps: %w", i, err)
		}
		files, err := s.usageList(r, "Files")
		if err != nil {
			return nil, fmt.Errorf("BeatmapSet[%d]: %w", i, err)
		}
		osuCount := 0
		if beatmapsT := s.db.Table("class_Beatmap"); beatmapsT != nil {
			for _, bmRef := range bmRefs {
				br, err := beatmapsT.RowByKey(bmRef)
				if err != nil {
					return nil, fmt.Errorf("BeatmapSet[%d] Beatmap key %d: %w", i, bmRef, err)
				}
				if s.isOsuBeatmap(br, includeDeleted) {
					osuCount++
				}
			}
		}
		result = append(result, BeatmapSet{
			ID:              id,
			OnlineID:        onlineID,
			Hash:            hash,
			DateAdded:       added,
			DeletePending:   deleted,
			BeatmapRefs:     bmRefs,
			HasOsuBeatmap:   osuCount > 0,
			OsuBeatmapCount: osuCount,
			Files:           files,
		})
	}
	return result, nil
}

// OsuBeatmapSets returns only sets containing at least one osu!standard beatmap
// (non-hidden when includeDeleted is false). This matches the beatmaps usable
// by danser-go's osu!standard visualisation.
func (s *Store) OsuBeatmapSets(includeDeleted bool) ([]BeatmapSet, error) {
	all, err := s.BeatmapSets(includeDeleted)
	if err != nil {
		return nil, err
	}
	out := make([]BeatmapSet, 0, len(all))
	for _, set := range all {
		if set.HasOsuBeatmap {
			out = append(out, set)
		}
	}
	return out, nil
}

func (s *Store) rulesetShortName(row realm.Row) string {
	ref, err := row.Link("Ruleset")
	if err != nil {
		return ""
	}
	rulesetsT := s.db.Table("class_Ruleset")
	if rulesetsT == nil {
		return ""
	}
	rr, err := rulesetsT.RowByKey(ref)
	if err != nil {
		return ""
	}
	name, _ := rr.String("ShortName")
	return name
}

func (s *Store) isOsuBeatmap(row realm.Row, includeDeleted bool) bool {
	hidden, _ := row.Bool("Hidden")
	if hidden && !includeDeleted {
		return false
	}
	return strings.EqualFold(s.rulesetShortName(row), "osu")
}

func beatmapSetRefs(row realm.Row) ([]uint64, error) {
	bmItems, err := row.List("Beatmaps")
	if err != nil {
		return nil, err
	}
	// class_BeatmapSet.Beatmaps stores ObjKeys into class_Beatmap.
	bmRefs := make([]uint64, 0, len(bmItems))
	for _, item := range bmItems {
		key, ok := item.Link()
		if !ok || key == ^uint64(0) {
			continue
		}
		bmRefs = append(bmRefs, key)
	}
	return bmRefs, nil
}

func (s *Store) buildBeatmap(setRow realm.Row, r realm.Row, metadataT *realm.Table, hidden bool, ruleShort string) Beatmap {
	setID, _ := setRow.String("ID")
	setOnlineID, _ := setRow.Int64("OnlineID")
	setHash, _ := setRow.String("Hash")
	setDateAdded, _, _ := setRow.Timestamp("DateAdded")

	bm := Beatmap{
		SetID:        setID,
		SetOnlineID:  setOnlineID,
		SetHash:      setHash,
		SetDateAdded: setDateAdded,
		Hidden:       hidden,
		RulesetShort: ruleShort,
	}
	bm.ID, _ = r.String("ID")
	bm.DifficultyName, _ = r.String("DifficultyName")
	bm.MD5Hash, _ = r.String("MD5Hash")
	bm.Hash, _ = r.String("Hash")
	bm.OnlineID, _ = r.Int64("OnlineID")
	bm.StarRating, _ = r.Float("StarRating")
	bm.BPM, _ = r.Float("BPM")
	bm.Length, _ = r.Float("Length")

	if metaRef, err := r.Link("Metadata"); err == nil {
		if mr, err := metadataT.RowByKey(metaRef); err == nil {
			bm.Title, _ = mr.String("Title")
			bm.TitleUnicode, _ = mr.String("TitleUnicode")
			bm.Artist, _ = mr.String("Artist")
			bm.ArtistUnicode, _ = mr.String("ArtistUnicode")
			bm.AudioFile, _ = mr.String("AudioFile")
			bm.BackgroundFile, _ = mr.String("BackgroundFile")
			if authorRef, err := mr.Link("Author"); err == nil {
				if ur, err := s.row("class_RealmUser", authorRef); err == nil {
					bm.Author, _ = ur.String("Username")
				}
			}
		}
	}
	return bm
}

func attachBeatmapFiles(bm *Beatmap, files []FileRef) {
	bm.SetFiles = files
	// BeatmapInfo.Hash is the SHA256 of the .osu content; match it
	// against the set's File.Hash entries (preferring .osu filenames).
	if osu, ok := findByHashAndExt(files, bm.Hash, ".osu"); ok {
		bm.OSU = osu
	}
	if bm.AudioFile != "" {
		if audio, ok := findByName(files, bm.AudioFile); ok {
			bm.Audio = audio
		}
	}
	if bm.BackgroundFile != "" {
		if bg, ok := findByName(files, bm.BackgroundFile); ok {
			bm.Background = bg
		}
	}
}

// Beatmaps returns beatmaps from non-deleted sets with resolved file references;
// when osuOnly is true only osu!standard (Ruleset.ShortName == "osu") and
// non-hidden beatmaps are returned.
func (s *Store) Beatmaps(osuOnly, includeDeleted bool) ([]Beatmap, error) {
	return s.BeatmapsWithOptions(osuOnly, includeDeleted, true)
}

// BeatmapsWithOptions returns beatmaps from non-deleted sets (or all sets when
// includeDeleted is true). When osuOnly is true, only osu!standard non-hidden
// beatmaps are returned, and unrelated beatmap sets' files are never statted.
// When resolveFiles is false, file references (SetFiles, OSU, Audio, Background)
// are left empty to avoid filesystem stat calls when only metadata is needed.
func (s *Store) BeatmapsWithOptions(osuOnly, includeDeleted, resolveFiles bool) ([]Beatmap, error) {
	return s.beatmapsWithOptions(osuOnly, includeDeleted, resolveFiles, true, true)
}

// BeatmapSummaries returns beatmaps with OSU, Audio, and Background file paths
// computed in memory (without calling os.Stat on set assets) and SetFiles left
// nil to keep memory usage small. Full SetFiles can be fetched on demand via
// FindBeatmapSet.
func (s *Store) BeatmapSummaries(osuOnly, includeDeleted bool) ([]Beatmap, error) {
	return s.beatmapsWithOptions(osuOnly, includeDeleted, true, false, false)
}

func (s *Store) beatmapsWithOptions(osuOnly, includeDeleted, resolveFiles, statFiles, keepSetFiles bool) ([]Beatmap, error) {
	setsT, err := s.table("class_BeatmapSet")
	if err != nil {
		return nil, err
	}
	beatmapsT, err := s.table("class_Beatmap")
	if err != nil {
		return nil, err
	}
	metadataT, err := s.table("class_BeatmapMetadata")
	if err != nil {
		return nil, err
	}

	type matchedRow struct {
		row       realm.Row
		hidden    bool
		ruleShort string
	}

	var result []Beatmap
	for i := 0; i < setsT.RowCount(); i++ {
		setRow, err := setsT.Row(i)
		if err != nil {
			return nil, fmt.Errorf("BeatmapSet[%d]: %w", i, err)
		}
		deleted, err := setRow.Bool("DeletePending")
		if err != nil {
			return nil, fmt.Errorf("BeatmapSet[%d] DeletePending: %w", i, err)
		}
		if deleted && !includeDeleted {
			continue
		}
		bmRefs, err := beatmapSetRefs(setRow)
		if err != nil {
			return nil, fmt.Errorf("BeatmapSet[%d] Beatmaps: %w", i, err)
		}
		setID, _ := setRow.String("ID")

		var matched []matchedRow
		for _, bmRef := range bmRefs {
			r, err := beatmapsT.RowByKey(bmRef)
			if err != nil {
				return nil, fmt.Errorf("BeatmapSet %s -> Beatmap key %d: %w", setID, bmRef, err)
			}
			hidden, _ := r.Bool("Hidden")
			if hidden && !includeDeleted {
				continue
			}
			ruleShort := s.rulesetShortName(r)
			if osuOnly && !strings.EqualFold(ruleShort, "osu") {
				continue
			}
			matched = append(matched, matchedRow{row: r, hidden: hidden, ruleShort: ruleShort})
		}
		if len(matched) == 0 {
			continue
		}

		var files []FileRef
		if resolveFiles {
			files, err = s.usageListWithStat(setRow, "Files", statFiles)
			if err != nil {
				return nil, fmt.Errorf("BeatmapSet[%d]: %w", i, err)
			}
		}

		for _, m := range matched {
			bm := s.buildBeatmap(setRow, m.row, metadataT, m.hidden, m.ruleShort)
			if resolveFiles {
				attachBeatmapFiles(&bm, files)
				if !keepSetFiles {
					bm.SetFiles = nil
				}
			}
			result = append(result, bm)
		}
	}
	return result, nil
}

// FindBeatmapSet finds the first non-deleted BeatmapSet matching setID (when
// non-empty, case-insensitive) or setHash (when non-empty, case-insensitive),
// resolving Files (with os.Stat) only for that single set. It returns (nil, nil)
// when no matching set is found.
func (s *Store) FindBeatmapSet(setID, setHash string) (*BeatmapSet, error) {
	setID = strings.TrimSpace(setID)
	setHash = strings.TrimSpace(setHash)
	if setID == "" && setHash == "" {
		return nil, nil
	}
	setsT, err := s.table("class_BeatmapSet")
	if err != nil {
		return nil, err
	}
	for i := 0; i < setsT.RowCount(); i++ {
		setRow, err := setsT.Row(i)
		if err != nil {
			return nil, fmt.Errorf("BeatmapSet[%d]: %w", i, err)
		}
		deleted, err := setRow.Bool("DeletePending")
		if err != nil {
			return nil, fmt.Errorf("BeatmapSet[%d] DeletePending: %w", i, err)
		}
		if deleted {
			continue
		}
		id, _ := setRow.String("ID")
		hash, _ := setRow.String("Hash")
		matchID := setID != "" && strings.EqualFold(id, setID)
		matchHash := setHash != "" && strings.EqualFold(hash, setHash)
		if !matchID && !matchHash {
			continue
		}
		onlineID, _ := setRow.Int64("OnlineID")
		added, _, _ := setRow.Timestamp("DateAdded")
		bmRefs, err := beatmapSetRefs(setRow)
		if err != nil {
			return nil, fmt.Errorf("BeatmapSet[%d] Beatmaps: %w", i, err)
		}
		files, err := s.usageList(setRow, "Files")
		if err != nil {
			return nil, fmt.Errorf("BeatmapSet[%d]: %w", i, err)
		}
		return &BeatmapSet{
			ID:          id,
			OnlineID:    onlineID,
			Hash:        hash,
			DateAdded:   added,
			BeatmapRefs: bmRefs,
			Files:       files,
		}, nil
	}
	return nil, nil
}

// FindBeatmap searches non-deleted beatmap sets for the first non-hidden
// beatmap matching onlineID (when onlineID >= 0) or md5 (otherwise,
// case-insensitive). File references are resolved only for the matched set.
// It returns (nil, nil) when no matching beatmap is found.
func (s *Store) FindBeatmap(osuOnly bool, md5 string, onlineID int64) (*Beatmap, error) {
	if onlineID < 0 && md5 == "" {
		return nil, nil
	}
	setsT, err := s.table("class_BeatmapSet")
	if err != nil {
		return nil, err
	}
	beatmapsT, err := s.table("class_Beatmap")
	if err != nil {
		return nil, err
	}
	metadataT, err := s.table("class_BeatmapMetadata")
	if err != nil {
		return nil, err
	}

	for i := 0; i < setsT.RowCount(); i++ {
		setRow, err := setsT.Row(i)
		if err != nil {
			return nil, fmt.Errorf("BeatmapSet[%d]: %w", i, err)
		}
		deleted, err := setRow.Bool("DeletePending")
		if err != nil {
			return nil, fmt.Errorf("BeatmapSet[%d] DeletePending: %w", i, err)
		}
		if deleted {
			continue
		}
		bmRefs, err := beatmapSetRefs(setRow)
		if err != nil {
			return nil, fmt.Errorf("BeatmapSet[%d] Beatmaps: %w", i, err)
		}
		setID, _ := setRow.String("ID")

		for _, bmRef := range bmRefs {
			r, err := beatmapsT.RowByKey(bmRef)
			if err != nil {
				return nil, fmt.Errorf("BeatmapSet %s -> Beatmap key %d: %w", setID, bmRef, err)
			}
			hidden, _ := r.Bool("Hidden")
			if hidden {
				continue
			}
			ruleShort := s.rulesetShortName(r)
			if osuOnly && !strings.EqualFold(ruleShort, "osu") {
				continue
			}

			if onlineID >= 0 {
				bmOnlineID, _ := r.Int64("OnlineID")
				if bmOnlineID != onlineID {
					continue
				}
			} else {
				bmMD5, _ := r.String("MD5Hash")
				if !strings.EqualFold(bmMD5, md5) {
					continue
				}
			}

			files, err := s.usageList(setRow, "Files")
			if err != nil {
				return nil, fmt.Errorf("BeatmapSet[%d]: %w", i, err)
			}
			bm := s.buildBeatmap(setRow, r, metadataT, hidden, ruleShort)
			attachBeatmapFiles(&bm, files)
			return &bm, nil
		}
	}
	return nil, nil
}
