package cstats

import (
	"strings"
	"testing"

	"github.com/wieku/danser-go/app/beatmap"
	"github.com/wieku/danser-go/app/beatmap/difficulty"
	"github.com/wieku/danser-go/app/beatmap/objects"
	"github.com/wieku/danser-go/app/settings"
)

// isolateActiveDisplays gives a test its own registry map without touching
// activeDisplays.registered: the single global settings listener must never be
// registered a second time within the same test process.
func isolateActiveDisplays(t *testing.T) {
	t.Helper()

	activeDisplays.Lock()
	saved := activeDisplays.m
	activeDisplays.m = make(map[*StatDisplay]struct{})
	activeDisplays.Unlock()

	t.Cleanup(func() {
		activeDisplays.Lock()
		activeDisplays.m = saved
		activeDisplays.Unlock()
	})
}

func newDisplayTestMap() (*beatmap.BeatMap, *difficulty.Difficulty) {
	circle := objects.NewCircle([]string{"0", "0", "1000", "1", "0"})

	bMap := &beatmap.BeatMap{
		Timings:    &objects.Timings{},
		HitObjects: []objects.IHitObject{circle},
	}

	return bMap, difficulty.NewDifficulty(1, 1, 1, 1)
}

func hasActiveDisplay(d *StatDisplay) bool {
	activeDisplays.Lock()
	defer activeDisplays.Unlock()
	_, ok := activeDisplays.m[d]
	return ok
}

func TestStatDisplayReloadFanOutSkipsClosedDisplays(t *testing.T) {
	origStats := settings.Gameplay.Statistics
	t.Cleanup(func() { settings.Gameplay.Statistics = origStats })

	isolateActiveDisplays(t)

	settings.Gameplay.Statistics = []*settings.Statistic{
		{Show: true, Template: "A:{{.score}}", Size: 14, Anchor: "TopLeft", Align: "Centre"},
	}

	bMap, diff := newDisplayTestMap()
	d1 := NewStatDisplay(bMap, diff)
	d2 := NewStatDisplay(bMap, diff)
	t.Cleanup(func() {
		d1.Close()
		d2.Close()
	})

	activeDisplays.Lock()
	registered := activeDisplays.registered
	activeDisplays.Unlock()
	if !registered {
		t.Fatal("NewStatDisplay did not register the global reload fan-out listener")
	}

	if !hasActiveDisplay(d1) || !hasActiveDisplay(d2) {
		t.Fatal("new displays missing from activeDisplays")
	}

	d1StatBefore := d1.stats[0]

	// Close must be idempotent and nil-safe.
	d1.Close()
	d1.Close()
	var nilDisplay *StatDisplay
	nilDisplay.Close()

	if hasActiveDisplay(d1) {
		t.Fatal("closed display still present in activeDisplays")
	}
	if !hasActiveDisplay(d2) {
		t.Fatal("open display removed from activeDisplays by another Close")
	}

	settings.Gameplay.Statistics = []*settings.Statistic{
		{Show: true, Template: "B:{{.scoreRoll2}}", Size: 14, Anchor: "TopLeft", Align: "Centre"},
	}

	reloadActiveStatDisplays()

	if len(d2.stats) != 1 || len(d2.stats[0].generatedText) == 0 || !strings.HasPrefix(d2.stats[0].generatedText[0], "B:") {
		t.Fatalf("open display was not reloaded: %+v", d2.stats)
	}
	if _, ok := d2.counterMap["scoreRoll2"]; !ok {
		t.Fatal("open display did not register new rolling counter on reload")
	}

	if len(d1.stats) != 1 || d1.stats[0] != d1StatBefore {
		t.Fatal("closed display reloaded after Close")
	}
	if _, ok := d1.counterMap["scoreRoll2"]; ok {
		t.Fatal("closed display gained rolling counter after Close")
	}

	d2.Close()
	if hasActiveDisplay(d2) || hasActiveDisplay(d1) {
		t.Fatal("activeDisplays still contains closed displays")
	}
}

