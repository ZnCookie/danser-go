package lazer

import (
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/wieku/danser-go/app/lazer/realm"
)

// maxNullableHashWarnings bounds per-enumeration log output when a corrupted
// database contains many rows with legal null nullable hash values. Every skip
// is still counted and summarized once at the end of the enumeration.
const maxNullableHashWarnings = 5

type nullableHashWarner struct {
	skipped int
	logged  int
}

func (w *nullableHashWarner) skip(format string, args ...any) {
	w.skipped++
	if w.logged >= maxNullableHashWarnings {
		return
	}
	w.logged++
	log.Printf(format, args...)
}

func (w *nullableHashWarner) flush() {
	if w.skipped == 0 {
		return
	}
	log.Printf("WARNING: lazer: skipped %d rows with a null nullable hash", w.skipped)
}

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

// BeatmapSets returns all BeatmapSet rows, optionally including soft-deleted
// ones. Rows whose nullable Hash is null are skipped.
func (s *Store) BeatmapSets(includeDeleted bool) ([]BeatmapSet, error) {
	return s.beatmapSets(false, includeDeleted)
}

// OsuBeatmapSets returns only sets containing at least one osu!standard beatmap
// (non-hidden when includeDeleted is false). Non-osu sets skip resolving/statting
// their Files list. This matches the beatmaps usable by danser-go's osu!standard
// visualisation.
func (s *Store) OsuBeatmapSets(includeDeleted bool) ([]BeatmapSet, error) {
	return s.beatmapSets(true, includeDeleted)
}

