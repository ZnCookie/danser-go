package launcher

import (
	"bytes"
	stdctx "context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"

	"github.com/wieku/danser-go/app/lazer"
	"github.com/wieku/danser-go/app/lazer/realm"
)

// buildReplayListFilterRealm builds 5 single-map sets: valid, hidden,
// DeletePending, missing .osu source blob, and non-mode-0 .osu content.
func buildReplayListFilterRealm(t *testing.T) (string, [5]string) {
	t.Helper()
	lazerDir := t.TempDir()
	filesDir := filepath.Join(lazerDir, "files")

	contents := [5][]byte{
		minimalOSU("Alpha", "Artist", "Easy", "a.mp3", "bg.png"),
		minimalOSU("Hidden", "Artist", "Easy", "a.mp3", "bg.png"),
		minimalOSU("Deleted", "Artist", "Easy", "a.mp3", "bg.png"),
		minimalOSU("Missing", "Artist", "Easy", "a.mp3", "bg.png"),
		[]byte(strings.Replace(string(minimalOSU("Mode3", "Artist", "Easy", "a.mp3", "bg.png")), "Mode: 0", "Mode: 3", 1)),
	}

	var hashes [5]string
	fileHashes := make([]string, 0, 5)
	filePaths := make([]string, 5)
	for i, c := range contents {
		h, p := writeTestLazerFile(t, filesDir, c)
		hashes[i] = h
		fileHashes = append(fileHashes, h)
		filePaths[i] = p
	}
	// Remove the 4th map's .osu blob to simulate a deleted/unavailable file.
	if err := os.Remove(filePaths[3]); err != nil {
		t.Fatal(err)
	}

	rb := newTestRealmBuilder()
	rb.addTable("class_Ruleset", 1, []testSynthCol{
		{name: "ShortName", typ: realm.TypeString, leafRef: rb.stringRefs([]string{"osu"})},
	})
	rb.addTable("class_File", 5, []testSynthCol{
		{name: "Hash", typ: realm.TypeString, leafRef: rb.stringRefs(fileHashes)},
	})
	usageLinks := make([]uint64, 5)
	filenames := make([]string, 5)
	setMapLinks := make([]uint64, 5)
	setBmLinks := make([]uint64, 5)
	hiddenVals := make([]uint64, 5)
	deleteVals := make([]uint64, 5)
	md5s := make([]string, 5)
	titles := make([]string, 5)
	for i := 0; i < 5; i++ {
		usageLinks[i] = uint64(i + 1)
		filenames[i] = "map.osu"
		setMapLinks[i] = rb.bits(16, []uint64{uint64(i)})
		setBmLinks[i] = rb.bits(16, []uint64{uint64(i)})
		md5s[i] = "md5-" + string(rune('a'+i))
		titles[i] = []string{"Alpha", "Hidden", "Deleted", "Missing", "Mode3"}[i]
	}
	hiddenVals[1] = 1
	deleteVals[2] = 1

	rb.addTable("class_RealmNamedFileUsage", 5, []testSynthCol{
		{name: "File", typ: realm.TypeLink, attr: realm.AttrNullable, leafRef: rb.bits(16, usageLinks)},
		{name: "Filename", typ: realm.TypeString, leafRef: rb.stringRefs(filenames)},
	})
	rb.addTable("class_BeatmapMetadata", 5, []testSynthCol{
		{name: "Title", typ: realm.TypeString, leafRef: rb.stringRefs(titles)},
		{name: "Artist", typ: realm.TypeString, leafRef: rb.stringRefs([]string{"Artist", "Artist", "Artist", "Artist", "Artist"})},
	})
	rb.addTable("class_Beatmap", 5, []testSynthCol{
		{name: "ID", typ: realm.TypeUUID, leafRef: rb.uuidRef([]string{"bm-0", "bm-1", "bm-2", "bm-3", "bm-4"})},
		{name: "DifficultyName", typ: realm.TypeString, leafRef: rb.stringRefs([]string{"Easy", "Easy", "Easy", "Easy", "Easy"})},
		{name: "MD5Hash", typ: realm.TypeString, leafRef: rb.stringRefs(md5s)},
		{name: "Hash", typ: realm.TypeString, leafRef: rb.stringRefs(fileHashes)},
		{name: "OnlineID", typ: realm.TypeInt, leafRef: rb.bits(32, []uint64{1, 2, 3, 4, 5})},
		{name: "Hidden", typ: realm.TypeBool, leafRef: rb.bits(1, hiddenVals)},
		{name: "Ruleset", typ: realm.TypeLink, attr: realm.AttrNullable, leafRef: rb.bits(16, []uint64{1, 1, 1, 1, 1})},
		{name: "Metadata", typ: realm.TypeLink, attr: realm.AttrNullable, leafRef: rb.bits(16, []uint64{1, 2, 3, 4, 5})},
	})
	setIDs := []string{"set-0", "set-1", "set-2", "set-3", "set-4"}
	setHashes := make([]string, 5)
	for i := 0; i < 5; i++ {
		setHashes[i] = strings.Repeat(string(rune('a'+i)), 64)
	}
	rb.addTable("class_BeatmapSet", 5, []testSynthCol{
		{name: "ID", typ: realm.TypeUUID, leafRef: rb.uuidRef(setIDs)},
		{name: "Hash", typ: realm.TypeString, leafRef: rb.stringRefs(setHashes)},
		{name: "OnlineID", typ: realm.TypeInt, leafRef: rb.bits(32, []uint64{11, 12, 13, 14, 15})},
		{name: "DeletePending", typ: realm.TypeBool, leafRef: rb.bits(1, deleteVals)},
		{name: "Files", typ: realm.TypeLink, attr: realm.AttrList, leafRef: rb.bits(32, setMapLinks)},
		{name: "Beatmaps", typ: realm.TypeLink, attr: realm.AttrList, leafRef: rb.bits(32, setBmLinks)},
	})

	realmPath := filepath.Join(lazerDir, "client.realm")
	if err := os.WriteFile(realmPath, rb.finish(), 0o600); err != nil {
		t.Fatal(err)
	}
	return realmPath, hashes
}

