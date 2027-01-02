package launcher

import (
	"cmp"
	stdctx "context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/wieku/danser-go/app/beatmap"
	"github.com/wieku/danser-go/app/i18n"
	"github.com/wieku/danser-go/app/lazer"
	"github.com/wieku/danser-go/app/utils"
)

// ReplaySortBy selects the ordering used by the Lazer replay select popup.
type ReplaySortBy int

const (
	ReplaySortTitle = ReplaySortBy(iota)
	ReplaySortArtist
	ReplaySortScore
	ReplaySortAccuracy
	ReplaySortCombo
	ReplaySortPlayer
)

var replaySortMethods = []ReplaySortBy{
	ReplaySortTitle,
	ReplaySortArtist,
	ReplaySortScore,
	ReplaySortAccuracy,
	ReplaySortCombo,
	ReplaySortPlayer,
}

func (s ReplaySortBy) String() string {
	switch s {
	case ReplaySortTitle:
		return i18n.T("Title")
	case ReplaySortArtist:
		return i18n.T("Artist")
	case ReplaySortScore:
		return i18n.T("Score")
	case ReplaySortAccuracy:
		return i18n.T("Accuracy")
	case ReplaySortCombo:
		return i18n.T("Combo")
	case ReplaySortPlayer:
		return i18n.T("Player")
	}

	return ""
}

// lazerReplayEntry pairs a local Lazer score with its matched beatmap metadata.
type lazerReplayEntry struct {
	Score   lazer.Score
	Beatmap *lazer.Beatmap
	MD5     string

	precomputed bool
	playerText  string
	titleText   string
	scoreText   string
	accText     string
	comboText   string
	modsText    string
}

func (e *lazerReplayEntry) precomputeDisplay() {
	e.precomputed = true
	e.playerText = e.player()
	if e.Beatmap != nil {
		e.titleText = fmt.Sprintf("%s - %s [%s]", e.Beatmap.Artist, e.Beatmap.Title, e.Beatmap.DifficultyName)
	}
	e.scoreText = utils.Humanize(e.scoreValue())
	e.accText = formatLazerAccuracy(e.Score.Accuracy)
	e.comboText = utils.Humanize(e.comboValue())
	e.modsText = formatLazerMods(e.Score.ModsJSON)
}

func (e lazerReplayEntry) displayPlayer() string {
	if e.precomputed {
		return e.playerText
	}
	return e.player()
}

func (e lazerReplayEntry) displayScore() string {
	if e.precomputed {
		return e.scoreText
	}
	return utils.Humanize(e.scoreValue())
}

func (e lazerReplayEntry) displayAccuracy() string {
	if e.precomputed {
		return e.accText
	}
	return formatLazerAccuracy(e.Score.Accuracy)
}

func (e lazerReplayEntry) displayCombo() string {
	if e.precomputed {
		return e.comboText
	}
	return utils.Humanize(e.comboValue())
}

func (e lazerReplayEntry) displayMods() string {
	if e.precomputed {
		return e.modsText
	}
	return formatLazerMods(e.Score.ModsJSON)
}

func (e lazerReplayEntry) player() string {
	if e.Score.Username != "" {
		return e.Score.Username
	}
	if e.Score.ReplayInfo != nil && e.Score.ReplayInfo.Username != "" {
		return e.Score.ReplayInfo.Username
	}
	return ""
}

func (e lazerReplayEntry) mapTitle() string {
	if e.Beatmap == nil {
		return i18n.T("Unknown beatmap")
	}
	if e.precomputed {
		return e.titleText
	}
	return fmt.Sprintf("%s - %s [%s]", e.Beatmap.Artist, e.Beatmap.Title, e.Beatmap.DifficultyName)
}

func (e lazerReplayEntry) scoreValue() int64 {
	if e.Score.TotalScore != 0 {
		return e.Score.TotalScore
	}
	if e.Score.ReplayInfo != nil {
		return int64(e.Score.ReplayInfo.Score)
	}
	return 0
}