func (s *Store) beatmapSets(osuOnly, includeDeleted bool) ([]BeatmapSet, error) {
	var warnings nullableHashWarner
	defer warnings.flush()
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
		id, idErr := requiredString(r, "ID")
		if idErr != nil {
			return nil, fmt.Errorf("BeatmapSet[%d] ID: %w", i, idErr)
		}
		hash, hashErr := requiredString(r, "Hash")
		if hashErr != nil {
			if isNullableHashNull(hashErr) {
				warnings.skip("WARNING: lazer: skipping BeatmapSet[%d]: %v", i, hashErr)
				continue
			}
			return nil, fmt.Errorf("BeatmapSet[%d] Hash: %w", i, hashErr)
		}
		bmRefs, err := beatmapSetRefs(r)
		if err != nil {
			return nil, fmt.Errorf("BeatmapSet[%d] Beatmaps: %w", i, err)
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
		if osuOnly && osuCount == 0 {
			continue
		}
		onlineID, _, oidErr := int64Field(r, "OnlineID")
		if oidErr != nil {
			return nil, fmt.Errorf("BeatmapSet[%d] OnlineID: %w", i, oidErr)
		}
		added := optTimestamp(r, "BeatmapSet", "DateAdded")
		files, err := s.usageList(r, "Files")
		if err != nil {
			return nil, fmt.Errorf("BeatmapSet[%d]: %w", i, err)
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

func (s *Store) rulesetShortName(row realm.Row) string {
	ref, ok := optionalLink(row, "Beatmap", "Ruleset")
	if !ok {
		return ""
	}
	return s.rulesetShortNameByRef(ref)
}

func (s *Store) isOsuBeatmap(row realm.Row, includeDeleted bool) bool {
	hidden := optBool(row, "Beatmap", "Hidden")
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

func (s *Store) buildBeatmap(setRow realm.Row, r realm.Row, metadataT *realm.Table, hidden bool, ruleShort string) (Beatmap, error) {
	setID, err := requiredString(setRow, "ID")
	if err != nil {
		return Beatmap{}, fmt.Errorf("set ID: %w", err)
	}
	setHash, err := requiredString(setRow, "Hash")
	if err != nil {
		return Beatmap{}, fmt.Errorf("set Hash: %w", err)
	}
	setOnlineID, _, err := int64Field(setRow, "OnlineID")
	if err != nil {
		return Beatmap{}, fmt.Errorf("set OnlineID: %w", err)
	}
	setDateAdded := optTimestamp(setRow, "BeatmapSet", "DateAdded")

	bm := Beatmap{
		SetID:        setID,
		SetOnlineID:  setOnlineID,
		SetHash:      setHash,
		SetDateAdded: setDateAdded,
		Hidden:       hidden,
		RulesetShort: ruleShort,
	}

	bmID, err := requiredString(r, "ID")
	if err != nil {
		return Beatmap{}, fmt.Errorf("ID: %w", err)
	}
	bm.ID = bmID
	bm.DifficultyName = optString(r, "Beatmap", "DifficultyName")
	md5, err := requiredString(r, "MD5Hash")
	if err != nil {
		return Beatmap{}, fmt.Errorf("MD5Hash: %w", err)
	}
	bm.MD5Hash = md5
	bmHash, err := requiredString(r, "Hash")
	if err != nil {
		return Beatmap{}, fmt.Errorf("Hash: %w", err)
	}
	bm.Hash = bmHash
	onlineID, _, err := int64Field(r, "OnlineID")
	if err != nil {
		return Beatmap{}, fmt.Errorf("OnlineID: %w", err)
	}
	bm.OnlineID = onlineID
	bm.StarRating = optFloat64(r, "Beatmap", "StarRating")
	bm.BPM = optFloat64(r, "Beatmap", "BPM")
	bm.Length = optFloat64(r, "Beatmap", "Length")

	if metaRef, ok := optionalLink(r, "Beatmap", "Metadata"); ok {
		if mr, rowErr := metadataT.RowByKey(metaRef); rowErr == nil {
			bm.Title = optString(mr, "BeatmapMetadata", "Title")
			bm.TitleUnicode = optString(mr, "BeatmapMetadata", "TitleUnicode")
			bm.Artist = optString(mr, "BeatmapMetadata", "Artist")
			bm.ArtistUnicode = optString(mr, "BeatmapMetadata", "ArtistUnicode")
			bm.AudioFile = optString(mr, "BeatmapMetadata", "AudioFile")
			bm.BackgroundFile = optString(mr, "BeatmapMetadata", "BackgroundFile")
			if authorRef, authorOK := optionalLink(mr, "BeatmapMetadata", "Author"); authorOK {
				if ur, userErr := s.row("class_RealmUser", authorRef); userErr == nil {
					bm.Author = optString(ur, "RealmUser", "Username")
				}
			}
		}
	}
	return bm, nil
}

type fileIndex struct {
	byExactName map[string]FileRef
	byLowerName map[string]FileRef
	byLowerHash map[string]FileRef // prefers .osu filenames
	isOSUHash   map[string]bool
}

func buildFileIndex(files []FileRef) *fileIndex {
	idx := &fileIndex{
		byExactName: make(map[string]FileRef, len(files)),
		byLowerName: make(map[string]FileRef, len(files)),
		byLowerHash: make(map[string]FileRef, len(files)),
		isOSUHash:   make(map[string]bool),
	}
	for _, f := range files {
		if _, exists := idx.byExactName[f.Filename]; !exists {
			idx.byExactName[f.Filename] = f
		}
		lowerName := strings.ToLower(normalizeRelPath(f.Filename))
		if _, exists := idx.byLowerName[lowerName]; !exists {
			idx.byLowerName[lowerName] = f
		}
		if f.Hash != "" {
			lowerHash := strings.ToLower(f.Hash)
			isOSU := len(f.Filename) >= 4 && strings.EqualFold(f.Filename[len(f.Filename)-4:], ".osu")
			if _, exists := idx.byLowerHash[lowerHash]; !exists || (isOSU && !idx.isOSUHash[lowerHash]) {
				idx.byLowerHash[lowerHash] = f
				idx.isOSUHash[lowerHash] = isOSU
			}
		}
	}
	return idx
}

func (idx *fileIndex) findByName(name string) (FileRef, bool) {
	norm := normalizeRelPath(name)
	if norm == "" {
		return FileRef{}, false
	}
	if f, ok := idx.byExactName[norm]; ok {
		return f, true
	}
	if f, ok := idx.byLowerName[strings.ToLower(norm)]; ok {
		return f, true
	}
	return FileRef{}, false
}

func (idx *fileIndex) findByHash(hash string) (FileRef, bool) {
	if hash == "" {
		return FileRef{}, false
	}
	f, ok := idx.byLowerHash[strings.ToLower(hash)]
	return f, ok
}

func attachBeatmapFiles(bm *Beatmap, files []FileRef) {
	attachBeatmapFilesIndexed(bm, files, nil)
}

func attachBeatmapFilesIndexed(bm *Beatmap, files []FileRef, idx *fileIndex) {
	bm.SetFiles = files
	if idx != nil {
		if osu, ok := idx.findByHash(bm.Hash); ok {
			bm.OSU = osu
		}
		if bm.AudioFile != "" {
			if audio, ok := idx.findByName(bm.AudioFile); ok {
				bm.Audio = audio
			}
		}
		if bm.BackgroundFile != "" {
			if bg, ok := idx.findByName(bm.BackgroundFile); ok {
				bm.Background = bg
			}
		}
		return
	}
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
// non-hidden beatmaps are returned. Sets with a null nullable Hash and beatmaps
// with a null nullable MD5Hash or Hash are skipped.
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
	var warnings nullableHashWarner
	defer warnings.flush()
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
		key       uint64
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
		setID, idErr := requiredString(setRow, "ID")
		if idErr != nil {
			return nil, fmt.Errorf("BeatmapSet[%d] ID: %w", i, idErr)
		}
		// BeatmapSets skips sets whose nullable Hash is null; keep beatmap
		// listings consistent by treating the whole set as absent here too.
		if _, setHashErr := requiredString(setRow, "Hash"); setHashErr != nil {
			if isNullableHashNull(setHashErr) {
				warnings.skip("WARNING: lazer: skipping BeatmapSet[%d]: %v", i, setHashErr)
				continue
			}
			return nil, fmt.Errorf("BeatmapSet[%d] Hash: %w", i, setHashErr)
		}
		bmRefs, err := beatmapSetRefs(setRow)
		if err != nil {
			return nil, fmt.Errorf("BeatmapSet[%d] Beatmaps: %w", i, err)
		}

		var matched []matchedRow
		for _, bmRef := range bmRefs {
			r, err := beatmapsT.RowByKey(bmRef)
			if err != nil {
				return nil, fmt.Errorf("BeatmapSet %s -> Beatmap key %d: %w", setID, bmRef, err)
			}
			hidden := optBool(r, "Beatmap", "Hidden")
			if hidden && !includeDeleted {
				continue
			}
			ruleShort := s.rulesetShortName(r)
			if osuOnly && !strings.EqualFold(ruleShort, "osu") {
				continue
			}
			matched = append(matched, matchedRow{key: bmRef, row: r, hidden: hidden, ruleShort: ruleShort})
		}
		if len(matched) == 0 {
			continue
		}

		var files []FileRef
		var idx *fileIndex
		if resolveFiles && keepSetFiles {
			built := make([]Beatmap, 0, len(matched))
			for _, m := range matched {
				bm, bmErr := s.buildBeatmap(setRow, m.row, metadataT, m.hidden, m.ruleShort)
				if bmErr != nil {
					if isNullableHashNull(bmErr) {
						warnings.skip("WARNING: lazer: skipping Beatmap key %d in BeatmapSet[%d]: %v", m.key, i, bmErr)
						continue
					}
					return nil, fmt.Errorf("BeatmapSet[%d] Beatmap: %w", i, bmErr)
				}
				built = append(built, bm)
			}
			if len(built) == 0 {
				continue
			}
			files, err = s.usageListWithStat(setRow, "Files", statFiles)
			if err != nil {
				return nil, fmt.Errorf("BeatmapSet[%d]: %w", i, err)
			}
			if len(built) > 1 {
				idx = buildFileIndex(files)
			}
			for j := range built {
				attachBeatmapFilesIndexed(&built[j], files, idx)
				result = append(result, built[j])
			}
			continue
		}

		if resolveFiles && !keepSetFiles {
			// Summary path: build beatmap metadata first so we only resolve
			// needed .osu hashes and AudioFile/BackgroundFile entries.
			built := make([]Beatmap, 0, len(matched))
			neededNames := make(map[string]struct{}, len(matched)*2)
			neededHashes := make(map[string]struct{}, len(matched))
			for _, m := range matched {
				bm, bmErr := s.buildBeatmap(setRow, m.row, metadataT, m.hidden, m.ruleShort)
				if bmErr != nil {
					if isNullableHashNull(bmErr) {
						warnings.skip("WARNING: lazer: skipping Beatmap key %d in BeatmapSet[%d]: %v", m.key, i, bmErr)
						continue
					}
					return nil, fmt.Errorf("BeatmapSet[%d] Beatmap: %w", i, bmErr)
				}
				built = append(built, bm)
				if bm.Hash != "" {
					neededHashes[strings.ToLower(bm.Hash)] = struct{}{}
				}
				if bm.AudioFile != "" {
					neededNames[strings.ToLower(normalizeRelPath(bm.AudioFile))] = struct{}{}
				}
				if bm.BackgroundFile != "" {
					neededNames[strings.ToLower(normalizeRelPath(bm.BackgroundFile))] = struct{}{}
				}
			}
			if len(built) == 0 {
				continue
			}
			files, err = s.usageListFiltered(setRow, "Files", neededNames, neededHashes, statFiles)
			if err != nil {
				return nil, fmt.Errorf("BeatmapSet[%d]: %w", i, err)
			}
			if len(built) > 1 {
				idx = buildFileIndex(files)
			}
			for j := range built {
				attachBeatmapFilesIndexed(&built[j], files, idx)
				built[j].SetFiles = nil
				result = append(result, built[j])
			}
			continue
		}

		for _, m := range matched {
			bm, bmErr := s.buildBeatmap(setRow, m.row, metadataT, m.hidden, m.ruleShort)
			if bmErr != nil {
				if isNullableHashNull(bmErr) {
					warnings.skip("WARNING: lazer: skipping Beatmap key %d in BeatmapSet[%d]: %v", m.key, i, bmErr)
					continue
				}
				return nil, fmt.Errorf("BeatmapSet[%d] Beatmap: %w", i, bmErr)
			}
			result = append(result, bm)
		}
	}
	return result, nil
}

// FindBeatmapSet finds the first non-deleted BeatmapSet matching setID (when
// non-empty, case-insensitive and matching hyphenated 36-char UUIDs against
// 32-hex IDs) or setHash (when non-empty, case-insensitive),
// preferring an exact setID match over a setHash match. It resolves Files
// (with os.Lstat) only for that single set and populates osu!standard counts.
// It returns (nil, nil) when no matching set is found. Sets with a null
// nullable Hash are treated as absent, including when matched by setID.
func (s *Store) FindBeatmapSet(setID, setHash string) (*BeatmapSet, error) {
	var warnings nullableHashWarner
	defer warnings.flush()
	setID = strings.TrimSpace(setID)
	setHash = strings.TrimSpace(setHash)
	if setID == "" && setHash == "" {
		return nil, nil
	}
	compactID := normalizeUUIDQuery(setID)
	setsT, err := s.table("class_BeatmapSet")
	if err != nil {
		return nil, err
	}
	var (
		matchedIdx = -1
		matchedRow realm.Row
	)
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
		id, idErr := requiredString(setRow, "ID")
		if idErr != nil {
			return nil, fmt.Errorf("BeatmapSet[%d] ID: %w", i, idErr)
		}
		idMatch := setID != "" && (strings.EqualFold(id, setID) || strings.EqualFold(id, compactID))
		if !idMatch && (matchedIdx >= 0 || setHash == "") {
			continue
		}
		hash, hashErr := requiredString(setRow, "Hash")
		if hashErr != nil {
			if isNullableHashNull(hashErr) {
				warnings.skip("WARNING: lazer: skipping BeatmapSet[%d]: %v", i, hashErr)
				continue
			}
			return nil, fmt.Errorf("BeatmapSet[%d] Hash: %w", i, hashErr)
		}
		if idMatch {
			matchedIdx = i
			matchedRow = setRow
			break
		}
		if strings.EqualFold(hash, setHash) {
			matchedIdx = i
			matchedRow = setRow
		}
	}
	if matchedIdx < 0 {
		return nil, nil
	}
	id, idErr := requiredString(matchedRow, "ID")
	if idErr != nil {
		return nil, fmt.Errorf("BeatmapSet[%d] ID: %w", matchedIdx, idErr)
	}
	hash, hashErr := requiredString(matchedRow, "Hash")
	if hashErr != nil {
		if isNullableHashNull(hashErr) {
			warnings.skip("WARNING: lazer: skipping BeatmapSet[%d]: %v", matchedIdx, hashErr)
			return nil, nil
		}
		return nil, fmt.Errorf("BeatmapSet[%d] Hash: %w", matchedIdx, hashErr)
	}
	onlineID, _, oidErr := int64Field(matchedRow, "OnlineID")
	if oidErr != nil {
		return nil, fmt.Errorf("BeatmapSet[%d] OnlineID: %w", matchedIdx, oidErr)
	}
	added := optTimestamp(matchedRow, "BeatmapSet", "DateAdded")
	bmRefs, err := beatmapSetRefs(matchedRow)
	if err != nil {
		return nil, fmt.Errorf("BeatmapSet[%d] Beatmaps: %w", matchedIdx, err)
	}
	files, err := s.usageList(matchedRow, "Files")
	if err != nil {
		return nil, fmt.Errorf("BeatmapSet[%d]: %w", matchedIdx, err)
	}
	osuCount := 0
	if beatmapsT := s.db.Table("class_Beatmap"); beatmapsT != nil {
		for _, bmRef := range bmRefs {
			br, err := beatmapsT.RowByKey(bmRef)
			if err != nil {
				return nil, fmt.Errorf("BeatmapSet[%d] Beatmap key %d: %w", matchedIdx, bmRef, err)
			}
			if s.isOsuBeatmap(br, false) {
				osuCount++
			}
		}
	}
	return &BeatmapSet{
		ID:              id,
		OnlineID:        onlineID,
		Hash:            hash,
		DateAdded:       added,
		BeatmapRefs:     bmRefs,
		HasOsuBeatmap:   osuCount > 0,
		OsuBeatmapCount: osuCount,
		Files:           files,
	}, nil
}

// FindBeatmap searches non-deleted beatmap sets for the first non-hidden
// beatmap matching onlineID (when onlineID > 0) or md5 (otherwise,
// case-insensitive). File references are resolved only for the matched set.
// It returns (nil, nil) when no matching beatmap is found. Sets with a null
// nullable Hash and beatmaps with a null nullable MD5Hash or Hash are skipped.
func (s *Store) FindBeatmap(osuOnly bool, md5 string, onlineID int64) (*Beatmap, error) {
	var warnings nullableHashWarner
	defer warnings.flush()
	md5 = strings.TrimSpace(md5)
	if onlineID <= 0 && md5 == "" {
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
		setID, idErr := requiredString(setRow, "ID")
		if idErr != nil {
			return nil, fmt.Errorf("BeatmapSet[%d] ID: %w", i, idErr)
		}
		if _, setHashErr := requiredString(setRow, "Hash"); setHashErr != nil {
			if isNullableHashNull(setHashErr) {
				warnings.skip("WARNING: lazer: skipping BeatmapSet[%d]: %v", i, setHashErr)
				continue
			}
			return nil, fmt.Errorf("BeatmapSet[%d] Hash: %w", i, setHashErr)
		}
		bmRefs, err := beatmapSetRefs(setRow)
		if err != nil {
			return nil, fmt.Errorf("BeatmapSet[%d] Beatmaps: %w", i, err)
		}

		for _, bmRef := range bmRefs {
			r, err := beatmapsT.RowByKey(bmRef)
			if err != nil {
				return nil, fmt.Errorf("BeatmapSet %s -> Beatmap key %d: %w", setID, bmRef, err)
			}
			hidden := optBool(r, "Beatmap", "Hidden")
			if hidden {
				continue
			}
			ruleShort := s.rulesetShortName(r)
			if osuOnly && !strings.EqualFold(ruleShort, "osu") {
				continue
			}

			if onlineID > 0 {
				bmOnlineID, isNull, matchErr := int64Field(r, "OnlineID")
				if matchErr != nil {
					return nil, fmt.Errorf("BeatmapSet %s -> Beatmap key %d OnlineID: %w", setID, bmRef, matchErr)
				}
				if isNull || bmOnlineID != onlineID {
					continue
				}
			} else {
				bmMD5, isNull, matchErr := stringField(r, "MD5Hash")
				if matchErr != nil {
					return nil, fmt.Errorf("BeatmapSet %s -> Beatmap key %d MD5Hash: %w", setID, bmRef, matchErr)
				}
				if isNull || !strings.EqualFold(bmMD5, md5) {
					continue
				}
			}

			bm, bmErr := s.buildBeatmap(setRow, r, metadataT, hidden, ruleShort)
			if bmErr != nil {
				if isNullableHashNull(bmErr) {
					warnings.skip("WARNING: lazer: skipping Beatmap key %d in BeatmapSet[%d]: %v", bmRef, i, bmErr)
					continue
				}
				return nil, fmt.Errorf("BeatmapSet %s -> Beatmap key %d: %w", setID, bmRef, bmErr)
			}
			files, err := s.usageList(setRow, "Files")
			if err != nil {
				return nil, fmt.Errorf("BeatmapSet[%d]: %w", i, err)
			}
			attachBeatmapFiles(&bm, files)
			return &bm, nil
		}
	}
	return nil, nil
}