func TestLazerReplayAvailabilityMatchesLoadableMaps(t *testing.T) {
	isolateLauncherConfig(t)
	realmPath, hashes := buildReplayListFilterRealm(t)
	cacheRoot := t.TempDir()

	store, err := lazer.Open(realmPath, "")
	if err != nil {
		t.Fatalf("open realm: %v", err)
	}
	idx, loadable, err := buildLazerBeatmapsFromStore(store, realmPath, cacheRoot)
	if err != nil {
		t.Fatalf("buildLazerBeatmapsFromStore: %v", err)
	}
	if len(idx.maps) != 1 || len(loadable) != 1 {
		t.Fatalf("expected 1 loadable map, got idx=%d loadable=%d", len(idx.maps), len(loadable))
	}

	osrPath := filepath.Join(t.TempDir(), "score.osr")
	writeSyntheticOSR(t, osrPath, "md5-a")

	scores := make([]lazer.Score, 5)
	for i := 0; i < 5; i++ {
		scores[i] = lazer.Score{
			ID:           string(rune('a' + i)),
			RulesetShort: "osu",
			BeatmapHash:  hashes[i],
			Replay:       lazer.FileRef{Filename: "score.osr", Path: osrPath, Exists: true},
		}
	}
	entries := buildLazerReplayEntries(scores, loadable)
	if len(entries) != 5 {
		t.Fatalf("got %d entries, want 5", len(entries))
	}
	availableCount := 0
	for _, e := range entries {
		if e.Available() {
			availableCount++
			if e.Score.BeatmapHash != hashes[0] {
				t.Errorf("unexpected available entry for BeatmapHash %q", e.Score.BeatmapHash)
			}
		}
	}
	if availableCount != 1 {
		t.Fatalf("Available() count = %d, want 1 (hidden/deleted/missing/mode3 unavailable)", availableCount)
	}
}

