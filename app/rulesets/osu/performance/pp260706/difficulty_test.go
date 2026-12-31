package pp260706

import (
	"bytes"
	"log"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wieku/danser-go/app/beatmap"
	"github.com/wieku/danser-go/app/beatmap/difficulty"
	"github.com/wieku/danser-go/app/beatmap/objects"
	"github.com/wieku/danser-go/app/rulesets/osu/performance/api"
)

func makeStepTestBeatMap(n int) *beatmap.BeatMap {
	bm := beatmap.NewBeatMap()
	bm.Timings.AddPoint(0, 500, 4, 1, 0, 5, false, false, false)
	bm.Timings.FinalizePoints()

	for i := range n {
		x := 100 + (i*37)%312
		y := 100 + (i*53)%184
		circle := objects.NewCircle([]string{
			strconv.Itoa(x), strconv.Itoa(y), strconv.Itoa(i * 250), "1", "0", "0:0:0:0",
		})
		if circle != nil {
			bm.HitObjects = append(bm.HitObjects, circle)
		}
	}

	return bm
}

func makeMixedStepTestBeatMap(t *testing.T) *beatmap.BeatMap {
	t.Helper()

	bm := beatmap.NewBeatMap()
	bm.Version = 14
	bm.SliderMultiplier = 1.4
	bm.Timings.SliderMult = 1.4
	bm.Timings.TickRate = 1
	bm.Diff.SetHP(5)
	bm.Diff.SetCS(4)
	bm.Diff.SetOD(6)
	bm.Diff.SetAR(8)

	bm.ParsePoint("0,500,4,2,0,100,1,0")
	bm.ParsePoint("3000,-50,4,2,0,100,0,0")
	bm.Timings.FinalizePoints()

	lines := [][]string{
		{"100", "100", "1000", "1", "0", "0:0:0:0"},
		{"120", "120", "1250", "1", "0", "0:0:0:0"},
		{"140", "140", "1500", "2", "0", "L|260:140", "1", "120"},
		{"160", "160", "1800", "1", "0", "0:0:0:0"},
		{"180", "180", "2100", "2", "0", "L|300:180", "2", "100"},
		{"100", "200", "2500", "1", "0", "0:0:0:0"},
		{"120", "220", "3000", "1", "0", "0:0:0:0"},
		{"140", "240", "3500", "2", "0", "L|280:240", "1", "140"},
		{"160", "260", "4000", "1", "0", "0:0:0:0"},
		{"256", "192", "6000", "8", "0", "7500"},
		{"200", "100", "9000", "1", "0", "0:0:0:0"},
		{"220", "120", "10000", "1", "0", "0:0:0:0"},
		{"240", "140", "15000", "1", "0", "0:0:0:0"},
		{"260", "160", "20000", "1", "0", "0:0:0:0"},
		{"280", "180", "30000", "1", "0", "0:0:0:0"},
		{"300", "200", "45000", "1", "0", "0:0:0:0"},
		{"320", "220", "55000", "1", "0", "0:0:0:0"},
		{"340", "240", "60000", "1", "0", "0:0:0:0"},
		{"360", "260", "61000", "1", "0", "0:0:0:0"},
		{"100", "100", "62000", "1", "0", "0:0:0:0"},
		{"120", "140", "63000", "2", "0", "L|240:140", "1", "110"},
		{"140", "180", "65000", "1", "0", "0:0:0:0"},
		{"160", "220", "68000", "1", "0", "0:0:0:0"},
		{"256", "192", "70000", "8", "0", "72000"},
		{"180", "260", "75000", "1", "0", "0:0:0:0"},
	}

	for i, line := range lines {
		obj := objects.CreateObject(line)
		if obj == nil {
			t.Fatalf("fixture hit object %d failed to parse", i)
		}

		obj.SetID(int64(i))
		obj.SetComboNumber(int64(i + 1))
		obj.SetStackLeniency(bm.StackLeniency)
		bm.HitObjects = append(bm.HitObjects, obj)
	}

	for _, obj := range bm.HitObjects {
		obj.SetTiming(bm.Timings, bm.Version, true)
	}

	bm.CalculateStackLeniency(bm.Diff)

	return bm
}

