package lazer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func makeSourceFile(t *testing.T, dir, name, content string) FileRef {
	t.Helper()
	hash := sha256HexOf(content)
	p := filepath.Join(dir, hash[:1], hash[:2], hash)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return FileRef{Filename: name, Hash: hash, Path: p, Exists: true}
}

func sha256HexOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func testSet(files []FileRef) BeatmapSet {
	return BeatmapSet{
		ID:    "a4855e1083bb47c4b570310b2dd44106",
		Hash:  files[0].Hash,
		Files: files,
	}
}

func TestMaterializeBeatmapSet(t *testing.T) {
	srcRoot := t.TempDir()
	cacheRoot := filepath.Join(t.TempDir(), "nonexistent", "cache") // must be created
	f1 := makeSourceFile(t, srcRoot, "song.osu", "osu file content")
	f2 := makeSourceFile(t, srcRoot, "audio.mp3", "audio bytes")
	f3 := makeSourceFile(t, srcRoot, "SB/normal.png", "storyboard sprite")
	set := testSet([]FileRef{f1, f2, f3})

	res, err := MaterializeBeatmapSet(cacheRoot, set)
	if err != nil {
		t.Fatalf("MaterializeBeatmapSet: %v", err)
	}
	if res.Reused || res.Kind != "beatmap-set" || res.Key != set.Hash || res.SourceHash != set.Hash {
		t.Fatalf("unexpected result: %+v", res)
	}
	wantRoot := filepath.Join(cacheRoot, "beatmap-sets", set.Hash)
	if res.Root != wantRoot {
		t.Fatalf("Root=%q want %q", res.Root, wantRoot)
	}
	for _, name := range []string{"song.osu", "audio.mp3", "SB/normal.png"} {
		got, err := os.ReadFile(filepath.Join(res.Root, filepath.FromSlash(name)))
		if err != nil {
			t.Fatalf("read %q: %v", name, err)
		}
		srcName := name
		if name == "song.osu" {
			srcName = f1.Filename
		} else if name == "audio.mp3" {
			srcName = f2.Filename
		} else {
			srcName = f3.Filename
		}
		want := "osu file content"
		if srcName == f2.Filename {
			want = "audio bytes"
		} else if srcName == f3.Filename {
			want = "storyboard sprite"
		}
		if string(got) != want {
			t.Fatalf("content of %q = %q, want %q", name, got, want)
		}
	}
	if res.Linked+res.Copied != 3 {
		t.Fatalf("expected 3 materialized files, got linked=%d copied=%d", res.Linked, res.Copied)
	}
	probeDst := filepath.Join(t.TempDir(), "probe-link")
	if err := os.Link(f1.Path, probeDst); err == nil {
		_ = os.Remove(probeDst)
		// song.osu is force-copied so cache edits cannot write through to the
		// lazer blob inode; media files remain hardlinked when supported.
		if res.Linked != 2 || res.Copied != 1 {
			t.Fatalf("expected 2 hardlinks and 1 copy for song.osu, got linked=%d copied=%d", res.Linked, res.Copied)
		}
	}
	marker, err := readMarker(filepath.Join(res.Root, cacheMarkerName))
	if err != nil {
		t.Fatal(err)
	}
	if marker.Version != cacheMarkerVersion || marker.Kind != "beatmap-set" || marker.Key != set.Hash || marker.SourceHash != set.Hash || marker.FileCount != 3 {
		t.Fatalf("unexpected marker: %+v", marker)
	}
	markerText := string(mustReadFile(t, filepath.Join(res.Root, cacheMarkerName)))
	if strings.Contains(markerText, srcRoot) || strings.Contains(markerText, cacheRoot) {
		t.Fatalf("marker leaks local path: %s", markerText)
	}

	// Reuse: identical inputs must not rebuild.
	again, err := MaterializeBeatmapSet(cacheRoot, set)
	if err != nil {
		t.Fatal(err)
	}
	if !again.Reused || again.Root != res.Root || again.Linked != 0 || again.Copied != 0 {
		t.Fatalf("expected cache reuse, got %+v", again)
	}

	// Invalidation: deleting a cached file triggers reconstruction.
	if err := os.Remove(filepath.Join(res.Root, "SB", "normal.png")); err != nil {
		t.Fatal(err)
	}
	rebuilt, err := MaterializeBeatmapSet(cacheRoot, set)
	if err != nil {
		t.Fatal(err)
	}
	if rebuilt.Reused {
		t.Fatal("expected rebuild after missing cached file")
	}
	if _, err := os.Stat(filepath.Join(rebuilt.Root, "SB", "normal.png")); err != nil {
		t.Fatalf("rebuild did not restore file: %v", err)
	}

	// Invalidation: marker change triggers reconstruction.
	marker.FileCount = 99
	if err := os.Remove(filepath.Join(rebuilt.Root, cacheMarkerName)); err != nil {
		t.Fatal(err)
	}
	if err := writeMarker(filepath.Join(rebuilt.Root, cacheMarkerName), marker); err != nil {
		t.Fatal(err)
	}
	rebuilt2, err := MaterializeBeatmapSet(cacheRoot, set)
	if err != nil || rebuilt2.Reused {
		t.Fatalf("expected rebuild after marker change, reused=%v err=%v", rebuilt2.Reused, err)
	}
}