func TestReloadActiveStatDisplaysRecoversPerDisplay(t *testing.T) {
	origStats := settings.Gameplay.Statistics
	t.Cleanup(func() { settings.Gameplay.Statistics = origStats })

	isolateActiveDisplays(t)

	bad := newTestStatDisplay()
	bad.mtx = nil // force loadDisplays to panic on lock acquisition

	good := newTestStatDisplay()

	// Duplicate registration must not add the same display twice, and nil map
	// entries must be ignored by the fan-out.
	registerStatDisplay(good)
	registerStatDisplay(good)

	activeDisplays.Lock()
	activeDisplays.m[bad] = struct{}{}
	activeDisplays.m[nil] = struct{}{}
	count := len(activeDisplays.m)
	activeDisplays.Unlock()

	if count != 3 {
		t.Fatalf("activeDisplays size = %d, want 3 (good once, bad, nil)", count)
	}

	settings.Gameplay.Statistics = []*settings.Statistic{
		{Show: true, Template: "ok", Size: 14, Anchor: "TopLeft", Align: "Centre"},
	}

	// Must not propagate bad's panic and must still reload good.
	reloadActiveStatDisplays()

	if len(good.stats) != 1 || len(good.stats[0].generatedText) == 0 || good.stats[0].generatedText[0] != "ok" {
		t.Fatalf("good display was not reloaded after bad display panicked: %+v", good.stats)
	}
}

func TestCompileFailedRollingStatLeavesNoOrphanCounters(t *testing.T) {
	origStats := settings.Gameplay.Statistics
	t.Cleanup(func() { settings.Gameplay.Statistics = origStats })

	display := newTestStatDisplay()
	display.counterMap = make(map[string]*rollingCounter)
	display.statHolder.stats["score"] = 100.0
	display.registerRollingValue("score", 1, true)

	settings.Gameplay.Statistics = []*settings.Statistic{
		{Show: true, Template: "{{.score}}", Size: 14, Anchor: "TopLeft", Align: "Centre"},
		{Show: true, Template: "{{.scoreRoll2}} {{.badRoll}}", Size: 14, Anchor: "TopLeft", Align: "Centre"},
		{Show: true, Template: "{{.comboRoll3S}} {{.fooRollabc}}", Size: 14, Anchor: "TopLeft", Align: "Centre"},
	}

	// Non-panic failure path: loadDisplays publishes the valid stats and returns.
	display.loadDisplays()

	if len(display.stats) != 1 {
		t.Fatalf("published stats = %d, want 1 valid stat", len(display.stats))
	}

	for _, name := range []string{"scoreRoll2", "scoreRoll2S", "comboRoll3", "comboRoll3S"} {
		if _, ok := display.counterMap[name]; ok {
			t.Fatalf("failed stat left counter %q in counterMap", name)
		}
		if _, ok := display.statHolder.stats[name]; ok {
			t.Fatalf("failed stat left value %q in holder stats", name)
		}
	}

	if _, ok := display.counterMap["scoreRoll1"]; !ok {
		t.Fatal("pre-existing scoreRoll1 counter was lost")
	}
	if _, ok := display.statHolder.stats["scoreRoll1"]; !ok {
		t.Fatal("pre-existing scoreRoll1 value was lost from holder stats")
	}
	if _, ok := display.statHolder.stats["scoreRoll1S"]; !ok {
		t.Fatal("pre-existing scoreRoll1S value was lost from holder stats")
	}

	// A template that only fails on rolling fields must publish no stats and
	// leave no rolling counters behind.
	settings.Gameplay.Statistics = []*settings.Statistic{
		{Show: true, Template: "{{.scoreRoll4}} {{.fooRoll}}", Size: 14, Anchor: "TopLeft", Align: "Centre"},
	}
	display.loadDisplays()

	if len(display.stats) != 0 {
		t.Fatalf("published stats = %d, want 0", len(display.stats))
	}
	if _, ok := display.counterMap["scoreRoll4"]; ok {
		t.Fatal("failed stat left scoreRoll4 in counterMap")
	}
	if _, ok := display.statHolder.stats["scoreRoll4"]; ok {
		t.Fatal("failed stat left scoreRoll4 in holder stats")
	}
}

