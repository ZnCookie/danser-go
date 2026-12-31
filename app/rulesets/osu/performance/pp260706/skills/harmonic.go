package skills

import (
	"math"
	"slices"
	"sort"

	"github.com/wieku/danser-go/app/beatmap/difficulty"
	"github.com/wieku/danser-go/app/rulesets/osu/performance/pp260706/preprocessing"
	"github.com/wieku/danser-go/app/rulesets/osu/performance/putils"
)

type Harmonic struct {
	NoteWeightSum float64

	HarmonicScale float64

	DecayExponent float64

	// Delegate to calculate strain value of skill
	DifficultyOf func(obj *preprocessing.DifficultyObject) float64
	PostProcess  func(obj *preprocessing.DifficultyObject, strain, diffValue float64)

	// Delegate to decay recorded strains when reconstructing graph peaks.
	StrainDecay func(ms float64) float64

	// ApplyDifficultyTransformation transforms a difficulty value using its
	// original insertion index. It is applied before values are sorted.
	ApplyDifficultyTransformation func(index int, value float64) float64

	difficulties        []timedStrain
	difficultiesNonZero []float64

	sortedDifficulties []float64
	difficultyWeights  []float64
	noteWeightSums     []float64
	transformDirty     bool

	diffStrains *putils.LogisticSum

	difficulty float64

	diff *difficulty.Difficulty

	stepCalc bool
}

func NewHarmonic(d *difficulty.Difficulty, stepCalc bool) *Harmonic {
	skill := &Harmonic{
		HarmonicScale: 1.0,
		DecayExponent: 0.9,

		difficulties:        make([]timedStrain, 0),
		difficultiesNonZero: make([]float64, 0),
		diff:                d,
		stepCalc:            stepCalc,
	}

	skill.diffStrains = putils.NewLogisticSum(stepCalc,
		0.88,
		10,
		1.1,
		func(previous, current float64) bool {
			return previous != current
		},
		func(strains []float64) float64 {
			if skill.NoteWeightSum == 0 {
				return 0
			}

			return skill.DifficultyValue() / skill.NoteWeightSum
		},
	)

	return skill
}

// Processes given DifficultyObject
func (skill *Harmonic) Process(current *preprocessing.DifficultyObject) {
	currentDiff := skill.DifficultyOf(current)

	skill.difficulties = append(skill.difficulties, timedStrain{value: currentDiff, startTime: current.StartTime})
	if currentDiff > 0 {
		skill.difficultiesNonZero = append(skill.difficultiesNonZero, currentDiff)
	}

	skill.diffStrains.AddStrain(currentDiff)

	if !skill.stepCalc {
		return
	}

	skill.difficulty = skill.defaultDifficulty()

	if skill.NoteWeightSum == 0 {
		skill.diffStrains.ProcessLastStrain(0)
	} else {
		skill.diffStrains.ProcessLastStrain(skill.difficulty / skill.NoteWeightSum)
	}

	if skill.PostProcess != nil {
		skill.PostProcess(current, currentDiff, skill.difficulty)
	}
}

func (skill *Harmonic) defaultDifficulty() float64 {
	n := len(skill.difficultiesNonZero)
	if n == 0 {
		return 0
	}

	skill.ensureDifficultyWeights(n)

	existing := len(skill.sortedDifficulties)
	if skill.transformDirty || existing == 0 || n-existing > harmonicBatchInsertThreshold {
		skill.rebuildSortedDifficulties()
	} else {
		for i := existing; i < n; i++ {
			value := skill.difficultiesNonZero[i]
			if skill.ApplyDifficultyTransformation != nil {
				value = skill.ApplyDifficultyTransformation(i, value)
			}

			skill.insertSortedDifficulty(value)
		}
	}

	firstNonZero := 0
	for firstNonZero < n && skill.sortedDifficulties[firstNonZero] == 0 {
		firstNonZero++
	}

	count := n - firstNonZero
	skill.NoteWeightSum = skill.noteWeightSums[count]

	diffValue := 0.0
	for i := 0; i < count; i++ {
		diffValue += skill.sortedDifficulties[n-1-i] * skill.difficultyWeights[i]
	}

	return diffValue
}

// harmonicBatchInsertThreshold caps how many values are inserted into the
// sorted cache one at a time. Larger batches are cheaper to rebuild and sort,
// especially for one-shot calculations that supply every value at once.
const harmonicBatchInsertThreshold = 1024

func (skill *Harmonic) rebuildSortedDifficulties() {
	skill.sortedDifficulties = append(skill.sortedDifficulties[:0], skill.difficultiesNonZero...)

	if skill.ApplyDifficultyTransformation != nil {
		for i := range skill.sortedDifficulties {
			skill.sortedDifficulties[i] = skill.ApplyDifficultyTransformation(i, skill.sortedDifficulties[i])
		}
	}

	slices.Sort(skill.sortedDifficulties)
	skill.transformDirty = false
}

func (skill *Harmonic) ensureDifficultyWeights(n int) {
	if len(skill.noteWeightSums) == 0 {
		skill.noteWeightSums = append(skill.noteWeightSums, 0)
	}

	for len(skill.difficultyWeights) < n {
		i := len(skill.difficultyWeights)
		weight := (1 + (skill.HarmonicScale / (1 + float64(i)))) / (math.Pow(float64(i), skill.DecayExponent) + 1 + (skill.HarmonicScale / (1 + float64(i))))

		skill.difficultyWeights = append(skill.difficultyWeights, weight)
		skill.noteWeightSums = append(skill.noteWeightSums, skill.noteWeightSums[len(skill.noteWeightSums)-1]+weight)
	}
}

func (skill *Harmonic) insertSortedDifficulty(value float64) {
	index := sort.Search(len(skill.sortedDifficulties), func(i int) bool {
		return skill.sortedDifficulties[i] >= value
	})

	skill.sortedDifficulties = append(skill.sortedDifficulties, 0)
	copy(skill.sortedDifficulties[index+1:], skill.sortedDifficulties[index:])
	skill.sortedDifficulties[index] = value
}

func (skill *Harmonic) GetCurrentStrainPeaks() []float64 {
	return getStrainPeaks(skill.difficulties, skill.StrainDecay)
}

func (skill *Harmonic) DifficultyValue() float64 {
	if skill.stepCalc {
		return skill.difficulty
	}

	return skill.defaultDifficulty()
}

func (skill *Harmonic) CountTopWeightedStrains() float64 {
	return skill.diffStrains.GetValue()
}

func HarmonicDifficultyToPerformance(difficulty float64) float64 {
	return 4.0 * math.Pow(difficulty, 3.0)
}
