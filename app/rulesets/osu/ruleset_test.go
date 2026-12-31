package osu

import (
	"slices"
	"strconv"
	"sync"
	"testing"

	"github.com/wieku/danser-go/app/beatmap"
	"github.com/wieku/danser-go/app/beatmap/difficulty"
	"github.com/wieku/danser-go/app/beatmap/objects"
	"github.com/wieku/danser-go/app/graphics"
	"github.com/wieku/danser-go/app/rulesets/osu/performance/api"
)

type fakeStepCalculator struct {
	attrs   []api.Attributes
	ensured []int
}

// recordingFakeStepCalculator records EnsureComputed calls in call order and
// is safe for concurrent use, unlike the fakeStepCalculator above.
type recordingFakeStepCalculator struct {
	mu       sync.Mutex
	ensured  []int
	onEnsure func(index int)
}

func (f *recordingFakeStepCalculator) EnsureComputed(index int) {
	f.mu.Lock()
	f.ensured = append(f.ensured, index)
	onEnsure := f.onEnsure
	f.mu.Unlock()

	if onEnsure != nil {
		onEnsure(index)
	}
}

func (f *recordingFakeStepCalculator) Attributes() []api.Attributes {
	f.mu.Lock()
	defer f.mu.Unlock()

	return make([]api.Attributes, len(f.ensured))
}

func (f *recordingFakeStepCalculator) recordedCalls() []int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]int(nil), f.ensured...)
}

func (f *fakeStepCalculator) EnsureComputed(index int) {
	f.ensured = append(f.ensured, index)
}

func (f *fakeStepCalculator) Attributes() []api.Attributes {
	return f.attrs
}

func TestOsuRuleSetDisposeConcurrent(t *testing.T) {
	stop := make(chan struct{})
	set := &OsuRuleSet{stepStop: stop}

	set.stepWG.Add(1)
	go func() {
		defer set.stepWG.Done()
		<-stop
	}()

	const callers = 8
	var wg sync.WaitGroup
	for range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			set.Dispose()
		}()
	}
	wg.Wait()

	select {
	case <-stop:
	default:
		t.Fatalf("stop channel was not closed")
	}
}

func TestGetDiffAttribsUsesStepCalculatorWithoutMutatingOppDiffs(t *testing.T) {
	attrs := make([]api.Attributes, 4)
	for i := range attrs {
		attrs[i].Total = float64(i)
	}

	calc := &fakeStepCalculator{attrs: attrs}
	initial := []api.Attributes{{Total: 99}}

	set := &OsuRuleSet{
		stepCalcs: map[string]api.IStepCalculator{"NM": calc},
		oppDiffs:  map[string][]api.Attributes{"NM": initial},
	}

	if got := set.getDiffAttribs("NM", 2); got.Total != 2 {
		t.Fatalf("getDiffAttribs(NM, 2) = %+v, want total 2", got)
	}
	if len(calc.ensured) != 1 || calc.ensured[0] != 2 {
		t.Fatalf("EnsureComputed calls = %v, want [2]", calc.ensured)
	}

	oppDiffs := set.oppDiffs["NM"]
	if len(oppDiffs) != 1 || oppDiffs[0].Total != 99 {
		t.Fatalf("oppDiffs was mutated: %+v", oppDiffs)
	}

	if got := set.getDiffAttribs("NM", 100); got.Total != 3 {
		t.Fatalf("getDiffAttribs(NM, 100) = %+v, want clamped total 3", got)
	}
	if got := calc.ensured[len(calc.ensured)-1]; got != 100 {
		t.Fatalf("EnsureComputed index = %d, want 100 (calculator clamps internally)", got)
	}
}

func TestGetDiffAttribsFallsBackToCalculateStepResult(t *testing.T) {
	set := &OsuRuleSet{
		oppDiffs: map[string][]api.Attributes{
			"NM": {{Total: 1}, {Total: 2}},
		},
	}

	if got := set.getDiffAttribs("NM", 1); got.Total != 2 {
		t.Fatalf("getDiffAttribs(NM, 1) = %+v, want total 2", got)
	}
	if got := set.getDiffAttribs("NM", 99); got.Total != 2 {
		t.Fatalf("getDiffAttribs(NM, 99) = %+v, want clamped total 2", got)
	}
}

