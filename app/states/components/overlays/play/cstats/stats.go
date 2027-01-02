package cstats

import (
	"fmt"
	"github.com/spf13/cast"
	"github.com/wieku/danser-go/app/beatmap"
	"github.com/wieku/danser-go/app/beatmap/difficulty"
	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/framework/graphics/batch"
	"github.com/wieku/danser-go/framework/math/animation"
	"log"
	"math"
	"strconv"
	"sync"
	"text/template"
)

type StatDisplay struct {
	engine     *template.Template
	stats      []*Stat
	statHolder *StatHolder

	counterMap map[string]*rollingCounter
	lastTime   int64

	mtx       *sync.RWMutex // To not risk a crash during settings reload
	closed    bool
	closeOnce sync.Once
}

// activeDisplays tracks live displays so settings reloads fan out to them from
// a single registered listener instead of retaining closed displays forever.
var activeDisplays = struct {
	sync.Mutex
	m          map[*StatDisplay]struct{}
	registered bool
}{m: make(map[*StatDisplay]struct{})}

type rollingCounter struct {
	src, target string
	toStr       bool
	decimals    int
	prevValue   float64
	glider      *animation.TargetGlider
}

func NewStatDisplay(bMap *beatmap.BeatMap, diff *difficulty.Difficulty) *StatDisplay {
	display := &StatDisplay{
		engine:     template.New("engine"),
		statHolder: NewStatHolder(bMap, diff),
		counterMap: make(map[string]*rollingCounter),
		lastTime:   math.MinInt64,
		mtx:        &sync.RWMutex{},
	}

	display.engine.Funcs(templateFuncs)

	// Register before the initial load so a concurrent settings reload cannot
	// slip through the window between loadDisplays and registration. Unregister
	// if initial load panics so the half-constructed display does not leak.
	registerStatDisplay(display)
	initDone := false
	defer func() {
		if !initDone {
			display.Close()
		}
	}()

	display.loadDisplays()
	initDone = true

	return display
}

func registerStatDisplay(display *StatDisplay) {
	if display == nil {
		return
	}

	needListener := false
	activeDisplays.Lock()
	if _, exists := activeDisplays.m[display]; !exists {
		activeDisplays.m[display] = struct{}{}
		if !activeDisplays.registered {
			activeDisplays.registered = true
			needListener = true
		}
	}
	activeDisplays.Unlock()

	// Register outside activeDisplays.Lock() to avoid activeDisplays -> listenersMu
	// lock ordering nesting.
	if needListener {
		settings.AddReloadListener(reloadActiveStatDisplays)
	}
}

func reloadActiveStatDisplays() {
	activeDisplays.Lock()
	displays := make([]*StatDisplay, 0, len(activeDisplays.m))
	for display := range activeDisplays.m {
		if display != nil {
			displays = append(displays, display)
		}
	}
	activeDisplays.Unlock()

	// Reload outside the registry lock so displays can close concurrently and
	// one failing display does not stop the others from updating.
	for _, display := range displays {
		func(d *StatDisplay) {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("cstats: failed to reload stat display: %v", r)
				}
			}()
			d.loadDisplays()
		}(display)
	}
}

// Close unregisters the display from settings reload fan-out. It is idempotent
// and safe to call on a nil receiver.
func (statDisplay *StatDisplay) Close() {
	if statDisplay == nil {
		return
	}

	statDisplay.closeOnce.Do(func() {
		activeDisplays.Lock()
		delete(activeDisplays.m, statDisplay)
		activeDisplays.Unlock()

		statDisplay.mtx.Lock()
		statDisplay.closed = true
		statDisplay.mtx.Unlock()
	})
}

type prevCounterState struct {
	toStr      bool
	hadStrStat bool
}

