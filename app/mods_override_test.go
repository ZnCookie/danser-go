package app

import (
	"encoding/json"
	"testing"

	"github.com/wieku/rplpa"

	"github.com/wieku/danser-go/app/beatmap/difficulty"
)

func TestMods2ExplicitEmptyOverrideClearsMods(t *testing.T) {
	replayLegacy := difficulty.Modifier(difficulty.Hidden)

	t.Run("explicit empty -mods2 clears replay mods", func(t *testing.T) {
		modsParsed := replayLegacy
		modsNew := difficulty.NonNilModInfos([]*rplpa.ModInfo{nil, nil})

		var mods2I []rplpa.ModInfo
		if err := json.Unmarshal([]byte(`[]`), &mods2I); err != nil {
			t.Fatal(err)
		}
		mods2Provided := true // simulates `-mods2 "[]"` (*mods2 != "")
		modsNew = mods2I
		if shouldApplyMods2(mods2Provided, modsNew) {
			tempDiff := difficulty.NewDifficulty(1, 1, 1, 1)
			tempDiff.SetMods2(modsNew)
			modsParsed = tempDiff.Mods
		}

		bDiff := difficulty.NewDifficulty(5, 5, 5, 5)
		bDiff.SetMods(replayLegacy)
		if shouldApplyMods2(mods2Provided, modsNew) {
			bDiff.SetMods2(modsNew)
		} else {
			bDiff.SetMods(modsParsed)
		}
		if bDiff.Mods != difficulty.None {
			t.Fatalf("-mods2 \"[]\" did not clear replay mods: got %v, want None", bDiff.Mods)
		}
	})

	t.Run("all-nil ScoreInfo.Mods without -mods2 falls back to legacy", func(t *testing.T) {
		modsParsed := replayLegacy
		modsNew := difficulty.NonNilModInfos([]*rplpa.ModInfo{nil, nil})
		mods2Provided := false

		bDiff := difficulty.NewDifficulty(5, 5, 5, 5)
		bDiff.SetMods(replayLegacy)
		if shouldApplyMods2(mods2Provided, modsNew) {
			bDiff.SetMods2(modsNew)
		} else {
			bDiff.SetMods(modsParsed)
		}
		if bDiff.Mods != replayLegacy {
			t.Fatalf("all-nil replay mods without -mods2 lost legacy mods: got %v, want %v", bDiff.Mods, replayLegacy)
		}
	})

	t.Run("non-empty ScoreInfo mods without -mods2 still apply", func(t *testing.T) {
		modsNew := []rplpa.ModInfo{{Acronym: "HD"}}
		if !shouldApplyMods2(false, modsNew) {
			t.Fatal("non-empty ScoreInfo mods must apply")
		}
	})
}