func makeStackedStepTestBeatMap(n int) *beatmap.BeatMap {
	bm := beatmap.NewBeatMap()
	bm.Version = 14
	// Stacked circles exercise the stack offset path. The stable and lazer
	// offset formulas are algebraically equivalent (CircleRadius/10 ==
	// CircleScaleL*6.4, see hitobject.go ModifyPosition), but they are
	// evaluated in float32 and can round differently for some CS and stack
	// index combinations, so this fixture only relies on non-mutation and on
	// CalculateStep matching CalculateSingle with DiffCalcMode enabled.
	bm.Diff.SetCS(4)
	bm.Timings.AddPoint(0, 500, 4, 1, 0, 5, false, false, false)
	bm.Timings.FinalizePoints()

	for i := range n {
		circle := objects.NewCircle([]string{
			"256", "192", strconv.Itoa(1000 + i*100), "1", "0", "0:0:0:0",
		})
		if circle != nil {
			circle.SetStackLeniency(bm.StackLeniency)
			bm.HitObjects = append(bm.HitObjects, circle)
		}
	}

	for _, obj := range bm.HitObjects {
		obj.SetTiming(bm.Timings, bm.Version, true)
	}

	bm.CalculateStackLeniency(bm.Diff)

	return bm
}

func assertAttributeSlicesEqual(t *testing.T, got, want []api.Attributes) {
	t.Helper()

	if len(got) != len(want) {
		t.Fatalf("attribute count = %d, want %d", len(got), len(want))
	}

	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("attribute %d differs: got %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestLazyStepCalculatorMatchesCalculateStep(t *testing.T) {
	bm := makeStepTestBeatMap(256)
	if len(bm.HitObjects) < 256 {
		t.Fatalf("expected 256 hit objects, got %d", len(bm.HitObjects))
	}

	calc := &DifficultyCalculator{}
	bm.Diff.DiffCalcMode = true
	want := calc.CalculateStep(bm, bm.Diff)

	lazy := calc.NewStepCalculator(bm, bm.Diff).(*StepCalculator)

	lazy.EnsureComputed(16)
	if got := lazy.Attributes(); len(got) != 17 {
		t.Fatalf("after initial compute len = %d, want 17", len(got))
	}

	for i := 17; i < len(want); i += 13 {
		lazy.EnsureComputed(i)
	}
	lazy.EnsureComputed(len(want) - 1)

	assertAttributeSlicesEqual(t, lazy.Attributes(), want)
}

func TestLazyStepCalculatorMatchesCalculateStepMixedMap(t *testing.T) {
	bm := makeMixedStepTestBeatMap(t)

	calc := &DifficultyCalculator{}
	bm.Diff.DiffCalcMode = true
	want := calc.CalculateStep(bm, bm.Diff)

	if len(want) != len(bm.HitObjects) {
		t.Fatalf("step attribute count = %d, want %d", len(want), len(bm.HitObjects))
	}
	if final := want[len(want)-1]; final.Sliders == 0 || final.Spinners == 0 {
		t.Fatalf("fixture must contain sliders and spinners, got %+v", final)
	}

	lazy := calc.NewStepCalculator(bm, bm.Diff).(*StepCalculator)

	for i := 1; i < len(want); i += 3 {
		lazy.EnsureComputed(i)
	}
	lazy.EnsureComputed(len(want) - 1)

	assertAttributeSlicesEqual(t, lazy.Attributes(), want)
}

func TestLazyStepCalculatorConcurrentAccess(t *testing.T) {
	bm := makeStepTestBeatMap(128)
	calc := &DifficultyCalculator{}

	bm.Diff.DiffCalcMode = true
	lazy := calc.NewStepCalculator(bm, bm.Diff).(*StepCalculator)
	lazy.EnsureComputed(0)

	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		for i := 1; i < len(bm.HitObjects); i += 7 {
			lazy.EnsureComputed(i)
		}
	}()

	go func() {
		defer wg.Done()
		for i := 1; i < len(bm.HitObjects); i += 5 {
			_ = lazy.Attributes()
		}
	}()

	wg.Wait()
	lazy.EnsureComputed(len(bm.HitObjects) - 1)
	if len(lazy.Attributes()) != len(bm.HitObjects) {
		t.Fatalf("unexpected attribute count %d, want %d", len(lazy.Attributes()), len(bm.HitObjects))
	}
}

func TestStepCalculatorAlreadyComputedDoesNotBlock(t *testing.T) {
	bm := makeStepTestBeatMap(128)
	calc := (&DifficultyCalculator{}).NewStepCalculator(bm, bm.Diff).(*StepCalculator)
	calc.EnsureComputed(16)

	// Simulate a background calculation holding the write lock.
	calc.mu.Lock()
	done := make(chan struct{})
	go func() {
		calc.EnsureComputed(0)
		_ = calc.Attributes()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		calc.mu.Unlock()
		t.Fatal("EnsureComputed/Attributes blocked on an already-computed index")
	}

	calc.mu.Unlock()
}

