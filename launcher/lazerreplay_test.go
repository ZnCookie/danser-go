package launcher

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wieku/rplpa"

	"github.com/wieku/danser-go/app/beatmap"
	"github.com/wieku/danser-go/app/i18n"
	"github.com/wieku/danser-go/app/lazer"
	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/framework/env"
)

func TestBuildLazerReplayEntriesFiltersAndMatches(t *testing.T) {
	isolateLauncherConfig(t)

	beatmaps := []lazer.Beatmap{
		{Hash: "sha-hash-1", MD5Hash: "md5-one", Title: "Song One", Artist: "Artist", DifficultyName: "Hard"},
		{Hash: "sha-hash-2", MD5Hash: "md5-two", Title: "Song Two", Artist: "Artist", DifficultyName: "Insane"},
	}

	scores := []lazer.Score{
		{
			ID: "1", Username: "Alice", RulesetShort: "osu", BeatmapHash: "sha-hash-1",
			TotalScore: 900000, MaxCombo: 120, Accuracy: 0.9825, ModsJSON: `[{"acronym":"HD"},{"acronym":"DT"}]`,
			Replay: lazer.FileRef{Filename: "replay.osr", Exists: true},
		},
		{
			ID: "2", Username: "Bob", RulesetShort: "taiko", BeatmapHash: "sha-hash-2",
			TotalScore: 999999,
			Replay:     lazer.FileRef{Filename: "replay.osr", Exists: true},
		},
		{
			ID: "3", Username: "OnlineOnly", RulesetShort: "osu", BeatmapHash: "sha-hash-2",
			TotalScore: 990000, OnlineID: 42,
			Replay: lazer.FileRef{Filename: "replay.osr", Exists: false},
		},
		{
			ID: "4", Username: "NoReplay", RulesetShort: "osu", BeatmapHash: "sha-hash-2",
			TotalScore: 880000,
		},
		{
			ID: "5", Username: "ByMD5", RulesetShort: "osu", BeatmapHash: "unknown-hash",
			TotalScore: 950000,
			ReplayInfo: &lazer.ReplayInfo{BeatmapMD5: "md5-two"},
			Replay:     lazer.FileRef{Filename: "score.osr", Exists: true},
		},
		{
			ID: "6", Username: "UnknownMap", RulesetShort: "osu", BeatmapHash: "unknown-hash",
			TotalScore: 850000,
			ReplayInfo: &lazer.ReplayInfo{BeatmapMD5: "md5-missing", Username: "FallbackName"},
			Replay:     lazer.FileRef{Filename: "score.osr", Exists: true},
		},
	}

	entries := buildLazerReplayEntries(scores, beatmaps)
	if len(entries) != 3 {
		t.Fatalf("got %d entries, want 3: %+v", len(entries), entries)
	}

	wantOrder := []string{"5", "1", "6"}
	for i, id := range wantOrder {
		if entries[i].Score.ID != id {
			t.Errorf("entries[%d].ID = %q, want %q", i, entries[i].Score.ID, id)
		}
	}

	if entries[0].Beatmap == nil || entries[0].MD5 != "md5-two" || entries[0].mapTitle() != "Artist - Song Two [Insane]" {
		t.Errorf("MD5 match failed: %+v", entries[0])
	}
	if entries[1].Beatmap == nil || entries[1].MD5 != "md5-one" {
		t.Errorf("hash match failed: %+v", entries[1])
	}
	if entries[2].Beatmap != nil || entries[2].MD5 != "md5-missing" || entries[2].mapTitle() != i18n.T("Unknown beatmap") {
		t.Errorf("unknown map fallback failed: %+v", entries[2])
	}
	if entries[2].player() != "UnknownMap" {
		t.Errorf("player() = %q, want UnknownMap", entries[2].player())
	}
}

