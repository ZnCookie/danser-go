package lazer

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/wieku/danser-go/app/beatmap"
)

const syntheticOSU = `osu file format v14

[General]
AudioFilename: audio.mp3
Mode: 0

[Metadata]
Title: Synthetic Title
Artist: Synthetic Artist
Creator: TestMapper
Version: Hard

[Difficulty]
HPDrainRate: 5
CircleSize: 4
OverallDifficulty: 5
ApproachRate: 5
SliderMultiplier: 1.4
SliderTickRate: 1

[TimingPoints]
0,500,4,2,0,100,1,0

[Events]
0,0,"bg.jpg",0,0

[HitObjects]
256,192,1000.5,1,0,0:0:0:0:
300,200,1500.25,1,2,0:0:0:0:
`

func syntheticBeatmap(t *testing.T) (Beatmap, []byte) {
	t.Helper()
	srcRoot := t.TempDir()
	osu := makeSourceFile(t, srcRoot, "song.osu", syntheticOSU)
	audio := makeSourceFile(t, srcRoot, "audio.mp3", "audio bytes")
	bg := makeSourceFile(t, srcRoot, "bg.jpg", "background bytes")
	files := []FileRef{osu, audio, bg}
	bm := Beatmap{
		SetID:          "a4855e1083bb47c4b570310b2dd44106",
		SetOnlineID:    67890,
		SetHash:        sha256HexOf("synthetic-set"),
		SetDateAdded:   time.Unix(1700000000, 0).UTC(),
		SetFiles:       files,
		ID:             "1234567890abcdef1234567890abcdef",
		RulesetShort:   "osu",
		DifficultyName: "Hard",
		Title:          "Synthetic Title",
		Artist:         "Synthetic Artist",
		Author:         "TestMapper",
		AudioFile:      "audio.mp3",
		BackgroundFile: "bg.jpg",
		MD5Hash:        "0123456789abcdef0123456789abcdef",
		OnlineID:       12345,
		StarRating:     4.25,
		OSU:            osu,
		Audio:          audio,
		Background:     bg,
	}
	return bm, []byte(syntheticOSU)
}

func TestLoadBeatmapSynthetic(t *testing.T) {
	bm, _ := syntheticBeatmap(t)
	cacheRoot := t.TempDir()
	loaded, err := LoadBeatmap(cacheRoot, bm)
	if err != nil {
		t.Fatalf("LoadBeatmap: %v", err)
	}
	if loaded.BaseDir != filepath.Join(cacheRoot, "beatmap-sets") {
		t.Fatalf("BaseDir=%q", loaded.BaseDir)
	}
	if loaded.GetBaseDir() != loaded.BaseDir || loaded.Dir != bm.SetHash {
		t.Fatalf("GetBaseDir()=%q Dir=%q (want set key %q)", loaded.GetBaseDir(), loaded.Dir, bm.SetHash)
	}
	if loaded.File != "song.osu" {
		t.Fatalf("File=%q", loaded.File)
	}
	wantPath := filepath.Join(loaded.BaseDir, loaded.Dir, loaded.File)
	if loaded.GetPath(loaded.File) != wantPath {
		t.Fatalf("GetPath=%q", loaded.GetPath(loaded.File))
	}
	if _, err := os.Stat(wantPath); err != nil {
		t.Fatalf("GetPath target missing: %v", err)
	}
	related, err := loaded.GetRelatedFile("audio.mp3")
	if err != nil || related != filepath.Join(loaded.BaseDir, loaded.Dir, "audio.mp3") {
		t.Fatalf("GetRelatedFile(audio.mp3)=%q err=%v", related, err)
	}
	if len(loaded.HitObjects) != 0 {
		t.Fatalf("LoadBeatmap must not parse hit objects; got %d", len(loaded.HitObjects))
	}
	if loaded.Circles != 2 || loaded.Length <= 0 {
		t.Fatalf("metadata counts: Circles=%d Length=%d", loaded.Circles, loaded.Length)
	}
	if loaded.Name != "Synthetic Title" || loaded.Artist != "Synthetic Artist" || loaded.Difficulty != "Hard" {
		t.Fatalf("metadata: title=%q artist=%q diff=%q", loaded.Name, loaded.Artist, loaded.Difficulty)
	}
	if loaded.MD5 != bm.MD5Hash || loaded.ID != bm.OnlineID || loaded.SetID != bm.SetOnlineID {
		t.Fatalf("IDs/MD5: md5=%q id=%d setID=%d", loaded.MD5, loaded.ID, loaded.SetID)
	}
	if loaded.Audio != "audio.mp3" || loaded.Bg != "bg.jpg" {
		t.Fatalf("Audio=%q Bg=%q", loaded.Audio, loaded.Bg)
	}
	if loaded.Stars != bm.StarRating || loaded.TimeAdded != bm.SetDateAdded.UnixMilli() || loaded.LastModified != bm.SetDateAdded.UnixMilli() {
		t.Fatalf("Stars=%v TimeAdded=%d LastModified=%d", loaded.Stars, loaded.TimeAdded, loaded.LastModified)
	}
	// The app's common play flow parses objects after applying mods.
	beatmap.ParseObjects(loaded, false, true)
	if len(loaded.HitObjects) != 2 {
		t.Fatalf("HitObjects=%d, want 2 after ParseObjects", len(loaded.HitObjects))
	}
	for _, name := range []string{"song.osu", "audio.mp3", "bg.jpg"} {
		if _, err := os.Stat(filepath.Join(loaded.BaseDir, loaded.Dir, name)); err != nil {
			t.Fatalf("missing materialized %q: %v", name, err)
		}
	}
}

