package pp260706

import (
	"log"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wieku/danser-go/app/beatmap"
	"github.com/wieku/danser-go/app/beatmap/difficulty"
	"github.com/wieku/danser-go/app/rulesets/osu/performance/api"
	"github.com/wieku/danser-go/app/rulesets/osu/performance/pp260706/preprocessing"
	"github.com/wieku/danser-go/app/rulesets/osu/performance/pp260706/skills"
	"github.com/wieku/danser-go/app/rulesets/osu/performance/putils"
	"github.com/wieku/danser-go/framework/math/mutils"
)

const (
	CurrentVersion int = 20260706
)

type DifficultyCalculator struct{}

func NewDifficultyCalculator() api.IDifficultyCalculator {
	return &DifficultyCalculator{}
}

// getStarsFromRawValues converts raw skill values to Attributes
func (diffCalc *DifficultyCalculator) getStarsFromRawValues(aimDifficultyValue, aimNoSlidersDifficultyValue, speedDifficultyValue, rawFlashlight, rawReading float64, totalHits int, diff *difficulty.Difficulty) api.Attributes {
	aimRating := CalculateAimDifficultyRating(aimDifficultyValue)
	aimNoSlidersRating := CalculateAimDifficultyRating(aimNoSlidersDifficultyValue)

	sliderFactor := ternary(aimDifficultyValue > 0, aimNoSlidersRating/aimRating, 1)

	speedRating := CalculateDifficultyRating(speedDifficultyValue)

	flashlightRating := 0.0
	if diff.CheckModActive(difficulty.Flashlight) {
		flashlightRating = CalculateDifficultyRating(rawFlashlight)
	}

	readingRating := CalculateDifficultyRating(rawReading)

	baseAimPerformance := skills.DefaultDifficultyToPerformance(aimRating)
	baseSpeedPerformance := skills.HarmonicDifficultyToPerformance(speedRating)
	baseReadingPerformance := skills.HarmonicDifficultyToPerformance(readingRating)
	baseFlashlightPerformance := skills.FlashlightDifficultyToPerformance(flashlightRating)
	baseCognitionPerformance := sumCognitionDifficulty(baseReadingPerformance, baseFlashlightPerformance)

	basePerformance := putils.Norm(1.1, baseAimPerformance, baseSpeedPerformance, baseCognitionPerformance)

	starRating := calculateStarRating(basePerformance)

	return api.Attributes{
		Total:        starRating,
		Aim:          aimRating,
		Speed:        speedRating,
		Flashlight:   flashlightRating,
		Reading:      readingRating,
		SliderFactor: sliderFactor,
		ObjectCount:  totalHits,
	}
}

func sumCognitionDifficulty(reading, flashlight float64) float64 {
	if reading <= 0 {
		return flashlight
	}

	if flashlight <= 0 {
		return reading
	}

	// Nerf flashlight value in cognition sum when reading is greater than flashlight
	return putils.Norm(1.1, reading, flashlight*mutils.Clamp(flashlight/reading, 0.25, 1.0))
}

// Retrieves skill values and converts to Attributes
func (diffCalc *DifficultyCalculator) getStars(aim *skills.AimSkill, aimWithoutSliders *skills.AimSkill, speed *skills.SpeedSkill, flashlight *skills.Flashlight, reading *skills.ReadingSkill, sim *scoreSimulator, diff *difficulty.Difficulty) api.Attributes {
	attr := diffCalc.getStarsFromRawValues(aim.DifficultyValue(), aimWithoutSliders.DifficultyValue(), speed.DifficultyValue(), flashlight.DifficultyValue(), reading.DifficultyValue(), sim.hitObjects, diff)

	aimDifficultStrainCount := aim.CountTopWeightedStrains()
	speedDifficultStrainCount := speed.CountTopWeightedStrains()
	readingDifficultNoteCount := reading.CountTopWeightedStrains()

	speedNotes := speed.RelevantNoteCount()

	aimNoSlidersTopWeightedSliderCount := aimWithoutSliders.CountTopWeightedSliders()
	aimNoSlidersDifficultStrainCount := aimWithoutSliders.CountTopWeightedStrains()

	aimTopWeightedSliderFactor := aimNoSlidersTopWeightedSliderCount / max(1, aimNoSlidersDifficultStrainCount-aimNoSlidersTopWeightedSliderCount)

	speedTopWeightedSliderCount := speed.CountTopWeightedSliders()
	speedTopWeightedSliderFactor := speedTopWeightedSliderCount / max(1, speedDifficultStrainCount-speedTopWeightedSliderCount)

	difficultSliders := aim.GetDifficultSliders()

	sliderNestedScorePerObject := sim.NestedScorePerObject
	legacyScoreBaseMultiplier := sim.ScoreMultiplier

	attr.SpeedNoteCount = speedNotes
	attr.AimDifficultStrainCount = aimDifficultStrainCount
	attr.AimDifficultSliderCount = difficultSliders
	attr.SpeedDifficultStrainCount = speedDifficultStrainCount
	attr.Circles = sim.circles
	attr.Sliders = sim.sliders
	attr.Spinners = sim.spinners
	attr.MaxCombo = int(sim.combo)

	attr.AimTopWeightedSliderFactor = aimTopWeightedSliderFactor
	attr.SpeedTopWeightedSliderFactor = speedTopWeightedSliderFactor
	attr.NestedScorePerObject = sliderNestedScorePerObject
	attr.LegacyScoreBaseMultiplier = legacyScoreBaseMultiplier
	attr.MaximumLegacyComboScore = sim.ComboScore

	attr.ReadingDifficultNoteCount = readingDifficultNoteCount

	return attr
}

