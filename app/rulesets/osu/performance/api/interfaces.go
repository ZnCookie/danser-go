package api

import (
	"github.com/wieku/danser-go/app/beatmap"
	"github.com/wieku/danser-go/app/beatmap/difficulty"
)

type IDifficultyCalculator interface {
	// CalculateSingle computes the final difficulty attributes using the passed
	// diff as-is: implementations must not clone it or modify DiffCalcMode, so
	// stacking offsets follow the caller's DiffCalcMode. Callers wanting
	// lazer-style stacking offsets should pass a clone with DiffCalcMode set
	// to true.
	CalculateSingle(bMap *beatmap.BeatMap, diff *difficulty.Difficulty) Attributes

	// CalculateStep calculates successive star ratings for every part of a beatmap.
	// It must not modify the caller's diff. Some implementations clone diff and
	// force DiffCalcMode on the clone, so results may differ from CalculateSingle
	// on beatmaps with visible stacking when the caller passes DiffCalcMode false.
	CalculateStep(bMap *beatmap.BeatMap, diff *difficulty.Difficulty) []Attributes

	// CalculateStrainPeaks behaves like CalculateSingle regarding diff ownership:
	// it uses the passed diff as-is without cloning or forcing DiffCalcMode.
	CalculateStrainPeaks(bMap *beatmap.BeatMap, diff *difficulty.Difficulty) StrainPeaks

	GetVersion() int
	GetVersionMessage() string
}

// IStepCalculator computes successive star ratings incrementally on demand.
type IStepCalculator interface {
	// EnsureComputed ensures attributes up to and including index are available.
	// It is safe for concurrent use.
	EnsureComputed(index int)

	// Attributes returns the attributes computed so far. The returned slice is a
	// read-only view that remains safe while EnsureComputed advances concurrently.
	Attributes() []Attributes
}

// IStepDifficultyCalculator is implemented by difficulty calculators that can
// defer step attribute calculation instead of computing every object upfront.
type IStepDifficultyCalculator interface {
	// NewStepCalculator creates a lazily advanced calculator. The returned
	// calculator is safe for concurrent use. The diff is cloned internally with
	// DiffCalcMode forced to true, so the caller's instance is never modified.
	NewStepCalculator(bMap *beatmap.BeatMap, diff *difficulty.Difficulty) IStepCalculator
}

type IPerformanceCalculator interface {
	Calculate(attribs Attributes, score PerfScore, diff *difficulty.Difficulty) PPv2Results
}
