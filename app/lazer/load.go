package lazer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/wieku/danser-go/app/beatmap"
)

// LoadBeatmap materializes the owning BeatmapSet into cacheRoot and parses the
// requested osu!standard beatmap's header/timing points via beatmap.ParseBeatMap
// into a *beatmap.BeatMap. It deliberately does NOT call ParseObjects: the
// launcher can use the metadata directly, and the app's common play flow calls
// ParseObjects only after applying mods (stacking depends on the final Diff).
//
// Path layout matches stable beatmaps so song select can group by Dir:
//
//	BaseDir = <cacheRoot>/beatmap-sets
//	Dir     = <set cache key>  (unique per set, shared by all its difficulties)
//	File    = relative .osu path (may contain subdirectories)
//
// GetPath/GetRelatedFile therefore resolve to the materialized set root, while
// a non-empty BaseDir also marks the map as Lazer for the launcher builder.
// It never writes to the lazer installation, the stable SQLite database, or the
// user's Songs directory.
func LoadBeatmap(cacheRoot string, bm Beatmap) (*beatmap.BeatMap, error) {
	return LoadBeatmapContext(context.Background(), cacheRoot, bm)
}

// LoadBeatmapContext is like LoadBeatmap but aborts materialization and parsing
// when ctx is cancelled.
func LoadBeatmapContext(ctx context.Context, cacheRoot string, bm Beatmap) (*beatmap.BeatMap, error) {
	return loadBeatmapWithCache(ctx, cacheRoot, bm, nil)
}

// LoadBeatmaps materializes and parses a batch of osu!standard beatmaps into
// cacheRoot, deduplicating beatmap set materialization and validation per set
// within the batch. If onSkip is non-nil, beatmaps that fail to load are
// reported to it and omitted from the returned slice.
func LoadBeatmaps(cacheRoot string, maps []Beatmap, onSkip func(Beatmap, error)) []*beatmap.BeatMap {
	matCache := make(map[string]MaterializedCache)
	out := make([]*beatmap.BeatMap, 0, len(maps))
	for _, bm := range maps {
		loaded, err := loadBeatmapWithCache(context.Background(), cacheRoot, bm, matCache)
		if err != nil {
			if onSkip != nil {
				onSkip(bm, err)
			}
			continue
		}
		out = append(out, loaded)
	}
	return out
}

