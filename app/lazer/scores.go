package lazer

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/wieku/rplpa"
)

const maxReplayFileSize = 64 << 20 // 64 MiB

// ReplayInfo holds the key facts extracted from a local .osr replay.
type ReplayInfo struct {
	OsuVersion   int32
	Frames       int
	Lazer        bool
	PlayMode     int8
	BeatmapMD5   string
	Username     string
	Score        int32
	MaxCombo     uint16
	Mods         uint32
	HasScoreInfo bool
}

// ParseReplayInfo parses a .osr file read-only using the existing rplpa library.
// Files larger than 64 MiB are rejected. Parse failures and panics inside rplpa
// are returned as errors (never panic).
func ParseReplayInfo(path string) (info *ReplayInfo, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("replay %q is not a regular file", filepath.Base(path))
	}
	if st.Size() > maxReplayFileSize {
		return nil, fmt.Errorf("replay %q exceeds %d bytes (%d)", filepath.Base(path), maxReplayFileSize, st.Size())
	}
	data, err := io.ReadAll(io.LimitReader(f, maxReplayFileSize+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxReplayFileSize {
		return nil, fmt.Errorf("replay %q exceeds %d bytes", filepath.Base(path), maxReplayFileSize)
	}
	defer func() {
		if r := recover(); r != nil {
			info = nil
			err = fmt.Errorf("rplpa.ParseReplay %q panic: %v", filepath.Base(path), r)
		}
	}()
	replay, err := rplpa.ParseReplay(data)
	if err != nil {
		return nil, fmt.Errorf("rplpa.ParseReplay %q: %w", filepath.Base(path), err)
	}
	if replay == nil {
		return nil, fmt.Errorf("rplpa.ParseReplay %q returned nil", filepath.Base(path))
	}
	return &ReplayInfo{
		OsuVersion:   replay.OsuVersion,
		Frames:       len(replay.ReplayData),
		Lazer:        replay.OsuVersion >= 30000000,
		PlayMode:     replay.PlayMode,
		BeatmapMD5:   replay.BeatmapMD5,
		Username:     replay.Username,
		Score:        replay.Score,
		MaxCombo:     replay.MaxCombo,
		Mods:         replay.Mods,
		HasScoreInfo: replay.ScoreInfo != nil,
	}, nil
}

// Score is a read-only summary of a lazer ScoreInfo.
type Score struct {
	ID               string
	BeatmapHash      string
	Hash             string
	Username         string
	RulesetShort     string
	ModsJSON         string
	TotalScore       int64
	MaxCombo         int64
	Accuracy         float64
	PP               float64
	OnlineID         int64
	LegacyOnlineID   int64
	DeletePending    bool
	HasOnlineReplay  bool
	Replay           FileRef
	ReplayInfo       *ReplayInfo
	ReplayParseError string
}

// Scores returns all Score rows, optionally including soft-deleted ones, with
// attached .osr files parsed via rplpa.
func (s *Store) Scores(includeDeleted bool) ([]Score, error) {
	return s.ScoresWithOptions(includeDeleted, true)
}

// ScoresWithOptions returns all Score rows, optionally including soft-deleted
// ones and optionally reading/parsing attached .osr files via rplpa. Null Hash
// or BeatmapHash values are read as empty strings so callers' BeatmapInfo and
// local .osr MD5 fallbacks can still match the score.
func (s *Store) ScoresWithOptions(includeDeleted, parseReplays bool) ([]Score, error) {
	return s.scoresWithOptions(false, includeDeleted, parseReplays)
}

// OsuScoresWithOptions returns only osu!standard Score rows, filtering before
// resolving/statting attached replay files.
func (s *Store) OsuScoresWithOptions(includeDeleted, parseReplays bool) ([]Score, error) {
	return s.scoresWithOptions(true, includeDeleted, parseReplays)
}

func (s *Store) scoresWithOptions(osuOnly, includeDeleted, parseReplays bool) ([]Score, error) {
	t, err := s.table("class_Score")
	if err != nil {
		return nil, err
	}
	result := make([]Score, 0, t.RowCount())
	for i := 0; i < t.RowCount(); i++ {
		r, err := t.Row(i)
		if err != nil {
			return nil, fmt.Errorf("Score[%d]: %w", i, err)
		}
		deleted, err := r.Bool("DeletePending")
		if err != nil {
			return nil, fmt.Errorf("Score[%d] DeletePending: %w", i, err)
		}
		if deleted && !includeDeleted {
			continue
		}
		ruleShort := s.rulesetShortName(r)
		if osuOnly && !strings.EqualFold(ruleShort, "osu") {
			continue
		}
		sc := Score{
			DeletePending: deleted,
			RulesetShort:  ruleShort,
		}
		scoreID, idErr := requiredString(r, "ID")
		if idErr != nil {
			return nil, fmt.Errorf("Score[%d] ID: %w", i, idErr)
		}
		sc.ID = scoreID
		// A legal null in BeatmapHash or Score.Hash reads as an empty string so
		// BeatmapHash can use the BeatmapInfo fallback below (and the caller's
		// .osr MD5 fallback); Score.Hash is not used for replay matching. Only
		// real decode/type errors (or a missing column) abort enumeration.
		bmHash, _, bhErr := stringField(r, "BeatmapHash")
		if bhErr != nil {
			return nil, fmt.Errorf("Score[%d] BeatmapHash: %w", i, bhErr)
		}
		sc.BeatmapHash = bmHash
		if sc.BeatmapHash == "" {
			if bmRef, ok := optionalLink(r, "Score", "BeatmapInfo"); ok {
				if br, rowErr := s.row("class_Beatmap", bmRef); rowErr == nil {
					if h := optString(br, "Score->Beatmap", "Hash"); h != "" {
						sc.BeatmapHash = h
					} else {
						sc.BeatmapHash = optString(br, "Score->Beatmap", "MD5Hash")
					}
				}
			}
		}
		hash, _, hErr := stringField(r, "Hash")
		if hErr != nil {
			return nil, fmt.Errorf("Score[%d] Hash: %w", i, hErr)
		}
		sc.Hash = hash
		sc.ModsJSON = optString(r, "Score", "Mods")
		sc.TotalScore = optInt64(r, "Score", "TotalScore")
		sc.MaxCombo = optInt64(r, "Score", "MaxCombo")
		sc.Accuracy = optFloat64(r, "Score", "Accuracy")
		sc.PP = optFloat64(r, "Score", "PP")
		onlineID, _, oidErr := int64Field(r, "OnlineID")
		if oidErr != nil {
			return nil, fmt.Errorf("Score[%d] OnlineID: %w", i, oidErr)
		}
		sc.OnlineID = onlineID
		sc.LegacyOnlineID = optInt64(r, "Score", "LegacyOnlineID")

		if userRef, ok := optionalLink(r, "Score", "User"); ok {
			if ur, rowErr := s.row("class_RealmUser", userRef); rowErr == nil {
				sc.Username = optString(ur, "RealmUser", "Username")
			}
		}

		files, err := s.usageList(r, "Files")
		if err != nil {
			return nil, fmt.Errorf("Score[%d] Files: %w", i, err)
		}
		for _, f := range files {
			if strings.EqualFold(filepath.Ext(f.Filename), ".osr") {
				sc.Replay = f
				break
			}
		}
		// HasOnlineReplay is [Ignored] in this osu! schema; treat scores with
		// OnlineID > 0 or LegacyOnlineID > 0 and no local .osr replay as online-only.
		sc.HasOnlineReplay = (sc.OnlineID > 0 || sc.LegacyOnlineID > 0) && !sc.Replay.Exists
		if parseReplays && sc.Replay.Exists {
			info, err := ParseReplayInfo(sc.Replay.Path)
			if err != nil {
				sc.ReplayParseError = err.Error()
			} else {
				sc.ReplayInfo = info
			}
		}
		result = append(result, sc)
	}
	return result, nil
}
