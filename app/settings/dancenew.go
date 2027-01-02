package settings

var CursorDance = initCursorDance()

// Default entries used when a cursor dance list is empty or contains a null
// entry. Hand-edited settings, and JSON nulls repaired to empty slices, can
// leave a list without entries, so the dance code must not divide by zero or
// dereference a null entry.
var (
	defaultMoverEntry    = &mover{Mover: "flower"}
	defaultSpinnerEntry  = DefaultsFactory.InitSpinner()
	defaultMoverSettings = &moverSettings{
		Bezier:     []*bezier{DefaultsFactory.InitBezier()},
		Flower:     []*flower{DefaultsFactory.InitFlower()},
		HalfCircle: []*circular{DefaultsFactory.InitCircular()},
		Spline:     []*spline{DefaultsFactory.InitSpline()},
		Momentum:   []*momentum{DefaultsFactory.InitMomentum()},
		ExGon:      []*exgon{DefaultsFactory.InitExGon()},
		Linear:     []*linear{DefaultsFactory.InitLinear()},
		Pippi:      []*pippi{DefaultsFactory.InitPippi()},
	}
)

func cloneDanceEntry[T any](entry *T) *T {
	copied := *entry
	return &copied
}

func pickDanceEntry[T any](entries []*T, index int, fallback *T) *T {
	if len(entries) > 0 {
		idx := index % len(entries)
		if idx < 0 {
			idx += len(entries)
		}

		if entry := entries[idx]; entry != nil {
			return entry
		}
	}

	return cloneDanceEntry(fallback)
}

// MoverAt returns the mover configuration for the given cursor index, falling
// back to a fresh copy of the default mover ("flower", slider dance disabled)
// when the list is empty or the entry is null. It is safe to call on a nil
// receiver.
func (c *cursorDance) MoverAt(index int) *mover {
	if c == nil {
		return cloneDanceEntry(defaultMoverEntry)
	}

	return pickDanceEntry(c.Movers, index, defaultMoverEntry)
}

// SpinnerAt returns the spinner configuration for the given cursor index,
// falling back to a fresh copy of the default spinner when the list is empty
// or the entry is null. It is safe to call on a nil receiver.
func (c *cursorDance) SpinnerAt(index int) *spinner {
	if c == nil {
		return cloneDanceEntry(defaultSpinnerEntry)
	}

	return pickDanceEntry(c.Spinners, index, defaultSpinnerEntry)
}

// BezierAt returns the bezier configuration for the given cursor index,
// falling back to a fresh copy of the default when the list is empty or the
// entry is null. It is safe to call on a nil receiver.
func (m *moverSettings) BezierAt(index int) *bezier {
	if m == nil {
		return cloneDanceEntry(defaultMoverSettings.Bezier[0])
	}

	return pickDanceEntry(m.Bezier, index, defaultMoverSettings.Bezier[0])
}

// FlowerAt returns the flower configuration for the given cursor index,
// falling back to a fresh copy of the default when the list is empty or the
// entry is null. It is safe to call on a nil receiver.
func (m *moverSettings) FlowerAt(index int) *flower {
	if m == nil {
		return cloneDanceEntry(defaultMoverSettings.Flower[0])
	}

	return pickDanceEntry(m.Flower, index, defaultMoverSettings.Flower[0])
}

// HalfCircleAt returns the half-circle configuration for the given cursor index,
// falling back to a fresh copy of the default when the list is empty or the
// entry is null. It is safe to call on a nil receiver.
func (m *moverSettings) HalfCircleAt(index int) *circular {
	if m == nil {
		return cloneDanceEntry(defaultMoverSettings.HalfCircle[0])
	}

	return pickDanceEntry(m.HalfCircle, index, defaultMoverSettings.HalfCircle[0])
}

// SplineAt returns the spline configuration for the given cursor index,
// falling back to a fresh copy of the default when the list is empty or the
// entry is null. It is safe to call on a nil receiver.
func (m *moverSettings) SplineAt(index int) *spline {
	if m == nil {
		return cloneDanceEntry(defaultMoverSettings.Spline[0])
	}

	return pickDanceEntry(m.Spline, index, defaultMoverSettings.Spline[0])
}

// MomentumAt returns the momentum configuration for the given cursor index,
// falling back to a fresh copy of the default when the list is empty or the
// entry is null. It is safe to call on a nil receiver.
func (m *moverSettings) MomentumAt(index int) *momentum {
	if m == nil {
		return cloneDanceEntry(defaultMoverSettings.Momentum[0])
	}

	return pickDanceEntry(m.Momentum, index, defaultMoverSettings.Momentum[0])
}