func TestBuildLazerReplayEntriesBeatmapHashMD5AndFallback(t *testing.T) {
	isolateLauncherConfig(t)

	md5Hash := "0123456789abcdef0123456789abcdef"
	unmatchedMD5 := "fedcba9876543210fedcba9876543210"
	beatmaps := []lazer.Beatmap{
		{Hash: "sha-256-hash", MD5Hash: md5Hash, Title: "MD5 Song", Artist: "Artist", DifficultyName: "Normal"},
	}

	scores := []lazer.Score{
		{
			ID: "by-sha", Username: "SHA", RulesetShort: "osu", BeatmapHash: "SHA-256-HASH",
			TotalScore: 300, Replay: lazer.FileRef{Filename: "a.osr", Exists: true},
		},
		{
			ID: "by-md5", Username: "MD5", RulesetShort: "osu", BeatmapHash: strings.ToUpper(md5Hash),
			TotalScore: 200, Replay: lazer.FileRef{Filename: "b.osr", Exists: true},
		},
		{
			ID: "fallback-nil-info", Username: "FallbackNil", RulesetShort: "osu", BeatmapHash: unmatchedMD5,
			TotalScore: 100, Replay: lazer.FileRef{Filename: "c.osr", Exists: true},
		},
		{
			ID: "fallback-empty-info-md5", Username: "FallbackEmpty", RulesetShort: "osu", BeatmapHash: unmatchedMD5,
			TotalScore: 50, ReplayInfo: &lazer.ReplayInfo{BeatmapMD5: ""}, Replay: lazer.FileRef{Filename: "d.osr", Exists: true},
		},
	}

	entries := buildLazerReplayEntries(scores, beatmaps)
	if len(entries) != 4 {
		t.Fatalf("got %d entries, want 4", len(entries))
	}

	if entries[0].Beatmap == nil || entries[0].MD5 != md5Hash {
		t.Errorf("SHA BeatmapHash match = (%v, %q), want match with %q", entries[0].Beatmap, entries[0].MD5, md5Hash)
	}
	if entries[1].Beatmap == nil || entries[1].MD5 != md5Hash {
		t.Errorf("MD5 BeatmapHash match = (%v, %q), want match with %q", entries[1].Beatmap, entries[1].MD5, md5Hash)
	}
	if entries[2].Beatmap != nil || entries[2].MD5 != "" {
		t.Errorf("nil ReplayInfo fallback = (%v, %q), want (nil, \"\")", entries[2].Beatmap, entries[2].MD5)
	}
	if entries[3].Beatmap != nil || entries[3].MD5 != "" {
		t.Errorf("empty ReplayInfo.BeatmapMD5 fallback = (%v, %q), want (nil, \"\")", entries[3].Beatmap, entries[3].MD5)
	}
}

func TestLazerReplayPopupDoesNotShadowPopupDraw(t *testing.T) {
	isolateLauncherConfig(t)

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "lazerreplaypopup.go", nil, 0)
	if err != nil {
		t.Fatalf("parse lazerreplaypopup.go: %v", err)
	}

	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || len(fn.Recv.List) == 0 {
			continue
		}
		recvType := fn.Recv.List[0].Type
		if star, ok := recvType.(*ast.StarExpr); ok {
			recvType = star.X
		}
		if ident, ok := recvType.(*ast.Ident); ok && ident.Name == "lazerReplayPopup" && fn.Name.Name == "draw" {
			t.Fatal("lazerReplayPopup must not define draw(); it would shadow (*popup).draw()")
		}
	}

	l, _, _ := makeReplayTestLauncher(t)
	p := newLazerReplayPopup(l)
	if p.popup == nil || p.internalDraw == nil {
		t.Fatalf("popup not initialized: popup=%v internalDrawNil=%v", p.popup, p.internalDraw == nil)
	}

	l.openPopup(p)
	if !p.opened || len(l.popupStack) != 1 || l.popupStack[0] != p {
		t.Fatalf("popup did not open: opened=%v stack=%v", p.opened, l.popupStack)
	}

	// Missing local replay sets selectErr immediately without entering selecting state.
	p.selectEntry(lazerReplayEntry{Score: lazer.Score{Replay: lazer.FileRef{Filename: "missing.osr", Exists: false}}})
	if p.selecting || p.selectErr == nil || !strings.Contains(p.selectErr.Error(), "No local replay file") {
		t.Errorf("missing replay selectEntry: selecting=%v err=%v", p.selecting, p.selectErr)
	}

	// While selecting is active, repeated clicks are ignored.
	p.selecting = true
	p.selectErr = nil
	prevSeq := p.selectSeq
	p.selectEntry(lazerReplayEntry{Score: lazer.Score{Replay: lazer.FileRef{Filename: "missing.osr", Exists: false}}})
	if p.selectSeq != prevSeq || p.selectErr != nil {
		t.Errorf("re-entrant selectEntry was not ignored: seq=%d->%d err=%v", prevSeq, p.selectSeq, p.selectErr)
	}
}