func (e lazerReplayEntry) comboValue() int64 {
	if e.Score.MaxCombo != 0 {
		return e.Score.MaxCombo
	}
	if e.Score.ReplayInfo != nil {
		return int64(e.Score.ReplayInfo.MaxCombo)
	}
	return 0
}

// matchesSearch reports whether the entry's beatmap metadata matches queryLower
// (expected to be already lowercased and trimmed).
func (e lazerReplayEntry) matchesSearch(queryLower string) bool {
	if queryLower == "" {
		return true
	}

	if e.Beatmap == nil {
		return strings.Contains(strings.ToLower(e.mapTitle()), queryLower) ||
			strings.Contains(strings.ToLower(e.MD5), queryLower)
	}

	bm := e.Beatmap
	formatted := fmt.Sprintf("%s - %s [%s]", bm.Artist, bm.Title, bm.DifficultyName)
	formattedUnicode := fmt.Sprintf("%s - %s [%s]", bm.ArtistUnicode, bm.TitleUnicode, bm.DifficultyName)
	for _, field := range []string{
		bm.Title,
		bm.TitleUnicode,
		bm.Artist,
		bm.ArtistUnicode,
		bm.DifficultyName,
		bm.Author,
		formatted,
		formattedUnicode,
	} {
		if field != "" && strings.Contains(strings.ToLower(field), queryLower) {
			return true
		}
	}

	return false
}

func normalizedLazerAccuracy(acc float64) float64 {
	if acc > 0 && acc <= 1 {
		return acc * 100
	}
	return acc
}

// formatLazerAccuracy normalizes Lazer's 0..1 accuracy and displays it as a percentage.
func formatLazerAccuracy(acc float64) string {
	return fmt.Sprintf("%.2f%%", normalizedLazerAccuracy(acc))
}

func compareBeatmapGroup(a, b lazerReplayEntry, primaryArtist bool) int {
	aKnown := a.Beatmap != nil
	bKnown := b.Beatmap != nil
	if aKnown != bKnown {
		if aKnown {
			return -1
		}
		return 1
	}

	if aKnown {
		if primaryArtist {
			if c := compareStrings(a.Beatmap.Artist, b.Beatmap.Artist); c != 0 {
				return c
			}
			if c := compareStrings(a.Beatmap.Title, b.Beatmap.Title); c != 0 {
				return c
			}
		} else {
			if c := compareStrings(a.Beatmap.Title, b.Beatmap.Title); c != 0 {
				return c
			}
			if c := compareStrings(a.Beatmap.Artist, b.Beatmap.Artist); c != 0 {
				return c
			}
		}
		if c := compareStrings(a.Beatmap.DifficultyName, b.Beatmap.DifficultyName); c != 0 {
			return c
		}
		return strings.Compare(strings.ToLower(a.MD5), strings.ToLower(b.MD5))
	}

	return compareStrings(a.MD5, b.MD5)
}