func TestBackfillLazerReplayMD5sMatchesEmbeddedOSRAndCaps(t *testing.T) {
	isolateLauncherConfig(t)

	var buf bytes.Buffer
	origLogWriter := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(origLogWriter) })

	md5 := "0123456789abcdef0123456789abcdef"
	loadable := []lazer.Beatmap{{Hash: "real-sha", MD5Hash: md5, Title: "Song", Artist: "A", DifficultyName: "Easy"}}

	osrPath := filepath.Join(t.TempDir(), "embedded.osr")
	writeSyntheticOSR(t, osrPath, md5)

	scores := []lazer.Score{{
		ID:           "s1",
		RulesetShort: "osu",
		BeatmapHash:  strings.Repeat("f", 64), // mismatched lazer SHA-256
		Replay:       lazer.FileRef{Filename: "embedded.osr", Path: osrPath, Exists: true},
	}}
	before := buildLazerReplayEntries(scores, loadable)
	if len(before) != 1 || before[0].Available() {
		t.Fatalf("score should be unmatched before .osr fallback: %+v", before)
	}

	parsed, err := backfillLazerReplayMD5s(stdctx.Background(), scores, loadable)
	if err != nil || parsed != 1 {
		t.Fatalf("backfill parsed=%d err=%v, want 1, nil", parsed, err)
	}
	after := buildLazerReplayEntries(scores, loadable)
	if len(after) != 1 || !after[0].Available() || after[0].Beatmap.MD5Hash != md5 {
		t.Fatalf("expected Available()=true after .osr MD5 fallback, got %+v", after)
	}

	// Missing/unparseable .osr paths are bounded by maxFallbackOSRParses.
	missingDir := t.TempDir()
	many := make([]lazer.Score, maxFallbackOSRParses+50)
	for i := range many {
		many[i] = lazer.Score{
			ID:           "m",
			RulesetShort: "osu",
			BeatmapHash:  "nonmatching",
			Replay:       lazer.FileRef{Filename: "missing.osr", Path: filepath.Join(missingDir, "nope.osr"), Exists: true},
		}
	}
	parsed, err = backfillLazerReplayMD5s(stdctx.Background(), many, loadable)
	if err != nil || parsed != maxFallbackOSRParses {
		t.Fatalf("bounded backfill parsed=%d err=%v, want %d", parsed, err, maxFallbackOSRParses)
	}
	if out := buf.String(); strings.Count(out, "Failed to parse") != 1 {
		t.Fatalf("bounded backfill logged %d summaries, want exactly 1: %s", strings.Count(out, "Failed to parse"), out)
	}

	ctx, cancel := stdctx.WithCancel(stdctx.Background())
	cancel()
	parsed, err = backfillLazerReplayMD5s(ctx, many, loadable)
	if !errors.Is(err, stdctx.Canceled) || parsed != 0 {
		t.Fatalf("cancelled backfill parsed=%d err=%v, want 0, Canceled", parsed, err)
	}
}

func TestBackfillLazerReplayMD5sLogsBoundedFailureSamples(t *testing.T) {
	isolateLauncherConfig(t)

	var buf bytes.Buffer
	origLogWriter := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(origLogWriter) })

	dir := t.TempDir()
	scores := make([]lazer.Score, 5)
	for i := range scores {
		name := fmt.Sprintf("missing-%d.osr", i)
		scores[i] = lazer.Score{
			ID:           name,
			RulesetShort: "osu",
			BeatmapHash:  "nonmatching",
			Replay:       lazer.FileRef{Filename: name, Path: filepath.Join(dir, name), Exists: true},
		}
	}

	parsed, err := backfillLazerReplayMD5s(stdctx.Background(), scores, nil)
	if err != nil || parsed != len(scores) {
		t.Fatalf("backfill parsed=%d err=%v, want %d, nil", parsed, err, len(scores))
	}

	out := buf.String()
	if !strings.Contains(out, "Failed to parse 5 of 5 attempted local .osr files") {
		t.Fatalf("log missing summary count: %s", out)
	}
	for i := 0; i < 3; i++ {
		name := fmt.Sprintf("missing-%d.osr", i)
		if !strings.Contains(out, name) {
			t.Errorf("log missing sample %q: %s", name, out)
		}
	}
	for i := 3; i < len(scores); i++ {
		name := fmt.Sprintf("missing-%d.osr", i)
		if strings.Contains(out, name) {
			t.Errorf("log exceeded sample limit with %q: %s", name, out)
		}
	}

	// Failure samples must not leak the user's data directory.
	if strings.Contains(out, dir) {
		t.Errorf("log leaked the absolute data directory %q: %s", dir, out)
	}
	if !strings.Contains(out, "showing 3 of 5 failures") {
		t.Errorf("log does not state how many failures are shown: %s", out)
	}
}

