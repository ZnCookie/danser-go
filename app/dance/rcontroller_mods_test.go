package dance

import (
	"testing"

	"github.com/wieku/rplpa"

	"github.com/wieku/danser-go/app/beatmap/difficulty"
)

func TestCandidateReplayModsAllNilModInfoUsesLegacyBitmask(t *testing.T) {
	legacy := difficulty.Modifier(difficulty.Hidden | difficulty.DoubleTime)
	r := &rplpa.Replay{
		OsuVersion: 30000000,
		Mods:       uint32(legacy),
		ScoreInfo:  &rplpa.ScoreInfo{Mods: []*rplpa.ModInfo{nil, nil}},
	}
	got := candidateReplayMods(r)
	want := legacy | difficulty.Lazer
	if got != want {
		t.Fatalf("candidateReplayMods all-nil = %v, want %v (legacy | Lazer)", got, want)
	}

	// Mixed nil + HD uses non-empty ScoreInfo.Mods via SetMods2.
	r.ScoreInfo.Mods = []*rplpa.ModInfo{nil, {Acronym: "HD"}}
	ref := difficulty.NewDifficulty(1, 1, 1, 1)
	ref.SetMods2([]rplpa.ModInfo{{Acronym: "HD"}})
	got = candidateReplayMods(r)
	want = ref.Mods | difficulty.Lazer
	if got != want {
		t.Fatalf("candidateReplayMods mixed = %v, want %v", got, want)
	}

	// Non-Lazer replay uses legacy bitmask unchanged even if ModInfo present.
	r.OsuVersion = 20200101
	r.Mods = uint32(difficulty.Easy)
	got = candidateReplayMods(r)
	if got != difficulty.Easy {
		t.Fatalf("non-Lazer candidate mods = %v, want Easy", got)
	}
}