// filterAndSortLazerReplayEntries filters entries by beatmap search text and
// returns a newly allocated sorted slice without mutating entries.
func filterAndSortLazerReplayEntries(entries []lazerReplayEntry, query string, sortBy ReplaySortBy, ascending bool) []lazerReplayEntry {
	queryLower := strings.ToLower(strings.TrimSpace(query))
	out := make([]lazerReplayEntry, 0, len(entries))
	for _, e := range entries {
		if e.matchesSearch(queryLower) {
			out = append(out, e)
		}
	}

	slices.SortStableFunc(out, func(a, b lazerReplayEntry) int {
		switch sortBy {
		case ReplaySortArtist:
			c := compareBeatmapGroup(a, b, true)
			if !ascending {
				c = -c
			}
			if c != 0 {
				return c
			}
			if c := cmp.Compare(b.scoreValue(), a.scoreValue()); c != 0 {
				return c
			}
			return strings.Compare(a.Score.ID, b.Score.ID)

		case ReplaySortScore:
			c := cmp.Compare(a.scoreValue(), b.scoreValue())
			if !ascending {
				c = -c
			}
			if c != 0 {
				return c
			}
			if c := compareBeatmapGroup(a, b, false); c != 0 {
				return c
			}
			return strings.Compare(a.Score.ID, b.Score.ID)

		case ReplaySortAccuracy:
			c := cmp.Compare(normalizedLazerAccuracy(a.Score.Accuracy), normalizedLazerAccuracy(b.Score.Accuracy))
			if !ascending {
				c = -c
			}
			if c != 0 {
				return c
			}
			if c := cmp.Compare(b.scoreValue(), a.scoreValue()); c != 0 {
				return c
			}
			if c := compareBeatmapGroup(a, b, false); c != 0 {
				return c
			}
			return strings.Compare(a.Score.ID, b.Score.ID)

		case ReplaySortCombo:
			c := cmp.Compare(a.comboValue(), b.comboValue())
			if !ascending {
				c = -c
			}
			if c != 0 {
				return c
			}
			if c := cmp.Compare(b.scoreValue(), a.scoreValue()); c != 0 {
				return c
			}
			if c := compareBeatmapGroup(a, b, false); c != 0 {
				return c
			}
			return strings.Compare(a.Score.ID, b.Score.ID)

		case ReplaySortPlayer:
			c := compareStrings(a.player(), b.player())
			if !ascending {
				c = -c
			}
			if c != 0 {
				return c
			}
			if c := compareBeatmapGroup(a, b, false); c != 0 {
				return c
			}
			if c := cmp.Compare(b.scoreValue(), a.scoreValue()); c != 0 {
				return c
			}
			return strings.Compare(a.Score.ID, b.Score.ID)

		default: // ReplaySortTitle
			c := compareBeatmapGroup(a, b, false)
			if !ascending {
				c = -c
			}
			if c != 0 {
				return c
			}
			if c := cmp.Compare(b.scoreValue(), a.scoreValue()); c != 0 {
				return c
			}
			return strings.Compare(a.Score.ID, b.Score.ID)
		}
	})

	return out
}

// formatLazerMods extracts mod acronyms from Lazer's JSON mod array. Raw strings
// are passed through so unusual/upcoming formats remain readable.
func formatLazerMods(modsJSON string) string {
	trimmed := strings.TrimSpace(modsJSON)
	if trimmed == "" || trimmed == "null" {
		return ""
	}

	var mods []struct {
		Acronym string `json:"acronym"`
	}
	if err := json.Unmarshal([]byte(trimmed), &mods); err == nil {
		acronyms := make([]string, 0, len(mods))
		for _, m := range mods {
			if m.Acronym != "" {
				acronyms = append(acronyms, m.Acronym)
			}
		}
		return strings.Join(acronyms, ", ")
	}

	return trimmed
}

// buildLazerReplayEntries filters Lazer scores down to osu!standard scores with
// an existing local .osr file, matches them to beatmap metadata, and sorts by
// score descending (with ID as a stable tie-breaker).
func buildLazerReplayEntries(scores []lazer.Score, beatmaps []lazer.Beatmap) []lazerReplayEntry {
	byHash := make(map[string]*lazer.Beatmap, len(beatmaps))
	byMD5 := make(map[string]*lazer.Beatmap, len(beatmaps))
	for i := range beatmaps {
		if beatmaps[i].Hash != "" {
			byHash[strings.ToLower(beatmaps[i].Hash)] = &beatmaps[i]
		}
		if beatmaps[i].MD5Hash != "" {
			byMD5[strings.ToLower(beatmaps[i].MD5Hash)] = &beatmaps[i]
		}
	}

	entries := make([]lazerReplayEntry, 0, len(scores))
	for _, sc := range scores {
		if !strings.EqualFold(sc.RulesetShort, "osu") {
			continue
		}
		if !sc.Replay.Exists || sc.Replay.Filename == "" || !strings.EqualFold(filepath.Ext(sc.Replay.Filename), ".osr") {
			continue
		}

		var bm *lazer.Beatmap
		if sc.BeatmapHash != "" {
			key := strings.ToLower(sc.BeatmapHash)
			bm = byHash[key]
			if bm == nil {
				bm = byMD5[key]
			}
		}
		if bm == nil && sc.ReplayInfo != nil && sc.ReplayInfo.BeatmapMD5 != "" {
			bm = byMD5[strings.ToLower(sc.ReplayInfo.BeatmapMD5)]
		}

		md5 := ""
		if bm != nil {
			md5 = bm.MD5Hash
		} else if sc.ReplayInfo != nil && sc.ReplayInfo.BeatmapMD5 != "" {
			md5 = sc.ReplayInfo.BeatmapMD5
		}

		entry := lazerReplayEntry{
			Score:   sc,
			Beatmap: bm,
			MD5:     md5,
		}
		entry.precomputeDisplay()
		entries = append(entries, entry)
	}

	slices.SortFunc(entries, func(a, b lazerReplayEntry) int {
		if c := cmp.Compare(b.scoreValue(), a.scoreValue()); c != 0 {
			return c
		}
		return strings.Compare(a.Score.ID, b.Score.ID)
	})

	return entries
}