func (statDisplay *StatDisplay) loadDisplays() {
	statDisplay.mtx.Lock()
	defer statDisplay.mtx.Unlock()

	if statDisplay.closed {
		return
	}

	previousCounters := make(map[string]prevCounterState, len(statDisplay.counterMap))
	if holder := statDisplay.statHolder; holder != nil {
		holder.mu.Lock()
		for name, c := range statDisplay.counterMap {
			_, hadStr := holder.stats[name+"S"]
			previousCounters[name] = prevCounterState{
				toStr:      c != nil && c.toStr,
				hadStrStat: hadStr,
			}
		}
		holder.mu.Unlock()
	} else {
		for name, c := range statDisplay.counterMap {
			previousCounters[name] = prevCounterState{
				toStr: c != nil && c.toStr,
			}
		}
	}

	stats := make([]*Stat, 0, len(settings.Gameplay.Statistics))
	applied := false
	defer func() {
		if applied {
			return
		}

		holder := statDisplay.statHolder
		if holder == nil {
			return
		}

		// NewStat registers or upgrades rolling counters while compiling, so a
		// panic part way through the list must leave neither new counters nor
		// upgraded string counter entries behind.
		holder.mu.Lock()
		for name, c := range statDisplay.counterMap {
			prev, existed := previousCounters[name]
			if existed {
				if c != nil {
					c.toStr = prev.toStr
				}
				if !prev.hadStrStat {
					delete(holder.stats, name+"S")
				}
				continue
			}

			delete(statDisplay.counterMap, name)
			delete(holder.stats, name)
			delete(holder.stats, name+"S")
		}
		holder.mu.Unlock()
	}()

	for i, c := range settings.Gameplay.Statistics {
		stat := NewStat(statDisplay, c, statDisplay.engine.New(strconv.Itoa(i)))

		if stat != nil {
			stats = append(stats, stat)
		}
	}

	statDisplay.stats = stats
	applied = true
}

func (statDisplay *StatDisplay) GetStatHolder() *StatHolder {
	return statDisplay.statHolder
}

func (statDisplay *StatDisplay) Update(audioTime, normalTime float64) {
	statDisplay.mtx.RLock()
	defer statDisplay.mtx.RUnlock()

	// The holder map is also written by the main thread (score updates) and by
	// registerRollingValue on the settings reload goroutine, so hold its lock for
	// the whole update. Lock order is always display.mtx -> holder.mu.
	holder := statDisplay.statHolder
	holder.mu.Lock()
	defer holder.mu.Unlock()

	holder.updateBPMLocked()
	holder.updateTimeLocked(audioTime)

	statDisplay.updateRolling(normalTime)
	statDisplay.updateBTimes(audioTime)

	for _, stat := range statDisplay.stats {
		stat.Update(holder.stats)
	}
}

func (statDisplay *StatDisplay) updateRolling(time float64) {
	for _, counter := range statDisplay.counterMap {
		counter.glider.SetValue(cast.ToFloat64(statDisplay.statHolder.stats[counter.src]), false)
		counter.glider.Update(time)

		statDisplay.statHolder.stats[counter.target] = counter.glider.GetValue()

		if counter.toStr && counter.prevValue != counter.glider.GetValue() {
			statDisplay.statHolder.stats[counter.target+"S"] = fmt.Sprintf("%.*f", counter.decimals, counter.glider.GetValue())
		}

		counter.prevValue = counter.glider.GetValue()
	}
}

func (statDisplay *StatDisplay) updateBTimes(time float64) {
	hitObjects := statDisplay.statHolder.bMap.HitObjects
	if len(hitObjects) == 0 {
		return
	}

	startTime := hitObjects[0].GetStartTime()
	endTime := hitObjects[len(hitObjects)-1].GetEndTime()

	currentTime := int64(math.Floor((time - startTime) / 1000))

	statDisplay.statHolder.stats["timeFromStart"] = currentTime

	if statDisplay.lastTime != currentTime {
		statDisplay.statHolder.stats["timeToEnd"] = max(0, int64(math.Floor((endTime-time)/1000)))
		statDisplay.lastTime = currentTime
	}
}

func (statDisplay *StatDisplay) registerRollingValue(field string, decimals int, toStr bool) {
	rollingName := field + "Roll" + strconv.Itoa(decimals)

	holder := statDisplay.statHolder
	holder.mu.Lock()
	defer holder.mu.Unlock()

	counter, ok := statDisplay.counterMap[rollingName]

	if !ok {
		counter = &rollingCounter{
			src:       field,
			target:    rollingName,
			prevValue: cast.ToFloat64(holder.stats[field]),
			decimals:  decimals,
			glider:    animation.NewTargetGlider(cast.ToFloat64(holder.stats[field]), decimals),
		}

		statDisplay.counterMap[rollingName] = counter
		holder.stats[rollingName] = counter.glider.GetValue()
	}

	if !counter.toStr && toStr {
		counter.toStr = toStr

		holder.stats[rollingName+"S"] = fmt.Sprintf("%.*f", decimals, counter.glider.GetValue())
	}
}

func (statDisplay *StatDisplay) Draw(batch *batch.QuadBatch, alpha float64, sclWidth, sclHeight float64) {
	statDisplay.mtx.RLock()
	defer statDisplay.mtx.RUnlock()

	for _, stat := range statDisplay.stats {
		stat.Draw(batch, alpha, sclWidth, sclHeight)
	}
}
