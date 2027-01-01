package cstats

import (
	"sync"
	"testing"
	"text/template"

	"github.com/wieku/danser-go/app/beatmap"
	"github.com/wieku/danser-go/app/beatmap/difficulty"
	"github.com/wieku/danser-go/app/beatmap/objects"
	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/framework/math/animation"
)

func newTestStatDisplay() *StatDisplay {
	display := &StatDisplay{
		engine:     template.New("engine"),
		statHolder: &StatHolder{stats: make(map[string]any)},
		mtx:        &sync.RWMutex{},
	}

	display.engine.Funcs(templateFuncs)

	return display
}

// newUpdatableStatDisplay builds a display whose holder can survive a full
// StatDisplay.Update: one hit object is enough for updateBTimes.
func newUpdatableStatDisplay(t *testing.T) *StatDisplay {
	t.Helper()

	circle := objects.NewCircle([]string{"0", "0", "1000", "1", "0"})
	if circle == nil {
		t.Fatal("failed to build the test hit object")
	}

	display := newTestStatDisplay()
	display.statHolder = &StatHolder{
		stats: make(map[string]any),
		bMap: &beatmap.BeatMap{
			Timings:    &objects.Timings{},
			HitObjects: []objects.IHitObject{circle},
		},
		diff: difficulty.NewDifficulty(1, 1, 1, 1),
	}

	return display
}

func panicRecover(t *testing.T, name string, fn func()) {
	t.Helper()

	defer func() {
		if r := recover(); r == nil {
			t.Fatalf("%s did not panic", name)
		}
	}()

	fn()
}

func TestLoadDisplaysReleasesLockOnPanicAndKeepsPreviousStats(t *testing.T) {
	orig := settings.Gameplay.Statistics
	t.Cleanup(func() { settings.Gameplay.Statistics = orig })

	display := newTestStatDisplay()
	previous := &Stat{}
	display.stats = []*Stat{previous}

	// A null statistic makes NewStat panic while loadDisplays holds the write lock.
	settings.Gameplay.Statistics = []*settings.Statistic{nil}

	panicRecover(t, "loadDisplays", display.loadDisplays)

	if !display.mtx.TryLock() {
		t.Fatal("mutex remained locked after loadDisplays panicked")
	}
	display.mtx.Unlock()

	if len(display.stats) != 1 || display.stats[0] != previous {
		t.Fatal("previous stats were replaced even though loadDisplays panicked")
	}
}

func TestStatDrawReleasesLockOnPanic(t *testing.T) {
	// A nil compiled template makes refreshText panic while Stat.Draw holds the lock.
	stat := &Stat{
		config: &settings.Statistic{Show: true, Opacity: 1},
		target: make(map[string]any),
		dirty:  true,
		mtx:    &sync.Mutex{},
	}

	panicRecover(t, "Stat.Draw", func() { stat.Draw(nil, 1, 100, 100) })

	if !stat.mtx.TryLock() {
		t.Fatal("stat mutex remained locked after Stat.Draw panicked")
	}
	stat.mtx.Unlock()
}

func TestDrawReleasesDisplayLockOnStatPanic(t *testing.T) {
	stat := &Stat{
		config: &settings.Statistic{Show: true, Opacity: 1},
		target: make(map[string]any),
		dirty:  true,
		mtx:    &sync.Mutex{},
	}

	display := newTestStatDisplay()
	display.stats = []*Stat{stat}

	panicRecover(t, "StatDisplay.Draw", func() { display.Draw(nil, 1, 100, 100) })

	if !display.mtx.TryLock() {
		t.Fatal("display mutex remained locked after StatDisplay.Draw panicked")
	}
	display.mtx.Unlock()
}

func TestUpdateReleasesDisplayLockOnPanic(t *testing.T) {
	display := newUpdatableStatDisplay(t)

	// A nil *Stat makes stat.Update panic inside the loop, which is the only
	// part of Update that was read-locked before this fix. Without a deferred
	// unlock the display mutex stays locked and the next frame deadlocks.
	display.stats = []*Stat{nil}

	panicRecover(t, "StatDisplay.Update", func() { display.Update(0, 0) })

	if !display.mtx.TryLock() {
		t.Fatal("display mutex remained locked after StatDisplay.Update panicked")
	}
	display.mtx.Unlock()

	if !display.statHolder.mu.TryLock() {
		t.Fatal("holder mutex remained locked after StatDisplay.Update panicked")
	}
	display.statHolder.mu.Unlock()
}