// ExGonAt returns the exgon configuration for the given cursor index, falling
// back to a fresh copy of the default when the list is empty or the entry is
// null. It is safe to call on a nil receiver.
func (m *moverSettings) ExGonAt(index int) *exgon {
	if m == nil {
		return cloneDanceEntry(defaultMoverSettings.ExGon[0])
	}

	return pickDanceEntry(m.ExGon, index, defaultMoverSettings.ExGon[0])
}

// LinearAt returns the linear configuration for the given cursor index,
// falling back to a fresh copy of the default when the list is empty or the
// entry is null. It is safe to call on a nil receiver.
func (m *moverSettings) LinearAt(index int) *linear {
	if m == nil {
		return cloneDanceEntry(defaultMoverSettings.Linear[0])
	}

	return pickDanceEntry(m.Linear, index, defaultMoverSettings.Linear[0])
}

// PippiAt returns the pippi configuration for the given cursor index, falling
// back to a fresh copy of the default when the list is empty or the entry is
// null. It is safe to call on a nil receiver.
func (m *moverSettings) PippiAt(index int) *pippi {
	if m == nil {
		return cloneDanceEntry(defaultMoverSettings.Pippi[0])
	}

	return pickDanceEntry(m.Pippi, index, defaultMoverSettings.Pippi[0])
}

func initCursorDance() *cursorDance {
	return &cursorDance{
		Movers: []*mover{
			DefaultsFactory.InitMover(),
		},
		Spinners: []*spinner{
			DefaultsFactory.InitSpinner(),
		},
		ComboTag:           false,
		Battle:             false,
		DoSpinnersTogether: true,
		TAGSliderDance:     false,
		Resolve2BAfterTAG:  false,
		MoverSettings: &moverSettings{
			Bezier: []*bezier{
				DefaultsFactory.InitBezier(),
			},
			Flower: []*flower{
				DefaultsFactory.InitFlower(),
			},
			HalfCircle: []*circular{
				DefaultsFactory.InitCircular(),
			},
			Spline: []*spline{
				DefaultsFactory.InitSpline(),
			},
			Momentum: []*momentum{
				DefaultsFactory.InitMomentum(),
			},
			ExGon: []*exgon{
				DefaultsFactory.InitExGon(),
			},
			Linear: []*linear{
				DefaultsFactory.InitLinear(),
			},
			Pippi: []*pippi{
				DefaultsFactory.InitPippi(),
			},
		},
	}
}

type mover struct {
	Mover             string `combo:"spline,bezier,circular,linear,axis,aggressive,flower,momentum,exgon,pippi"`
	SliderDance       bool
	RandomSliderDance bool
}

func (d *defaultsFactory) InitMover() *mover {
	return &mover{
		Mover:             "spline",
		SliderDance:       false,
		RandomSliderDance: false,
	}
}

type spinner struct {
	Mover         string  `combo:"heart,triangle,square,cube,circle"`
	centerOffset  string  `vector:"true" left:"CenterOffsetX" right:"CenterOffsetY"`
	CenterOffsetX float64 `min:"-1000" max:"1000"`
	CenterOffsetY float64 `min:"-1000" max:"1000"`
	Radius        float64 `max:"200" format:"%.0fo!px"`
}

func (d *defaultsFactory) InitSpinner() *spinner {
	return &spinner{
		Mover:  "circle",
		Radius: 100,
	}
}

type cursorDance struct {
	Movers             []*mover   `new:"InitMover" wiki:"Help|https://github.com/Wieku/danser-go/wiki/Movers#available-movers"`
	Spinners           []*spinner `new:"InitSpinner" wiki:"Help|https://github.com/Wieku/danser-go/wiki/Movers#available-spinner-movers"`
	ComboTag           bool       `liveedit:"false" tooltip:"Splits objects by combo, like osu!stable TAG multiplayer"`
	Battle             bool       `liveedit:"false" tooltip:"All cursors together, like a knockout"`
	DoSpinnersTogether bool       `liveedit:"false"`
	TAGSliderDance     bool       `label:"TAG slider dance" liveedit:"false" tooltip:"Splits all sliders to \"circles\" if TAG is enabled"`
	Resolve2BAfterTAG  bool       `label:"Resolve 2B conflicts per TAG cursor" liveedit:"false" tooltip:"Delays 2B evaluation until after objects are assigned to cursors"`
	MoverSettings      *moverSettings
}

type moverSettings struct {
	Bezier     []*bezier   `new:"InitBezier"`
	Flower     []*flower   `new:"InitFlower"`
	HalfCircle []*circular `new:"InitCircular"`
	Spline     []*spline   `new:"InitSpline"`
	Momentum   []*momentum `new:"InitMomentum"`
	ExGon      []*exgon    `new:"InitExGon"`
	Linear     []*linear   `new:"InitLinear"`
	Pippi      []*pippi    `new:"InitPippi"`
}