func TestGetDiffAttribsDefensiveBounds(t *testing.T) {
	// Sets the sign bit of int on any architecture so int(overflowIndex) < 0.
	overflowIndex := uint(^uint(0)>>1) + 1

	t.Run("ClampsIntOverflowToZero", func(t *testing.T) {
		calc := &fakeStepCalculator{attrs: []api.Attributes{{Total: 1}, {Total: 2}}}
		set := &OsuRuleSet{stepCalcs: map[string]api.IStepCalculator{"NM": calc}}

		got := set.getDiffAttribs("NM", overflowIndex)
		if got.Total != 1 {
			t.Fatalf("getDiffAttribs overflow index = %+v, want total 1", got)
		}
		if !slices.Equal(calc.ensured, []int{0}) {
			t.Fatalf("EnsureComputed calls = %v, want [0]", calc.ensured)
		}
	})

	t.Run("EmptyStepAttributesReturnsZeroValue", func(t *testing.T) {
		calc := &fakeStepCalculator{}
		set := &OsuRuleSet{stepCalcs: map[string]api.IStepCalculator{"NM": calc}}

		if got := set.getDiffAttribs("NM", 5); got != (api.Attributes{}) {
			t.Fatalf("getDiffAttribs with empty attrs = %+v, want zero Attributes", got)
		}
	})

	t.Run("EmptyOrMissingOppDiffsReturnsZeroValue", func(t *testing.T) {
		set := &OsuRuleSet{oppDiffs: map[string][]api.Attributes{"Empty": {}}}

		if got := set.getDiffAttribs("Empty", 5); got != (api.Attributes{}) {
			t.Fatalf("getDiffAttribs with empty oppDiffs = %+v, want zero Attributes", got)
		}
		if got := set.getDiffAttribs("Missing", 5); got != (api.Attributes{}) {
			t.Fatalf("getDiffAttribs with missing mask = %+v, want zero Attributes", got)
		}
	})
}

func makeRulesetStepTestBeatMap(n int) *beatmap.BeatMap {
	bm := beatmap.NewBeatMap()
	bm.Timings.AddPoint(0, 500, 4, 1, 0, 5, false, false, false)
	bm.Timings.FinalizePoints()

	for i := range n {
		circle := objects.NewCircle([]string{
			strconv.Itoa(100 + (i*37)%312), strconv.Itoa(100 + (i*53)%184), strconv.Itoa(i * 250), "1", "0", "0:0:0:0",
		})
		if circle != nil {
			bm.HitObjects = append(bm.HitObjects, circle)
		}
	}

	return bm
}

func TestNewOsuRulesetStartsInitialStepWindowAndDisposes(t *testing.T) {
	const objectCount = 100

	// Do not call bm.Reset here: object texture setup requires the skin asset
	// manager, which ruleset tests do not initialize.
	bm := makeRulesetStepTestBeatMap(objectCount)
	cursor := &graphics.Cursor{}
	ruleset := NewOsuRuleset(bm, []*graphics.Cursor{cursor}, []*difficulty.Difficulty{bm.Diff.Clone()})
	t.Cleanup(ruleset.Dispose)

	if len(ruleset.stepCalcs) != 1 {
		t.Fatalf("step calculators = %d, want 1", len(ruleset.stepCalcs))
	}
	if ruleset.stepStop == nil {
		t.Fatalf("step stop channel = nil, want non-nil")
	}
	if len(ruleset.stepCalcList) != len(ruleset.stepCalcs) {
		t.Fatalf("step calc list = %d, want %d", len(ruleset.stepCalcList), len(ruleset.stepCalcs))
	}
	stop := ruleset.stepStop

	subSet := ruleset.cursors[cursor]
	mask := subSet.player.maskedModString
	if _, ok := ruleset.oppDiffs[mask]; ok {
		t.Fatal("lazy step calculators must not seed oppDiffs")
	}
	if subSet.player.diff.DiffCalcMode {
		t.Fatal("NewOsuRuleset mutated player.diff.DiffCalcMode")
	}

	ruleset.Dispose()
	ruleset.Dispose()

	select {
	case <-stop:
	default:
		t.Fatal("background step cancellation channel is still open after Dispose")
	}

	// The initial window is computed synchronously. The background worker may
	// have advanced past it before Dispose stopped it, so only the lower bound
	// is deterministic here.
	if got := len(ruleset.stepCalcs[mask].Attributes()); got < stepInitialObjects {
		t.Fatalf("initial step attributes = %d, want at least %d", got, stepInitialObjects)
	}

	// Force the final index so the query has to finish any work the stopped
	// background goroutine did not complete.
	subSet.score.scoredObjects = uint(objectCount)
	current := ruleset.GetCurrentDiffAttribs(cursor)
	if current.ObjectCount != objectCount {
		t.Fatalf("current attributes ObjectCount = %d, want %d", current.ObjectCount, objectCount)
	}
	if final := ruleset.GetFinalDiffAttribs(cursor); current != final {
		t.Fatalf("current attributes = %+v, want final attributes %+v", current, final)
	}
	if _, ok := ruleset.oppDiffs[mask]; ok {
		t.Fatal("step query must not create oppDiffs entries for lazy calculators")
	}
	if got := len(ruleset.stepCalcs[mask].Attributes()); got != objectCount {
		t.Fatalf("step attributes after query = %d, want %d", got, objectCount)
	}
}