// CalculateSingle calculates the final difficulty Attributes of a map. It uses
// the passed diff as-is: it neither clones it nor touches DiffCalcMode, so the
// stacking offsets follow the caller's DiffCalcMode. Callers wanting lazer-style
// stacking offsets should pass a clone with DiffCalcMode set to true.
func (diffCalc *DifficultyCalculator) CalculateSingle(bMap *beatmap.BeatMap, diff *difficulty.Difficulty) api.Attributes {
	diffObjects := preprocessing.CreateDifficultyObjects(bMap.HitObjects, diff)

	aimSkill := skills.NewAimSkill(diff, true, false)
	aimNoSlidersSkill := skills.NewAimSkill(diff, false, false)
	speedSkill := skills.NewSpeedSkill(diff, false)
	flashlightSkill := skills.NewFlashlightSkill(diff, func() int {
		return len(bMap.HitObjects)
	})
	readingSkill := skills.NewReadingSkill(diff, false)
	sim := newScoreSim(bMap, diff)
	sim.AddFirst(bMap.HitObjects[0])

	for _, o := range diffObjects {
		sim.Add(o, false)

		aimSkill.Process(o)
		aimNoSlidersSkill.Process(o)
		speedSkill.Process(o)
		flashlightSkill.Process(o)
		readingSkill.Process(o)
	}

	return diffCalc.getStars(aimSkill, aimNoSlidersSkill, speedSkill, flashlightSkill, readingSkill, sim, diff)
}

type StepCalculator struct {
	mu       sync.Mutex
	computed atomic.Int64

	diffCalc    *DifficultyCalculator
	diffObjects []*preprocessing.DifficultyObject
	maxIndex    int

	aimSkill          *skills.AimSkill
	aimNoSlidersSkill *skills.AimSkill
	speedSkill        *skills.SpeedSkill
	flashlightSkill   *skills.Flashlight
	readingSkill      *skills.ReadingSkill
	sim               *scoreSimulator
	diff              *difficulty.Difficulty
	stars             []api.Attributes
	modString         string
	computeTime       time.Duration
	loggedCompletion  bool
}

// NewStepCalculator prepares a lazily advanced step SR calculation. The diff is
// cloned and DiffCalcMode is forced to true on the clone, so the caller's
// instance is never modified.
func (diffCalc *DifficultyCalculator) NewStepCalculator(bMap *beatmap.BeatMap, diff *difficulty.Difficulty) api.IStepCalculator {
	started := time.Now()

	calcDiff := diff.Clone()
	calcDiff.DiffCalcMode = true

	modString := diff.GetModStringMasked()
	if modString == "" {
		modString = "NM"
	}
	log.Println("Calculating step SR for mods:", modString)

	diffObjects := preprocessing.CreateDifficultyObjects(bMap.HitObjects, calcDiff)

	calc := &StepCalculator{
		diffCalc:          diffCalc,
		diffObjects:       diffObjects,
		maxIndex:          len(diffObjects),
		aimSkill:          skills.NewAimSkill(calcDiff, true, true),
		aimNoSlidersSkill: skills.NewAimSkill(calcDiff, false, false),
		speedSkill:        skills.NewSpeedSkill(calcDiff, true),
		flashlightSkill: skills.NewFlashlightSkill(calcDiff, func() int {
			return len(bMap.HitObjects) // weird
		}),
		readingSkill: skills.NewReadingSkill(calcDiff, true),
		sim:          newScoreSim(bMap, calcDiff),
		diff:         calcDiff,
		stars:        make([]api.Attributes, len(bMap.HitObjects)),
		modString:    modString,
	}

	calc.sim.AddFirst(bMap.HitObjects[0])
	calc.stars[0] = diffCalc.getStars(calc.aimSkill, calc.aimNoSlidersSkill, calc.speedSkill, calc.flashlightSkill, calc.readingSkill, calc.sim, calcDiff)
	calc.computed.Store(1)
	calc.computeTime = time.Since(started)

	if calc.maxIndex == 0 {
		calc.finish()
	}

	return calc
}

