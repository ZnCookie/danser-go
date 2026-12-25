package lazer

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/wieku/rplpa"
)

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
	Error        string
}

// ParseReplayInfo parses a .osr file read-only using the existing rplpa library.
// Parse failures are returned as errors (never panic).
func ParseReplayInfo(path string) (*ReplayInfo, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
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
// ones and optionally reading/parsing attached .osr files via rplpa.
func (s *Store) ScoresWithOptions(includeDeleted, parseReplays bool) ([]Score, error) {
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
		deleted, _ := r.Bool("DeletePending")
		if deleted && !includeDeleted {
			continue
		}
		sc := Score{DeletePending: deleted}
		sc.ID, _ = r.String("ID")
		sc.BeatmapHash, _ = r.String("BeatmapHash")
		sc.Hash, _ = r.String("Hash")
		sc.ModsJSON, _ = r.String("Mods")
		sc.TotalScore, _ = r.Int64("TotalScore")
		sc.MaxCombo, _ = r.Int64("MaxCombo")
		sc.Accuracy, _ = r.Float("Accuracy")
		sc.PP, _ = r.Float("PP")
		sc.OnlineID, _ = r.Int64("OnlineID")
		// HasOnlineReplay is [Ignored] in this osu! schema; OnlineID > 0 is the
		// available proxy for an online-only score.
		sc.HasOnlineReplay = sc.OnlineID > 0

		if userRef, err := r.Link("User"); err == nil {
			if ur, err := s.row("class_RealmUser", userRef); err == nil {
				sc.Username, _ = ur.String("Username")
			}
		}
		if ruleRef, err := r.Link("Ruleset"); err == nil {
			if rr, err := s.row("class_Ruleset", ruleRef); err == nil {
				sc.RulesetShort, _ = rr.String("ShortName")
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
