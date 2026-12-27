package difficulty

import (
	"testing"

	"github.com/wieku/rplpa"
)

func TestNonNilModInfos(t *testing.T) {
	if got := NonNilModInfos(nil); got != nil {
		t.Errorf("NonNilModInfos(nil) = %v, want nil", got)
	}
	if got := NonNilModInfos([]*rplpa.ModInfo{nil, nil}); got != nil {
		t.Errorf("NonNilModInfos(all nil) = %v, want nil so legacy Mods fallback runs", got)
	}
	mods := []*rplpa.ModInfo{nil, {Acronym: "HD"}, nil, {Acronym: "DT"}}
	got := NonNilModInfos(mods)
	if len(got) != 2 || got[0].Acronym != "HD" || got[1].Acronym != "DT" {
		t.Errorf("NonNilModInfos mixed = %+v, want HD and DT", got)
	}
}

func TestAllNilReplayModsFallBackToLegacyBitmask(t *testing.T) {
	const legacy = Modifier(Hidden | DoubleTime)

	d := NewDifficulty(5, 5, 5, 5)
	modsNew := NonNilModInfos([]*rplpa.ModInfo{nil, nil})
	if len(modsNew) > 0 {
		d.SetMods2(modsNew)
	} else {
		d.SetMods(legacy)
	}
	if d.Mods != legacy {
		t.Fatalf("all-nil ScoreInfo.Mods produced Mods = %v, want legacy %v", d.Mods, legacy)
	}
}