func TestLoadDisplaysPanicRollsBackNewCounters(t *testing.T) {
	orig := settings.Gameplay.Statistics
	t.Cleanup(func() { settings.Gameplay.Statistics = orig })

	display := newTestStatDisplay()
	// Pre-seed scoreRoll1 with toStr=false so index 0's scoreRoll1S upgrades an
	// existing counter. Rollback only deletes brand-new counters, so the
	// scoreRoll1S entry and toStr flag survive a later panic only if index 0
	// actually reached registerRollingValue before index 1 panicked.
	existingCounter := &rollingCounter{src: "score", target: "scoreRoll1", decimals: 1, glider: animation.NewTargetGlider(123.0, 1)}
	display.statHolder = &StatHolder{stats: map[string]any{
		"score":      123.0,
		"scoreRoll1": 123.0,
	}}
	display.counterMap = map[string]*rollingCounter{
		"scoreRoll1": existingCounter,
	}

	previous := &Stat{}
	display.stats = []*Stat{previous}

	settings.Gameplay.Statistics = []*settings.Statistic{
		{Show: true, Template: "{{.scoreRoll0}} {{.scoreRoll1S}}", Size: 14, Anchor: "TopLeft", Align: "Centre"},
		nil,
	}

	panicRecover(t, "loadDisplays", display.loadDisplays)

	if !display.mtx.TryLock() {
		t.Fatal("display mutex remained locked after loadDisplays panicked")
	}
	display.mtx.Unlock()

	if !display.statHolder.mu.TryLock() {
		t.Fatal("holder mutex remained locked after loadDisplays panicked")
	}
	display.statHolder.mu.Unlock()

	if existingCounter.toStr {
		t.Fatal("panic rollback did not restore pre-existing scoreRoll1.toStr to false")
	}
	if _, ok := display.statHolder.stats["scoreRoll1S"]; ok {
		t.Fatal("panic rollback did not remove newly added scoreRoll1S from holder stats")
	}

	// Both the new scoreRoll0 counter and the in-place upgrade of scoreRoll1
	// to scoreRoll1S must be rolled back, leaving only the pre-existing entries.
	if len(display.counterMap) != 1 || display.counterMap["scoreRoll1"] != existingCounter {
		t.Fatalf("counterMap after panic = %v, want only pre-existing scoreRoll1", display.counterMap)
	}
	if len(display.stats) != 1 || display.stats[0] != previous {
		t.Fatal("previous stats were replaced even though loadDisplays panicked")
	}
	if len(display.statHolder.stats) != 2 ||
		display.statHolder.stats["score"] != 123.0 ||
		display.statHolder.stats["scoreRoll1"] != 123.0 {
		t.Fatalf("holder stats after panic = %v, want only previous entries", display.statHolder.stats)
	}
	if _, ok := display.statHolder.stats["scoreRoll0"]; ok {
		t.Fatal("holder stats still contain rolled-back scoreRoll0")
	}
}

func TestUpdateHandlesEmptyHitObjects(t *testing.T) {
	display := newUpdatableStatDisplay(t)
	display.statHolder.bMap.HitObjects = nil

	display.Update(0, 0)
}

// StatHolder values are written from the main thread while the settings reload
// listener rebuilds the displays on the file watcher goroutine. Update must not
// race with those setters.
func TestStatHolderSettersDoNotRaceWithUpdate(t *testing.T) {
	display := newUpdatableStatDisplay(t)
	holder := display.statHolder

	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			holder.SetHP(float64(i) / 200)
			holder.SetUsername("player")
			holder.AddClick(float64(i))
		}
	}()

	for i := 0; i < 200; i++ {
		display.Update(float64(i), float64(i))
	}

	wg.Wait()
}
