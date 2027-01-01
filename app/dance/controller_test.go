package dance

import (
	"testing"

	"github.com/wieku/danser-go/app/beatmap/difficulty"
	"github.com/wieku/danser-go/app/beatmap/objects"
	"github.com/wieku/danser-go/app/dance/movers"
	"github.com/wieku/danser-go/app/dance/schedulers"
	"github.com/wieku/danser-go/app/dance/spinners"
	"github.com/wieku/danser-go/app/settings"
)

func TestCursorMoverNameHandlesEmptyNullAndWrap(t *testing.T) {
	orig := settings.CursorDance.Movers
	t.Cleanup(func() { settings.CursorDance.Movers = orig })

	settings.CursorDance.Movers = nil
	if got := cursorMoverName(0); got != "flower" {
		t.Fatalf("cursorMoverName(0) with empty movers = %q, want flower", got)
	}

	nullList := append(orig[:0:0], nil)
	settings.CursorDance.Movers = nullList
	if got := cursorMoverName(0); got != "flower" {
		t.Fatalf("cursorMoverName(0) with a null mover = %q, want flower", got)
	}

	linear := settings.DefaultsFactory.InitMover()
	linear.Mover = "Linear"

	settings.CursorDance.Movers = append(orig[:0:0], linear)
	if got := cursorMoverName(0); got != "linear" {
		t.Fatalf("cursorMoverName(0) = %q, want linear", got)
	}
	if got := cursorMoverName(3); got != "linear" {
		t.Fatalf("cursorMoverName(3) = %q, want wrapped linear", got)
	}
}

func TestNormalizeTagClampsNonPositiveValues(t *testing.T) {
	origTag := settings.TAG
	t.Cleanup(func() { settings.TAG = origTag })

	for _, tc := range []struct {
		in   int
		want int
	}{
		{0, 1},
		{-2, 1},
		{-100, 1},
		{1, 1},
		{4, 4},
	} {
		settings.TAG = tc.in
		if got := normalizeTag(); got != tc.want || settings.TAG != tc.want {
			t.Fatalf("normalizeTag() with TAG=%d = (%d, settings.TAG=%d), want (%d, %d)", tc.in, got, settings.TAG, tc.want, tc.want)
		}
	}
}

func TestCursorQueuesWithNormalizedTagAndSchedulers(t *testing.T) {
	origTag := settings.TAG
	origComboTag := settings.CursorDance.ComboTag
	origMovers := settings.CursorDance.Movers
	t.Cleanup(func() {
		settings.TAG = origTag
		settings.CursorDance.ComboTag = origComboTag
		settings.CursorDance.Movers = origMovers
	})
	settings.CursorDance.Movers = nil

	c1 := objects.NewCircle([]string{"100", "100", "1000", "1", "0"})
	c2 := objects.NewCircle([]string{"200", "200", "2000", "1", "0"})
	if c1 == nil || c2 == nil {
		t.Fatal("failed to build test circles")
	}
	oneObj := []objects.IHitObject{c1}
	twoObjs := []objects.IHitObject{c1, c2}
	diff := difficulty.NewDifficulty(1, 1, 1, 1)

	// Non-positive TAG values normalize to 1 cursor and must distribute and
	// initialize without modulo-by-zero or empty-queue mover panics.
	for _, rawTag := range []int{0, -2} {
		settings.TAG = rawTag
		for _, comboTag := range []bool{false, true} {
			settings.CursorDance.ComboTag = comboTag
			tag := normalizeTag()
			queues := cursorQueues(twoObjs, tag)
			if len(queues) != 1 || len(queues[0]) != 2 {
				t.Fatalf("TAG=%d comboTag=%v: unexpected queues %+v", rawTag, comboTag, queues)
			}
			for _, q := range queues {
				moverCtor, _ := movers.GetMoverCtorByName("linear")
				s := schedulers.NewGenericScheduler(moverCtor, 0, 0)
				// Non-empty queue Init works with nil cursor and initKeys=true;
				// skip Update here because non-empty queues require a cursor.
				s.Init(q, diff, nil, spinners.GetMoverCtorByName("circle"), true)
			}
		}
	}

	// TAG=2 with a single object leaves cursor 1 with an empty queue; run the
	// exact per-cursor scheduler Init/Update sequence InitCursors performs.
	settings.TAG = 2
	settings.CursorDance.ComboTag = false
	tag := normalizeTag()
	queues := cursorQueues(oneObj, tag)
	if len(queues) != 2 || len(queues[0]) != 1 || len(queues[1]) != 0 {
		t.Fatalf("unexpected TAG=2 single-object queues: lengths %d, %d, %d", len(queues), len(queues[0]), len(queues[1]))
	}

	for i, q := range queues {
		moverCtor, _ := movers.GetMoverCtorByName("linear")
		s := schedulers.NewGenericScheduler(moverCtor, i, 0)
		s.Init(q, diff, nil, spinners.GetMoverCtorByName("circle"), true)
		if len(q) == 0 {
			// The empty per-cursor queue has nil input and empty queue, so
			// Update must not touch the nil cursor or call the mover.
			s.Update(0)
			s.Update(1000)
		}
	}
}
