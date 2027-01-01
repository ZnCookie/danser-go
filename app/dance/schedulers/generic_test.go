package schedulers

import (
	"testing"

	"github.com/wieku/danser-go/app/beatmap/difficulty"
	"github.com/wieku/danser-go/app/beatmap/objects"
	"github.com/wieku/danser-go/app/dance/movers"
	"github.com/wieku/danser-go/app/dance/spinners"
	"github.com/wieku/danser-go/app/settings"
)

func TestSliderDanceSettingsForIndexHandlesEmptyMovers(t *testing.T) {
	orig := settings.CursorDance.Movers
	t.Cleanup(func() { settings.CursorDance.Movers = orig })

	settings.CursorDance.Movers = nil
	if slider, random := sliderDanceSettingsForIndex(0); slider || random {
		t.Fatalf("empty movers = (%v, %v), want (false, false)", slider, random)
	}

	sliderMover := settings.DefaultsFactory.InitMover()
	sliderMover.SliderDance = true
	randomMover := settings.DefaultsFactory.InitMover()
	randomMover.RandomSliderDance = true
	settings.CursorDance.Movers = append(orig[:0:0], sliderMover, randomMover)

	if slider, random := sliderDanceSettingsForIndex(0); !slider || random {
		t.Fatalf("mover 0 = (%v, %v), want (true, false)", slider, random)
	}
	if slider, random := sliderDanceSettingsForIndex(3); slider || !random {
		t.Fatalf("mover 1 = (%v, %v), want (false, true)", slider, random)
	}

	settings.CursorDance.Movers = append(orig[:0:0], nil, sliderMover)
	if slider, random := sliderDanceSettingsForIndex(0); slider || random {
		t.Fatalf("null mover = (%v, %v), want (false, false)", slider, random)
	}
	if slider, random := sliderDanceSettingsForIndex(1); !slider || random {
		t.Fatalf("mover after null = (%v, %v), want (true, false)", slider, random)
	}
}

func TestGenericSchedulerInitHandlesEmptyMovers(t *testing.T) {
	orig := settings.CursorDance.Movers
	t.Cleanup(func() { settings.CursorDance.Movers = orig })

	settings.CursorDance.Movers = nil

	circle := objects.NewCircle([]string{"0", "0", "1000", "1", "0"})
	if circle == nil {
		t.Fatal("failed to build the test hit object")
	}

	moverCtor, _ := movers.GetMoverCtorByName("linear")
	scheduler := NewGenericScheduler(moverCtor, 0, 0)

	// A nil cursor keeps the test free of OpenGL while still exercising the
	// production Init path that reads the mover list.
	scheduler.Init([]objects.IHitObject{circle}, difficulty.NewDifficulty(1, 1, 1, 1), nil, spinners.GetMoverCtorByName("circle"), false)
}

func TestGenericSchedulerInitEmptyQueueAllMovers(t *testing.T) {
	origMovers := settings.CursorDance.Movers
	origResolve2B := settings.CursorDance.Resolve2BAfterTAG
	t.Cleanup(func() {
		settings.CursorDance.Movers = origMovers
		settings.CursorDance.Resolve2BAfterTAG = origResolve2B
	})
	settings.CursorDance.Movers = nil
	settings.CursorDance.Resolve2BAfterTAG = false

	names := []string{"flower", "spline", "bezier", "circular", "linear", "axis", "exgon", "aggressive", "momentum", "pippi"}
	diffs := difficulty.NewDifficulty(1, 1, 1, 1)

	for _, name := range names {
		for _, objs := range [][]objects.IHitObject{nil, {}} {
			for _, initKeys := range []bool{false, true} {
				moverCtor, _ := movers.GetMoverCtorByName(name)
				scheduler := NewGenericScheduler(moverCtor, 0, 0).(*GenericScheduler)

				scheduler.Init(objs, diffs, nil, spinners.GetMoverCtorByName("circle"), initKeys)

				if len(scheduler.queue) != 0 {
					t.Fatalf("%s (initKeys=%v): queue length = %d after empty Init, want 0", name, initKeys, len(scheduler.queue))
				}
				if scheduler.input != nil {
					t.Fatalf("%s (initKeys=%v): input processor created for empty queue", name, initKeys)
				}

				// nil cursor and nil input must both be safe when queue is empty.
				scheduler.Update(0)
				scheduler.Update(1000)
				scheduler.Update(-50)
				if scheduler.lastTime != -50 {
					t.Fatalf("%s: lastTime = %v, want -50", name, scheduler.lastTime)
				}
			}
		}
	}
}