func TestBackfillLazerReplayMD5sLogsMixedFailuresOnce(t *testing.T) {
	isolateLauncherConfig(t)

	var buf bytes.Buffer
	origLogWriter := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(origLogWriter) })

	md5 := "0123456789abcdef0123456789abcdef"
	osrPath := filepath.Join(t.TempDir(), "good.osr")
	writeSyntheticOSR(t, osrPath, md5)

	missingDir := t.TempDir()
	scores := []lazer.Score{
		{
			ID:           "good",
			RulesetShort: "osu",
			BeatmapHash:  "nonmatching",
			Replay:       lazer.FileRef{Filename: "good.osr", Path: osrPath, Exists: true},
		},
		{
			ID:           "missing-1",
			RulesetShort: "osu",
			BeatmapHash:  "nonmatching",
			Replay:       lazer.FileRef{Filename: "missing-1.osr", Path: filepath.Join(missingDir, "missing-1.osr"), Exists: true},
		},
		{
			ID:           "missing-2",
			RulesetShort: "osu",
			BeatmapHash:  "nonmatching",
			Replay:       lazer.FileRef{Filename: "missing-2.osr", Path: filepath.Join(missingDir, "missing-2.osr"), Exists: true},
		},
	}

	parsed, err := backfillLazerReplayMD5s(stdctx.Background(), scores, nil)
	if err != nil || parsed != 3 {
		t.Fatalf("backfill parsed=%d err=%v, want 3, nil", parsed, err)
	}

	if scores[0].ReplayInfo == nil {
		t.Fatal("valid .osr did not populate ReplayInfo")
	}
	if scores[1].ReplayInfo != nil || scores[2].ReplayInfo != nil {
		t.Fatal("unparseable .osr files populated ReplayInfo")
	}

	out := buf.String()
	if !strings.Contains(out, "Failed to parse 2 of 3 attempted local .osr files") {
		t.Fatalf("log missing mixed summary count: %s", out)
	}
	if count := strings.Count(out, "Failed to parse"); count != 1 {
		t.Fatalf("failure summary logged %d times, want 1: %s", count, out)
	}
	if strings.Contains(out, "good.osr") {
		t.Fatalf("log sampled a successfully parsed file: %s", out)
	}
}

func TestBackfillLazerReplayMD5sLogsNothingOnFullSuccess(t *testing.T) {
	isolateLauncherConfig(t)

	var buf bytes.Buffer
	origLogWriter := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(origLogWriter) })

	md5 := "0123456789abcdef0123456789abcdef"
	dir := t.TempDir()
	scores := make([]lazer.Score, 2)
	for i := range scores {
		name := fmt.Sprintf("good-%d.osr", i)
		path := filepath.Join(dir, name)
		writeSyntheticOSR(t, path, md5)
		scores[i] = lazer.Score{
			ID:           name,
			RulesetShort: "osu",
			BeatmapHash:  "nonmatching",
			Replay:       lazer.FileRef{Filename: name, Path: path, Exists: true},
		}
	}

	parsed, err := backfillLazerReplayMD5s(stdctx.Background(), scores, nil)
	if err != nil || parsed != 2 {
		t.Fatalf("backfill parsed=%d err=%v, want 2, nil", parsed, err)
	}
	for i := range scores {
		if scores[i].ReplayInfo == nil {
			t.Fatalf("score %d has no ReplayInfo", i)
		}
	}

	if out := buf.String(); strings.Contains(out, "Failed to parse") {
		t.Fatalf("unexpected failure log on full success: %s", out)
	}
}

// cancelAfterChecksContext reports Canceled once it has allowed a fixed number
// of nil Err results. backfillLazerReplayMD5s checks the context once per
// candidate, so this cancels the listing after a bounded number of failed .osr
// parses without relying on a specific total number of Err calls.
type cancelAfterChecksContext struct {
	stdctx.Context
	checks int
	allow  int
}

func (c *cancelAfterChecksContext) Err() error {
	if c.checks >= c.allow {
		return stdctx.Canceled
	}
	c.checks++
	return nil
}

func TestBackfillLazerReplayMD5sLogsFailuresOnContextCancel(t *testing.T) {
	isolateLauncherConfig(t)

	var buf bytes.Buffer
	origLogWriter := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(origLogWriter) })

	dir := t.TempDir()
	scores := make([]lazer.Score, 2)
	for i := range scores {
		name := fmt.Sprintf("missing-%d.osr", i)
		scores[i] = lazer.Score{
			ID:           name,
			RulesetShort: "osu",
			BeatmapHash:  "nonmatching",
			Replay:       lazer.FileRef{Filename: name, Path: filepath.Join(dir, name), Exists: true},
		}
	}

	ctx := &cancelAfterChecksContext{Context: stdctx.Background(), allow: 1}
	parsed, err := backfillLazerReplayMD5s(ctx, scores, nil)
	if !errors.Is(err, stdctx.Canceled) {
		t.Fatalf("backfill err=%v, want Canceled", err)
	}
	// At least one candidate must be attempted before cancellation so the
	// deferred summary has something to report.
	if parsed < 1 || parsed > len(scores) {
		t.Fatalf("backfill parsed=%d, want between 1 and %d", parsed, len(scores))
	}

	wantSummary := fmt.Sprintf("Failed to parse %d of %d attempted local .osr files", parsed, parsed)
	if out := buf.String(); !strings.Contains(out, wantSummary) {
		t.Fatalf("log missing summary on context cancel: %s", out)
	}
}