func TestStepCalculatorClampsIndexAndReleasesState(t *testing.T) {
	bm := makeStepTestBeatMap(32)
	calc := (&DifficultyCalculator{}).NewStepCalculator(bm, bm.Diff).(*StepCalculator)

	calc.EnsureComputed(1 << 30)

	attrs := calc.Attributes()
	if len(attrs) != len(bm.HitObjects) {
		t.Fatalf("attribute count = %d, want %d", len(attrs), len(bm.HitObjects))
	}
	if final := attrs[len(attrs)-1]; final.ObjectCount != len(bm.HitObjects) {
		t.Fatalf("final ObjectCount = %d, want %d", final.ObjectCount, len(bm.HitObjects))
	}

	if calc.diffObjects != nil || calc.aimSkill != nil || calc.aimNoSlidersSkill != nil ||
		calc.speedSkill != nil || calc.flashlightSkill != nil || calc.readingSkill != nil ||
		calc.sim != nil || calc.diff != nil {
		t.Fatal("skill state was not released after completion")
	}

	// Calls after completion must stay harmless and return the full prefix.
	calc.EnsureComputed(4)
	calc.EnsureComputed(1 << 30)

	assertAttributeSlicesEqual(t, calc.Attributes(), attrs)
}

func TestCalculateSingleMatchesFinalStepAttributes(t *testing.T) {
	bm := makeStepTestBeatMap(256)
	bm.Diff.DiffCalcMode = true

	calc := &DifficultyCalculator{}
	step := calc.CalculateStep(bm, bm.Diff)
	single := calc.CalculateSingle(bm, bm.Diff)

	if want := step[len(step)-1]; single != want {
		t.Fatalf("CalculateSingle = %+v, want final step %+v", single, want)
	}
}

func TestCalculateSingleMatchesFinalStepAttributesMixedMap(t *testing.T) {
	bm := makeMixedStepTestBeatMap(t)
	bm.Diff.DiffCalcMode = true

	calc := &DifficultyCalculator{}
	step := calc.CalculateStep(bm, bm.Diff)
	single := calc.CalculateSingle(bm, bm.Diff)

	if len(step) == 0 {
		t.Fatal("step calculation returned no attributes")
	}

	want := step[len(step)-1]
	if want.Sliders == 0 || want.Spinners == 0 {
		t.Fatalf("fixture must contain sliders and spinners, got %+v", want)
	}
	if single != want {
		t.Fatalf("CalculateSingle = %+v, want final step %+v", single, want)
	}
}

func TestCalculateSingleSingleObjectMapIncludesObject(t *testing.T) {
	bm := makeStepTestBeatMap(1)
	bm.Diff.DiffCalcMode = true

	calc := &DifficultyCalculator{}
	step := calc.CalculateStep(bm, bm.Diff)
	single := calc.CalculateSingle(bm, bm.Diff)

	if single.ObjectCount != 1 || single.MaxCombo != 1 {
		t.Fatalf("CalculateSingle ObjectCount=%d MaxCombo=%d, want 1 and 1", single.ObjectCount, single.MaxCombo)
	}
	if want := step[len(step)-1]; single != want {
		t.Fatalf("CalculateSingle = %+v, want final step %+v", single, want)
	}
}

func TestStepAndSingleCalculationsMatchWithMods(t *testing.T) {
	for _, tc := range []struct {
		name string
		mod  difficulty.Modifier
	}{
		{name: "HR", mod: difficulty.HardRock},
		{name: "DT", mod: difficulty.DoubleTime},
		{name: "FL", mod: difficulty.Flashlight},
		{name: "HD", mod: difficulty.Hidden},
		{name: "HDHR", mod: difficulty.Hidden | difficulty.HardRock},
		{name: "Relax", mod: difficulty.Relax},
		{name: "HT", mod: difficulty.HalfTime},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bm := makeMixedStepTestBeatMap(t)
			bm.Diff.SetMods(tc.mod)
			bm.Diff.DiffCalcMode = true

			calc := &DifficultyCalculator{}
			step := calc.CalculateStep(bm, bm.Diff)
			single := calc.CalculateSingle(bm, bm.Diff)

			if want := step[len(step)-1]; single != want {
				t.Fatalf("CalculateSingle = %+v, want final step %+v", single, want)
			}

			lazy := calc.NewStepCalculator(bm, bm.Diff).(*StepCalculator)
			lazy.EnsureComputed(len(step) - 1)
			assertAttributeSlicesEqual(t, lazy.Attributes(), step)
		})
	}
}

func TestCalculateStepEnablesDiffCalcModeWithoutMutatingCaller(t *testing.T) {
	calc := &DifficultyCalculator{}

	plain := makeStepTestBeatMap(64)
	plain.Diff.DiffCalcMode = false
	got := calc.CalculateStep(plain, plain.Diff)

	if plain.Diff.DiffCalcMode {
		t.Fatal("CalculateStep mutated the caller's DiffCalcMode")
	}

	withMode := makeStepTestBeatMap(64)
	withMode.Diff.DiffCalcMode = true
	want := calc.CalculateStep(withMode, withMode.Diff)

	assertAttributeSlicesEqual(t, got, want)
}