func loadBeatmapWithCache(ctx context.Context, cacheRoot string, bm Beatmap, matCache map[string]MaterializedCache) (*beatmap.BeatMap, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if bm.RulesetShort != "" && !strings.EqualFold(bm.RulesetShort, "osu") {
		return nil, fmt.Errorf("beatmap %q uses ruleset %q; only osu!standard is supported", bm.DifficultyName, bm.RulesetShort)
	}
	if strings.TrimSpace(cacheRoot) == "" {
		return nil, errors.New("cache root is empty")
	}

	set := BeatmapSet{
		ID:    bm.SetID,
		Hash:  bm.SetHash,
		Files: bm.SetFiles,
	}
	if len(set.Files) == 0 {
		// Allow callers that constructed a Beatmap manually with only the
		// essential file references.
		for _, ref := range []FileRef{bm.OSU, bm.Audio, bm.Background} {
			if ref.Filename != "" {
				set.Files = append(set.Files, ref)
			}
		}
	}
	if len(set.Files) == 0 {
		return nil, fmt.Errorf("beatmap %q has no set files to materialize", bm.DifficultyName)
	}

	var (
		mat        MaterializedCache
		err        error
		cacheEntry string
	)
	if matCache != nil {
		if key, kerr := cacheKey(set.Hash, set.ID); kerr == nil {
			cacheEntry = key + ":" + listDigest(set.Files)
			if cached, ok := matCache[cacheEntry]; ok {
				mat = cached
			}
		}
	}
	if mat.Root == "" {
		mat, err = MaterializeBeatmapSetContext(ctx, cacheRoot, set)
		if err != nil {
			return nil, fmt.Errorf("materialize beatmap set: %w", err)
		}
		if matCache != nil && cacheEntry != "" {
			matCache[cacheEntry] = mat
		}
	}

	osuRel := bm.OSU.Filename
	if osuRel == "" {
		// Fall back to matching BeatmapInfo.Hash against the set's file hashes.
		for _, f := range set.Files {
			if strings.EqualFold(f.Hash, bm.Hash) && strings.EqualFold(filepath.Ext(f.Filename), ".osu") {
				osuRel = f.Filename
				break
			}
		}
	}
	if osuRel == "" {
		return nil, fmt.Errorf("beatmap %q has no .osu file reference", bm.DifficultyName)
	}
	if _, err := SafeFileName(osuRel); err != nil {
		return nil, fmt.Errorf("unsafe .osu filename: %w", err)
	}
	if !strings.EqualFold(filepath.Ext(osuRel), ".osu") {
		return nil, fmt.Errorf("file %q is not an .osu file", osuRel)
	}
	found := false
	for _, f := range mat.Files {
		if strings.EqualFold(f, osuRel) {
			osuRel = f
			found = true
			break
		}
	}
	if !found {
		return nil, fmt.Errorf(".osu file %q not present in materialized set", osuRel)
	}
	osuPath := filepath.Join(mat.Root, filepath.FromSlash(osuRel))
	if info, err := os.Stat(osuPath); err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("materialized .osu %q unavailable: %v", osuRel, err)
	}

	bMap := newLazerBeatMap(filepath.Dir(mat.Root), filepath.Base(mat.Root), osuRel, bm)

	if err := parseMaterialized(bMap); err != nil {
		return nil, fmt.Errorf("parse %q: %w", osuRel, err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if bMap.Mode != 0 {
		return nil, fmt.Errorf("beatmap %q has mode %d; only osu!standard (mode 0) is supported", osuRel, bMap.Mode)
	}

	applyLazerBeatmapMetadata(bMap, bm, mat.Files)
	remapMaterializedAssetPath(&bMap.Audio, mat.Files)
	remapMaterializedAssetPath(&bMap.Bg, mat.Files)
	return bMap, nil
}

func remapMaterializedAssetPath(field *string, matFiles []string) {
	norm := normalizeRelPath(*field)
	if norm == "" {
		return
	}
	for _, f := range matFiles {
		if strings.EqualFold(normalizeRelPath(f), norm) {
			*field = f
			return
		}
	}
}

// LoadBeatmapSummary parses an osu!standard beatmap's header/timing points
// directly from its read-only osu!lazer files/ path without materializing or
// creating any files or directories under cacheRoot.
func LoadBeatmapSummary(cacheRoot string, bm Beatmap) (*beatmap.BeatMap, error) {
	if bm.RulesetShort != "" && !strings.EqualFold(bm.RulesetShort, "osu") {
		return nil, fmt.Errorf("beatmap %q uses ruleset %q; only osu!standard is supported", bm.DifficultyName, bm.RulesetShort)
	}
	if strings.TrimSpace(cacheRoot) == "" {
		return nil, errors.New("cache root is empty")
	}
	absRoot, err := filepath.Abs(cacheRoot)
	if err != nil {
		return nil, err
	}
	setKey, err := cacheKey(bm.SetHash, bm.SetID)
	if err != nil {
		return nil, fmt.Errorf("beatmap set cache key: %w", err)
	}
	osuRel := bm.OSU.Filename
	if osuRel == "" {
		return nil, fmt.Errorf("beatmap %q has no .osu file reference", bm.DifficultyName)
	}
	if _, err := SafeFileName(osuRel); err != nil {
		return nil, fmt.Errorf("unsafe .osu filename: %w", err)
	}
	if !strings.EqualFold(filepath.Ext(osuRel), ".osu") {
		return nil, fmt.Errorf("file %q is not an .osu file", osuRel)
	}
	if bm.OSU.Path == "" {
		return nil, fmt.Errorf("beatmap %q has empty .osu source path", bm.DifficultyName)
	}
	if info, err := os.Lstat(bm.OSU.Path); err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("source .osu %q unavailable: %v", osuRel, err)
	}

	bMap := newLazerBeatMap(filepath.Join(absRoot, beatmapSetsDirName), setKey, osuRel, bm)
	if err := parseBeatmapFromPath(bMap, bm.OSU.Path); err != nil {
		return nil, fmt.Errorf("parse %q: %w", osuRel, err)
	}
	if bMap.Mode != 0 {
		return nil, fmt.Errorf("beatmap %q has mode %d; only osu!standard (mode 0) is supported", osuRel, bMap.Mode)
	}

	applyLazerBeatmapMetadata(bMap, bm, nil)
	return bMap, nil
}

