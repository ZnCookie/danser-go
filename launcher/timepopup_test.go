package launcher

import (
	stdctx "context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/wieku/danser-go/app/beatmap"
	"github.com/wieku/danser-go/app/rulesets/osu/performance"
)

func TestTimePopupCancelsPreviousGraphLoadOnSwitch(t *testing.T) {
	m := &timePopup{
		popup:       newPopup("Time/Offset Menu", popMedium),
		graphStatus: "No map selected",
	}

	started1 := make(chan struct{})
	canceled1 := make(chan struct{})
	started2 := make(chan struct{})
	canceled2 := make(chan struct{})

	m.ensureMaterialized = func(ctx stdctx.Context, b *beatmap.BeatMap) error {
		switch b.MD5 {
		case "map-1":
			close(started1)
			<-ctx.Done()
			close(canceled1)
		case "map-2":
			close(started2)
			<-ctx.Done()
			close(canceled2)
		}
		return ctx.Err()
	}

	b1 := beatmap.NewBeatMap()
	b1.MD5 = "map-1"
	b2 := beatmap.NewBeatMap()
	b2.MD5 = "map-2"

	m.timeCMap = b1
	m.loadStrainGraphAsync(b1)
	select {
	case <-started1:
	case <-time.After(2 * time.Second):
		t.Fatal("first graph load did not start")
	}

	// Switching map must cancel the in-flight graph context immediately.
	m.timeCMap = b2
	m.loadStrainGraphAsync(b2)
	select {
	case <-canceled1:
	case <-time.After(2 * time.Second):
		t.Fatal("switching map did not cancel previous graphCtx")
	}

	select {
	case <-started2:
	case <-time.After(2 * time.Second):
		t.Fatal("second graph load did not start")
	}
	m.cancelGraphLoad()
	select {
	case <-canceled2:
	case <-time.After(2 * time.Second):
		t.Fatal("cancelGraphLoad did not cancel active graphCtx")
	}
	m.waitPendingLoads(time.Second)
}

func TestTimePopupOpenRetriesFailedGraphAndWaitPendingLoads(t *testing.T) {
	bMap := beatmap.NewBeatMap()
	m := &timePopup{
		popup:       newPopup("Time/Offset Menu", popMedium),
		timeCMap:    bMap,
		graphStatus: "Failed to load",
	}

	m.open()
	if m.timeCMap != nil {
		t.Fatal("open() did not reset failed timeCMap for retry")
	}

	// Non-failed cached graph stays intact on reopen.
	m.timeCMap = bMap
	m.graphStatus = ""
	m.open()
	if m.timeCMap != bMap {
		t.Fatal("open() unexpectedly cleared loaded timeCMap")
	}

	// waitPendingLoads waits until beginLoad/endLoad completes and respects timeout.
	m.beginLoad()
	start := time.Now()
	m.waitPendingLoads(20 * time.Millisecond)
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("waitPendingLoads timed out slowly: %v", elapsed)
	}
	go func() {
		time.Sleep(10 * time.Millisecond)
		m.endLoad()
	}()
	m.waitPendingLoads(time.Second)
}

func TestCloneBeatmapForStrainGraphConcurrentIsolation(t *testing.T) {
	dir := t.TempDir()
	setDir := filepath.Join(dir, "strain-set")
	if err := os.MkdirAll(setDir, 0o755); err != nil {
		t.Fatal(err)
	}
	osuContent := "osu file format v14\n\n[General]\nAudioFilename: audio.mp3\nMode: 0\n\n[Metadata]\nTitle: Strain\nArtist: Artist\nCreator: Mapper\nVersion: Normal\n\n[Difficulty]\nHPDrainRate:5\nCircleSize:4\nOverallDifficulty:5\nApproachRate:5\nSliderMultiplier:1.4\nSliderTickRate:1\n\n[TimingPoints]\n0,500,4,1,0,100,1,0\n\n[HitObjects]\n256,192,1000,1,0,0:0:0:0:\n320,192,1500,1,0,0:0:0:0:\n"
	if err := os.WriteFile(filepath.Join(setDir, "map.osu"), []byte(osuContent), 0o600); err != nil {
		t.Fatal(err)
	}

	shared := beatmap.NewBeatMap()
	shared.BaseDir = dir
	shared.Dir = "strain-set"
	shared.File = "map.osu"
	if err := beatmap.ParseBeatMap(shared); err != nil {
		t.Fatalf("ParseBeatMap: %v", err)
	}

	diffCalc := performance.GetDifficultyCalculator()
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cp := cloneBeatmapForStrainGraph(shared)
			beatmap.ParseTimingPointsAndPauses(cp)
			beatmap.ParseObjects(cp, true, false)
			if len(cp.HitObjects) != 2 {
				t.Errorf("clone HitObjects = %d, want 2", len(cp.HitObjects))
			}
			_ = diffCalc.CalculateStrainPeaks(cp, cp.Diff)
		}()
	}
	wg.Wait()

	if len(shared.HitObjects) != 0 {
		t.Errorf("shared BeatMap.HitObjects mutated: len=%d, want 0", len(shared.HitObjects))
	}
}