func (calc *StepCalculator) EnsureComputed(index int) {
	if index < 0 {
		index = 0
	}
	if index > calc.maxIndex {
		index = calc.maxIndex
	}

	if index < int(calc.computed.Load()) {
		return
	}

	calc.mu.Lock()
	defer calc.mu.Unlock()

	next := int(calc.computed.Load())
	if next > index {
		return
	}

	started := time.Now()
	for next <= index {
		o := calc.diffObjects[next-1]

		calc.sim.Add(o, false)

		calc.aimSkill.Process(o)
		calc.aimNoSlidersSkill.Process(o)
		calc.speedSkill.Process(o)
		calc.flashlightSkill.Process(o)
		calc.readingSkill.Process(o)

		calc.stars[next] = calc.diffCalc.getStars(calc.aimSkill, calc.aimNoSlidersSkill, calc.speedSkill, calc.flashlightSkill, calc.readingSkill, calc.sim, calc.diff)
		next++
		calc.computed.Store(int64(next))
	}
	calc.computeTime += time.Since(started)

	if next == calc.maxIndex+1 {
		calc.finish()
	}
}

func (calc *StepCalculator) finish() {
	if !calc.loggedCompletion {
		calc.loggedCompletion = true
		log.Printf("Step SR calculations finished for %s! Took %s", calc.modString, calc.computeTime.Truncate(time.Millisecond))
	}

	// The skills and preprocessed objects are only needed while advancing.
	calc.diffObjects = nil
	calc.aimSkill = nil
	calc.aimNoSlidersSkill = nil
	calc.speedSkill = nil
	calc.flashlightSkill = nil
	calc.readingSkill = nil
	calc.sim = nil
	calc.diff = nil
}

func (calc *StepCalculator) Attributes() []api.Attributes {
	computed := int(calc.computed.Load())
	return calc.stars[:computed:computed]
}

// CalculateStep calculates successive star ratings for every part of a beatmap.
// It clones diff and enables DiffCalcMode on the clone, leaving the caller's
// instance unchanged.
func (diffCalc *DifficultyCalculator) CalculateStep(bMap *beatmap.BeatMap, diff *difficulty.Difficulty) []api.Attributes {
	calc := diffCalc.NewStepCalculator(bMap, diff).(*StepCalculator)
	calc.EnsureComputed(calc.maxIndex)
	return calc.Attributes()
}

// CalculateStrainPeaks calculates strain peaks for aim, speed, flashlight and
// reading. Like CalculateSingle, it uses the passed diff as-is: no clone and no
// DiffCalcMode mutation, so stacking offsets follow the caller's DiffCalcMode.
func (diffCalc *DifficultyCalculator) CalculateStrainPeaks(bMap *beatmap.BeatMap, diff *difficulty.Difficulty) api.StrainPeaks {
	diffObjects := preprocessing.CreateDifficultyObjects(bMap.HitObjects, diff)

	aimSkill := skills.NewAimSkill(diff, true, false)
	speedSkill := skills.NewSpeedSkill(diff, false)
	flashlightSkill := skills.NewFlashlightSkill(diff, func() int {
		return 0
	})
	readingSkill := skills.NewReadingSkill(diff, false)

	for _, o := range diffObjects {
		aimSkill.Process(o)
		speedSkill.Process(o)
		flashlightSkill.Process(o)
		readingSkill.Process(o)
	}

	peaks := api.StrainPeaks{
		Aim:        aimSkill.GetCurrentStrainPeaks(),
		Speed:      speedSkill.GetCurrentStrainPeaks(),
		Flashlight: flashlightSkill.GetCurrentStrainPeaks(),
	}
	readingPeaks := readingSkill.GetCurrentStrainPeaks()

	peaks.Total = make([]float64, len(peaks.Aim))

	for i := range peaks.Aim {
		stars := diffCalc.getStarsFromRawValues(peaks.Aim[i], peaks.Aim[i], peaks.Speed[i], peaks.Flashlight[i], readingPeaks[i], len(bMap.HitObjects), diff)
		peaks.Total[i] = stars.Total
	}

	return peaks
}

func (diffCalc *DifficultyCalculator) GetVersion() int {
	return CurrentVersion
}

func (diffCalc *DifficultyCalculator) GetVersionMessage() string {
	return "2026-07-06: https://osu.ppy.sh/home/news/2026-07-03-performance-points-star-rating-updates"
}

func calculateStarRating(basePerformance float64) float64 {
	return math.Cbrt(basePerformance * PerformanceBaseMultiplier)
}