// LoadBeatmapSummaries parses a batch of osu!standard beatmap summaries directly
// from read-only lazer files without touching cacheRoot on disk. If onSkip is
// non-nil, beatmaps that fail to parse are reported to it and omitted.
func LoadBeatmapSummaries(cacheRoot string, maps []Beatmap, onSkip func(Beatmap, error)) []*beatmap.BeatMap {
	out := make([]*beatmap.BeatMap, 0, len(maps))
	for _, bm := range maps {
		loaded, err := LoadBeatmapSummary(cacheRoot, bm)
		if err != nil {
			if onSkip != nil {
				onSkip(bm, err)
			}
			continue
		}
		out = append(out, loaded)
	}
	return out
}

func newLazerBeatMap(baseDir, dir, osuRel string, bm Beatmap) *beatmap.BeatMap {
	bMap := beatmap.NewBeatMap()
	bMap.BaseDir = baseDir
	bMap.Dir = dir
	bMap.File = filepath.ToSlash(osuRel)
	bMap.MD5 = bm.MD5Hash
	bMap.Stars = bm.StarRating // display metadata from lazer; gameplay star calc unchanged
	if !bm.SetDateAdded.IsZero() {
		ms := bm.SetDateAdded.UnixMilli()
		// songselect's DateAdded sort reads LastModified.
		bMap.LastModified = ms
		bMap.TimeAdded = ms
	}
	return bMap
}

func findMaterializedFile(matFiles []string, name string) (string, bool) {
	norm := normalizeRelPath(name)
	if norm == "" {
		return "", false
	}
	for _, f := range matFiles {
		if strings.EqualFold(normalizeRelPath(f), norm) {
			return f, true
		}
	}
	return "", false
}

func applyLazerBeatmapMetadata(bMap *beatmap.BeatMap, bm Beatmap, matFiles []string) {
	// Prefer lazer's authoritative metadata over .osu header values where present.
	if bm.Title != "" {
		bMap.Name = bm.Title
	}
	if bm.TitleUnicode != "" {
		bMap.NameUnicode = bm.TitleUnicode
	}
	if bm.Artist != "" {
		bMap.Artist = bm.Artist
	}
	if bm.ArtistUnicode != "" {
		bMap.ArtistUnicode = bm.ArtistUnicode
	}
	if bm.Author != "" {
		bMap.Creator = bm.Author
	}
	if bm.DifficultyName != "" {
		bMap.Difficulty = bm.DifficultyName
	}
	if bm.MD5Hash != "" {
		bMap.MD5 = bm.MD5Hash
	}
	if bm.OnlineID > 0 {
		bMap.ID = bm.OnlineID
	}
	if bm.SetOnlineID > 0 {
		bMap.SetID = bm.SetOnlineID
	}
	if bm.Audio.Filename != "" {
		if matFiles == nil {
			bMap.Audio = bm.Audio.Filename
		} else if canon, ok := findMaterializedFile(matFiles, bm.Audio.Filename); ok {
			bMap.Audio = canon
		}
	}
	if bm.Background.Filename != "" {
		if matFiles == nil {
			bMap.Bg = bm.Background.Filename
		} else if canon, ok := findMaterializedFile(matFiles, bm.Background.Filename); ok {
			bMap.Bg = canon
		}
	}
}

// parseMaterialized runs only the metadata/timing-point pass (ParseBeatMap) and
// converts any upstream parser panic into a regular error. Hit objects are
// parsed later by the caller (e.g. app.go after mods are applied).
func parseMaterialized(bMap *beatmap.BeatMap) error {
	return parseBeatmapFromPath(bMap, bMap.GetPath(bMap.File))
}

func parseBeatmapFromPath(bMap *beatmap.BeatMap, path string) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("beatmap parser panic: %v", r)
		}
	}()
	if err := beatmap.ParseBeatMapFromPath(bMap, path); err != nil {
		return fmt.Errorf("ParseBeatMap: %w", err)
	}
	return nil
}
