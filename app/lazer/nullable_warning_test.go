package lazer

import (
	"fmt"
	"strings"
	"testing"

	"github.com/wieku/danser-go/app/lazer/realm"
)

func TestNullableHashSkipWarningsAreBounded(t *testing.T) {
	const rowCount = 40
	nulls := make([]bool, rowCount)
	for i := range nulls {
		nulls[i] = true
	}
	allNull := make([]string, rowCount)

	t.Run("BeatmapSets", func(t *testing.T) {
		b := newSyntheticRealmBuilder()
		ids := make([]string, rowCount)
		for i := range ids {
			ids[i] = fmt.Sprintf("set-%02d", i)
		}
		b.addTable("class_BeatmapSet", rowCount, []synthCol{
			{name: "ID", typ: realm.TypeString, leafRef: b.stringRefs(ids)},
			{name: "Hash", typ: realm.TypeString, attr: realm.AttrNullable, leafRef: b.nullableStringRefs(allNull, nulls)},
			{name: "DeletePending", typ: realm.TypeBool, leafRef: b.bits(1, make([]uint64, rowCount))},
		})
		store := openSyntheticStore(t, t.TempDir(), b)
		logBuf := captureLazerLogs(t)

		sets, err := store.BeatmapSets(false)
		if err != nil {
			t.Fatalf("BeatmapSets with many null hashes: %v", err)
		}
		if len(sets) != 0 {
			t.Fatalf("BeatmapSets returned %d sets, want 0", len(sets))
		}
		logged := logBuf.String()
		if got := strings.Count(logged, "WARNING: lazer: skipping BeatmapSet["); got != maxNullableHashWarnings {
			t.Fatalf("BeatmapSet skip warning count = %d, want %d; log=%q", got, maxNullableHashWarnings, logged)
		}
		if !strings.Contains(logged, fmt.Sprintf("skipped %d rows", rowCount)) {
			t.Fatalf("log missing bounded summary for %d skipped rows: %q", rowCount, logged)
		}
	})

	t.Run("Beatmaps", func(t *testing.T) {
		b := newSyntheticRealmBuilder()
		b.addTable("class_BeatmapMetadata", 0, []synthCol{
			{name: "Title", typ: realm.TypeString, leafRef: b.stringRefs(nil)},
		})
		ids := make([]string, rowCount)
		for i := range ids {
			ids[i] = fmt.Sprintf("bm-%02d", i)
		}
		b.addTable("class_Beatmap", rowCount, []synthCol{
			{name: "ID", typ: realm.TypeString, leafRef: b.stringRefs(ids)},
			{name: "MD5Hash", typ: realm.TypeString, attr: realm.AttrNullable, leafRef: b.nullableStringRefs(allNull, nulls)},
			{name: "Hash", typ: realm.TypeString, leafRef: b.stringRefs(allNull)},
			{name: "OnlineID", typ: realm.TypeInt, leafRef: b.bits(32, make([]uint64, rowCount))},
			{name: "Hidden", typ: realm.TypeBool, leafRef: b.bits(1, make([]uint64, rowCount))},
		})
		refs := make([]uint64, rowCount)
		for i := range refs {
			refs[i] = uint64(i)
		}
		beatmapList := b.bits(16, refs)
		b.addTable("class_BeatmapSet", 1, []synthCol{
			{name: "ID", typ: realm.TypeString, leafRef: b.stringRefs([]string{"set-valid"})},
			{name: "Hash", typ: realm.TypeString, leafRef: b.stringRefs([]string{"set-hash"})},
			{name: "OnlineID", typ: realm.TypeInt, leafRef: b.bits(32, []uint64{1})},
			{name: "DeletePending", typ: realm.TypeBool, leafRef: b.bits(1, []uint64{0})},
			{name: "Beatmaps", typ: realm.TypeLink, attr: realm.AttrList, leafRef: b.bits(32, []uint64{beatmapList})},
		})
		store := openSyntheticStore(t, t.TempDir(), b)
		logBuf := captureLazerLogs(t)

		beatmaps, err := store.BeatmapsWithOptions(false, false, false)
		if err != nil {
			t.Fatalf("BeatmapsWithOptions with many null MD5 hashes: %v", err)
		}
		if len(beatmaps) != 0 {
			t.Fatalf("BeatmapsWithOptions returned %d beatmaps, want 0", len(beatmaps))
		}
		logged := logBuf.String()
		if got := strings.Count(logged, "WARNING: lazer: skipping Beatmap key "); got != maxNullableHashWarnings {
			t.Fatalf("Beatmap skip warning count = %d, want %d; log=%q", got, maxNullableHashWarnings, logged)
		}
		if !strings.Contains(logged, fmt.Sprintf("skipped %d rows", rowCount)) {
			t.Fatalf("log missing bounded summary for %d skipped rows: %q", rowCount, logged)
		}
	})

	t.Run("Scores tolerate many null hashes without skipping", func(t *testing.T) {
		b := newSyntheticRealmBuilder()
		ids := make([]string, rowCount)
		for i := range ids {
			ids[i] = fmt.Sprintf("score-%02d", i)
		}
		validHashes := make([]string, rowCount)
		for i := range validHashes {
			validHashes[i] = fmt.Sprintf("HASH-%02d", i)
		}
		b.addTable("class_Score", rowCount, []synthCol{
			{name: "ID", typ: realm.TypeString, leafRef: b.stringRefs(ids)},
			{name: "BeatmapHash", typ: realm.TypeString, attr: realm.AttrNullable, leafRef: b.nullableStringRefs(allNull, nulls)},
			{name: "Hash", typ: realm.TypeString, attr: realm.AttrNullable, leafRef: b.nullableStringRefs(validHashes, nil)},
			{name: "OnlineID", typ: realm.TypeInt, leafRef: b.bits(32, make([]uint64, rowCount))},
			{name: "DeletePending", typ: realm.TypeBool, leafRef: b.bits(1, make([]uint64, rowCount))},
			{name: "Files", typ: realm.TypeLink, attr: realm.AttrList, leafRef: b.bits(32, make([]uint64, rowCount))},
		})
		store := openSyntheticStore(t, t.TempDir(), b)
		logBuf := captureLazerLogs(t)

		scores, err := store.ScoresWithOptions(false, false)
		if err != nil {
			t.Fatalf("ScoresWithOptions with many null BeatmapHashes: %v", err)
		}
		if len(scores) != rowCount {
			t.Fatalf("ScoresWithOptions returned %d scores, want %d", len(scores), rowCount)
		}
		for i, sc := range scores {
			if sc.BeatmapHash != "" || sc.Hash != validHashes[i] {
				t.Fatalf("score[%d] = %+v, want empty BeatmapHash and Hash %q", i, sc, validHashes[i])
			}
		}
		logged := logBuf.String()
		if strings.Contains(logged, "skipping Score[") || strings.Contains(logged, "skipped") {
			t.Fatalf("ScoresWithOptions should not log skip warnings for null hashes: %q", logged)
		}
	})
}
