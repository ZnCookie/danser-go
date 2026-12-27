package states

import (
	"testing"

	"github.com/wieku/danser-go/app/beatmap"
	"github.com/wieku/danser-go/app/beatmap/objects"
	"github.com/wieku/danser-go/framework/math/vector"
)

func TestScrubBeatmapRangeKeepsObjectsWhenRangeEmpty(t *testing.T) {
	first := objects.DummyCircle(vector.NewVec2f(0, 0), 1000)
	second := objects.DummyCircle(vector.NewVec2f(0, 0), 2000)
	bm := &beatmap.BeatMap{
		HitObjects: []objects.IHitObject{first, second},
		Pauses:     []*beatmap.Pause{{StartTime: 1100, EndTime: 1900}},
	}

	// The objects sit exactly on the range boundaries, so the range contains
	// none. Scrubbing must not leave the player with an empty object list.
	if removed := scrubBeatmapRange(bm, 1000, 2000); removed {
		t.Fatal("scrubBeatmapRange returned true for a range without objects")
	}

	if len(bm.HitObjects) != 2 {
		t.Fatalf("len(HitObjects) = %d, want 2", len(bm.HitObjects))
	}
	if bm.HitObjects[0] != first || bm.HitObjects[1] != second {
		t.Fatal("scrubBeatmapRange modified hit objects for an empty range")
	}
	if len(bm.Pauses) != 1 {
		t.Fatalf("len(Pauses) = %d, want 1", len(bm.Pauses))
	}
}

func TestScrubBeatmapRangeFiltersObjectsAndPauses(t *testing.T) {
	before := objects.DummyCircle(vector.NewVec2f(0, 0), 500)
	firstInside := objects.DummyCircle(vector.NewVec2f(0, 0), 1200)
	secondInside := objects.DummyCircle(vector.NewVec2f(0, 0), 1500)
	atEnd := objects.DummyCircle(vector.NewVec2f(0, 0), 2000)
	after := objects.DummyCircle(vector.NewVec2f(0, 0), 2500)

	bm := &beatmap.BeatMap{
		HitObjects: []objects.IHitObject{before, firstInside, secondInside, atEnd, after},
		Pauses: []*beatmap.Pause{
			{StartTime: 1100, EndTime: 1400},
			{StartTime: 1500, EndTime: 2100},
		},
	}

	if removed := scrubBeatmapRange(bm, 1000, 2000); !removed {
		t.Fatal("scrubBeatmapRange returned false for a range with objects")
	}

	if len(bm.HitObjects) != 2 {
		t.Fatalf("len(HitObjects) = %d, want 2", len(bm.HitObjects))
	}
	if bm.HitObjects[0] != firstInside || bm.HitObjects[1] != secondInside {
		t.Fatalf("scrubBeatmapRange kept unexpected hit objects: %v", bm.HitObjects)
	}
	if bm.HitObjects[0].GetID() != 0 || bm.HitObjects[1].GetID() != 1 {
		t.Fatalf("hit object IDs = %d, %d, want 0, 1", bm.HitObjects[0].GetID(), bm.HitObjects[1].GetID())
	}
	if len(bm.Pauses) != 1 || bm.Pauses[0].GetStartTime() != 1100 || bm.Pauses[0].GetEndTime() != 1400 {
		t.Fatalf("scrubBeatmapRange kept unexpected pauses: %v", bm.Pauses)
	}
}