func TestStepCalculatorAccumulatesComputeTime(t *testing.T) {
	bm := makeStepTestBeatMap(64)
	calc := (&DifficultyCalculator{}).NewStepCalculator(bm, bm.Diff).(*StepCalculator)

	if calc.computeTime <= 0 {
		t.Fatal("computeTime should include the NewStepCalculator creation phase")
	}

	want := bm.Diff.GetModStringMasked()
	if want == "" {
		want = "NM"
	}
	if calc.modString != want {
		t.Fatalf("modString = %q, want %q", calc.modString, want)
	}

	calc.EnsureComputed(calc.maxIndex)

	if calc.computeTime <= 0 {
		t.Fatal("computeTime should stay positive after EnsureComputed")
	}
	if !calc.loggedCompletion {
		t.Fatal("loggedCompletion should be true after completing all steps")
	}
}

func TestStepCalculatorCompletionLogIncludesModString(t *testing.T) {
	var logBuf bytes.Buffer
	flags := log.Flags()
	writer := log.Writer()
	log.SetOutput(&logBuf)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(writer)
		log.SetFlags(flags)
	})

	bm := makeStepTestBeatMap(16)
	bm.Diff.SetMods(difficulty.DoubleTime)

	calc := (&DifficultyCalculator{}).NewStepCalculator(bm, bm.Diff).(*StepCalculator)

	// Drop the creation log so the assertions only cover the completion log.
	logBuf.Reset()

	calc.EnsureComputed(calc.maxIndex)

	out := logBuf.String()
	want := bm.Diff.GetModStringMasked()
	if want == "" {
		want = "NM"
	}
	if !strings.Contains(out, want) {
		t.Fatalf("completion log %q does not contain mod label %q", out, want)
	}
	if !strings.Contains(out, "Took") {
		t.Fatalf("completion log %q does not contain %q", out, "Took")
	}
	if !strings.Contains(out, "finished") {
		t.Fatalf("completion log %q does not contain %q", out, "finished")
	}
}

func TestCalculateSingleRespectsCallerDiffCalcModeWithoutMutation(t *testing.T) {
	calc := &DifficultyCalculator{}

	bm := makeStackedStepTestBeatMap(8)

	diffFalse := bm.Diff.Clone()
	diffFalse.DiffCalcMode = false
	diffTrue := bm.Diff.Clone()
	diffTrue.DiffCalcMode = true

	// Both instances must go through CalculateSingle untouched.
	singleFalse := calc.CalculateSingle(bm, diffFalse)
	singleTrue := calc.CalculateSingle(bm, diffTrue)

	if diffFalse.DiffCalcMode {
		t.Fatal("CalculateSingle mutated the caller's DiffCalcMode (false instance)")
	}
	if !diffTrue.DiffCalcMode {
		t.Fatal("CalculateSingle mutated the caller's DiffCalcMode (true instance)")
	}
	if singleFalse.ObjectCount != len(bm.HitObjects) || singleTrue.ObjectCount != len(bm.HitObjects) {
		t.Fatalf("CalculateSingle ObjectCount = %d/%d, want %d", singleFalse.ObjectCount, singleTrue.ObjectCount, len(bm.HitObjects))
	}

	// CalculateStep forces DiffCalcMode internally, so its result must match the
	// caller-controlled true variant.
	step := calc.CalculateStep(bm, bm.Diff)
	if want := step[len(step)-1]; singleTrue != want {
		t.Fatalf("CalculateSingle(true) = %+v, want final step %+v", singleTrue, want)
	}

	// The fixture must be genuinely stacked so this contract test stays meaningful.
	stacked := false
	for _, obj := range bm.HitObjects {
		if obj.GetStackIndexMod(bm.Diff) > 0 {
			stacked = true
			break
		}
	}
	if !stacked {
		t.Fatal("fixture has no stacked objects; stacking fixture is broken")
	}

	// singleFalse and singleTrue are deliberately not compared: the two stack
	// offset branches are algebraically equivalent but float32 rounding can make
	// them differ for some CS and stack index combinations, so equality depends
	// on the fixture rather than on the DiffCalcMode contract.
}

func TestCalculateStrainPeaksDoesNotMutateDiffCalcMode(t *testing.T) {
	bm := makeStepTestBeatMap(32)
	bm.Diff.DiffCalcMode = false

	calc := &DifficultyCalculator{}
	peaks := calc.CalculateStrainPeaks(bm, bm.Diff)

	if len(peaks.Total) == 0 {
		t.Fatal("CalculateStrainPeaks returned no peaks")
	}
	if bm.Diff.DiffCalcMode {
		t.Fatal("CalculateStrainPeaks mutated the caller's DiffCalcMode")
	}
}