func TestLazerReplayPopupCloseListenerAndCloseRequested(t *testing.T) {
	isolateLauncherConfig(t)

	l, _, _ := makeReplayTestLauncher(t)
	p := newLazerReplayPopup(l)
	l.openPopup(p)

	p.loading = true
	p.selecting = true
	p.closeRequested = true
	loadSeqBefore := p.loadSeq
	selectSeqBefore := p.selectSeq

	// Closing the popup (e.g. Escape mid-load/mid-select) fires closeListener and
	// invalidates any in-flight callbacks.
	p.opened = false
	if !p.shouldClose() {
		t.Fatal("shouldClose() = false, want true")
	}
	if p.loadSeq != loadSeqBefore+1 || p.selectSeq != selectSeqBefore+1 {
		t.Errorf("close listener did not bump seqs: loadSeq=%d->%d selectSeq=%d->%d", loadSeqBefore, p.loadSeq, selectSeqBefore, p.selectSeq)
	}
	if p.loading || p.selecting || p.closeRequested {
		t.Errorf("close listener did not clear flags: loading=%v selecting=%v closeRequested=%v", p.loading, p.selecting, p.closeRequested)
	}

	// Reopening resets listenerCalled; setting closeRequested causes drawLazerReplayPopup
	// to clear closeRequested and set opened=false (so popup closes cleanly after (*popup).draw sets opened=true).
	p.open()
	p.opened = true
	p.closeRequested = true
	p.drawLazerReplayPopup()
	if p.closeRequested || p.opened {
		t.Errorf("drawLazerReplayPopup with closeRequested=true: closeRequested=%v opened=%v, want false/false", p.closeRequested, p.opened)
	}
}

func TestLazerReplayEntryFormatting(t *testing.T) {
	isolateLauncherConfig(t)

	if got := formatLazerAccuracy(0.9825); got != "98.25%" {
		t.Errorf("formatLazerAccuracy(0.9825) = %q, want 98.25%%", got)
	}
	if got := formatLazerAccuracy(98.25); got != "98.25%" {
		t.Errorf("formatLazerAccuracy(98.25) = %q, want 98.25%%", got)
	}
	if got := formatLazerAccuracy(0); got != "0.00%" {
		t.Errorf("formatLazerAccuracy(0) = %q, want 0.00%%", got)
	}

	cases := map[string]string{
		"":                                    "",
		"null":                                "",
		`[{"acronym":"HD"},{"acronym":"HR"}]`: "HD, HR",
		`[{"acronym":""},{"acronym":"DT"}]`:   "DT",
		"HDHR":                                "HDHR",
	}
	for in, want := range cases {
		if got := formatLazerMods(in); got != want {
			t.Errorf("formatLazerMods(%q) = %q, want %q", in, got, want)
		}
	}

	entry := lazerReplayEntry{Score: lazer.Score{
		Username: "", TotalScore: 0, MaxCombo: 0,
		ReplayInfo: &lazer.ReplayInfo{Username: "FromReplay", Score: 12345, MaxCombo: 67},
	}}
	if entry.player() != "FromReplay" || entry.scoreValue() != 12345 || entry.comboValue() != 67 {
		t.Errorf("replay info fallbacks: player=%q score=%d combo=%d", entry.player(), entry.scoreValue(), entry.comboValue())
	}
}

