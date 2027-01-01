package settings

import "testing"

func TestCursorDanceAccessorsFallBackToDefaults(t *testing.T) {
	origDance := CursorDance
	t.Cleanup(func() { CursorDance = origDance })

	if got := (*cursorDance)(nil).SpinnerAt(0); got == nil || got.Mover != "circle" || got.Radius != 100 {
		t.Fatalf("nil receiver SpinnerAt(0) = %+v, want the default spinner", got)
	}
	if got := (&cursorDance{}).SpinnerAt(4); got == nil || got.Mover != "circle" || got.Radius != 100 {
		t.Fatalf("empty SpinnerAt(4) = %+v, want the default spinner", got)
	}

	dance := &cursorDance{Spinners: []*spinner{nil}}
	if got := dance.SpinnerAt(3); got == nil || got.Mover != "circle" {
		t.Fatalf("null SpinnerAt(3) = %+v, want the default spinner", got)
	}

	configured := DefaultsFactory.InitSpinner()
	configured.Mover = "heart"
	configured.Radius = 42
	dance.Spinners = []*spinner{configured}

	if got := dance.SpinnerAt(0); got != configured || got.Radius != 42 {
		t.Fatalf("configured SpinnerAt(0) = %+v, want %+v", got, configured)
	}
	if got := dance.SpinnerAt(7); got != configured {
		t.Fatalf("configured SpinnerAt(7) = %+v, want wrapped %+v", got, configured)
	}

	accessors := []struct {
		name string
		get  func(*moverSettings) any
	}{
		{"BezierAt", func(m *moverSettings) any { return m.BezierAt(0) }},
		{"FlowerAt", func(m *moverSettings) any { return m.FlowerAt(0) }},
		{"HalfCircleAt", func(m *moverSettings) any { return m.HalfCircleAt(0) }},
		{"SplineAt", func(m *moverSettings) any { return m.SplineAt(0) }},
		{"MomentumAt", func(m *moverSettings) any { return m.MomentumAt(0) }},
		{"ExGonAt", func(m *moverSettings) any { return m.ExGonAt(0) }},
		{"LinearAt", func(m *moverSettings) any { return m.LinearAt(0) }},
		{"PippiAt", func(m *moverSettings) any { return m.PippiAt(0) }},
	}

	for _, accessor := range accessors {
		if got := accessor.get(nil); got == nil {
			t.Errorf("%s on a nil receiver = nil, want a default", accessor.name)
		}
		if got := accessor.get(&moverSettings{}); got == nil {
			t.Errorf("%s on an empty list = nil, want a default", accessor.name)
		}
	}

	// Null entries fall back, non-null entries are returned with wrap-around.
	customBezier := DefaultsFactory.InitBezier()
	customBezier.Aggressiveness = 12
	ms := &moverSettings{Bezier: []*bezier{nil, customBezier}}

	if got := ms.BezierAt(0); got == nil || *got != *defaultMoverSettings.Bezier[0] {
		t.Fatalf("BezierAt(0) = %+v, want the default for a null entry", got)
	} else if got == defaultMoverSettings.Bezier[0] {
		t.Fatalf("BezierAt(0) returned the shared default pointer; want a fresh copy")
	} else {
		got.Aggressiveness = 999
		if next := ms.BezierAt(0); next.Aggressiveness != defaultMoverSettings.Bezier[0].Aggressiveness {
			t.Fatalf("mutating fallback polluted subsequent BezierAt(0): got %v, want %v", next.Aggressiveness, defaultMoverSettings.Bezier[0].Aggressiveness)
		}
	}
	if got := ms.BezierAt(1); got != customBezier || got.Aggressiveness != 12 {
		t.Fatalf("BezierAt(1) = %+v, want %+v", got, customBezier)
	}
	if got := ms.BezierAt(3); got != customBezier {
		t.Fatalf("BezierAt(3) = %+v, want wrapped %+v", got, customBezier)
	}

	// Mutating a nil-receiver fallback must not pollute package-level defaults.
	if m := (*cursorDance)(nil).MoverAt(0); m == defaultMoverEntry {
		t.Fatalf("nil receiver MoverAt(0) returned the shared default pointer")
	} else {
		m.Mover = "mutated"
		if next := (*cursorDance)(nil).MoverAt(0); next.Mover != "flower" {
			t.Fatalf("mutating fallback polluted MoverAt(0): got %q, want flower", next.Mover)
		}
	}
}
