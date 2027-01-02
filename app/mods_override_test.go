package app

import (
	"testing"

	"github.com/wieku/rplpa"

	"github.com/wieku/danser-go/app/beatmap/difficulty"
)

func TestMods2OverrideSemantics(t *testing.T) {
	replayLegacy := difficulty.Modifier(difficulty.Hidden)

	t.Run("explicit [] -mods2 clears replay mods", func(t *testing.T) {
		modsNew, mods2Provided, err := parseMods2Override("[]")
		if err != nil {
			t.Fatal(err)
		}
		if !mods2Provided {
			t.Fatal(`parseMods2Override("[]") did not report the flag as provided`)
		}

		bDiff := difficulty.NewDifficulty(5, 5, 5, 5)
		bDiff.SetMods(replayLegacy)

		// Exercise the same helper the run loop uses to resolve mods.
		applyMods2Override(bDiff, mods2Provided, modsNew, replayLegacy)

		if bDiff.Mods != difficulty.None {
			t.Fatalf(`-mods2 "[]" did not clear replay mods: got %v, want None`, bDiff.Mods)
		}
	})

	t.Run("null -mods2 is not provided", func(t *testing.T) {
		mods, provided, err := parseMods2Override("null")
		if err != nil || provided || mods != nil {
			t.Fatalf("parseMods2Override(\"null\") = (%v, %v, %v), want (nil, false, nil)", mods, provided, err)
		}
	})

	t.Run("null -mods2 preserves legacy replay mods and Lazer", func(t *testing.T) {
		fallback := replayLegacy | difficulty.Lazer

		bDiff := difficulty.NewDifficulty(5, 5, 5, 5)
		bDiff.SetMods(fallback)
		applyMods2Override(bDiff, false, nil, fallback)

		if bDiff.Mods != fallback {
			t.Fatalf("null -mods2 changed replay mods: got %v, want %v", bDiff.Mods, fallback)
		}
	})

	t.Run("null -mods2 keeps replay ScoreInfo mods instead of overriding", func(t *testing.T) {
		modsNew := []rplpa.ModInfo{{Acronym: "HD"}, {Acronym: "LZ"}}

		bDiff := difficulty.NewDifficulty(5, 5, 5, 5)
		bDiff.SetMods(difficulty.None)
		applyMods2Override(bDiff, false, modsNew, replayLegacy)

		if !bDiff.Mods.Active(difficulty.Hidden) || !bDiff.Mods.Active(difficulty.Lazer) {
			t.Fatalf("null -mods2 lost replay ScoreInfo mods/Lazer: got %v, want Hidden|Lazer", bDiff.Mods)
		}
	})

	t.Run("missing -mods2 is not provided", func(t *testing.T) {
		mods, provided, err := parseMods2Override("")
		if err != nil || provided || mods != nil {
			t.Fatalf("parseMods2Override(\"\") = (%v, %v, %v), want (nil, false, nil)", mods, provided, err)
		}
	})

	t.Run("invalid -mods2 returns an error", func(t *testing.T) {
		if _, provided, err := parseMods2Override("{"); err == nil || provided {
			t.Fatalf("parseMods2Override(\"{\") = (provided %v, err %v), want (false, error)", provided, err)
		}
	})

	t.Run("-mods conflicts with -mods2", func(t *testing.T) {
		if !modsOverridesConflict("HD", "null") {
			t.Fatal("modsOverridesConflict(HD, null) = false, want true")
		}
		if !modsOverridesConflict("HD", "[]") {
			t.Fatal("modsOverridesConflict(HD, []) = false, want true")
		}
		if modsOverridesConflict("HD", "") || modsOverridesConflict("", "null") {
			t.Fatal("modsOverridesConflict reported a conflict when only one flag is set")
		}
	})

	t.Run("all-nil ScoreInfo.Mods without -mods2 falls back to legacy", func(t *testing.T) {
		modsNew := difficulty.NonNilModInfos([]*rplpa.ModInfo{nil, nil})

		bDiff := difficulty.NewDifficulty(5, 5, 5, 5)
		bDiff.SetMods(replayLegacy)
		applyMods2Override(bDiff, false, modsNew, replayLegacy)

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