func TestLoadLazerReplayEntriesErrors(t *testing.T) {
	isolateLauncherConfig(t)

	if _, err := loadLazerReplayEntries("", t.TempDir()); err == nil {
		t.Error("expected error for empty realm path")
	}
	dir := t.TempDir()
	realm := filepath.Join(dir, "client.realm")
	if err := os.WriteFile(realm, []byte("not a realm"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "files"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := loadLazerReplayEntries(realm, t.TempDir()); err == nil {
		t.Error("expected error for invalid realm file")
	}
	if _, err := loadLazerReplayEntries(filepath.Join(dir, "missing.realm"), t.TempDir()); err == nil {
		t.Error("expected error for missing realm file")
	}
}

func writeSyntheticOSR(t *testing.T, path, md5 string) {
	t.Helper()

	data, err := rplpa.WriteReplay(&rplpa.Replay{
		PlayMode:   0,
		OsuVersion: 30000019,
		BeatmapMD5: md5,
		Username:   "Tester",
		Score:      123456,
		MaxCombo:   42,
		ReplayData: []*rplpa.ReplayData{
			{Time: 0, MouseX: 100, MouseY: 100, KeyPressed: &rplpa.KeyPressed{}},
			{Time: 100, MouseX: 120, MouseY: 110, KeyPressed: &rplpa.KeyPressed{}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func makeReplayTestLauncher(t *testing.T) (*launcher, *beatmap.BeatMap, string) {
	t.Helper()
	isolateLauncherConfig(t)

	cfg := settings.NewConfigFile()
	cfg.General.OsuLazerRealmPath = filepath.Join(t.TempDir(), "client.realm")
	realmPath := cfg.General.GetLazerRealmPath()

	stable := beatmap.NewBeatMap()
	stable.MD5 = "stable-md5"

	lazerMap := beatmap.NewBeatMap()
	lazerMap.MD5 = "lazer-md5"
	lazerMap.BaseDir = filepath.Join(env.DataDir(), "lazer-cache", "beatmap-sets", "abc")

	l := &launcher{
		bld:              newBuilder(),
		currentConfig:    cfg,
		stableBeatmaps:   []*beatmap.BeatMap{stable},
		stableMapsLoaded: true,
		lazerBeatmaps:    []*beatmap.BeatMap{lazerMap},
		lazerMapsRealm:   realmPath,
	}
	launcherConfig.ShowLazerMaps = false
	l.applyBeatmapSource(nil)

	return l, lazerMap, realmPath
}

func selectLazerReplayForTest(l *launcher, entry lazerReplayEntry) error {
	if !entry.Score.Replay.Exists || entry.Score.Replay.Path == "" {
		return errLazerNoLocalReplay
	}
	replay, err := l.loadReplayFile(entry.Score.Replay.Path)
	if err != nil {
		return err
	}
	realmPath := l.currentLazerRealmPath()
	if l.lazerBeatmaps == nil || l.lazerMapsRealm != realmPath {
		idx, err := buildLazerBeatmaps(realmPath, l.lazerCacheRoot())
		if err != nil {
			return err
		}
		l.setLazerBeatmapIndex(realmPath, idx)
	}
	bMap := l.findLazerBeatmapForReplay(entry, replay)
	if bMap == nil {
		return errLazerBeatmapUnavailable
	}
	if err := l.ensureLazerBeatmapMaterialized(bMap); err != nil {
		return err
	}
	l.configureSelectedLazerReplay(entry, replay, bMap)
	return nil
}

func TestSelectLazerReplaySwitchesSourceAndBuildsArgs(t *testing.T) {
	l, lazerMap, realmPath := makeReplayTestLauncher(t)
	seedPersistedShowLazerMaps(t, false)
	osrPath := filepath.Join(t.TempDir(), "score.osr")
	writeSyntheticOSR(t, osrPath, lazerMap.MD5)

	entry := lazerReplayEntry{
		Score: lazer.Score{Username: "Tester", Replay: lazer.FileRef{Filename: "score.osr", Path: osrPath, Exists: true}},
		MD5:   lazerMap.MD5,
	}
	if err := selectLazerReplayForTest(l, entry); err != nil {
		t.Fatalf("selectLazerReplayForTest: %v", err)
	}

	if !l.activeLazerSource || launcherConfig.ShowLazerMaps || persistedShowLazerMaps(t) || launcherConfig.CurrentMode != Replay {
		t.Errorf("source/mode = active:%v pref:%v persisted:%v mode:%v, want active true, pref/persisted false, mode Replay", l.activeLazerSource, launcherConfig.ShowLazerMaps, persistedShowLazerMaps(t), launcherConfig.CurrentMode)
	}
	if l.beatmaps[0] != lazerMap || l.bld.currentMap != lazerMap {
		t.Errorf("active/current map not Lazer: active=%v current=%v", l.beatmaps, l.bld.currentMap)
	}
	if l.bld.lazerRealm != realmPath || l.bld.replayPath != osrPath || l.bld.currentReplay == nil {
		t.Errorf("builder not configured: realm=%q replay=%q replayObj=%v", l.bld.lazerRealm, l.bld.replayPath, l.bld.currentReplay)
	}

	args := l.bld.getArguments()
	if !hasFlagValue(args, "-replay", osrPath) || !hasFlagValue(args, "-lazerRealm", realmPath) {
		t.Errorf("getArguments() = %v, want -replay and -lazerRealm", args)
	}
}

func TestSelectLazerReplayExtensionlessHashPath(t *testing.T) {
	l, lazerMap, realmPath := makeReplayTestLauncher(t)
	hash := "ab" + strings.Repeat("01", 31)
	hashPath := filepath.Join(t.TempDir(), "files", hash[:1], hash[:2], hash)
	if err := os.MkdirAll(filepath.Dir(hashPath), 0755); err != nil {
		t.Fatal(err)
	}
	writeSyntheticOSR(t, hashPath, lazerMap.MD5)

	// loadReplay still enforces the .osr extension for direct/drop paths.
	if _, err := l.loadReplay(hashPath); err == nil {
		t.Fatal("loadReplay should reject extensionless path")
	}

	// Lazer replays live at extensionless SHA256 paths in files/, so selectLazerReplayForTest must accept them.
	entry := lazerReplayEntry{
		Score: lazer.Score{Username: "Tester", Replay: lazer.FileRef{Filename: "score.osr", Path: hashPath, Exists: true}},
		MD5:   lazerMap.MD5,
	}
	if err := selectLazerReplayForTest(l, entry); err != nil {
		t.Fatalf("selectLazerReplayForTest(extensionless): %v", err)
	}

	if l.bld.currentMap != lazerMap || l.bld.replayPath != hashPath || l.bld.lazerRealm != realmPath {
		t.Errorf("builder mismatch: map=%v replay=%q realm=%q", l.bld.currentMap, l.bld.replayPath, l.bld.lazerRealm)
	}
}

func TestReplaySortByStrings(t *testing.T) {
	isolateLauncherConfig(t)

	want := map[ReplaySortBy]string{
		ReplaySortTitle:    "Title",
		ReplaySortArtist:   "Artist",
		ReplaySortScore:    "Score",
		ReplaySortAccuracy: "Accuracy",
		ReplaySortCombo:    "Combo",
		ReplaySortPlayer:   "Player",
	}
	for _, m := range replaySortMethods {
		if got := m.String(); got != want[m] {
			t.Errorf("ReplaySortBy(%d).String() = %q, want %q", m, got, want[m])
		}
	}
	if got := ReplaySortBy(99).String(); got != "" {
		t.Errorf("unknown ReplaySortBy.String() = %q, want empty", got)
	}
}

func makeFilterSortFixtures() []lazerReplayEntry {
	alphaMap := &lazer.Beatmap{
		Title:          "Alpha Song",
		TitleUnicode:   "アルファ曲",
		Artist:         "Zeta Artist",
		ArtistUnicode:  "ゼータ",
		DifficultyName: "Insane",
		Author:         "MapperOne",
		MD5Hash:        "md5-alpha",
	}
	betaMap := &lazer.Beatmap{
		Title:          "Beta Song",
		TitleUnicode:   "ベータ曲",
		Artist:         "Aaron Artist",
		ArtistUnicode:  "アーロン",
		DifficultyName: "Extra",
		Author:         "MapperTwo",
		MD5Hash:        "md5-beta",
	}

	return []lazerReplayEntry{
		{
			Score:   lazer.Score{ID: "a-low", Username: "charlie", TotalScore: 500000, MaxCombo: 150, Accuracy: 0.95},
			Beatmap: alphaMap, MD5: alphaMap.MD5Hash,
		},
		{
			Score:   lazer.Score{ID: "b-mid", Username: "Alice", TotalScore: 700000, MaxCombo: 300, Accuracy: 97.5},
			Beatmap: betaMap, MD5: betaMap.MD5Hash,
		},
		{
			Score:   lazer.Score{ID: "unk", Username: "dave", TotalScore: 600000, MaxCombo: 200, Accuracy: 0.99},
			Beatmap: nil, MD5: "md5-unknown-xyz",
		},
		{
			Score:   lazer.Score{ID: "a-high", Username: "bob", TotalScore: 900000, MaxCombo: 400, Accuracy: 0.98},
			Beatmap: alphaMap, MD5: alphaMap.MD5Hash,
		},
	}
}

func replayIDs(entries []lazerReplayEntry) []string {
	ids := make([]string, len(entries))
	for i, e := range entries {
		ids[i] = e.Score.ID
	}
	return ids
}

func TestFilterAndSortLazerReplayEntriesSorting(t *testing.T) {
	isolateLauncherConfig(t)

	entries := makeFilterSortFixtures()
	origOrder := strings.Join(replayIDs(entries), ",")

	cases := []struct {
		name      string
		sortBy    ReplaySortBy
		ascending bool
		want      []string
	}{
		// Same beatmap (alphaMap) ALWAYS keeps score descending (a-high before a-low).
		{name: "title asc", sortBy: ReplaySortTitle, ascending: true, want: []string{"a-high", "a-low", "b-mid", "unk"}},
		{name: "title desc keeps same-map score desc", sortBy: ReplaySortTitle, ascending: false, want: []string{"unk", "b-mid", "a-high", "a-low"}},
		{name: "artist asc", sortBy: ReplaySortArtist, ascending: true, want: []string{"b-mid", "a-high", "a-low", "unk"}},
		{name: "artist desc keeps same-map score desc", sortBy: ReplaySortArtist, ascending: false, want: []string{"unk", "a-high", "a-low", "b-mid"}},
		{name: "score asc", sortBy: ReplaySortScore, ascending: true, want: []string{"a-low", "unk", "b-mid", "a-high"}},
		{name: "score desc", sortBy: ReplaySortScore, ascending: false, want: []string{"a-high", "b-mid", "unk", "a-low"}},
		// Mixed accuracy representations: 0.95 (95%), 97.5 (97.5%), 0.98 (98%), 0.99 (99%).
		{name: "accuracy asc", sortBy: ReplaySortAccuracy, ascending: true, want: []string{"a-low", "b-mid", "a-high", "unk"}},
		{name: "accuracy desc", sortBy: ReplaySortAccuracy, ascending: false, want: []string{"unk", "a-high", "b-mid", "a-low"}},
		{name: "combo asc", sortBy: ReplaySortCombo, ascending: true, want: []string{"a-low", "unk", "b-mid", "a-high"}},
		{name: "combo desc", sortBy: ReplaySortCombo, ascending: false, want: []string{"a-high", "b-mid", "unk", "a-low"}},
		{name: "player asc", sortBy: ReplaySortPlayer, ascending: true, want: []string{"b-mid", "a-high", "a-low", "unk"}},
		{name: "player desc", sortBy: ReplaySortPlayer, ascending: false, want: []string{"unk", "a-low", "a-high", "b-mid"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := replayIDs(filterAndSortLazerReplayEntries(entries, "", tc.sortBy, tc.ascending))
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}

	if got := strings.Join(replayIDs(entries), ","); got != origOrder {
		t.Errorf("input slice was mutated: got %q, want %q", got, origOrder)
	}
}

func TestFilterAndSortLazerReplayEntriesSearch(t *testing.T) {
	isolateLauncherConfig(t)

	entries := makeFilterSortFixtures()

	cases := []struct {
		name  string
		query string
		want  []string
	}{
		{name: "empty whitespace", query: "   ", want: []string{"a-high", "a-low", "b-mid", "unk"}},
		{name: "title case-insensitive", query: "  BETA  ", want: []string{"b-mid"}},
		{name: "title unicode", query: "アルファ", want: []string{"a-high", "a-low"}},
		{name: "artist", query: "aaron", want: []string{"b-mid"}},
		{name: "artist unicode", query: "ゼータ", want: []string{"a-high", "a-low"}},
		{name: "difficulty", query: "insane", want: []string{"a-high", "a-low"}},
		{name: "author", query: "mappertwo", want: []string{"b-mid"}},
		{name: "combined artist and title", query: "zeta artist - alpha song", want: []string{"a-high", "a-low"}},
		{name: "combined unicode", query: "ゼータ - アルファ曲 [insane]", want: []string{"a-high", "a-low"}},
		{name: "unknown beatmap title", query: "unknown beatmap", want: []string{"unk"}},
		{name: "unknown beatmap md5", query: "unknown-xyz", want: []string{"unk"}},
		{name: "no matches", query: "does-not-exist", want: []string{}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := replayIDs(filterAndSortLazerReplayEntries(entries, tc.query, ReplaySortTitle, true))
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Errorf("query %q: got %v, want %v", tc.query, got, tc.want)
			}
		})
	}
}

func TestLazerReplayPopupRefreshFiltered(t *testing.T) {
	l, _, _ := makeReplayTestLauncher(t)
	p := newLazerReplayPopup(l)
	p.entries = makeFilterSortFixtures()
	launcherConfig.SortLazerReplaysBy = ReplaySortTitle
	launcherConfig.SortLazerReplaysAscending = true

	p.refreshFiltered()
	if got, want := strings.Join(replayIDs(p.filtered), ","), "a-high,a-low,b-mid,unk"; got != want {
		t.Errorf("default refreshFiltered = %q, want %q", got, want)
	}
	if got, want := strings.Join(p.rowIDs, ","), "a-high,a-low,b-mid,unk"; got != want {
		t.Errorf("default rowIDs = %q, want %q", got, want)
	}

	p.searchStr = "alpha"
	launcherConfig.SortLazerReplaysBy = ReplaySortScore
	launcherConfig.SortLazerReplaysAscending = true
	p.refreshFiltered()
	if got, want := strings.Join(replayIDs(p.filtered), ","), "a-low,a-high"; got != want {
		t.Errorf("filtered score asc refreshFiltered = %q, want %q", got, want)
	}
	if got, want := strings.Join(p.rowIDs, ","), "a-low,a-high"; got != want {
		t.Errorf("filtered score asc rowIDs = %q, want %q", got, want)
	}
}

func TestBuildLazerReplayRowIDs(t *testing.T) {
	if got := buildLazerReplayRowIDs(nil); got != nil {
		t.Fatalf("buildLazerReplayRowIDs(nil) = %v, want nil", got)
	}

	entries := []lazerReplayEntry{
		{Score: lazer.Score{ID: "abc"}},
		{Score: lazer.Score{ID: "abc"}},
		{Score: lazer.Score{ID: ""}},
		{Score: lazer.Score{ID: "id##1\x00x"}},
		{Score: lazer.Score{ID: "\x00\x00"}},
		{Score: lazer.Score{ID: "id__1x"}},
	}
	got := buildLazerReplayRowIDs(entries)
	want := []string{"abc", "abc_1", "idx2", "id__1x", "idx4", "id__1x_1"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("buildLazerReplayRowIDs = %q, want %q", got, want)
	}
}

func TestSelectLazerReplayErrors(t *testing.T) {
	l, _, _ := makeReplayTestLauncher(t)

	t.Run("missing local replay file", func(t *testing.T) {
		entry := lazerReplayEntry{Score: lazer.Score{Replay: lazer.FileRef{Filename: "score.osr", Path: "/missing.osr", Exists: false}}}
		if err := selectLazerReplayForTest(l, entry); err == nil || !strings.Contains(err.Error(), "No local replay file") {
			t.Errorf("expected missing file error, got %v", err)
		}
	})

	t.Run("corrupt replay file", func(t *testing.T) {
		broken := filepath.Join(t.TempDir(), "broken.osr")
		if err := os.WriteFile(broken, []byte("not a replay"), 0600); err != nil {
			t.Fatal(err)
		}
		entry := lazerReplayEntry{Score: lazer.Score{Replay: lazer.FileRef{Filename: "broken.osr", Path: broken, Exists: true}}}
		if err := selectLazerReplayForTest(l, entry); err == nil {
			t.Error("expected error for corrupt replay")
		}
	})

	t.Run("unknown beatmap", func(t *testing.T) {
		valid := filepath.Join(t.TempDir(), "score.osr")
		writeSyntheticOSR(t, valid, "unknown-md5")
		entry := lazerReplayEntry{
			Score: lazer.Score{Replay: lazer.FileRef{Filename: "score.osr", Path: valid, Exists: true}},
			MD5:   "unknown-md5",
		}
		if err := selectLazerReplayForTest(l, entry); err == nil || !strings.Contains(err.Error(), "not available") {
			t.Errorf("expected unknown beatmap error, got %v", err)
		}
	})
}

func TestLoadReplayFileHardening(t *testing.T) {
	isolateLauncherConfig(t)

	l := &launcher{bld: newBuilder()}

	t.Run("rejects directory", func(t *testing.T) {
		dir := t.TempDir()
		if _, err := l.loadReplayFile(dir); err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("expected non-regular file error, got %v", err)
		}
	})

	t.Run("rejects oversized replay", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "big.osr")
		if err := os.WriteFile(p, []byte("0123456789abcdef"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := readBoundedReplayFile(p, 8); err == nil || !strings.Contains(err.Error(), "exceeds") {
			t.Errorf("expected size limit error, got %v", err)
		}
	})

	t.Run("recovers parser panic", func(t *testing.T) {
		orig := parseReplayFunc
		parseReplayFunc = func([]byte) (*rplpa.Replay, error) {
			panic("synthetic rplpa crash")
		}
		t.Cleanup(func() { parseReplayFunc = orig })

		p := filepath.Join(t.TempDir(), "panic.osr")
		if err := os.WriteFile(p, []byte("payload"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := l.loadReplayFile(p); err == nil || !strings.Contains(err.Error(), "synthetic rplpa crash") {
			t.Errorf("expected recovered panic error, got %v", err)
		}
	})
}

func TestApplySelectedLazerReplayMainDoesNotBlock(t *testing.T) {
	l, lazerMap, _ := makeReplayTestLauncher(t)
	lazerMap.Dir = "unmaterialized-set"
	l.lazerSetSources = map[string]lazerSetSource{
		lazerMap.Dir: {
			realmPath: filepath.Join(t.TempDir(), "missing.realm"),
			setID:     "missing-set",
		},
	}

	// Mark the set as already in-flight so async materialization does not try
	// to touch disk or spawn a worker during this unit test.
	l.lazerMatInFlight = map[string][]func(error){
		lazerMap.Dir: nil,
	}

	replay := &knockoutReplay{
		path:         "/tmp/replay.osr",
		parsedReplay: &rplpa.Replay{PlayMode: 0, OsuVersion: 30000019, BeatmapMD5: lazerMap.MD5},
	}
	entry := lazerReplayEntry{
		Score: lazer.Score{Replay: lazer.FileRef{Filename: "score.osr", Path: replay.path, Exists: true}},
		MD5:   lazerMap.MD5,
	}

	if err := l.applySelectedLazerReplayMain(entry, replay); err != nil {
		t.Fatalf("applySelectedLazerReplayMain() returned error %v, want nil without blocking", err)
	}
	if !l.activeLazerSource || launcherConfig.ShowLazerMaps || launcherConfig.CurrentMode != Replay || l.bld.currentMap != lazerMap {
		t.Fatalf("replay selection state not applied: active=%v pref=%v mode=%v map=%v", l.activeLazerSource, launcherConfig.ShowLazerMaps, launcherConfig.CurrentMode, l.bld.currentMap)
	}
}

func TestReplayNilModElementAndLookupMD5AndPrecomputedDisplay(t *testing.T) {
	isolateLauncherConfig(t)

	t.Run("loadReplayFile and setReplay skip nil ModInfo elements", func(t *testing.T) {
		origParse := parseReplayFunc
		t.Cleanup(func() { parseReplayFunc = origParse })
		parseReplayFunc = func(_ []byte) (*rplpa.Replay, error) {
			return &rplpa.Replay{
				PlayMode:   0,
				OsuVersion: 30000019,
				BeatmapMD5: "abc123",
				ReplayData: []*rplpa.ReplayData{{}, {}},
				ScoreInfo: &rplpa.ScoreInfo{
					Mods: []*rplpa.ModInfo{nil, {Acronym: "HD"}, nil},
				},
			}, nil
		}
		p := filepath.Join(t.TempDir(), "nilmod.osr")
		if err := os.WriteFile(p, []byte("stub"), 0o600); err != nil {
			t.Fatal(err)
		}
		l := &launcher{bld: newBuilder()}
		rep, err := l.loadReplayFile(p)
		if err != nil {
			t.Fatalf("loadReplayFile failed: %v", err)
		}
		l.bld.setReplay(rep.parsedReplay)
	})

	t.Run("replayLookupMD5 prefers osr MD5 and rejects empty", func(t *testing.T) {
		emptyMap := &beatmap.BeatMap{MD5: ""}
		l := &launcher{lazerBeatmaps: []*beatmap.BeatMap{emptyMap}}
		if got := l.findLazerBeatmapForReplay(lazerReplayEntry{}, &knockoutReplay{parsedReplay: &rplpa.Replay{}}); got != nil {
			t.Fatalf("empty MD5 erroneously matched %v", got)
		}

		rep := &knockoutReplay{parsedReplay: &rplpa.Replay{BeatmapMD5: "osr-md5"}}
		entry := lazerReplayEntry{MD5: "entry-md5"}
		if got := replayLookupMD5(entry, rep); got != "osr-md5" {
			t.Fatalf("replayLookupMD5 = %q, want osr-md5", got)
		}
		if got := replayLookupMD5(entry, nil); got != "entry-md5" {
			t.Fatalf("replayLookupMD5(nil replay) = %q, want entry-md5", got)
		}
	})

	t.Run("buildLazerReplayEntries precomputes display strings", func(t *testing.T) {
		bm := []lazer.Beatmap{{Hash: "h1", MD5Hash: "m1", Artist: "Artist", Title: "Title", DifficultyName: "Insane"}}
		sc := []lazer.Score{{
			ID:           "s1",
			BeatmapHash:  "h1",
			Username:     "Player1",
			RulesetShort: "osu",
			TotalScore:   123456,
			MaxCombo:     500,
			Accuracy:     0.985,
			ModsJSON:     `[{"acronym":"HD"},{"acronym":"DT"}]`,
			Replay:       lazer.FileRef{Filename: "r.osr", Path: "/r.osr", Exists: true},
		}}
		entries := buildLazerReplayEntries(sc, bm)
		if len(entries) != 1 || !entries[0].precomputed {
			t.Fatalf("expected 1 precomputed entry, got %+v", entries)
		}
		if entries[0].displayMods() != "HD, DT" || entries[0].displayAccuracy() != "98.50%" {
			t.Errorf("unexpected precomputed display: mods=%q acc=%q", entries[0].displayMods(), entries[0].displayAccuracy())
		}
		if entries[0].mapTitle() != "Artist - Title [Insane]" || entries[0].displayPlayer() != "Player1" {
			t.Errorf("unexpected precomputed title/player: %q / %q", entries[0].mapTitle(), entries[0].displayPlayer())
		}
	})
}

func TestIsLazerReplayPopupOpen(t *testing.T) {
	pop := newLazerReplayPopup(&launcher{})
	l := &launcher{lazerReplayPopup: pop}
	if l.isLazerReplayPopupOpen() {
		t.Error("expected closed popup to report false")
	}
	l.popupStack = append(l.popupStack, pop)
	if !l.isLazerReplayPopupOpen() {
		t.Error("expected open popup to report true")
	}

	// NUL-only player names sanitize to empty and must fall back to "-".
	label := sanitizeImGuiLabel("\x00\x00")
	if label == "" {
		label = "-"
	}
	if label != "-" {
		t.Errorf("sanitized NUL-only player label = %q, want -", label)
	}
}

func TestLoadLazerReplayEntriesRealDB(t *testing.T) {
	realmPath := os.Getenv("DANSER_LAZER_REALM")
	if realmPath == "" {
		t.Skip("set DANSER_LAZER_REALM to run real database replay check")
	}
	entries, err := loadLazerReplayEntries(realmPath, t.TempDir())
	if err != nil {
		t.Fatalf("loadLazerReplayEntries(%q): %v", realmPath, err)
	}
	t.Logf("loaded %d local osu!lazer replay entries", len(entries))
	for _, e := range entries {
		if e.Score.Replay.Path == "" || !e.Score.Replay.Exists {
			t.Errorf("entry %q missing local replay file", e.Score.ID)
		}
		if _, err := (&launcher{}).loadReplayFile(e.Score.Replay.Path); err != nil {
			t.Errorf("loadReplayFile(%q): %v", e.Score.Replay.Path, err)
		}
	}
}