func TestMaterializeCopyFallback(t *testing.T) {
	srcRoot := t.TempDir()
	cacheRoot := t.TempDir()
	f := makeSourceFile(t, srcRoot, "map.osu", "copy me")
	set := testSet([]FileRef{f})

	orig := linkFile
	linkFile = func(_, _ string) error { return errors.New("EXDEV") }
	t.Cleanup(func() { linkFile = orig })

	res, err := MaterializeBeatmapSet(cacheRoot, set)
	if err != nil {
		t.Fatalf("copy fallback: %v", err)
	}
	if res.Linked != 0 || res.Copied != 1 {
		t.Fatalf("expected 1 copy, got linked=%d copied=%d", res.Linked, res.Copied)
	}
	got, err := os.ReadFile(filepath.Join(res.Root, "map.osu"))
	if err != nil || string(got) != "copy me" {
		t.Fatalf("copied content %q err=%v", got, err)
	}
	if sameFile(f.Path, filepath.Join(res.Root, "map.osu")) {
		t.Fatal("copy fallback unexpectedly created a hardlink")
	}
}

func TestMaterializeRejectsUnsafeInputs(t *testing.T) {
	srcRoot := t.TempDir()
	cacheRoot := t.TempDir()
	good := makeSourceFile(t, srcRoot, "ok.osu", "ok")

	cases := []struct {
		name string
		file FileRef
	}{
		{"traversal", FileRef{Filename: "../escape.osu", Hash: good.Hash, Path: good.Path}},
		{"absolute", FileRef{Filename: "/abs.osu", Hash: good.Hash, Path: good.Path}},
		{"backslash", FileRef{Filename: "a\\b.osu", Hash: good.Hash, Path: good.Path}},
		{"invalid utf8", FileRef{Filename: string([]byte{0xff, 0xfe}), Hash: good.Hash, Path: good.Path}},
		{"bad hash", FileRef{Filename: "x.osu", Hash: "not-a-hash", Path: good.Path}},
		{"missing source", FileRef{Filename: "missing.osu", Hash: sha256HexOf("missing"), Path: filepath.Join(srcRoot, "nonexistent")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			set := BeatmapSet{ID: "safe-id", Hash: good.Hash, Files: []FileRef{tc.file}}
			if _, err := MaterializeBeatmapSet(cacheRoot, set); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
	// No half-built cache directory may remain under beatmap-sets.
	entries, err := os.ReadDir(filepath.Join(cacheRoot, beatmapSetsDirName))
	if err == nil && len(entries) != 0 {
		t.Fatalf("leftover cache entries: %v", entries)
	}
}

func TestMaterializeInvalidCacheKey(t *testing.T) {
	cacheRoot := t.TempDir()
	if _, err := MaterializeBeatmapSet(cacheRoot, BeatmapSet{Hash: "bad", ID: "safe-id"}); err == nil {
		t.Fatal("expected error for invalid hash")
	}
	if _, err := MaterializeBeatmapSet(cacheRoot, BeatmapSet{ID: "../evil"}); err == nil {
		t.Fatal("expected error for unsafe ID")
	}
}

func TestMaterializeContentHashInvalidation(t *testing.T) {
	srcRoot := t.TempDir()
	cacheRoot := t.TempDir()
	f1 := makeSourceFile(t, srcRoot, "song.osu", "osu content")
	f2 := makeSourceFile(t, srcRoot, "audio.mp3", "audio v1")
	set := testSet([]FileRef{f1, f2})
	set.Hash = sha256HexOf("set-content-hash") // fixed source set hash

	first, err := MaterializeBeatmapSet(cacheRoot, set)
	if err != nil {
		t.Fatal(err)
	}
	if first.Reused {
		t.Fatal("first materialization should not be reused")
	}
	marker, err := readMarker(filepath.Join(first.Root, cacheMarkerName))
	if err != nil {
		t.Fatal(err)
	}
	if marker.Version != 2 || marker.ListHash != listDigest(set.Files) {
		t.Fatalf("marker digest/version incorrect: %+v", marker)
	}

	// Same set.Hash and same filenames, but one file's content SHA256 changes.
	f2New := makeSourceFile(t, srcRoot, "audio.mp3", "audio v2")
	if f2New.Hash == f2.Hash {
		t.Fatal("test fixture hashes must differ")
	}
	set.Files = []FileRef{f1, f2New}
	second, err := MaterializeBeatmapSet(cacheRoot, set)
	if err != nil {
		t.Fatal(err)
	}
	if second.Reused || second.Root != first.Root {
		t.Fatalf("expected rebuild on content hash change, got reused=%v root=%q", second.Reused, second.Root)
	}
	got, err := os.ReadFile(filepath.Join(second.Root, "audio.mp3"))
	if err != nil || string(got) != "audio v2" {
		t.Fatalf("stale audio content %q err=%v", got, err)
	}
	marker2, err := readMarker(filepath.Join(second.Root, cacheMarkerName))
	if err != nil {
		t.Fatal(err)
	}
	if marker2.ListHash == marker.ListHash {
		t.Fatal("list digest did not change with content hash")
	}
	if marker2.ListHash != listDigest(set.Files) {
		t.Fatalf("list digest mismatch: %q", marker2.ListHash)
	}

	// Old v1 marker must be invalidated automatically.
	marker.Version = 1
	if err := os.Remove(filepath.Join(second.Root, cacheMarkerName)); err != nil {
		t.Fatal(err)
	}
	if err := writeMarker(filepath.Join(second.Root, cacheMarkerName), marker); err != nil {
		t.Fatal(err)
	}
	third, err := MaterializeBeatmapSet(cacheRoot, set)
	if err != nil || third.Reused {
		t.Fatalf("expected v1 marker invalidation, reused=%v err=%v", third.Reused, err)
	}
}

func TestMaterializeRejectsEmptyCacheRoot(t *testing.T) {
	cwd := t.TempDir()
	t.Chdir(cwd)
	srcRoot := t.TempDir()
	f := makeSourceFile(t, srcRoot, "song.osu", "osu")
	set := testSet([]FileRef{f})
	for _, root := range []string{"", "   ", "\t\n "} {
		if _, err := MaterializeBeatmapSet(root, set); err == nil {
			t.Fatalf("expected error for cache root %q", root)
		}
		skin := Skin{ID: "safe-id", Kind: SkinLegacy, FileCount: 1, Files: []FileRef{f}}
		if _, err := MaterializeSkin(root, skin); err == nil {
			t.Fatalf("expected error for skin cache root %q", root)
		}
	}
	entries, err := os.ReadDir(cwd)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("empty cache root wrote into cwd: %v", entries)
	}
}
func TestMaterializeSkin(t *testing.T) {
	srcRoot := t.TempDir()
	cacheRoot := t.TempDir()
	f1 := makeSourceFile(t, srcRoot, "skin.ini", "[General]")
	f2 := makeSourceFile(t, srcRoot, "hitnormal.wav", "wav bytes")

	legacy := Skin{
		ID:              "1234567890abcdef1234567890abcdef",
		Name:            "User Legacy Skin",
		Hash:            sha256HexOf("skin-v1"),
		Kind:            SkinLegacy,
		LegacySupported: true,
		FileCount:       2,
		Files:           []FileRef{f1, f2},
	}
	res, err := MaterializeSkin(cacheRoot, legacy)
	if err != nil {
		t.Fatalf("MaterializeSkin: %v", err)
	}
	// The skin ID (not the content hash) is the cache key.
	if res.Key != legacy.ID || res.Root != filepath.Join(cacheRoot, "skins", legacy.ID) || res.SourceHash != legacy.Hash {
		t.Fatalf("unexpected skin cache: %+v", res)
	}
	if res.SkinINI != "skin.ini" {
		t.Fatalf("SkinINI=%q", res.SkinINI)
	}
	if got, err := os.ReadFile(filepath.Join(res.Root, "skin.ini")); err != nil || string(got) != "[General]" {
		t.Fatalf("skin.ini content %q err=%v", got, err)
	}
	again, err := MaterializeSkin(cacheRoot, legacy)
	if err != nil || !again.Reused {
		t.Fatalf("expected skin cache reuse, reused=%v err=%v", again.Reused, err)
	}

	// Changing the skin's source hash invalidates the ID-keyed cache.
	changed := legacy
	changed.Hash = sha256HexOf("skin-v2")
	updated, err := MaterializeSkin(cacheRoot, changed)
	if err != nil || updated.Reused || updated.Root != res.Root || updated.SourceHash != changed.Hash {
		t.Fatalf("expected rebuild on hash change, got %+v err=%v", updated, err)
	}

	if _, err := MaterializeSkin(cacheRoot, Skin{ID: "../evil", Kind: SkinLegacy, Files: []FileRef{f1}}); err == nil {
		t.Error("expected error for unsafe skin ID")
	}

	// Uppercase skin IDs normalize to a lowercase cache key directory.
	upper := legacy
	upper.ID = "ABCDEF1234567890ABCDEF1234567890"
	upperRes, err := MaterializeSkin(cacheRoot, upper)
	if err != nil {
		t.Fatalf("MaterializeSkin uppercase ID: %v", err)
	}
	wantUpperKey := strings.ToLower(upper.ID)
	if upperRes.Key != wantUpperKey || upperRes.Root != filepath.Join(cacheRoot, "skins", wantUpperKey) {
		t.Fatalf("uppercase skin cache = (key=%q, root=%q), want key=%q", upperRes.Key, upperRes.Root, wantUpperKey)
	}

	rejected := []Skin{
		{ID: "partial", Name: "Retro", Kind: SkinLegacyPartial, InstantiationInfo: "osu.Game.Skinning.RetroSkin, osu.Game", FileCount: 1, Files: []FileRef{f1}},
		{ID: "other", Name: "Argon", Kind: SkinOther, InstantiationInfo: "osu.Game.Skinning.ArgonSkin, osu.Game", FileCount: 1, Files: []FileRef{f1}},
		{ID: "protected", Name: "Protected", Kind: SkinLegacy, Protected: true, FileCount: 1, Files: []FileRef{f1}},
		{ID: "empty", Name: "Builtin", Kind: SkinLegacy, FileCount: 0},
	}
	for _, sk := range rejected {
		if _, err := MaterializeSkin(cacheRoot, sk); err == nil {
			t.Fatalf("expected rejection for skin %q (%s)", sk.Name, sk.Kind)
		}
	}
}

func TestCacheKeyRejectsReservedNamesAndLowercases(t *testing.T) {
	for _, bad := range []string{"CON", "con", "PRN", "AUX", "NUL", "COM1", "com9", "LPT1", "lpt9", "bad.name", "bad "} {
		if _, err := cacheKey("", bad); err == nil {
			t.Fatalf("cacheKey(%q) unexpectedly succeeded", bad)
		}
	}
	got, err := cacheKey("", "Safe_ID-123")
	if err != nil || got != "safe_id-123" {
		t.Fatalf("cacheKey = %q, %v; want safe_id-123", got, err)
	}
}

func TestPrepareFilesRejectsFileDirCollisions(t *testing.T) {
	srcRoot := t.TempDir()
	f1 := makeSourceFile(t, srcRoot, "SB", "file named SB")
	f2 := makeSourceFile(t, srcRoot, "sb/bg.png", "nested file")

	if _, err := prepareFiles(context.Background(), []FileRef{f1, f2}); err == nil {
		t.Fatal("expected collision error for SB followed by sb/bg.png")
	}
	if _, err := prepareFiles(context.Background(), []FileRef{f2, f1}); err == nil {
		t.Fatal("expected collision error for sb/bg.png followed by SB")
	}
}

func TestShouldTryHardlinkWindowsReadOnly(t *testing.T) {
	if shouldTryHardlink("windows", 0o444) {
		t.Fatal("windows read-only file must fall back to writable copy")
	}
	if !shouldTryHardlink("windows", 0o644) {
		t.Fatal("windows writable file should try hardlink")
	}
	if !shouldTryHardlink("linux", 0o444) {
		t.Fatal("linux read-only file should still allow hardlink")
	}
}

func TestValidateCacheDirRejectsSymlinks(t *testing.T) {
	srcRoot := t.TempDir()
	cacheRoot := t.TempDir()
	f := makeSourceFile(t, srcRoot, "SB/bg.png", "bg bytes")
	set := testSet([]FileRef{f})
	res, err := MaterializeBeatmapSet(cacheRoot, set)
	if err != nil {
		t.Fatal(err)
	}
	want := cacheMarker{
		Version:    cacheMarkerVersion,
		Kind:       "beatmap-set",
		Key:        res.Key,
		SourceHash: strings.ToLower(set.Hash),
		FileCount:  1,
		ListHash:   listDigest([]FileRef{f}),
	}

	// Replace subdirectory SB with a symlink to a directory containing bg.png.
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "bg.png"), []byte("bg bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	sbDir := filepath.Join(res.Root, "SB")
	if err := os.RemoveAll(sbDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, sbDir); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if ok, err := validateCacheDir(res.Root, []FileRef{f}, want); err == nil || ok {
		t.Fatalf("expected validateCacheDir to reject symlinked subdir, got ok=%v err=%v", ok, err)
	}

	// Replace target directory itself with a symlink.
	realTarget := res.Root + ".real"
	if err := os.Rename(res.Root, realTarget); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realTarget, res.Root); err != nil {
		t.Fatal(err)
	}
	if ok, err := validateCacheDir(res.Root, []FileRef{f}, want); err == nil || ok {
		t.Fatalf("expected validateCacheDir to reject symlinked target, got ok=%v err=%v", ok, err)
	}
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestMaterializeRealDataIntegration is skipped unless DANSER_LAZER_REALM is set.
// It materializes one osu!standard set into a temporary cache directory and
// never writes to the lazer installation.
func TestMaterializeRealDataIntegration(t *testing.T) {
	realmPath := os.Getenv("DANSER_LAZER_REALM")
	if realmPath == "" {
		t.Skip("set DANSER_LAZER_REALM to run real database materialization check")
	}
	store, err := Open(realmPath, "")
	if err != nil {
		t.Fatal(err)
	}
	sets, err := store.OsuBeatmapSets(false)
	if err != nil {
		t.Fatal(err)
	}
	if len(sets) == 0 {
		t.Skip("no osu!standard beatmap sets in database")
	}
	cacheRoot := t.TempDir()
	res, err := MaterializeBeatmapSet(cacheRoot, sets[0])
	if err != nil {
		t.Fatalf("materialize real set: %v", err)
	}
	for _, f := range sets[0].Files {
		p := filepath.Join(res.Root, filepath.FromSlash(f.Filename))
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("missing materialized file %q: %v", f.Filename, err)
		}
	}
	t.Logf("materialized %d files (%d linked, %d copied) into %s", len(res.Files), res.Linked, res.Copied, res.Root)
}

func TestMaterializeRejectsReservedCacheMarkerName(t *testing.T) {
	srcRoot := t.TempDir()
	cacheRoot := t.TempDir()
	const originalContent = "untouched source content"

	for _, name := range []string{cacheMarkerName, strings.ToUpper(cacheMarkerName)} {
		t.Run(name, func(t *testing.T) {
			f := makeSourceFile(t, srcRoot, name, originalContent)
			set := BeatmapSet{
				ID:    "safe-set",
				Hash:  f.Hash,
				Files: []FileRef{f},
			}
			if _, err := MaterializeBeatmapSet(cacheRoot, set); err == nil {
				t.Fatalf("MaterializeBeatmapSet accepted reserved filename %q", name)
			}
			sk := Skin{
				ID:              "1234567890abcdef1234567890abcdef",
				Name:            "Bad Skin",
				Kind:            SkinLegacy,
				LegacySupported: true,
				FileCount:       1,
				Files:           []FileRef{f},
			}
			if _, err := MaterializeSkin(cacheRoot, sk); err == nil {
				t.Fatalf("MaterializeSkin accepted reserved filename %q", name)
			}
			got, err := os.ReadFile(f.Path)
			if err != nil || string(got) != originalContent {
				t.Fatalf("source file mutated: got=%q err=%v", got, err)
			}
		})
	}
}

func TestWriteMarkerRefusesToOverwriteExistingFile(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "source.txt")
	dst := filepath.Join(dir, cacheMarkerName)
	const originalContent = "important lazer file"
	if err := os.WriteFile(src, []byte(originalContent), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(src, dst); err != nil {
		t.Fatal(err)
	}
	err := writeMarker(dst, cacheMarker{Version: cacheMarkerVersion, Kind: "beatmap-set", Key: "k"})
	if !errors.Is(err, os.ErrExist) {
		t.Fatalf("writeMarker on existing hardlink = %v, want os.ErrExist", err)
	}
	got, err := os.ReadFile(src)
	if err != nil || string(got) != originalContent {
		t.Fatalf("source content after failed writeMarker = %q, err=%v", got, err)
	}
}

func TestMaterializeCaseInsensitiveDuplicates(t *testing.T) {
	t.Run("same hash deduplicates cleanly", func(t *testing.T) {
		srcRoot := t.TempDir()
		cacheRoot := t.TempDir()
		f1 := makeSourceFile(t, srcRoot, "Audio.mp3", "same audio")
		f2 := FileRef{Filename: "audio.mp3", Hash: f1.Hash, Path: f1.Path, Exists: true}
		f3 := makeSourceFile(t, srcRoot, "SB/Bg.png", "same bg")
		f4 := FileRef{Filename: "sb/bg.png", Hash: strings.ToUpper(f3.Hash), Path: f3.Path, Exists: true}

		res, err := MaterializeBeatmapSet(cacheRoot, testSet([]FileRef{f1, f2, f3, f4}))
		if err != nil {
			t.Fatalf("expected same-hash case duplicates to deduplicate, got %v", err)
		}
		if len(res.Files) != 2 || res.Linked+res.Copied != 2 {
			t.Fatalf("expected 2 materialized files, got files=%v linked=%d copied=%d", res.Files, res.Linked, res.Copied)
		}
	})

	t.Run("different hash returns conflict error", func(t *testing.T) {
		srcRoot := t.TempDir()
		cacheRoot := t.TempDir()
		f1 := makeSourceFile(t, srcRoot, "Audio.mp3", "audio v1")
		f2 := makeSourceFile(t, srcRoot, "audio.mp3", "audio v2")

		_, err := MaterializeBeatmapSet(cacheRoot, testSet([]FileRef{f1, f2}))
		if err == nil || !strings.Contains(err.Error(), "conflicting duplicate filename") {
			t.Fatalf("expected conflicting duplicate filename error, got %v", err)
		}
		entries, rerr := os.ReadDir(filepath.Join(cacheRoot, beatmapSetsDirName))
		if rerr == nil && len(entries) != 0 {
			t.Fatalf("leftover cache entries after conflict: %v", entries)
		}
	})
}

func TestCacheRootHelpers(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	wantRoot := filepath.Join(dataDir, "lazer-cache")
	wantSkins := filepath.Join(wantRoot, "skins")
	if got := CacheRoot(dataDir); got != wantRoot {
		t.Errorf("CacheRoot = %q, want %q", got, wantRoot)
	}
	if got := SkinsCacheDir(dataDir); got != wantSkins {
		t.Errorf("SkinsCacheDir = %q, want %q", got, wantSkins)
	}
}

func TestMaterializeConcurrentReuse(t *testing.T) {
	srcRoot := t.TempDir()
	cacheRoot := t.TempDir()
	f1 := makeSourceFile(t, srcRoot, "song.osu", "osu concurrent content")
	f2 := makeSourceFile(t, srcRoot, "audio.mp3", "audio concurrent bytes")
	set := testSet([]FileRef{f1, f2})

	const workers = 8
	errs := make(chan error, workers)
	roots := make(chan string, workers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			res, err := MaterializeBeatmapSet(cacheRoot, set)
			if err != nil {
				errs <- err
				return
			}
			roots <- res.Root
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	close(roots)

	for err := range errs {
		t.Errorf("concurrent MaterializeBeatmapSet failed: %v", err)
	}
	wantRoot := filepath.Join(cacheRoot, beatmapSetsDirName, set.Hash)
	count := 0
	for root := range roots {
		if root != wantRoot {
			t.Errorf("got root %q, want %q", root, wantRoot)
		}
		count++
	}
	if count != workers {
		t.Errorf("got %d successful roots, want %d", count, workers)
	}
	if _, err := os.Stat(filepath.Join(wantRoot, "song.osu")); err != nil {
		t.Fatalf("missing materialized file after concurrent run: %v", err)
	}
}

func TestMaterializeSkipsMissingOptionalFilesAndRebuildsWhenRestored(t *testing.T) {
	srcRoot := t.TempDir()
	cacheRoot := t.TempDir()

	osu := makeSourceFile(t, srcRoot, "song.osu", "osu data")
	missingPath := filepath.Join(srcRoot, "missing-bg.jpg")
	missingHash := sha256HexOf("bg data")
	missing := FileRef{Filename: "bg.jpg", Hash: missingHash, Path: missingPath}

	set := BeatmapSet{
		ID:    "partial-set",
		Hash:  sha256HexOf("partial-set"),
		Files: []FileRef{osu, missing},
	}

	first, err := MaterializeBeatmapSet(cacheRoot, set)
	if err != nil {
		t.Fatalf("MaterializeBeatmapSet with missing optional file failed: %v", err)
	}
	if len(first.Files) != 1 || first.Files[0] != "song.osu" {
		t.Fatalf("materialized files = %v, want [song.osu]", first.Files)
	}
	if _, err := os.Stat(filepath.Join(first.Root, "song.osu")); err != nil {
		t.Fatalf("song.osu missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(first.Root, "bg.jpg")); !os.IsNotExist(err) {
		t.Fatalf("bg.jpg unexpectedly exists: err=%v", err)
	}

	// Restoring the missing file must invalidate the previous cache and materialize it.
	if err := os.WriteFile(missingPath, []byte("bg data"), 0o600); err != nil {
		t.Fatal(err)
	}
	second, err := MaterializeBeatmapSet(cacheRoot, set)
	if err != nil {
		t.Fatalf("MaterializeBeatmapSet after restore failed: %v", err)
	}
	if second.Reused {
		t.Fatal("expected rebuild after missing optional file appeared on disk")
	}
	if len(second.Files) != 2 {
		t.Fatalf("materialized files after restore = %v, want 2 files", second.Files)
	}
	if _, err := os.Stat(filepath.Join(second.Root, "bg.jpg")); err != nil {
		t.Fatalf("bg.jpg missing after restore: %v", err)
	}

	// Missing files with unsafe names or invalid hashes must still be rejected.
	badCases := []FileRef{
		{Filename: "../escape.jpg", Hash: missingHash, Path: filepath.Join(srcRoot, "nonexistent-1")},
		{Filename: "bad-hash.jpg", Hash: "not-a-sha256", Path: filepath.Join(srcRoot, "nonexistent-2")},
	}
	for _, bad := range badCases {
		badSet := BeatmapSet{ID: "bad-missing", Hash: sha256HexOf("bad-missing"), Files: []FileRef{osu, bad}}
		if _, err := MaterializeBeatmapSet(cacheRoot, badSet); err == nil {
			t.Errorf("expected error for invalid missing file %+v", bad)
		}
	}
}

func TestMaterializeSkinMissingOptionalAndAllMissing(t *testing.T) {
	srcRoot := t.TempDir()
	cacheRoot := t.TempDir()

	ini := makeSourceFile(t, srcRoot, "skin.ini", "[General]\nName: Test\n")
	missing := FileRef{Filename: "cursor.png", Hash: sha256HexOf("cursor"), Path: filepath.Join(srcRoot, "missing-cursor.png")}

	partial := Skin{
		ID:              "partial-skin",
		Name:            "Partial",
		Hash:            sha256HexOf("partial-skin"),
		Kind:            SkinLegacy,
		LegacySupported: true,
		FileCount:       2,
		Files:           []FileRef{ini, missing},
	}
	res, err := MaterializeSkin(cacheRoot, partial)
	if err != nil {
		t.Fatalf("MaterializeSkin with missing optional file failed: %v", err)
	}
	if len(res.Files) != 1 || res.Files[0] != "skin.ini" || res.SkinINI != "skin.ini" {
		t.Fatalf("unexpected materialized skin result: %+v", res)
	}

	allMissing := Skin{
		ID:              "empty-disk-skin",
		Name:            "AllMissing",
		Hash:            sha256HexOf("empty-disk-skin"),
		Kind:            SkinLegacy,
		LegacySupported: true,
		FileCount:       1,
		Files:           []FileRef{missing},
	}
	if _, err := MaterializeSkin(cacheRoot, allMissing); err == nil || !strings.Contains(err.Error(), "no available files") {
		t.Fatalf("expected all-missing skin error, got %v", err)
	}
}

func TestMaterializeSubdirCaseCanonicalization(t *testing.T) {
	srcRoot := t.TempDir()
	cacheRoot := t.TempDir()
	osu := makeSourceFile(t, srcRoot, "song.osu", "osu")
	a := makeSourceFile(t, srcRoot, "SB/a.png", "a")
	b := makeSourceFile(t, srcRoot, "sb/b.png", "b")

	res, err := MaterializeBeatmapSet(cacheRoot, BeatmapSet{
		ID:    "case-dirs",
		Hash:  sha256HexOf("case-dirs"),
		Files: []FileRef{osu, a, b},
	})
	if err != nil {
		t.Fatalf("MaterializeBeatmapSet: %v", err)
	}
	for _, want := range []string{"SB/a.png", "SB/b.png"} {
		found := false
		for _, got := range res.Files {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("canonical file %q missing from res.Files=%v", want, res.Files)
		}
	}
	if _, err := os.Stat(filepath.Join(res.Root, "SB", "b.png")); err != nil {
		t.Fatalf("SB/b.png not materialized under canonical dir: %v", err)
	}
}

func TestMaterializeForceCopiesSmallFilesAndVerifiesSHA256(t *testing.T) {
	t.Run("beatmap osu copied media linked", func(t *testing.T) {
		srcRoot := t.TempDir()
		cacheRoot := t.TempDir()
		const osuText = "osu file format v14\n"
		osu := makeSourceFile(t, srcRoot, "song.osu", osuText)
		audio := makeSourceFile(t, srcRoot, "audio.mp3", "audio bytes")
		set := testSet([]FileRef{osu, audio})

		res, err := MaterializeBeatmapSet(cacheRoot, set)
		if err != nil {
			t.Fatal(err)
		}
		cachedOSU := filepath.Join(res.Root, "song.osu")
		if sameFile(osu.Path, cachedOSU) {
			t.Fatal(".osu must not share inode with lazer source (hardlink write-through risk)")
		}
		if res.Copied < 1 {
			t.Fatalf("expected .osu to be counted as copied, got %+v", res)
		}
		probe := filepath.Join(t.TempDir(), "probe")
		if err := os.Link(audio.Path, probe); err == nil {
			_ = os.Remove(probe)
			if !sameFile(audio.Path, filepath.Join(res.Root, "audio.mp3")) {
				t.Fatal("media audio.mp3 should still be hardlinked when supported")
			}
		}

		// Editing the cached .osu in place must not modify the lazer source blob.
		if err := os.WriteFile(cachedOSU, []byte("edited in cache"), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := string(mustReadFile(t, osu.Path)); got != osuText {
			t.Fatalf("lazer source .osu was mutated through cache: %q", got)
		}
	})

	t.Run("skin.ini copied not linked", func(t *testing.T) {
		srcRoot := t.TempDir()
		cacheRoot := t.TempDir()
		ini := makeSourceFile(t, srcRoot, "skin.ini", "[General]\nName: X\n")
		wav := makeSourceFile(t, srcRoot, "hitnormal.wav", "wav data")
		sk := Skin{
			ID: "forcecopy-skin", Kind: SkinLegacy, Hash: sha256HexOf("skin-force"),
			FileCount: 2, Files: []FileRef{ini, wav},
		}
		res, err := MaterializeSkin(cacheRoot, sk)
		if err != nil {
			t.Fatal(err)
		}
		if sameFile(ini.Path, filepath.Join(res.Root, "skin.ini")) {
			t.Fatal("skin.ini must not share inode with lazer source")
		}
		probe := filepath.Join(t.TempDir(), "probe")
		if err := os.Link(wav.Path, probe); err == nil {
			_ = os.Remove(probe)
			if !sameFile(wav.Path, filepath.Join(res.Root, "hitnormal.wav")) {
				t.Fatal("skin wav should remain hardlinked when supported")
			}
		}
	})

	assertNoTempOrTarget := func(t *testing.T, parent, targetName string) {
		t.Helper()
		if _, err := os.Lstat(filepath.Join(parent, targetName)); !os.IsNotExist(err) {
			t.Fatalf("failed materialization committed target %q: err=%v", targetName, err)
		}
		entries, err := os.ReadDir(parent)
		if err == nil {
			for _, e := range entries {
				if strings.HasPrefix(e.Name(), ".tmp-") || strings.HasPrefix(e.Name(), ".old-") {
					t.Fatalf("staging dir left behind after failure: %q", e.Name())
				}
			}
		}
	}

	t.Run("tampered osu rejected and rolled back", func(t *testing.T) {
		srcRoot := t.TempDir()
		cacheRoot := t.TempDir()
		osu := makeSourceFile(t, srcRoot, "song.osu", "original osu body")
		if err := os.WriteFile(osu.Path, []byte("tampered osu body"), 0o644); err != nil {
			t.Fatal(err)
		}
		set := testSet([]FileRef{osu})
		_, err := MaterializeBeatmapSet(cacheRoot, set)
		if err == nil || !strings.Contains(err.Error(), "SHA256 mismatch") {
			t.Fatalf("expected SHA256 mismatch error, got %v", err)
		}
		assertNoTempOrTarget(t, filepath.Join(cacheRoot, beatmapSetsDirName), set.Hash)
	})

	t.Run("tampered skin.ini rejected and rolled back", func(t *testing.T) {
		srcRoot := t.TempDir()
		cacheRoot := t.TempDir()
		ini := makeSourceFile(t, srcRoot, "skin.ini", "[General]\n")
		if err := os.WriteFile(ini.Path, []byte("corrupted ini"), 0o644); err != nil {
			t.Fatal(err)
		}
		sk := Skin{
			ID: "tampered-skin", Kind: SkinLegacy, Hash: sha256HexOf("tampered-skin"),
			FileCount: 1, Files: []FileRef{ini},
		}
		_, err := MaterializeSkin(cacheRoot, sk)
		if err == nil || !strings.Contains(err.Error(), "SHA256 mismatch") {
			t.Fatalf("expected skin.ini SHA256 mismatch error, got %v", err)
		}
		assertNoTempOrTarget(t, filepath.Join(cacheRoot, skinsDirName), sk.ID)
	})

	t.Run("verifyFileSHA256 direct", func(t *testing.T) {
		dir := t.TempDir()
		p := filepath.Join(dir, "blob")
		if err := os.WriteFile(p, []byte("hello"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := verifyFileSHA256(p, sha256HexOf("hello")); err != nil {
			t.Fatalf("valid sha256 rejected: %v", err)
		}
		if err := verifyFileSHA256(p, strings.ToUpper(sha256HexOf("hello"))); err != nil {
			t.Fatalf("uppercase want hash rejected: %v", err)
		}
		if err := verifyFileSHA256(p, sha256HexOf("other")); err == nil {
			t.Fatal("wrong sha256 accepted")
		}
		if err := verifyFileSHA256(p, "bad-hex"); err == nil {
			t.Fatal("invalid want hex accepted")
		}
		if err := verifyFileSHA256(filepath.Join(dir, "missing"), sha256HexOf("hello")); err == nil {
			t.Fatal("missing file accepted")
		}
	})
}

func TestSafeFileNameRejectsNewWindowsDeviceNames(t *testing.T) {
	for _, name := range []string{
		"CONIN$", "conin$", "CONOUT$", "conout$", "CLOCK$", "clock$",
		"CONIN$.txt", "conin$.osu", "CONOUT$.ini", "conout$.txt", "clock$.osu",
		"CONIN$ .txt", "SB/conin$.png", "SB/CLOCK$.dat",
	} {
		if _, err := SafeFileName(name); err == nil {
			t.Errorf("SafeFileName(%q) accepted reserved device name", name)
		}
	}

	srcRoot := t.TempDir()
	cacheRoot := t.TempDir()
	good := makeSourceFile(t, srcRoot, "base", "payload")
	for _, name := range []string{"conin$.txt", "conout$.txt", "clock$.ini"} {
		f := FileRef{Filename: name, Hash: good.Hash, Path: good.Path, Exists: true}
		if _, err := MaterializeBeatmapSet(cacheRoot, BeatmapSet{ID: "devname-test", Hash: good.Hash, Files: []FileRef{f}}); err == nil {
			t.Errorf("MaterializeBeatmapSet accepted reserved filename %q", name)
		}
	}
}

func TestCtxReaderAndMidCopyContextCancellation(t *testing.T) {
	t.Run("ctxReader checks before pipe read", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		pr, pw := io.Pipe()
		defer pr.Close()
		defer pw.Close()

		r := ctxReader{ctx: ctx, r: pr}
		buf := make([]byte, 8)
		cancel()
		if _, err := r.Read(buf); !errors.Is(err, context.Canceled) {
			t.Fatalf("ctxReader.Read after cancel = %v, want context.Canceled", err)
		}
	})

	t.Run("mid-materialize cancel returns context.Canceled and cleans tmp", func(t *testing.T) {
		origLink := linkFile
		t.Cleanup(func() { linkFile = origLink })

		srcRoot := t.TempDir()
		f1 := makeSourceFile(t, srcRoot, "a.mp3", "first audio")
		f2 := makeSourceFile(t, srcRoot, "b.mp3", "second audio")
		set := testSet([]FileRef{f1, f2})
		cacheRoot := filepath.Join(t.TempDir(), "ctx-cache")

		started := make(chan struct{})
		proceed := make(chan struct{})
		var once sync.Once
		linkFile = func(_, _ string) error {
			once.Do(func() { close(started) })
			<-proceed
			return errors.New("EXDEV")
		}

		ctx, cancel := context.WithCancel(context.Background())
		errCh := make(chan error, 1)
		go func() {
			_, err := MaterializeBeatmapSetContext(ctx, cacheRoot, set)
			errCh <- err
		}()

		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("materialize did not reach copy fallback")
		}
		cancel()
		close(proceed)

		select {
		case err := <-errCh:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("mid-copy error = %v, want context.Canceled", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("MaterializeBeatmapSetContext did not return after cancel")
		}
		parent := filepath.Join(cacheRoot, beatmapSetsDirName)
		entries, err := os.ReadDir(parent)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("expected no committed or .tmp directories after cancel, got %v", entries)
		}
	})
}