func TestLazerReplayPopupSelectUnavailableEntry(t *testing.T) {
	p := newLazerReplayPopup(&launcher{bld: newBuilder()})
	p.selectEntry(lazerReplayEntry{
		Beatmap: nil,
		Score:   lazer.Score{Replay: lazer.FileRef{Filename: "r.osr", Path: "/tmp/r.osr", Exists: true}},
	})
	if !errors.Is(p.selectErr, errLazerBeatmapUnavailable) || p.selecting {
		t.Fatalf("selectEntry on unavailable row: selectErr=%v selecting=%v", p.selectErr, p.selecting)
	}
}

// Lazer's files directory stores replays under their content hash, so failure
// samples must show the realm filename instead of the hash, without leaking the
// data directory.
func TestBackfillLazerReplayMD5sUsesRealmFileNameInFailureSamples(t *testing.T) {
	isolateLauncherConfig(t)

	var buf bytes.Buffer
	origLogWriter := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(origLogWriter) })

	dir := t.TempDir()
	hash := strings.Repeat("a", 64)
	hashPath := filepath.Join(dir, hash[:1], hash[:2], hash)

	t.Run("missing file", func(t *testing.T) {
		buf.Reset()
		scores := []lazer.Score{
			{
				ID:           "missing",
				RulesetShort: "osu",
				BeatmapHash:  "nonmatching",
				Replay: lazer.FileRef{
					Filename: "My Replay.osr",
					Path:     hashPath,
					Exists:   true,
				},
			},
		}

		parsed, err := backfillLazerReplayMD5s(stdctx.Background(), scores, nil)
		if err != nil || parsed != 1 {
			t.Fatalf("backfill parsed=%d err=%v, want 1, nil", parsed, err)
		}

		out := buf.String()
		if !strings.Contains(out, "open My Replay.osr:") {
			t.Fatalf("log does not name the realm replay file: %s", out)
		}
		if strings.Contains(out, dir) {
			t.Errorf("log leaked the absolute data directory %q: %s", dir, out)
		}
		if strings.Contains(out, hash) {
			t.Errorf("log shows the hashed file name instead of the realm filename: %s", out)
		}
	})

	t.Run("corrupt file", func(t *testing.T) {
		buf.Reset()
		if err := os.MkdirAll(filepath.Dir(hashPath), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(hashPath, []byte("not a replay"), 0644); err != nil {
			t.Fatal(err)
		}

		scores := []lazer.Score{
			{
				ID:           "corrupt",
				RulesetShort: "osu",
				BeatmapHash:  "nonmatching",
				Replay: lazer.FileRef{
					Filename: "Broken Replay.osr",
					Path:     hashPath,
					Exists:   true,
				},
			},
		}

		parsed, err := backfillLazerReplayMD5s(stdctx.Background(), scores, nil)
		if err != nil || parsed != 1 {
			t.Fatalf("backfill parsed=%d err=%v, want 1, nil", parsed, err)
		}

		out := buf.String()
		if !strings.Contains(out, "Broken Replay.osr") {
			t.Fatalf("log does not name the realm replay file: %s", out)
		}
		if strings.Contains(out, dir) {
			t.Errorf("log leaked the absolute data directory %q: %s", dir, out)
		}
		if strings.Contains(out, hash) {
			t.Errorf("log shows the hashed file name instead of the realm filename: %s", out)
		}
	})
}

func TestShortReplayParseErrorSanitizesControlCharacters(t *testing.T) {
	err := &fs.PathError{
		Op:   "open",
		Path: "/secret/data/" + strings.Repeat("a", 64),
		Err:  errors.New("permission\x1bdenied\r\n"),
	}

	msg := shortReplayParseError(err, "replay\nname\x1b[31m.osr", "/secret/data/"+strings.Repeat("a", 64))

	if strings.ContainsFunc(msg, unicode.IsControl) {
		t.Fatalf("shortReplayParseError left control characters in %q", msg)
	}
	if strings.Contains(msg, "/secret/data") {
		t.Fatalf("shortReplayParseError leaked the data directory: %q", msg)
	}
	if !strings.Contains(msg, "open replay name [31m.osr: permission denied") {
		t.Fatalf("shortReplayParseError = %q, want sanitized realm name and error", msg)
	}
}
