package launcher

import (
	"testing"

	"github.com/wieku/rplpa"

	"github.com/wieku/danser-go/app/beatmap/difficulty"
)

func TestBuilderSetReplayAllNilModInfoFallsBackToLegacyMods(t *testing.T) {
	b := newBuilder()
	legacy := difficulty.Modifier(difficulty.Hidden | difficulty.DoubleTime)
	replay := &rplpa.Replay{
		OsuVersion: 30000000,
		Mods:       uint32(legacy),
		ScoreInfo:  &rplpa.ScoreInfo{Mods: []*rplpa.ModInfo{nil, nil}},
	}

	b.setReplay(replay)
	if !b.diff.Mods.Active(difficulty.Hidden) || !b.diff.Mods.Active(difficulty.DoubleTime) {
		t.Fatalf("all-nil ScoreInfo.Mods lost legacy bitmask mods: got %v", b.diff.Mods)
	}

	replay.ScoreInfo.Mods = []*rplpa.ModInfo{nil, {Acronym: "HD"}}
	b.setReplay(replay)
	if b.sourceDiff.Mods&difficulty.Hidden == 0 || b.diff.Mods&difficulty.Hidden == 0 {
		t.Fatalf("mixed nil+HD mods not applied via SetMods2: source=%v diff=%v", b.sourceDiff.Mods, b.diff.Mods)
	}
}