func TestNewStatRollingRegistrationSucceedsWithoutFont(t *testing.T) {
	display := newTestStatDisplay()
	display.counterMap = make(map[string]*rollingCounter)
	display.statHolder.stats["score"] = 50.0

	// Same template and fields used at index 0 of
	// TestLoadDisplaysPanicRollsBackNewCounters: it must compile and register
	// scoreRoll0 without a loaded HUDFont before any later stat can panic.
	stat := NewStat(display, &settings.Statistic{
		Show: true, Template: "{{.scoreRoll0}}", Size: 14, Anchor: "TopLeft", Align: "Centre",
	}, display.engine.New("direct"))

	if stat == nil {
		t.Fatal("NewStat returned nil for a valid rolling template without HUDFont")
	}
	if _, ok := display.counterMap["scoreRoll0"]; !ok {
		t.Fatal("NewStat did not register scoreRoll0 in counterMap")
	}
	if _, ok := display.statHolder.stats["scoreRoll0"]; !ok {
		t.Fatal("NewStat did not publish scoreRoll0 to holder stats")
	}
}

func TestClosedStatDisplaySkipsReload(t *testing.T) {
	origStats := settings.Gameplay.Statistics
	t.Cleanup(func() { settings.Gameplay.Statistics = origStats })

	display := newTestStatDisplay()
	settings.Gameplay.Statistics = []*settings.Statistic{
		{Show: true, Template: "initial", Size: 14, Anchor: "TopLeft", Align: "Centre"},
	}
	display.loadDisplays()
	if len(display.stats) != 1 || display.stats[0].generatedText[0] != "initial" {
		t.Fatalf("unexpected initial stats: %+v", display.stats)
	}

	display.Close()

	settings.Gameplay.Statistics = []*settings.Statistic{
		{Show: true, Template: "reloaded", Size: 14, Anchor: "TopLeft", Align: "Centre"},
	}
	display.loadDisplays()

	if len(display.stats) != 1 || display.stats[0].generatedText[0] != "initial" {
		t.Fatalf("closed display rebuilt stats on reload: %+v", display.stats)
	}
}

func TestLoadDisplaysPanicRollsBackUpgradedToStrCounter(t *testing.T) {
	origStats := settings.Gameplay.Statistics
	t.Cleanup(func() { settings.Gameplay.Statistics = origStats })

	display := newTestStatDisplay()
	display.counterMap = make(map[string]*rollingCounter)
	display.statHolder.stats["score"] = 100.0
	// Register scoreRoll0 initially WITHOUT string formatting (toStr=false).
	display.registerRollingValue("score", 0, false)
	if display.counterMap["scoreRoll0"].toStr {
		t.Fatal("expected initial scoreRoll0.toStr == false")
	}

	// First stat upgrades scoreRoll0 to scoreRoll0S, second stat panics (nil config).
	settings.Gameplay.Statistics = []*settings.Statistic{
		{Show: true, Template: "{{.scoreRoll0S}}", Size: 14, Anchor: "TopLeft", Align: "Centre"},
		nil,
	}

	func() {
		defer func() { _ = recover() }()
		display.loadDisplays()
	}()

	if display.counterMap["scoreRoll0"].toStr {
		t.Fatal("panic rollback did not restore scoreRoll0.toStr to false")
	}
	if _, ok := display.statHolder.stats["scoreRoll0S"]; ok {
		t.Fatal("panic rollback did not remove newly added scoreRoll0S from holder.stats")
	}
}