func (e lazerReplayEntry) Available() bool {
	return e.Beatmap != nil
}

const maxFallbackOSRParses = 256

// loadLazerReplayEntries reads the local score list and loadable beatmap
// metadata from the configured client.realm. Entries are matched against the
// exact beatmap set the launcher can load, so unavailable maps yield entries
// with Beatmap == nil (Available() == false). Does not modify lazer.
func loadLazerReplayEntries(realmPath, cacheRoot string) ([]lazerReplayEntry, error) {
	return loadLazerReplayEntriesContext(stdctx.Background(), realmPath, cacheRoot)
}

func loadLazerReplayEntriesContext(ctx stdctx.Context, realmPath, cacheRoot string) ([]lazerReplayEntry, error) {
	if strings.TrimSpace(realmPath) == "" {
		return nil, errLazerRealmNotConfigured
	}
	if ctx == nil {
		ctx = stdctx.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	store, err := lazer.Open(realmPath, "")
	if err != nil {
		return nil, err
	}

	scores, err := store.OsuScoresWithOptions(false, false)
	if err != nil {
		return nil, err
	}

	_, loadable, err := buildLazerBeatmapsFromStore(store, realmPath, cacheRoot)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if _, err := backfillLazerReplayMD5s(ctx, scores, loadable); err != nil {
		return nil, err
	}

	return buildLazerReplayEntries(scores, loadable), nil
}

// backfillLazerReplayMD5s fills missing ReplayInfo from local .osr files for
// scores whose BeatmapHash does not already match a loadable map. At most
// maxFallbackOSRParses files are attempted per call. It returns the number of
// local .osr files attempted, including files that failed to parse.
func backfillLazerReplayMD5s(ctx stdctx.Context, scores []lazer.Score, loadable []lazer.Beatmap) (int, error) {
	if ctx == nil {
		ctx = stdctx.Background()
	}

	byHash := make(map[string]struct{}, len(loadable))
	byMD5 := make(map[string]struct{}, len(loadable))
	for i := range loadable {
		if loadable[i].Hash != "" {
			byHash[strings.ToLower(loadable[i].Hash)] = struct{}{}
		}
		if loadable[i].MD5Hash != "" {
			byMD5[strings.ToLower(loadable[i].MD5Hash)] = struct{}{}
		}
	}

	attempted := 0
	failed := 0
	const maxFailureSamples = 3
	var failureSamples []string
	defer func() {
		if failed > 0 {
			log.Printf("Failed to parse %d of %d attempted local .osr files, keeping realm score metadata for those entries (showing %d of %d failures): %s",
				failed, attempted, len(failureSamples), failed, strings.Join(failureSamples, "; "))
		}
	}()

	for i := range scores {
		sc := &scores[i]
		if !strings.EqualFold(sc.RulesetShort, "osu") || !sc.Replay.Exists || sc.Replay.Filename == "" || !strings.EqualFold(filepath.Ext(sc.Replay.Filename), ".osr") {
			continue
		}
		if sc.ReplayInfo != nil {
			continue
		}
		if sc.BeatmapHash != "" {
			key := strings.ToLower(sc.BeatmapHash)
			_, hitHash := byHash[key]
			_, hitMD5 := byMD5[key]
			if hitHash || hitMD5 {
				continue
			}
		}
		if sc.Replay.Path == "" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return attempted, err
		}
		if attempted >= maxFallbackOSRParses {
			break
		}
		attempted++
		info, parseErr := lazer.ParseReplayInfo(sc.Replay.Path)
		if parseErr != nil {
			failed++
			if len(failureSamples) < maxFailureSamples {
				failureSamples = append(failureSamples, shortReplayParseError(parseErr, sc.Replay.Filename, sc.Replay.Path))
			}
			continue
		}
		if info != nil {
			sc.ReplayInfo = info
		}
	}

	return attempted, nil
}

