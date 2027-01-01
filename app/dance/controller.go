package dance

import (
	"strings"

	"github.com/wieku/danser-go/app/beatmap"
	"github.com/wieku/danser-go/app/beatmap/objects"
	"github.com/wieku/danser-go/app/dance/movers"
	"github.com/wieku/danser-go/app/dance/schedulers"
	"github.com/wieku/danser-go/app/dance/spinners"
	"github.com/wieku/danser-go/app/dance/utils"
	"github.com/wieku/danser-go/app/graphics"
	"github.com/wieku/danser-go/app/settings"
)

type Controller interface {
	SetBeatMap(beatMap *beatmap.BeatMap)
	InitCursors()
	Update(time float64, delta float64)
	GetCursors() []*graphics.Cursor
}

type GenericController struct {
	bMap       *beatmap.BeatMap
	cursors    []*graphics.Cursor
	schedulers []schedulers.Scheduler
}

func NewGenericController() Controller {
	return &GenericController{}
}

func (controller *GenericController) SetBeatMap(beatMap *beatmap.BeatMap) {
	controller.bMap = beatMap
}

func (controller *GenericController) InitCursors() {
	tag := normalizeTag()

	controller.cursors = make([]*graphics.Cursor, tag)
	controller.schedulers = make([]schedulers.Scheduler, tag)

	counter := make(map[string]int)

	// Mover initialization
	for i := range controller.cursors {
		controller.cursors[i] = graphics.NewCursor()

		mover := cursorMoverName(i)

		moverCtor, mName := movers.GetMoverCtorByName(mover)

		controller.schedulers[i] = schedulers.NewGenericScheduler(moverCtor, i, counter[mName])

		counter[mName]++
	}

	queue := controller.bMap.GetObjectsCopy()

	// Convert retarded (0 length / 0ms) sliders to pseudo-circles
	for i := range queue {
		if s, ok := queue[i].(*objects.Slider); ok && s.IsRetarded() {
			queue = utils.PreprocessQueue(i, queue, true)
		}
	}

	// Convert sliders to pseudo-circles for tag cursors
	if !settings.CursorDance.ComboTag && !settings.CursorDance.Battle &&
		settings.CursorDance.TAGSliderDance && tag > 1 {
		for i := range queue {
			queue = utils.PreprocessQueue(i, queue, true)
		}
	}

	if !settings.CursorDance.Resolve2BAfterTAG {
		queue = utils.Solve2B(queue)
	}

	queues := cursorQueues(queue, tag)

	//Initialize spinner movers
	for i := range controller.cursors {
		spinMover := settings.CursorDance.SpinnerAt(i).Mover

		controller.schedulers[i].Init(queues[i], controller.bMap.Diff, controller.cursors[i], spinners.GetMoverCtorByName(spinMover), true)
	}
}

// normalizeTag clamps TAG to at least one cursor so non-positive -tag values
// cannot cause modulo-by-zero or negative slice lengths, and keeps settings.TAG
// consistent with the number of cursors created.
func normalizeTag() int {
	if settings.TAG < 1 {
		settings.TAG = 1
	}

	return settings.TAG
}

// cursorQueues distributes objects across tag per-cursor queues for InitCursors.
func cursorQueues(queue []objects.IHitObject, tag int) [][]objects.IHitObject {
	if tag < 1 {
		tag = 1
	}

	queues := make([][]objects.IHitObject, tag)

	// If DoSpinnersTogether is true with tag mode, allow all tag cursors to spin the same spinner with different movers
	for j, o := range queue {
		_, isSpinner := o.(*objects.Spinner)

		if (isSpinner && settings.CursorDance.DoSpinnersTogether) || settings.CursorDance.Battle {
			for i := range queues {
				queues[i] = append(queues[i], o)
			}
		} else if settings.CursorDance.ComboTag {
			i := (int(o.GetComboSet())%tag + tag) % tag
			queues[i] = append(queues[i], o)
		} else {
			i := j % tag
			queues[i] = append(queues[i], o)
		}
	}

	return queues
}

// cursorMoverName returns the mover configured for the given cursor index,
// falling back to the default mover when the list is empty or the entry is
// null (a hand-edited config must not crash before the schedulers run).
func cursorMoverName(index int) string {
	return strings.ToLower(settings.CursorDance.MoverAt(index).Mover)
}

func (controller *GenericController) Update(time float64, delta float64) {
	for i := range controller.cursors {
		controller.schedulers[i].Update(time)
		controller.cursors[i].Update(delta)

		controller.cursors[i].LeftButton = controller.cursors[i].LeftKey || controller.cursors[i].LeftMouse
		controller.cursors[i].RightButton = controller.cursors[i].RightKey || controller.cursors[i].RightMouse
	}
}

func (controller *GenericController) GetCursors() []*graphics.Cursor {
	return controller.cursors
}