func TestAdvanceStepCalculatorsInterleavesByObjectIndex(t *testing.T) {
	const calculators = 3
	const objectCount = 70
	const wantCallsPerCalc = objectCount - stepInitialObjects

	var mu sync.Mutex
	var order []int // calculator index per EnsureComputed call, in call order.

	anyIface := make([]api.IStepCalculator, calculators)
	calcs := make([]*recordingFakeStepCalculator, calculators)
	for i := range calcs {
		calcIndex := i
		calcs[i] = &recordingFakeStepCalculator{
			onEnsure: func(int) {
				mu.Lock()
				order = append(order, calcIndex)
				mu.Unlock()
			},
		}
		anyIface[i] = calcs[i]
	}

	advanceStepCalculators(anyIface, objectCount, make(chan struct{}))

	// Each wave must visit every calculator in slice order before advancing,
	// which keeps per-calculator progress within one object index of each other.
	wantOrder := make([]int, 0, wantCallsPerCalc*calculators)
	for range wantCallsPerCalc {
		for c := range calculators {
			wantOrder = append(wantOrder, c)
		}
	}

	if !slices.Equal(order, wantOrder) {
		t.Fatalf("calculator call order = %v, want %v", order, wantOrder)
	}

	for i, calc := range calcs {
		ensured := calc.recordedCalls()
		if len(ensured) != wantCallsPerCalc {
			t.Fatalf("calculator %d EnsureComputed calls = %d, want %d", i, len(ensured), wantCallsPerCalc)
		}
		for j, index := range ensured {
			if index != stepInitialObjects+j {
				t.Fatalf("calculator %d call %d hit object index %d, want %d", i, j, index, stepInitialObjects+j)
			}
		}
	}
}

func TestAdvanceStepCalculatorsChecksStop(t *testing.T) {
	t.Run("AlreadyClosedStopSkipsAllCalculators", func(t *testing.T) {
		calc := &recordingFakeStepCalculator{}
		stopped := make(chan struct{})
		close(stopped)

		advanceStepCalculators([]api.IStepCalculator{calc}, 70, stopped)

		if len(calc.ensured) != 0 {
			t.Fatalf("EnsureComputed calls = %d, want 0", len(calc.ensured))
		}
	})

	t.Run("InnerStopCheckStopsBetweenCalculators", func(t *testing.T) {
		stopped := make(chan struct{})
		var closeOnce sync.Once

		// The first calculator closes stop during its own EnsureComputed call;
		// the inner check must then prevent the second calculator from being
		// called in the same wave.
		first := &recordingFakeStepCalculator{
			// closeOnce guards the close for the race detector.
			onEnsure: func(int) {
				closeOnce.Do(func() {
					close(stopped)
				})
			},
		}
		second := &recordingFakeStepCalculator{}

		advanceStepCalculators([]api.IStepCalculator{first, second}, 70, stopped)

		firstCalls := first.recordedCalls()
		secondCalls := second.recordedCalls()

		total := len(firstCalls) + len(secondCalls)
		if total != 1 {
			t.Fatalf("EnsureComputed calls = %d, want 1", total)
		}
		if len(firstCalls) != 1 || firstCalls[0] != stepInitialObjects {
			t.Fatalf("first calculator calls = %v, want [%d]", firstCalls, stepInitialObjects)
		}
		if len(secondCalls) != 0 {
			t.Fatalf("second calculator calls = %v, want none", secondCalls)
		}
		select {
		case <-stopped:
		default:
			t.Fatal("stop channel was not closed by the fake calculator")
		}
	})
}

func TestNewOsuRulesetDeduplicatesByMaskedModString(t *testing.T) {
	t.Run("SameMaskSharesOneCalculator", func(t *testing.T) {
		bm := makeRulesetStepTestBeatMap(70)
		diffA := bm.Diff.Clone()
		diffB := bm.Diff.Clone()

		ruleset := NewOsuRuleset(bm, []*graphics.Cursor{{}, {}}, []*difficulty.Difficulty{diffA, diffB})
		t.Cleanup(ruleset.Dispose)

		if len(ruleset.stepCalcs) != 1 {
			t.Fatalf("step calculators = %d, want 1", len(ruleset.stepCalcs))
		}
		if len(ruleset.stepCalcList) != 1 {
			t.Fatalf("step calc list = %d, want 1", len(ruleset.stepCalcList))
		}
		if len(ruleset.finalAttribs) != 1 {
			t.Fatalf("final attributes = %d, want 1", len(ruleset.finalAttribs))
		}
	})

	t.Run("DifferentMasksCreateTwoCalculators", func(t *testing.T) {
		bm := makeRulesetStepTestBeatMap(70)
		diffA := bm.Diff.Clone()
		diffB := bm.Diff.Clone()
		diffB.SetMods(difficulty.DoubleTime)

		ruleset := NewOsuRuleset(bm, []*graphics.Cursor{{}, {}}, []*difficulty.Difficulty{diffA, diffB})
		t.Cleanup(ruleset.Dispose)

		if len(ruleset.stepCalcs) != 2 {
			t.Fatalf("step calculators = %d, want 2", len(ruleset.stepCalcs))
		}
		if len(ruleset.stepCalcList) != 2 {
			t.Fatalf("step calc list = %d, want 2", len(ruleset.stepCalcList))
		}
		if len(ruleset.finalAttribs) != 2 {
			t.Fatalf("final attributes = %d, want 2", len(ruleset.finalAttribs))
		}
		if ruleset.stepStop == nil {
			t.Fatal("step stop channel = nil, want a single non-nil channel")
		}
	})
}