func TestGenericSchedulerReInitEmptyClearsQueueAndInput(t *testing.T) {
	origMovers := settings.CursorDance.Movers
	t.Cleanup(func() { settings.CursorDance.Movers = origMovers })
	settings.CursorDance.Movers = nil

	c1 := objects.NewCircle([]string{"100", "100", "1000", "1", "0"})
	c2 := objects.NewCircle([]string{"300", "300", "5000", "1", "0"})
	if c1 == nil || c2 == nil {
		t.Fatal("failed to build test circles")
	}
	objs := []objects.IHitObject{c1, c2}
	diff := difficulty.NewDifficulty(1, 1, 1, 1)
	moverCtor, _ := movers.GetMoverCtorByName("linear")

	for _, initKeys := range []bool{false, true} {
		scheduler := NewGenericScheduler(moverCtor, 0, 0).(*GenericScheduler)
		scheduler.Init(objs, diff, nil, spinners.GetMoverCtorByName("circle"), initKeys)
		if len(scheduler.queue) == 0 {
			t.Fatal("expected non-empty queue after initial Init")
		}
		if initKeys && scheduler.input == nil {
			t.Fatal("expected non-nil input after initial Init with initKeys=true")
		}

		scheduler.Init(nil, diff, nil, spinners.GetMoverCtorByName("circle"), initKeys)
		if len(scheduler.queue) != 0 || scheduler.input != nil {
			t.Fatalf("reused scheduler retained queue/input after empty Init (initKeys=%v)", initKeys)
		}
		scheduler.Update(0)
		scheduler.Update(1000)
	}
}

type fixedCountMover struct {
	movers.MultiPointMover
	count int
}

func (m *fixedCountMover) Reset(*difficulty.Difficulty, int) {}

func (m *fixedCountMover) SetObjects([]objects.IHitObject) int { return m.count }

func TestGenericSchedulerInitClampsMoverSetObjectsCount(t *testing.T) {
	origMovers := settings.CursorDance.Movers
	t.Cleanup(func() { settings.CursorDance.Movers = origMovers })
	settings.CursorDance.Movers = nil

	circle := objects.NewCircle([]string{"0", "0", "1000", "1", "0"})
	if circle == nil {
		t.Fatal("failed to build the test hit object")
	}
	diff := difficulty.NewDifficulty(1, 1, 1, 1)

	// Before SetObjects, Init prepends one dummy to the 1-object input (length 2).
	for _, tc := range []struct {
		count     int
		wantQueue int
	}{
		{-10, 2}, // negative SetObjects count clamped to toRemove=0
		{0, 2},   // SetObjects returning 0 clamped to toRemove=0
		{1, 2},   // SetObjects returning 1 leaves toRemove=0
		{2, 1},   // normal return removing only the dummy
		{999, 0}, // oversized count clamped to len(queue)
	} {
		moverCtor := func() movers.MultiPointMover { return &fixedCountMover{count: tc.count} }
		scheduler := NewGenericScheduler(moverCtor, 0, 0).(*GenericScheduler)

		scheduler.Init([]objects.IHitObject{circle}, diff, nil, spinners.GetMoverCtorByName("circle"), false)

		if len(scheduler.queue) != tc.wantQueue {
			t.Fatalf("SetObjects count %d: queue length = %d, want %d", tc.count, len(scheduler.queue), tc.wantQueue)
		}
		if len(scheduler.queue) == 0 {
			scheduler.Update(0)
			scheduler.Update(1000)
		}
	}
}