// shortReplayParseError trims a parse error down to something that can be
// logged without leaking the user's data directory. os.Open errors embed the
// full path, and Lazer's file paths end in the content hash, so the realm
// filename is shown instead of the hash where available (falling back to the
// path's base name). Control characters are replaced with spaces so one failure
// cannot split the summary log line or inject terminal escapes.
func shortReplayParseError(err error, realmFileName, path string) string {
	msg := err.Error()

	name := strings.TrimSpace(realmFileName)
	if name != "" {
		name = filepath.Base(name)
	}
	if name == "." || name == string(filepath.Separator) {
		name = ""
	}

	var pathErr *fs.PathError
	if errors.As(err, &pathErr) && pathErr.Path != "" {
		base := filepath.Base(pathErr.Path)
		if name == "" {
			name = base
		}

		msg = fmt.Sprintf("%s %s: %s", pathErr.Op, name, pathErr.Err)
	} else if name != "" && path != "" {
		if base := filepath.Base(path); base != "" && base != name {
			msg = strings.ReplaceAll(msg, base, name)
		}
	}

	msg = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, msg)

	return msg
}

// replayLookupMD5 resolves the beatmap MD5 to match for a replay, preferring
// the authoritative MD5 embedded in the .osr (matching CLI -replay behavior)
// and falling back to entry.MD5. Returns "" when neither is set.
func replayLookupMD5(entry lazerReplayEntry, replay *knockoutReplay) string {
	if replay != nil && replay.parsedReplay != nil {
		if md5 := strings.TrimSpace(replay.parsedReplay.BeatmapMD5); md5 != "" {
			return md5
		}
	}
	return strings.TrimSpace(entry.MD5)
}

func (l *launcher) findLazerBeatmapForReplay(entry lazerReplayEntry, replay *knockoutReplay) *beatmap.BeatMap {
	md5 := replayLookupMD5(entry, replay)
	if md5 == "" {
		return nil
	}

	for _, b := range l.lazerBeatmaps {
		if strings.EqualFold(b.MD5, md5) {
			return b
		}
	}
	return nil
}

func (l *launcher) configureSelectedLazerReplay(entry lazerReplayEntry, replay *knockoutReplay, bMap *beatmap.BeatMap) {
	l.activateBeatmapSource(true, false)
	launcherConfig.CurrentMode = Replay
	l.bld.replayPath = entry.Score.Replay.Path
	l.bld.setMap(bMap)
	l.bld.setReplay(replay.parsedReplay)
}

// applySelectedLazerReplayMain finds the matching beatmap in l.lazerBeatmaps,
// switches to the Lazer source, and configures replay mode without performing
// blocking Realm or filesystem I/O on the main thread. If a concurrent reload
// cleared the materialized flag, it schedules background materialization.
func (l *launcher) applySelectedLazerReplayMain(entry lazerReplayEntry, replay *knockoutReplay) error {
	bMap := l.findLazerBeatmapForReplay(entry, replay)
	if bMap == nil {
		return errLazerBeatmapUnavailable
	}

	l.configureSelectedLazerReplay(entry, replay, bMap)
	if !l.isLazerSetMaterialized(bMap) {
		l.ensureLazerBeatmapMaterializedAsync(bMap, func(err error) {
			if err != nil {
				log.Printf("Failed to materialize beatmap for replay: %v", err)
				return
			}
			if l.bld.currentMap == bMap {
				l.prevMap = nil
			}
		})
	}

	return nil
}