func TestLoadBeatmapDirGrouping(t *testing.T) {
	bmA, _ := syntheticBeatmap(t)
	bmB := bmA
	bmB.SetHash = sha256HexOf("another-set")
	bmB.SetDateAdded = time.Unix(1700000100, 0).UTC()
	cacheRoot := t.TempDir()

	load := func(b Beatmap) *beatmap.BeatMap {
		got, err := LoadBeatmap(cacheRoot, b)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	a1 := load(bmA)
	a2 := load(bmA) // same set, different difficulty name
	a2.Difficulty = "Insane"
	b1 := load(bmB)

	if a1.Dir != a2.Dir || a1.Dir != bmA.SetHash {
		t.Fatalf("same set must share Dir: a1=%q a2=%q", a1.Dir, a2.Dir)
	}
	if a1.Dir == b1.Dir {
		t.Fatalf("different sets must have different Dir: %q", a1.Dir)
	}
	if a1.BaseDir != a2.BaseDir || a1.BaseDir != b1.BaseDir {
		t.Fatalf("BaseDir must be the beatmap-sets parent: %q %q %q", a1.BaseDir, a2.BaseDir, b1.BaseDir)
	}
	if a1.BaseDir == "" || b1.BaseDir == "" {
		t.Fatal("BaseDir must be non-empty for Lazer builder detection")
	}
}

func TestLoadBeatmapsDeduplicatesSetAndSkipsErrors(t *testing.T) {
	srcRoot := t.TempDir()
	osu1 := makeSourceFile(t, srcRoot, "diff1.osu", syntheticOSU)
	osu2 := makeSourceFile(t, srcRoot, "diff2.osu", syntheticOSU)
	audio := makeSourceFile(t, srcRoot, "audio.mp3", "audio bytes")
	bg := makeSourceFile(t, srcRoot, "bg.jpg", "background bytes")
	files := []FileRef{osu1, osu2, audio, bg}
	setHash := sha256HexOf("shared-set")

	bm1 := Beatmap{
		SetID: "set1", SetHash: setHash, SetFiles: files,
		RulesetShort: "osu", DifficultyName: "Easy", OSU: osu1, Audio: audio, Background: bg, MD5Hash: "md5-1",
	}
	bm2 := Beatmap{
		SetID: "set1", SetHash: setHash, SetFiles: files,
		RulesetShort: "osu", DifficultyName: "Normal", OSU: osu2, Audio: audio, Background: bg, MD5Hash: "md5-2",
	}
	bmBad := bm1
	bmBad.RulesetShort = "taiko"
	bmBad.DifficultyName = "Bad"

	cacheRoot := t.TempDir()
	var skipped []string
	loaded := LoadBeatmaps(cacheRoot, []Beatmap{bm1, bmBad, bm2}, func(bm Beatmap, err error) {
		if err == nil {
			t.Errorf("onSkip called with nil error for %q", bm.DifficultyName)
		}
		skipped = append(skipped, bm.DifficultyName)
	})
	if len(loaded) != 2 {
		t.Fatalf("loaded %d beatmaps, want 2", len(loaded))
	}
	if len(skipped) != 1 || skipped[0] != "Bad" {
		t.Fatalf("skipped=%v, want [Bad]", skipped)
	}
	if loaded[0].Dir != loaded[1].Dir || loaded[0].Dir != setHash {
		t.Fatalf("shared set Dir mismatch: %q vs %q", loaded[0].Dir, loaded[1].Dir)
	}

	// Verify internal matCache stores only one entry for both difficulties in the same set.
	matCache := make(map[string]MaterializedCache)
	if _, err := loadBeatmapWithCache(context.Background(), cacheRoot, bm1, matCache); err != nil {
		t.Fatal(err)
	}
	if _, err := loadBeatmapWithCache(context.Background(), cacheRoot, bm2, matCache); err != nil {
		t.Fatal(err)
	}
	if len(matCache) != 1 {
		t.Fatalf("matCache has %d entries, want 1", len(matCache))
	}
}

func TestLoadBeatmapSummaryDoesNotTouchCacheRoot(t *testing.T) {
	bm, _ := syntheticBeatmap(t)
	bm.SetFiles = nil
	cacheRoot := filepath.Join(t.TempDir(), "lazy-session")

	loaded, err := LoadBeatmapSummary(cacheRoot, bm)
	if err != nil {
		t.Fatalf("LoadBeatmapSummary: %v", err)
	}
	if _, err := os.Stat(cacheRoot); !os.IsNotExist(err) {
		t.Fatalf("LoadBeatmapSummary must not create cacheRoot %q, stat err=%v", cacheRoot, err)
	}
	if loaded.BaseDir != filepath.Join(cacheRoot, beatmapSetsDirName) || loaded.Dir != bm.SetHash || loaded.File != "song.osu" {
		t.Fatalf("unexpected BaseDir/Dir/File: %q %q %q", loaded.BaseDir, loaded.Dir, loaded.File)
	}
	if loaded.Name != "Synthetic Title" || loaded.Artist != "Synthetic Artist" || loaded.Difficulty != "Hard" {
		t.Fatalf("metadata: title=%q artist=%q diff=%q", loaded.Name, loaded.Artist, loaded.Difficulty)
	}
	if loaded.Circles != 2 || loaded.Length <= 0 || loaded.Stars != bm.StarRating {
		t.Fatalf("counts/stars: Circles=%d Length=%d Stars=%v", loaded.Circles, loaded.Length, loaded.Stars)
	}
	if loaded.MD5 != bm.MD5Hash || loaded.ID != bm.OnlineID || loaded.SetID != bm.SetOnlineID {
		t.Fatalf("IDs/MD5: md5=%q id=%d setID=%d", loaded.MD5, loaded.ID, loaded.SetID)
	}
	if len(loaded.HitObjects) != 0 {
		t.Fatalf("LoadBeatmapSummary must not parse hit objects; got %d", len(loaded.HitObjects))
	}

	// Batch helper skips invalid entries and still never touches cacheRoot.
	bad := bm
	bad.RulesetShort = "taiko"
	bad.DifficultyName = "TaikoDiff"
	var skipped []string
	batch := LoadBeatmapSummaries(cacheRoot, []Beatmap{bm, bad}, func(b Beatmap, err error) {
		if err == nil {
			t.Errorf("onSkip called with nil error for %q", b.DifficultyName)
		}
		skipped = append(skipped, b.DifficultyName)
	})
	if len(batch) != 1 || len(skipped) != 1 || skipped[0] != "TaikoDiff" {
		t.Fatalf("batch=%d skipped=%v, want 1 and [TaikoDiff]", len(batch), skipped)
	}
	if _, err := os.Stat(cacheRoot); !os.IsNotExist(err) {
		t.Fatalf("LoadBeatmapSummaries must not create cacheRoot %q, stat err=%v", cacheRoot, err)
	}
}

func TestLoadBeatmapErrors(t *testing.T) {
	bm, _ := syntheticBeatmap(t)
	cacheRoot := t.TempDir()

	t.Run("empty cache root", func(t *testing.T) {
		if _, err := LoadBeatmap("  ", bm); err == nil {
			t.Fatal("expected error for empty cache root")
		}
	})
	t.Run("unsupported ruleset", func(t *testing.T) {
		bad := bm
		bad.RulesetShort = "taiko"
		if _, err := LoadBeatmap(cacheRoot, bad); err == nil {
			t.Fatal("expected error for taiko ruleset")
		}
	})
	t.Run("missing osu reference", func(t *testing.T) {
		bad := bm
		bad.OSU = FileRef{}
		bad.Hash = ""
		if _, err := LoadBeatmap(cacheRoot, bad); err == nil {
			t.Fatal("expected error for missing .osu")
		}
	})
	t.Run("malformed osu", func(t *testing.T) {
		srcRoot := t.TempDir()
		f := makeSourceFile(t, srcRoot, "broken.osu", "not an osu file")
		bad := bm
		bad.SetFiles = []FileRef{f}
		bad.OSU = f
		bad.Audio = FileRef{}
		bad.Background = FileRef{}
		bad.Hash = ""
		if _, err := LoadBeatmap(cacheRoot, bad); err == nil {
			t.Fatal("expected error for malformed .osu")
		}
	})
	t.Run("non-osu mode in osu file", func(t *testing.T) {
		for _, mode := range []string{"1", "2", "3"} {
			srcRoot := t.TempDir()
			content := strings.Replace(syntheticOSU, "Mode: 0", "Mode: "+mode, 1)
			f := makeSourceFile(t, srcRoot, "mode.osu", content)
			bad := bm
			bad.SetFiles = []FileRef{f}
			bad.OSU = f
			bad.Audio = FileRef{}
			bad.Background = FileRef{}
			bad.Hash = f.Hash
			if _, err := LoadBeatmap(cacheRoot, bad); err == nil {
				t.Fatalf("LoadBeatmap accepted Mode: %s", mode)
			}
			if _, err := LoadBeatmapSummary(cacheRoot, bad); err == nil {
				t.Fatalf("LoadBeatmapSummary accepted Mode: %s", mode)
			}
		}
	})
}

func TestLoadBeatmapCaseVariantOSUAndBackslashPaths(t *testing.T) {
	srcRoot := t.TempDir()
	cacheRoot := t.TempDir()
	osuContent := strings.Replace(syntheticOSU, `"bg.jpg"`, `"SB\BG.JPG"`, 1)
	osuContent = strings.Replace(osuContent, "AudioFilename: audio.mp3", "AudioFilename: Audio\\Song.mp3", 1)

	osuCanon := makeSourceFile(t, srcRoot, "song.osu", osuContent)
	audioCanon := makeSourceFile(t, srcRoot, "audio/song.mp3", "audio bytes")
	bgCanon := makeSourceFile(t, srcRoot, "SB/bg.jpg", "bg bytes")

	// Request Song.osu while the materialized set keeps canonical song.osu.
	osuVariant := osuCanon
	osuVariant.Filename = "Song.osu"

	bm := Beatmap{
		SetID:          "set-case",
		SetHash:        sha256HexOf("set-case"),
		SetFiles:       []FileRef{osuCanon, audioCanon, bgCanon},
		RulesetShort:   "osu",
		DifficultyName: "Hard",
		AudioFile:      "Audio\\Song.mp3",
		BackgroundFile: "SB\\BG.JPG",
		OSU:            osuVariant,
		Audio:          audioCanon,
		Background:     bgCanon,
	}
	loaded, err := LoadBeatmap(cacheRoot, bm)
	if err != nil {
		t.Fatalf("LoadBeatmap failed on case-variant .osu: %v", err)
	}
	if loaded.File != "song.osu" {
		t.Fatalf("loaded.File = %q, want canonical %q", loaded.File, "song.osu")
	}
	if loaded.Audio != "audio/song.mp3" {
		t.Fatalf("loaded.Audio = %q, want %q", loaded.Audio, "audio/song.mp3")
	}
	if loaded.Bg != "SB/bg.jpg" {
		t.Fatalf("loaded.Bg = %q, want %q", loaded.Bg, "SB/bg.jpg")
	}
}

// TestLoadBeatmapRealDataIntegration is skipped unless DANSER_LAZER_REALM is set.
// It materializes and parses one osu!standard beatmap into a temp cache and
// verifies the source lazer files remain untouched.
func TestLoadBeatmapRealDataIntegration(t *testing.T) {
	realmPath := os.Getenv("DANSER_LAZER_REALM")
	if realmPath == "" {
		t.Skip("set DANSER_LAZER_REALM to run real beatmap loading check")
	}
	store, err := Open(realmPath, "")
	if err != nil {
		t.Fatal(err)
	}
	maps, err := store.Beatmaps(true, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(maps) == 0 {
		t.Skip("no osu!standard beatmaps in database")
	}
	bm := maps[0]
	snapshot := make(map[string]string)
	for _, f := range []FileRef{bm.OSU, bm.Audio, bm.Background} {
		if f.Path == "" {
			t.Fatalf("missing source path for %q", f.Filename)
		}
		st, err := os.Stat(f.Path)
		if err != nil {
			t.Fatal(err)
		}
		snapshot[f.Path] = st.ModTime().UTC().Format(time.RFC3339Nano) + ":" + strconv.FormatInt(st.Size(), 10)
	}

	cacheRoot := t.TempDir()
	loaded, err := LoadBeatmap(cacheRoot, bm)
	if err != nil {
		t.Fatalf("LoadBeatmap real data: %v", err)
	}
	if loaded.BaseDir != filepath.Join(cacheRoot, "beatmap-sets") || loaded.Dir != bm.SetHash || loaded.File == "" {
		t.Fatalf("unexpected BaseDir/Dir/File: %q %q %q (want Dir=%q)", loaded.BaseDir, loaded.Dir, loaded.File, bm.SetHash)
	}
	if loaded.GetPath(loaded.File) != filepath.Join(loaded.BaseDir, loaded.Dir, loaded.File) {
		t.Fatalf("GetPath mismatch: %q", loaded.GetPath(loaded.File))
	}
	if !bm.SetDateAdded.IsZero() && loaded.LastModified != bm.SetDateAdded.UnixMilli() {
		t.Fatalf("LastModified=%d want %d", loaded.LastModified, bm.SetDateAdded.UnixMilli())
	}
	if len(loaded.HitObjects) != 0 {
		t.Fatalf("LoadBeatmap must not parse hit objects; got %d", len(loaded.HitObjects))
	}
	beatmap.ParseObjects(loaded, false, true)
	if len(loaded.HitObjects) == 0 {
		t.Fatal("no hit objects parsed after ParseObjects")
	}
	for _, name := range []string{bm.OSU.Filename, bm.Audio.Filename, bm.Background.Filename} {
		if name == "" {
			continue
		}
		related, err := loaded.GetRelatedFile(name)
		if err != nil {
			t.Fatalf("GetRelatedFile(%q): %v", name, err)
		}
		if _, err := os.Stat(related); err != nil {
			t.Fatalf("missing materialized %q: %v", name, err)
		}
	}
	for p, before := range snapshot {
		st, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		after := st.ModTime().UTC().Format(time.RFC3339Nano) + ":" + strconv.FormatInt(st.Size(), 10)
		if after != before {
			t.Fatalf("source lazer file modified: %s", p)
		}
	}
	t.Logf("loaded %s - %s [%s]: %d objects, length=%d, BaseDir=%s",
		loaded.Artist, loaded.Name, loaded.Difficulty, len(loaded.HitObjects), loaded.Length, loaded.BaseDir)
}

func TestLoadBeatmapMissingOptionalAssetAndMissingOSU(t *testing.T) {
	srcRoot := t.TempDir()
	cacheRoot := t.TempDir()

	osu := makeSourceFile(t, srcRoot, "song.osu", syntheticOSU)
	audio := makeSourceFile(t, srcRoot, "audio.mp3", "fake audio")
	missingBG := FileRef{Filename: "bg.jpg", Hash: sha256HexOf("missing-bg"), Path: filepath.Join(srcRoot, "no-bg.jpg")}

	bm := Beatmap{
		SetID:          "set-missing-bg",
		SetHash:        sha256HexOf("set-missing-bg"),
		RulesetShort:   "osu",
		DifficultyName: "Normal",
		Hash:           osu.Hash,
		OSU:            osu,
		Audio:          audio,
		Background:     missingBG,
		SetFiles:       []FileRef{osu, audio, missingBG},
	}

	loaded, err := LoadBeatmap(cacheRoot, bm)
	if err != nil {
		t.Fatalf("LoadBeatmap with missing optional background failed: %v", err)
	}
	if loaded.File != "song.osu" || loaded.Audio != "audio.mp3" {
		t.Fatalf("unexpected loaded map: File=%q Audio=%q", loaded.File, loaded.Audio)
	}

	missingOSU := FileRef{Filename: "missing.osu", Hash: sha256HexOf("missing-osu"), Path: filepath.Join(srcRoot, "no.osu")}
	bmMissingOSU := bm
	bmMissingOSU.SetID = "set-missing-osu"
	bmMissingOSU.SetHash = sha256HexOf("set-missing-osu")
	bmMissingOSU.Hash = missingOSU.Hash
	bmMissingOSU.OSU = missingOSU
	bmMissingOSU.SetFiles = []FileRef{missingOSU, audio}
	if _, err := LoadBeatmap(cacheRoot, bmMissingOSU); err == nil {
		t.Fatal("expected error when requested .osu file is missing")
	}
}

const metadataOSU = `osu file format v14

[General]
AudioFilename: osu-audio.mp3
Mode: 0

[Metadata]
Title: Osu Title
TitleUnicode: Osu Unicode Title
Artist: Osu Artist
ArtistUnicode: Osu Unicode Artist
Creator: Osu Mapper
Version: Osu Diff
BeatmapID: 777
BeatmapSetID: 888

[Difficulty]
HPDrainRate: 5
CircleSize: 4
OverallDifficulty: 5
ApproachRate: 5
SliderMultiplier: 1.4
SliderTickRate: 1

[TimingPoints]
0,500,4,2,0,100,1,0

[Events]
0,0,"osu-bg.jpg",0,0

[HitObjects]
256,192,1000.5,1,0,0:0:0:0:
`

func TestApplyLazerBeatmapMetadataPrecedenceAndFallbacks(t *testing.T) {
	srcRoot := t.TempDir()
	osu := makeSourceFile(t, srcRoot, "song.osu", metadataOSU)
	osuAudio := makeSourceFile(t, srcRoot, "osu-audio.mp3", "osu audio bytes")
	osuBG := makeSourceFile(t, srcRoot, "osu-bg.jpg", "osu bg bytes")
	lazerAudio := makeSourceFile(t, srcRoot, "Audio/LazerTrack.MP3", "lazer audio bytes")
	lazerBG := makeSourceFile(t, srcRoot, "Images/LazerBG.png", "lazer bg bytes")
	allFiles := []FileRef{osu, osuAudio, osuBG, lazerAudio, lazerBG}

	t.Run("lazer values and canonical assets win", func(t *testing.T) {
		bm := Beatmap{
			SetID: "meta-set", SetHash: sha256HexOf("meta-set"), SetFiles: allFiles,
			RulesetShort: "osu",
			Title:        "Lazer Title", TitleUnicode: "Lazer Unicode Title",
			Artist: "Lazer Artist", ArtistUnicode: "Lazer Unicode Artist",
			Author: "Lazer Mapper", DifficultyName: "Lazer Diff",
			MD5Hash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", OnlineID: 1234, SetOnlineID: 5678,
			OSU:        osu,
			Audio:      FileRef{Filename: "audio/lazertrack.mp3", Hash: lazerAudio.Hash, Path: lazerAudio.Path},
			Background: FileRef{Filename: "./images/lazerbg.png", Hash: lazerBG.Hash, Path: lazerBG.Path},
		}
		loaded, err := LoadBeatmap(t.TempDir(), bm)
		if err != nil {
			t.Fatal(err)
		}
		if loaded.Name != "Lazer Title" || loaded.NameUnicode != "Lazer Unicode Title" ||
			loaded.Artist != "Lazer Artist" || loaded.ArtistUnicode != "Lazer Unicode Artist" ||
			loaded.Creator != "Lazer Mapper" || loaded.Difficulty != "Lazer Diff" {
			t.Fatalf("lazer text metadata not applied: %+v", loaded)
		}
		if loaded.Audio != "Audio/LazerTrack.MP3" || loaded.Bg != "Images/LazerBG.png" {
			t.Fatalf("canonical asset names = (%q, %q), want (Audio/LazerTrack.MP3, Images/LazerBG.png)", loaded.Audio, loaded.Bg)
		}
		if loaded.MD5 != bm.MD5Hash || loaded.ID != 1234 || loaded.SetID != 5678 {
			t.Fatalf("IDs/MD5 = (%q, %d, %d)", loaded.MD5, loaded.ID, loaded.SetID)
		}
	})

	t.Run("missing materialized assets fall back to osu values", func(t *testing.T) {
		bm := Beatmap{
			SetID: "meta-set-miss", SetHash: sha256HexOf("meta-set-miss"),
			SetFiles: append(append([]FileRef(nil), allFiles...),
				FileRef{Filename: "missing-audio.mp3", Hash: sha256HexOf("missing-audio"), Path: filepath.Join(srcRoot, "no-audio.mp3")},
				FileRef{Filename: "missing-bg.png", Hash: sha256HexOf("missing-bg"), Path: filepath.Join(srcRoot, "no-bg.png")},
			),
			RulesetShort: "osu",
			OSU:          osu,
			Audio:        FileRef{Filename: "missing-audio.mp3", Hash: sha256HexOf("missing-audio"), Path: filepath.Join(srcRoot, "no-audio.mp3")},
			Background:   FileRef{Filename: "missing-bg.png", Hash: sha256HexOf("missing-bg"), Path: filepath.Join(srcRoot, "no-bg.png")},
		}
		loaded, err := LoadBeatmap(t.TempDir(), bm)
		if err != nil {
			t.Fatal(err)
		}
		if loaded.Audio != "osu-audio.mp3" || loaded.Bg != "osu-bg.jpg" {
			t.Fatalf("fallback assets = (%q, %q), want osu-audio.mp3 and osu-bg.jpg", loaded.Audio, loaded.Bg)
		}
		// Empty Lazer text fields preserve .osu values; zero IDs preserve .osu IDs.
		if loaded.Name != "Osu Title" || loaded.NameUnicode != "Osu Unicode Title" ||
			loaded.Artist != "Osu Artist" || loaded.ArtistUnicode != "Osu Unicode Artist" ||
			loaded.Creator != "Osu Mapper" || loaded.Difficulty != "Osu Diff" ||
			loaded.ID != 777 || loaded.SetID != 888 {
			t.Fatalf("empty lazer metadata clobbered .osu values: %+v", loaded)
		}
	})

	t.Run("summary nil matFiles overwrites directly", func(t *testing.T) {
		bm := Beatmap{
			SetID: "meta-summary", SetHash: sha256HexOf("meta-summary"),
			RulesetShort: "osu", OSU: osu, Audio: lazerAudio, Background: lazerBG,
		}
		// Background not materialized and absent from matFiles; nil matFiles overwrites anyway.
		bm.Background.Filename = "direct/lazer-bg-unmaterialized.png"
		loaded, err := LoadBeatmapSummary(t.TempDir(), bm)
		if err != nil {
			t.Fatal(err)
		}
		if loaded.Audio != lazerAudio.Filename || loaded.Bg != "direct/lazer-bg-unmaterialized.png" {
			t.Fatalf("summary direct asset override = (%q, %q)", loaded.Audio, loaded.Bg)
		}
	})

	t.Run("findMaterializedFile and non-positive IDs", func(t *testing.T) {
		if got, ok := findMaterializedFile([]string{"Audio/Track.MP3"}, ` .\audio\track.mp3 `); !ok || got != "Audio/Track.MP3" {
			t.Fatalf("findMaterializedFile = (%q, %v)", got, ok)
		}
		b := beatmap.NewBeatMap()
		b.Name, b.Creator, b.ID, b.SetID = "keep", "keep-author", 11, 22
		applyLazerBeatmapMetadata(b, Beatmap{OnlineID: -5, SetOnlineID: 0}, nil)
		if b.Name != "keep" || b.Creator != "keep-author" || b.ID != 11 || b.SetID != 22 {
			t.Fatalf("applyLazerBeatmapMetadata overwrote non-empty fields with empty: %+v", b)
		}
	})
}
