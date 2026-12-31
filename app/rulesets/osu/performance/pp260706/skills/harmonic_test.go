package skills

import (
	"math"
	"reflect"
	"slices"
	"testing"

	"github.com/wieku/danser-go/app/beatmap/difficulty"
	"github.com/wieku/danser-go/framework/math/mutils"
)

func referenceHarmonicDifficulty(difficultiesNonZero []float64, scale, exponent float64, transform func(int, float64) float64) (float64, float64) {
	if len(difficultiesNonZero) == 0 {
		return 0, 0
	}

	diffValue := 0.0
	noteWeightSum := 0.0
	difficulties := slices.Clone(difficultiesNonZero)

	if transform != nil {
		for i := range difficulties {
			difficulties[i] = transform(i, difficulties[i])
		}
	}

	slices.Sort(difficulties)

	for i := range difficulties {
		note := difficulties[len(difficulties)-1-i]
		if note == 0 {
			break
		}

		weight := (1 + (scale / (1 + float64(i)))) / (math.Pow(float64(i), exponent) + 1 + (scale / (1 + float64(i))))
		noteWeightSum += weight
		diffValue += note * weight
	}

	return diffValue, noteWeightSum
}

func assertHarmonicMatchesReference(t *testing.T, skill *Harmonic, transform func(int, float64) float64, step int) {
	t.Helper()

	want, wantSum := referenceHarmonicDifficulty(skill.difficultiesNonZero, skill.HarmonicScale, skill.DecayExponent, transform)
	got := skill.defaultDifficulty()

	if math.Float64bits(got) != math.Float64bits(want) || math.Float64bits(skill.NoteWeightSum) != math.Float64bits(wantSum) {
		t.Fatalf("step %d: defaultDifficulty() = %.17g (sum %.17g), want %.17g (sum %.17g)", step, got, skill.NoteWeightSum, want, wantSum)
	}
}

func TestHarmonicDefaultDifficultyMatchesReference(t *testing.T) {
	for _, tc := range []struct {
		name      string
		values    []float64
		scale     float64
		exponent  float64
		transform func(int, float64) float64
	}{
		{
			name:     "incremental ascending values",
			values:   []float64{0.1, 0.5, 0.2, 1.7, 0.9, 0.2, 2.4},
			scale:    1.0,
			exponent: 0.9,
		},
		{
			name:     "custom scale and exponent",
			values:   []float64{3, 2, 1, 0, 4, 5, 1.5},
			scale:    2.0,
			exponent: 1.1,
		},
		{
			name:     "with transformation",
			values:   []float64{0, 0.5, 1, 2, 3},
			scale:    1.0,
			exponent: 0.9,
			transform: func(index int, value float64) float64 {
				if index < 3 {
					return value * 0.5
				}

				return value
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			skill := &Harmonic{
				HarmonicScale:                 tc.scale,
				DecayExponent:                 tc.exponent,
				ApplyDifficultyTransformation: tc.transform,
				diff:                          difficulty.NewDifficulty(5, 5, 5, 5),
			}

			for i, v := range tc.values {
				if v > 0 {
					skill.difficultiesNonZero = append(skill.difficultiesNonZero, v)
				}

				assertHarmonicMatchesReference(t, skill, tc.transform, i)
			}
		})
	}
}

func TestHarmonicTransformChangeRebuilds(t *testing.T) {
	factor := 0.5
	transform := func(index int, value float64) float64 {
		if index < 3 {
			return value * factor
		}

		return value
	}

	skill := &Harmonic{
		HarmonicScale:                 1,
		DecayExponent:                 0.9,
		ApplyDifficultyTransformation: transform,
		diff:                          difficulty.NewDifficulty(5, 5, 5, 5),
	}

	for i, value := range []float64{1, 2, 3, 4} {
		skill.difficultiesNonZero = append(skill.difficultiesNonZero, value)
		assertHarmonicMatchesReference(t, skill, transform, i)
	}

	factor = 0.25
	skill.transformDirty = true
	assertHarmonicMatchesReference(t, skill, transform, 4)
	assertHarmonicMatchesReference(t, skill, transform, 5)
}

func TestHarmonicBatchRebuildMatchesReference(t *testing.T) {
	transform := func(index int, value float64) float64 {
		if index < 600 {
			return value * 0.5
		}

		return value
	}

	skill := &Harmonic{
		HarmonicScale:                 1,
		DecayExponent:                 0.9,
		ApplyDifficultyTransformation: transform,
		diff:                          difficulty.NewDifficulty(5, 5, 5, 5),
	}

	value := func(i int) float64 {
		return 0.1 + math.Mod(float64(i)*7.31, 5.0)
	}

	step := 0
	for i := range 8 {
		skill.difficultiesNonZero = append(skill.difficultiesNonZero, value(i))
		assertHarmonicMatchesReference(t, skill, transform, step)
		step++
	}

	large := make([]float64, 0, 1100)
	for i := 8; i < 1108; i++ {
		large = append(large, value(i))
	}
	skill.difficultiesNonZero = append(skill.difficultiesNonZero, large...)
	assertHarmonicMatchesReference(t, skill, transform, step)
	step++

	for i := 1108; i < 1112; i++ {
		skill.difficultiesNonZero = append(skill.difficultiesNonZero, value(i))
		assertHarmonicMatchesReference(t, skill, transform, step)
		step++
	}
}

func TestReadingDifficultyTransformationMatchesLegacy(t *testing.T) {
	skill := &ReadingSkill{reducedNoteCount: 37}

	for i := range 100 {
		value := 0.1 + float64(i)*0.7
		want := value

		if i < skill.reducedNoteCount {
			scale := math.Log10(mutils.Lerp(1.0, 10.0, mutils.Clamp(float64(i)/float64(skill.reducedNoteCount), 0.0, 1.0)))
			want *= mutils.Lerp(0.0, 1.0, scale)
		}

		got := skill.transformDifficulty(i, value)
		if math.Float64bits(got) != math.Float64bits(want) {
			t.Fatalf("index %d: transformDifficulty() = %.17g, want %.17g", i, got, want)
		}
	}
}

func TestHarmonicSortState(t *testing.T) {
	skill := &Harmonic{HarmonicScale: 1, DecayExponent: 0.9}
	for _, v := range []float64{3, 1, 4, 1, 5, 9, 2} {
		skill.difficultiesNonZero = append(skill.difficultiesNonZero, v)
		skill.defaultDifficulty()
	}
	want := slices.Clone(skill.difficultiesNonZero)
	slices.Sort(want)
	if !reflect.DeepEqual(skill.sortedDifficulties, want) {
		t.Fatalf("sortedDifficulties = %v, want %v", skill.sortedDifficulties, want)
	}
}
