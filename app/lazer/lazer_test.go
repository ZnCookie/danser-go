package lazer

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"log"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wieku/danser-go/app/lazer/realm"
)

func TestValidateSHA256(t *testing.T) {
	valid := strings.Repeat("a", 64)
	if err := ValidateSHA256(valid); err != nil {
		t.Fatalf("valid lower hash rejected: %v", err)
	}
	if err := ValidateSHA256(strings.ToUpper(valid)); err != nil {
		t.Fatalf("valid upper hash rejected: %v", err)
	}
	for _, bad := range []string{"", "abc", valid[:63], valid[:63] + "g", strings.Repeat("z", 64)} {
		if err := ValidateSHA256(bad); err == nil {
			t.Fatalf("bad hash %q accepted", bad)
		}
	}
}

func TestSafeFileName(t *testing.T) {
	good := []string{"audio.mp3", "SB/normal.png", "Sub Dir/0-0.png", "replay.osr"}
	for _, name := range good {
		if got, err := SafeFileName(name); err != nil || got != name {
			t.Fatalf("SafeFileName(%q) = %q, %v", name, got, err)
		}
	}
	bad := []string{
		"", ".", "..", "../escape.mp3", "SB/../../x", "/abs.mp3", "C:/x.mp3",
		"foo.osu:bar", "SB/a:stream", ":hidden", "a\\b", "a\x00b",
		string([]byte{0xff, 0xfe}),
		"CON", "NUL.png", "SB/AUX.wav", "com1", "LPT9.osu",
		".lazer-cache.json.", "song.osu.", "song.osu ",
		"bad<name.png", "bad>name.png", `bad"name.png`, "bad|name.png", "bad?name.png", "bad*name.png",
		"bad\x01name.png",
	}
	for _, name := range bad {
		if _, err := SafeFileName(name); err == nil {
			t.Fatalf("SafeFileName(%q) accepted unsafe name", name)
		}
	}
}

func TestFindByHashAndExtEmptyHash(t *testing.T) {
	files := []FileRef{{Filename: "empty.osu", Hash: ""}}
	if _, ok := findByHashAndExt(files, "", ".osu"); ok {
		t.Fatal("findByHashAndExt must reject empty hash")
	}
}

func TestFindByNameNormalization(t *testing.T) {
	files := []FileRef{{Filename: "SB/bg.png", Hash: strings.Repeat("a", 64)}}
	if got, ok := findByName(files, ` ./SB\BG.PNG `); !ok || got.Filename != "SB/bg.png" {
		t.Fatalf("findByName failed to normalize path: got=%+v ok=%v", got, ok)
	}
}

func TestFilePath(t *testing.T) {
	dir := t.TempDir()
	s := &Store{FilesDir: dir}
	hash := strings.Repeat("ab", 32)
	p, err := s.FilePath(hash)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dir, "a", "ab", hash)
	if p != want {
		t.Fatalf("FilePath = %q, want %q", p, want)
	}
	if _, err := s.FilePath("../" + strings.Repeat("a", 61)); err == nil {
		t.Fatal("path traversal hash accepted")
	}
	emptyStore := &Store{}
	if _, err := emptyStore.FilePath(hash); err == nil {
		t.Fatal("empty FilesDir accepted")
	}
}

func TestClassifySkin(t *testing.T) {
	cases := []struct {
		info string
		want SkinKind
	}{
		{"", SkinLegacy},
		{"osu.Game.Skinning.LegacySkin, osu.Game", SkinLegacy},
		{"osu.Game.Skinning.DefaultLegacySkin, osu.Game", SkinLegacyPartial},
		{"osu.Game.Skinning.RetroSkin, osu.Game", SkinLegacyPartial},
		{"osu.Game.Skinning.ArgonSkin, osu.Game", SkinOther},
		{"osu.Game.Skinning.TrianglesSkin, osu.Game", SkinOther},
		{"osu.Game.Skinning.NotALegacySkinFactory, osu.Game", SkinOther},
		{"Custom.Namespace.LegacySkin, CustomAssembly", SkinLegacy},
		{"osu.Game.Skinning.ArgonSkin, LegacySkinAssembly", SkinOther},
	}
	for _, tc := range cases {
		got := ClassifySkin(tc.info)
		if got != tc.want {
			t.Fatalf("ClassifySkin(%q) = %q, want %q", tc.info, got, tc.want)
		}
		if supported := got == SkinLegacy; supported != (tc.want == SkinLegacy) {
			t.Fatalf("legacy support mismatch for %q", tc.info)
		}
	}
}

func writeBString(buf *[]byte, s string) {
	*buf = append(*buf, 11) // rplpa string marker
	*buf = append(*buf, byte(len(s)))
	*buf = append(*buf, s...)
}

func writeLE[T interface {
	~int8 | ~int16 | ~int32 | ~int64 | ~uint16 | ~uint32
}](buf *[]byte, v T) {
	var tmp [8]byte
	switch any(v).(type) {
	case int8:
		tmp[0] = byte(int8(v))
		*buf = append(*buf, tmp[:1]...)
	case uint16:
		binary.LittleEndian.PutUint16(tmp[:2], uint16(v))
		*buf = append(*buf, tmp[:2]...)
	case int32:
		binary.LittleEndian.PutUint32(tmp[:4], uint32(int32(v)))
		*buf = append(*buf, tmp[:4]...)
	case uint32:
		binary.LittleEndian.PutUint32(tmp[:4], uint32(v))
		*buf = append(*buf, tmp[:4]...)
	case int64:
		binary.LittleEndian.PutUint64(tmp[:8], uint64(int64(v)))
		*buf = append(*buf, tmp[:8]...)
	}
}

func minValidOSR() []byte {
	var b []byte
	writeLE(&b, int8(0))         // PlayMode
	writeLE(&b, int32(30000019)) // OsuVersion (lazer)
	writeBString(&b, "0123456789abcdef0123456789abcdef")
	writeBString(&b, "tester")
	writeBString(&b, "")
	for i := 0; i < 6; i++ {
		writeLE(&b, uint16(0)) // hit counts
	}
	writeLE(&b, int32(123456)) // Score
	writeLE(&b, uint16(50))    // MaxCombo
	writeLE(&b, int8(1))       // Fullcombo
	writeLE(&b, uint32(0))     // Mods
	writeBString(&b, "")       // Lifebar
	writeLE(&b, int64(638000000000000000))
	writeLE(&b, int32(0)) // ReplayData length
	writeLE(&b, int64(0)) // ScoreID
	return b
}

func TestParseReplayInfo(t *testing.T) {
	dir := t.TempDir()
	valid := filepath.Join(dir, "valid.osr")
	if err := os.WriteFile(valid, minValidOSR(), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := ParseReplayInfo(valid)
	if err != nil {
		t.Fatalf("valid .osr: %v", err)
	}
	if info.OsuVersion != 30000019 || !info.Lazer || info.Frames != 0 || info.PlayMode != 0 || info.Score != 123456 {
		t.Fatalf("unexpected replay info: %+v", info)
	}

	broken := filepath.Join(dir, "broken.osr")
	if err := os.WriteFile(broken, []byte("not a replay"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseReplayInfo(broken); err == nil {
		t.Fatal("expected error for malformed .osr")
	}
	if _, err := ParseReplayInfo(filepath.Join(dir, "missing.osr")); err == nil {
		t.Fatal("expected error for missing .osr")
	}
}

// TestRealStoreIntegration is skipped unless DANSER_LAZER_REALM points at a
// real client.realm. It never writes to the Realm file or files/ directory.
func TestRealStoreIntegration(t *testing.T) {
	realmPath := os.Getenv("DANSER_LAZER_REALM")
	if realmPath == "" {
		t.Skip("set DANSER_LAZER_REALM to run real database integration check")
	}
	store, err := Open(realmPath, "")
	if err != nil {
		t.Fatal(err)
	}
	allSets, err := store.BeatmapSets(false)
	if err != nil {
		t.Fatal(err)
	}
	sets, err := store.OsuBeatmapSets(false)
	if err != nil {
		t.Fatal(err)
	}
	if len(sets) == 0 || len(sets) > len(allSets) {
		t.Fatalf("unexpected osu set count: %d of %d", len(sets), len(allSets))
	}
	maps, err := store.Beatmaps(true, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(maps) == 0 {
		t.Fatal("no beatmaps found")
	}
	for _, bm := range maps {
		if bm.RulesetShort != "osu" {
			t.Fatalf("Beatmaps(true) returned non-osu ruleset %q for %s", bm.RulesetShort, bm.DifficultyName)
		}
	}
	stats, err := store.Stats()
	if err != nil {
		t.Fatal(err)
	}
	if stats.Beatmaps != len(maps) || stats.BeatmapSets != len(sets) || stats.BeatmapSetsAll != len(allSets) {
		t.Fatalf("Stats mismatch: %+v (maps=%d sets=%d allSets=%d)", stats, len(maps), len(sets), len(allSets))
	}
	withOSU := 0
	for _, bm := range maps {
		if bm.OSU.Exists && bm.Audio.Exists {
			withOSU++
		}
	}
	if withOSU == 0 {
		t.Fatal("no beatmap with existing .osu and audio files")
	}
	skins, err := store.Skins(false)
	if err != nil {
		t.Fatal(err)
	}
	if len(skins) == 0 {
		t.Fatal("no active skins in real database")
	}
	resolvedFiles := make(map[string]int)
	for _, sk := range skins {
		if sk.ID == "" {
			t.Fatalf("skin %q has empty decoded ID", sk.Name)
		}
		if sk.LegacySupported != (sk.Kind == SkinLegacy) {
			t.Fatalf("skin %q legacy support mismatch: kind=%s supported=%v", sk.Name, sk.Kind, sk.LegacySupported)
		}
		// Every active skin must be re-findable by its decoded ID. A real database
		// may contain both built-in skins and imported user Legacy skins; FindSkin
		// is read-only and must work for both. Files assertions only apply to
		// Legacy skins that carry a Files list: an imported legacy skin can
		// legitimately have an empty list (empty skin dir, all files removed).
		found, findErr := store.FindSkin(sk.ID, false)
		if findErr != nil {
			t.Fatalf("FindSkin(%q): %v", sk.ID, findErr)
		}
		if found == nil || found.ID != sk.ID {
			t.Fatalf("FindSkin(%q) = %+v, want matching skin", sk.ID, found)
		}
		resolved := len(found.Files)
		resolvedFiles[sk.ID] = resolved
		// User-importable legacy skins (plain LegacySkin, not the built-in
		// Retro/DefaultLegacy partials) carry their own Files list. A large
		// imported skin stores that list as a BPlusTreeInner; resolving it must
		// return the full list rather than silently zero. An empty Files list is
		// legal (empty import / removed files) and is logged, not fatal.
		if sk.Kind == SkinLegacy {
			if resolved != sk.FileCount {
				t.Fatalf("legacy skin %q file count mismatch: list=%d foundCount=%d foundLen=%d",
					sk.Name, sk.FileCount, found.FileCount, resolved)
			}
			if sk.FileCount > 0 {
				t.Logf("legacy skin %q: FileCount=%d, FindSkin resolved %d files",
					sk.Name, sk.FileCount, resolved)
			} else {
				t.Logf("legacy skin %q (%s) has an empty Files list; allowed", sk.Name, sk.ID)
			}
		}
	}

	// Listing-only path (resolveFiles=false, statFiles=false): buildSkin counts
	// Files via r.List without resolving/statting each usage. The Files B+tree
	// must still decode so FileCount is populated; this regressed for large
	// legacy skins when BPlusTreeInner elem[0] (compact meta) was read as a child.
	listed, listErr := store.SkinsWithOptions(false, false, false)
	if listErr != nil {
		t.Fatalf("SkinsWithOptions(list-only): %v", listErr)
	}
	listedLegacy := 0
	nonEmptyLegacy := 0
	for _, sk := range listed {
		if sk.Kind != SkinLegacy {
			continue
		}
		listedLegacy++
		expected := resolvedFiles[sk.ID]
		// The list-only count must agree with the FindSkin-resolved count. For a
		// non-empty legacy list this catches a BPlusTree regression to 0; an empty
		// legacy list (expected 0) is legal and does not false-fail.
		if sk.FileCount != expected {
			t.Fatalf("list-only legacy skin %q (%s): FileCount=%d, want FindSkin-resolved %d",
				sk.Name, sk.ID, sk.FileCount, expected)
		}
		if sk.FileCount > 0 {
			nonEmptyLegacy++
		} else {
			t.Logf("list-only legacy skin %q (%s) has an empty Files list; allowed", sk.Name, sk.ID)
		}
	}
	switch {
	case listedLegacy == 0:
		t.Log("no user Legacy skin in real database; skipped legacy Files list-path assertion")
	case nonEmptyLegacy == 0:
		t.Logf("%d Legacy skin(s) all have empty Files lists; non-empty list-path assertion skipped", listedLegacy)
	default:
		t.Logf("list-only path validated %d non-empty Legacy skin(s); FileCount cross-checked vs FindSkin", nonEmptyLegacy)
	}

	scores, err := store.Scores(false)
	if err != nil {
		t.Fatal(err)
	}
	for _, sc := range scores {
		if sc.ID == "" {
			t.Fatalf("score %q has empty decoded ID", sc.Username)
		}
	}

	// Active beatmap sets and beatmaps must carry decoded UUID IDs.
	for _, set := range allSets {
		if set.ID == "" {
			t.Fatalf("beatmap set %q has empty decoded ID", set.Hash)
		}
	}
	for _, bm := range maps {
		if bm.ID == "" || bm.SetID == "" {
			t.Fatalf("beatmap %q has empty decoded ID/SetID: %+v", bm.DifficultyName, bm)
		}
	}

	// FindBeatmapSet must hit by decoded ID. Check a bounded sample to keep the
	// read-only integration run fast.
	sampleSets := sets
	if len(sampleSets) > 3 {
		sampleSets = sampleSets[:3]
	}
	for _, set := range sampleSets {
		found, findErr := store.FindBeatmapSet(set.ID, "")
		if findErr != nil {
			t.Fatalf("FindBeatmapSet(%q): %v", set.ID, findErr)
		}
		if found == nil || found.ID != set.ID {
			t.Fatalf("FindBeatmapSet(%q) = %+v, want matching set", set.ID, found)
		}
	}
}

// syntheticRealmBuilder builds minimal valid Realm v24 files for store tests.
type syntheticRealmBuilder struct {
	buf    bytes.Buffer
	tables []namedTableRef
}

type namedTableRef struct {
	name string
	ref  uint64
}

func newSyntheticRealmBuilder() *syntheticRealmBuilder {
	b := &syntheticRealmBuilder{}
	b.buf.Write(make([]byte, 24)) // file header placeholder
	return b
}

func (b *syntheticRealmBuilder) node(inner bool, wtype, width uint8, size uint32, payload []byte) uint64 {
	for b.buf.Len()&7 != 0 {
		b.buf.WriteByte(0)
	}
	off := uint64(b.buf.Len())
	var widthEnc uint8
	for enc := uint8(0); enc <= 7; enc++ {
		w := uint8(0)
		if enc > 0 {
			w = 1 << (enc - 1)
		}
		if w == width {
			widthEnc = enc
			break
		}
	}
	flags := (wtype&3)<<3 | (widthEnc & 7)
	if inner {
		flags |= 0x80
	}
	b.buf.Write([]byte{'A', 'A', 'A', 'A', flags, byte(size >> 16), byte(size >> 8), byte(size)})
	b.buf.Write(payload)
	return off
}

func (b *syntheticRealmBuilder) bits(width uint8, elems []uint64) uint64 {
	var p bytes.Buffer
	var cur uint64
	curBits := uint8(0)
	for _, v := range elems {
		mask := uint64(1<<width) - 1
		if width == 64 {
			mask = ^uint64(0)
		}
		cur |= (v & mask) << curBits
		curBits += width
		for curBits >= 8 {
			p.WriteByte(byte(cur))
			cur >>= 8
			curBits -= 8
		}
	}
	if curBits > 0 {
		p.WriteByte(byte(cur))
	}
	return b.node(false, 0, width, uint32(len(elems)), p.Bytes())
}

func (b *syntheticRealmBuilder) shortStrings(width int, vals []string) uint64 {
	var p bytes.Buffer
	for _, s := range vals {
		slot := make([]byte, width)
		copy(slot, s)
		slot[width-1] = byte(width - 1 - len(s))
		p.Write(slot)
	}
	return b.node(false, 1, uint8(width), uint32(len(vals)), p.Bytes())
}

func (b *syntheticRealmBuilder) colKey(idx uint16, typ realm.ColumnType, attr realm.ColumnAttr) uint64 {
	return uint64(idx) | (uint64(typ) << 16) | (uint64(attr) << 22) | (1 << 30)
}

func (b *syntheticRealmBuilder) stringRefs(vals []string) uint64 {
	refs := make([]uint64, len(vals))
	for i, s := range vals {
		data := append([]byte(s), 0)
		refs[i] = b.node(false, 2, 0, uint32(len(data)), data)
	}
	return b.bits(32, refs)
}

// nullableStringRefs builds per-row string refs, using 0 for a legal null slot.
// Callers set the column attr to realm.AttrNullable when exercising null rows.
func (b *syntheticRealmBuilder) nullableStringRefs(vals []string, nullAt []bool) uint64 {
	refs := make([]uint64, len(vals))
	for i, s := range vals {
		if nullAt != nil && nullAt[i] {
			continue
		}
		data := append([]byte(s), 0)
		refs[i] = b.node(false, 2, 0, uint32(len(data)), data)
	}
	return b.bits(32, refs)
}

// synthUUIDBytes maps a short human-readable fixture label (<=16 bytes) to the
// 16 stored UUID bytes, ASCII zero-padded. The real v24 schema stores ID columns
// as TypeUUID ArrayFixedBytes blocks; this keeps fixtures readable while using
// the on-disk block layout.
func synthUUIDBytes(label string) [16]byte {
	var slot [16]byte
	copy(slot[:], []byte(label))
	return slot
}

// synthUUIDHex returns the 32-char lowercase hex ID the parser decodes for a label.
func synthUUIDHex(label string) string {
	slot := synthUUIDBytes(label)
	return hex.EncodeToString(slot[:])
}

// uuidRef builds a non-null TypeUUID ArrayFixedBytes block leaf for labels
// (wtypeMultiply=1, width=1, 8 slots per bitmap block).
func (b *syntheticRealmBuilder) uuidRef(labels []string) uint64 {
	const blockSlots = 8
	var payload bytes.Buffer
	for start := 0; start < len(labels); start += blockSlots {
		end := start + blockSlots
		if end > len(labels) {
			end = len(labels)
		}
		payload.WriteByte(0x00) // null bitmap: every ID slot is present
		for i := start; i < end; i++ {
			slot := synthUUIDBytes(labels[i])
			payload.Write(slot[:])
		}
	}
	return b.node(false, 1, 1, uint32(payload.Len()), payload.Bytes())
}

// doubleRef builds a non-null TypeDouble leaf, matching lazer's double
// properties such as Beatmap.Length/BPM/StarRating.
func (b *syntheticRealmBuilder) doubleRef(vals []float64) uint64 {
	bitsVals := make([]uint64, len(vals))
	for i, v := range vals {
		bitsVals[i] = math.Float64bits(v)
	}
	return b.bits(64, bitsVals)
}

// timestampRef builds a non-null TypeTimestamp leaf for whole-second UTC
// values, matching lazer's required DateTimeOffset properties such as
// BeatmapSet.DateAdded.
func (b *syntheticRealmBuilder) timestampRef(secs []int64) uint64 {
	const sentinel = uint64(0x7fffffff)
	secVals := make([]uint64, 0, len(secs)+1)
	secVals = append(secVals, sentinel)
	nanos := make([]uint64, len(secs))
	for i, s := range secs {
		secVals = append(secVals, uint64(s))
		nanos[i] = 0
	}
	return b.bits(32, []uint64{
		b.bits(32, secVals),
		b.bits(32, nanos),
	})
}

type synthCol struct {
	name    string
	typ     realm.ColumnType
	attr    realm.ColumnAttr
	leafRef uint64
}

func (b *syntheticRealmBuilder) addTable(name string, rowCount uint64, cols []synthCol) {
	types := make([]uint64, len(cols))
	attrs := make([]uint64, len(cols))
	keys := make([]uint64, len(cols))
	names := make([]string, len(cols))
	clusterElems := make([]uint64, 0, len(cols)+1)
	clusterElems = append(clusterElems, (rowCount<<1)|1)
	for i, c := range cols {
		types[i] = uint64(c.typ)
		attrs[i] = uint64(c.attr)
		keys[i] = b.colKey(uint16(i), c.typ, c.attr)
		names[i] = c.name
		clusterElems = append(clusterElems, c.leafRef)
	}
	spec := b.bits(32, []uint64{
		b.bits(8, types),
		b.shortStrings(32, names),
		b.bits(8, attrs),
		0, 0,
		b.bits(32, keys),
	})
	cluster := b.bits(32, clusterElems)
	top := b.bits(32, []uint64{spec, 0, cluster, 1})
	b.tables = append(b.tables, namedTableRef{name: name, ref: top})
}

func (b *syntheticRealmBuilder) finish(t *testing.T) []byte {
	t.Helper()
	names := make([]string, len(b.tables))
	refs := make([]uint64, len(b.tables))
	for i, tbl := range b.tables {
		names[i] = tbl.name
		refs[i] = tbl.ref
	}
	group := b.bits(32, []uint64{
		b.shortStrings(64, names),
		b.bits(32, refs),
	})
	data := b.buf.Bytes()
	binary.LittleEndian.PutUint64(data[0:8], group)
	copy(data[16:20], "T-DB")
	data[20] = 24
	return data
}

func openSyntheticStore(t *testing.T, filesDir string, b *syntheticRealmBuilder) *Store {
	t.Helper()
	dir := t.TempDir()
	realmPath := filepath.Join(dir, "client.realm")
	if err := os.WriteFile(realmPath, b.finish(t), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := Open(realmPath, filesDir)
	if err != nil {
		t.Fatalf("Open synthetic store: %v", err)
	}
	return st
}

func captureLazerLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	origOut := log.Writer()
	origFlags := log.Flags()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(origOut)
		log.SetFlags(origFlags)
	})
	return &buf
}

func TestBeatmapsWithOptionsAndFindBeatmap(t *testing.T) {
	filesDir := t.TempDir()
	osuFile := makeSourceFile(t, filesDir, "song.osu", "osu data")
	audioFile := makeSourceFile(t, filesDir, "audio.mp3", "audio data")
	taikoFile := makeSourceFile(t, filesDir, "taiko.osu", "taiko data")

	b := newSyntheticRealmBuilder()
	b.addTable("class_Ruleset", 2, []synthCol{
		{name: "ShortName", typ: realm.TypeString, leafRef: b.stringRefs([]string{"osu", "taiko"})},
	})
	b.addTable("class_RealmUser", 1, []synthCol{
		{name: "Username", typ: realm.TypeString, leafRef: b.stringRefs([]string{"Mapper"})},
	})
	b.addTable("class_File", 3, []synthCol{
		{name: "Hash", typ: realm.TypeString, leafRef: b.stringRefs([]string{osuFile.Hash, audioFile.Hash, taikoFile.Hash})},
	})
	b.addTable("class_RealmNamedFileUsage", 3, []synthCol{
		{name: "Filename", typ: realm.TypeString, leafRef: b.stringRefs([]string{"song.osu", "audio.mp3", "taiko.osu"})},
		{name: "File", typ: realm.TypeLink, attr: realm.AttrNullable, leafRef: b.bits(16, []uint64{1, 2, 3})},
	})
	b.addTable("class_BeatmapMetadata", 2, []synthCol{
		{name: "Title", typ: realm.TypeString, leafRef: b.stringRefs([]string{"Osu Song", "Taiko Song"})},
		{name: "TitleUnicode", typ: realm.TypeString, leafRef: b.stringRefs([]string{"Osu Song (Unicode)", "Taiko Song (Unicode)"})},
		{name: "Artist", typ: realm.TypeString, leafRef: b.stringRefs([]string{"Artist A", "Artist B"})},
		{name: "ArtistUnicode", typ: realm.TypeString, leafRef: b.stringRefs([]string{"Artist A (Unicode)", "Artist B (Unicode)"})},
		{name: "AudioFile", typ: realm.TypeString, leafRef: b.stringRefs([]string{"audio.mp3", ""})},
		{name: "BackgroundFile", typ: realm.TypeString, leafRef: b.stringRefs([]string{"", ""})},
		{name: "Author", typ: realm.TypeLink, attr: realm.AttrNullable, leafRef: b.bits(16, []uint64{1, 1})},
	})
	b.addTable("class_Beatmap", 3, []synthCol{
		{name: "ID", typ: realm.TypeUUID, leafRef: b.uuidRef([]string{"bm-osu", "bm-hidden", "bm-taiko"})},
		{name: "DifficultyName", typ: realm.TypeString, leafRef: b.stringRefs([]string{"Hard", "Hidden", "Oni"})},
		{name: "MD5Hash", typ: realm.TypeString, leafRef: b.stringRefs([]string{"AABBCCDD", "11223344", "DEADBEEF"})},
		{name: "Hash", typ: realm.TypeString, leafRef: b.stringRefs([]string{osuFile.Hash, osuFile.Hash, taikoFile.Hash})},
		{name: "OnlineID", typ: realm.TypeInt, leafRef: b.bits(32, []uint64{1001, 1002, 2001})},
		{name: "Hidden", typ: realm.TypeBool, leafRef: b.bits(1, []uint64{0, 1, 0})},
		{name: "Ruleset", typ: realm.TypeLink, attr: realm.AttrNullable, leafRef: b.bits(16, []uint64{1, 1, 2})},
		{name: "Metadata", typ: realm.TypeLink, attr: realm.AttrNullable, leafRef: b.bits(16, []uint64{1, 1, 2})},
		{name: "StarRating", typ: realm.TypeDouble, leafRef: b.doubleRef([]float64{4.25, 3.5, 5.0})},
		{name: "BPM", typ: realm.TypeDouble, leafRef: b.doubleRef([]float64{180, 200, 160})},
		{name: "Length", typ: realm.TypeDouble, leafRef: b.doubleRef([]float64{120000, 60000, 90000})},
	})
	set0BMs := b.bits(16, []uint64{0, 1})
	set1BMs := b.bits(16, []uint64{2})
	set0Files := b.bits(16, []uint64{0, 1})
	set1Files := b.bits(16, []uint64{2})
	b.addTable("class_BeatmapSet", 2, []synthCol{
		{name: "ID", typ: realm.TypeUUID, leafRef: b.uuidRef([]string{"set-osu", "set-taiko"})},
		{name: "Hash", typ: realm.TypeString, leafRef: b.stringRefs([]string{sha256HexOf("set-osu"), sha256HexOf("set-taiko")})},
		{name: "OnlineID", typ: realm.TypeInt, leafRef: b.bits(32, []uint64{500, 600})},
		{name: "DateAdded", typ: realm.TypeTimestamp, leafRef: b.timestampRef([]int64{1700000000, 1700000100})},
		{name: "DeletePending", typ: realm.TypeBool, leafRef: b.bits(1, []uint64{0, 0})},
		{name: "Beatmaps", typ: realm.TypeLink, attr: realm.AttrList, leafRef: b.bits(32, []uint64{set0BMs, set1BMs})},
		{name: "Files", typ: realm.TypeLink, attr: realm.AttrList, leafRef: b.bits(32, []uint64{set0Files, set1Files})},
	})

	store := openSyntheticStore(t, filesDir, b)

	// resolveFiles=false returns metadata with no FileRefs populated.
	metaOnly, err := store.BeatmapsWithOptions(true, false, false)
	if err != nil {
		t.Fatalf("BeatmapsWithOptions(metadata only): %v", err)
	}
	if len(metaOnly) != 1 || metaOnly[0].Title != "Osu Song" || metaOnly[0].MD5Hash != "AABBCCDD" {
		t.Fatalf("unexpected metaOnly: %+v", metaOnly)
	}
	if len(metaOnly[0].SetFiles) != 0 || metaOnly[0].OSU.Filename != "" || metaOnly[0].Audio.Filename != "" {
		t.Fatalf("resolveFiles=false must not populate files: %+v", metaOnly[0])
	}

	// Beatmaps(true, false) resolves files for the matching osu set only.
	resolved, err := store.Beatmaps(true, false)
	if err != nil {
		t.Fatalf("Beatmaps(true, false): %v", err)
	}
	if len(resolved) != 1 || !resolved[0].OSU.Exists || !resolved[0].Audio.Exists || len(resolved[0].SetFiles) != 2 {
		t.Fatalf("unexpected resolved beatmaps: %+v", resolved)
	}
	if resolved[0].TitleUnicode != "Osu Song (Unicode)" || resolved[0].ArtistUnicode != "Artist A (Unicode)" {
		t.Fatalf("unexpected unicode metadata: %+v", resolved[0])
	}
	if resolved[0].StarRating != 4.25 || resolved[0].BPM != 180 || resolved[0].Length != 120000 {
		t.Fatalf("unexpected double metadata: %+v", resolved[0])
	}
	if !resolved[0].SetDateAdded.Equal(time.Unix(1700000000, 0).UTC()) {
		t.Fatalf("SetDateAdded = %v, want 1700000000", resolved[0].SetDateAdded)
	}

	// FindBeatmap matches by onlineID and case-insensitive MD5.
	byID, err := store.FindBeatmap(true, "", 1001)
	if err != nil || byID == nil || byID.ID != synthUUIDHex("bm-osu") || !byID.OSU.Exists || len(byID.SetFiles) != 2 {
		t.Fatalf("FindBeatmap by ID: %+v err=%v", byID, err)
	}
	byMD5, err := store.FindBeatmap(true, "aabbccdd", -1)
	if err != nil || byMD5 == nil || byMD5.ID != synthUUIDHex("bm-osu") || !byMD5.Audio.Exists {
		t.Fatalf("FindBeatmap by MD5: %+v err=%v", byMD5, err)
	}
	// Hidden and taiko beatmaps are excluded when osuOnly=true.
	if got, err := store.FindBeatmap(true, "11223344", -1); err != nil || got != nil {
		t.Fatalf("expected nil for hidden beatmap, got %+v err=%v", got, err)
	}
	if got, err := store.FindBeatmap(true, "", 2001); err != nil || got != nil {
		t.Fatalf("expected nil for taiko beatmap with osuOnly=true, got %+v err=%v", got, err)
	}
	if got, err := store.FindBeatmap(false, "", 2001); err != nil || got == nil || got.ID != synthUUIDHex("bm-taiko") {
		t.Fatalf("expected taiko beatmap with osuOnly=false, got %+v err=%v", got, err)
	}
	if got, err := store.FindBeatmap(true, "", -1); err != nil || got != nil {
		t.Fatalf("expected nil for empty query, got %+v err=%v", got, err)
	}

	// BeatmapSummaries computes paths without calling os.Stat and leaves SetFiles nil.
	summaries, err := store.BeatmapSummaries(true, false)
	if err != nil {
		t.Fatalf("BeatmapSummaries: %v", err)
	}
	if len(summaries) != 1 || summaries[0].Title != "Osu Song" {
		t.Fatalf("unexpected summaries: %+v", summaries)
	}
	if summaries[0].SetFiles != nil {
		t.Fatalf("BeatmapSummaries must leave SetFiles nil, got %d items", len(summaries[0].SetFiles))
	}
	if summaries[0].OSU.Path != osuFile.Path || summaries[0].OSU.Exists {
		t.Fatalf("BeatmapSummaries OSU mismatch: %+v (want Path=%q Exists=false)", summaries[0].OSU, osuFile.Path)
	}
	if summaries[0].Audio.Path != audioFile.Path || summaries[0].Audio.Exists {
		t.Fatalf("BeatmapSummaries Audio mismatch: %+v (want Path=%q Exists=false)", summaries[0].Audio, audioFile.Path)
	}

	// FindBeatmapSet resolves Files (with os.Stat) only for the matched set.
	foundSet, err := store.FindBeatmapSet(strings.ToUpper(synthUUIDHex("set-osu")), "")
	if err != nil || foundSet == nil || foundSet.ID != synthUUIDHex("set-osu") || len(foundSet.Files) != 2 || !foundSet.Files[0].Exists {
		t.Fatalf("FindBeatmapSet by ID: %+v err=%v", foundSet, err)
	}
	h32 := synthUUIDHex("set-osu")
	hyphenID := strings.ToUpper(h32[:8] + "-" + h32[8:12] + "-" + h32[12:16] + "-" + h32[16:20] + "-" + h32[20:])
	if byHyphen, err := store.FindBeatmapSet(hyphenID, ""); err != nil || byHyphen == nil || byHyphen.ID != h32 {
		t.Fatalf("FindBeatmapSet by hyphenated UUID %q: got %+v err=%v", hyphenID, byHyphen, err)
	}
	foundByHash, err := store.FindBeatmapSet("", strings.ToUpper(sha256HexOf("set-taiko")))
	if err != nil || foundByHash == nil || foundByHash.ID != synthUUIDHex("set-taiko") || len(foundByHash.Files) != 1 || !foundByHash.Files[0].Exists {
		t.Fatalf("FindBeatmapSet by Hash: %+v err=%v", foundByHash, err)
	}
	if got, err := store.FindBeatmapSet("missing", ""); err != nil || got != nil {
		t.Fatalf("expected nil for missing set, got %+v err=%v", got, err)
	}
	if got, err := store.FindBeatmapSet("  ", "  "); err != nil || got != nil {
		t.Fatalf("expected nil for empty set query, got %+v err=%v", got, err)
	}
}

func TestScoresWithOptions(t *testing.T) {
	filesDir := t.TempDir()
	badOSR := makeSourceFile(t, filesDir, "bad.osr", "corrupt replay bytes")

	b := newSyntheticRealmBuilder()
	b.addTable("class_Ruleset", 1, []synthCol{
		{name: "ShortName", typ: realm.TypeString, leafRef: b.stringRefs([]string{"osu"})},
	})
	b.addTable("class_RealmUser", 1, []synthCol{
		{name: "Username", typ: realm.TypeString, leafRef: b.stringRefs([]string{"Player1"})},
	})
	b.addTable("class_File", 1, []synthCol{
		{name: "Hash", typ: realm.TypeString, leafRef: b.stringRefs([]string{badOSR.Hash})},
	})
	b.addTable("class_RealmNamedFileUsage", 1, []synthCol{
		{name: "Filename", typ: realm.TypeString, leafRef: b.stringRefs([]string{"bad.osr"})},
		{name: "File", typ: realm.TypeLink, attr: realm.AttrNullable, leafRef: b.bits(16, []uint64{1})},
	})
	scoreFiles := b.bits(16, []uint64{0})
	b.addTable("class_Score", 1, []synthCol{
		{name: "ID", typ: realm.TypeUUID, leafRef: b.uuidRef([]string{"score-1"})},
		{name: "BeatmapHash", typ: realm.TypeString, leafRef: b.stringRefs([]string{"AABB"})},
		{name: "Hash", typ: realm.TypeString, leafRef: b.stringRefs([]string{badOSR.Hash})},
		{name: "Mods", typ: realm.TypeString, leafRef: b.stringRefs([]string{"[]"})},
		{name: "TotalScore", typ: realm.TypeInt, leafRef: b.bits(32, []uint64{123456})},
		{name: "MaxCombo", typ: realm.TypeInt, leafRef: b.bits(32, []uint64{50})},
		{name: "OnlineID", typ: realm.TypeInt, leafRef: b.bits(32, []uint64{0})},
		{name: "DeletePending", typ: realm.TypeBool, leafRef: b.bits(1, []uint64{0})},
		{name: "User", typ: realm.TypeLink, attr: realm.AttrNullable, leafRef: b.bits(16, []uint64{1})},
		{name: "Ruleset", typ: realm.TypeLink, attr: realm.AttrNullable, leafRef: b.bits(16, []uint64{1})},
		{name: "Files", typ: realm.TypeLink, attr: realm.AttrList, leafRef: b.bits(32, []uint64{scoreFiles})},
	})

	store := openSyntheticStore(t, filesDir, b)

	// Without replay parsing, corrupt .osr is not read or parsed.
	noParse, err := store.ScoresWithOptions(false, false)
	if err != nil {
		t.Fatalf("ScoresWithOptions(false, false): %v", err)
	}
	if len(noParse) != 1 || noParse[0].Username != "Player1" || !noParse[0].Replay.Exists {
		t.Fatalf("unexpected score metadata: %+v", noParse)
	}
	if noParse[0].ReplayInfo != nil || noParse[0].ReplayParseError != "" {
		t.Fatalf("parseReplays=false must not parse .osr: %+v", noParse[0])
	}

	// Default Scores parses the .osr and records the parse error.
	parsed, err := store.Scores(false)
	if err != nil {
		t.Fatalf("Scores(false): %v", err)
	}
	if len(parsed) != 1 || parsed[0].ReplayParseError == "" {
		t.Fatalf("expected ReplayParseError for corrupt .osr, got %+v", parsed)
	}
}

func TestSkinsWithOptionsFindSkinAndStats(t *testing.T) {
	filesDir := t.TempDir()
	ini := makeSourceFile(t, filesDir, "skin.ini", "[General]")
	arg := makeSourceFile(t, filesDir, "argon.json", "{}")

	b := newSyntheticRealmBuilder()
	b.addTable("class_Ruleset", 2, []synthCol{
		{name: "ShortName", typ: realm.TypeString, leafRef: b.stringRefs([]string{"osu", "taiko"})},
	})
	b.addTable("class_File", 2, []synthCol{
		{name: "Hash", typ: realm.TypeString, leafRef: b.stringRefs([]string{ini.Hash, arg.Hash})},
	})
	b.addTable("class_RealmNamedFileUsage", 2, []synthCol{
		{name: "Filename", typ: realm.TypeString, leafRef: b.stringRefs([]string{"skin.ini", "argon.json"})},
		{name: "File", typ: realm.TypeLink, attr: realm.AttrNullable, leafRef: b.bits(16, []uint64{1, 2})},
	})
	skin0Files := b.bits(16, []uint64{0})
	skin1Files := b.bits(16, []uint64{1})
	b.addTable("class_Skin", 2, []synthCol{
		{name: "ID", typ: realm.TypeUUID, leafRef: b.uuidRef([]string{"skin-legacy", "skin-argon"})},
		{name: "Name", typ: realm.TypeString, leafRef: b.stringRefs([]string{"My Legacy", "Argon"})},
		{name: "Creator", typ: realm.TypeString, leafRef: b.stringRefs([]string{"User", "ppy"})},
		{name: "InstantiationInfo", typ: realm.TypeString, leafRef: b.stringRefs([]string{"osu.Game.Skinning.LegacySkin, osu.Game", "osu.Game.Skinning.ArgonSkin, osu.Game"})},
		{name: "Hash", typ: realm.TypeString, leafRef: b.stringRefs([]string{ini.Hash, arg.Hash})},
		{name: "Protected", typ: realm.TypeBool, leafRef: b.bits(1, []uint64{0, 1})},
		{name: "DeletePending", typ: realm.TypeBool, leafRef: b.bits(1, []uint64{0, 0})},
		{name: "Files", typ: realm.TypeLink, attr: realm.AttrList, leafRef: b.bits(32, []uint64{skin0Files, skin1Files})},
	})
	b.addTable("class_Beatmap", 1, []synthCol{
		{name: "ID", typ: realm.TypeUUID, leafRef: b.uuidRef([]string{"bm-1"})},
		{name: "OnlineID", typ: realm.TypeInt, attr: realm.AttrNullable, leafRef: b.bits(32, []uint64{0})},
		{name: "Hidden", typ: realm.TypeBool, leafRef: b.bits(1, []uint64{0})},
		{name: "Ruleset", typ: realm.TypeLink, attr: realm.AttrNullable, leafRef: b.bits(16, []uint64{1})},
	})
	set0BMs := b.bits(16, []uint64{0})
	set1BMs := b.bits(16, []uint64{})
	b.addTable("class_BeatmapSet", 2, []synthCol{
		{name: "ID", typ: realm.TypeUUID, leafRef: b.uuidRef([]string{"set-1", "set-2"})},
		{name: "Hash", typ: realm.TypeString, leafRef: b.stringRefs([]string{sha256HexOf("hash-a"), sha256HexOf("hash-b")})},
		{name: "OnlineID", typ: realm.TypeInt, leafRef: b.bits(32, []uint64{10, 20})},
		{name: "DeletePending", typ: realm.TypeBool, leafRef: b.bits(1, []uint64{0, 0})},
		{name: "Beatmaps", typ: realm.TypeLink, attr: realm.AttrList, leafRef: b.bits(32, []uint64{set0BMs, set1BMs})},
		{name: "Files", typ: realm.TypeLink, attr: realm.AttrList, leafRef: b.bits(32, []uint64{b.bits(16, []uint64{}), b.bits(16, []uint64{})})},
	})
	b.addTable("class_BeatmapMetadata", 0, []synthCol{
		{name: "Title", typ: realm.TypeString, leafRef: b.stringRefs(nil)},
	})
	b.addTable("class_Score", 0, []synthCol{
		{name: "DeletePending", typ: realm.TypeBool, leafRef: b.bits(1, nil)},
	})

	store := openSyntheticStore(t, filesDir, b)

	// SkinsWithOptions(false, false, false) skips usageList entirely.
	noFiles, err := store.SkinsWithOptions(false, false, false)
	if err != nil {
		t.Fatalf("SkinsWithOptions: %v", err)
	}
	if len(noFiles) != 2 || len(noFiles[0].Files) != 0 || len(noFiles[1].Files) != 0 {
		t.Fatalf("expected no resolved files, got %+v", noFiles)
	}
	if noFiles[0].FileCount != 1 || noFiles[1].FileCount != 1 {
		t.Fatalf("expected FileCount=1 from list length, got %+v", noFiles)
	}

	// Skins(false) skips usageList for protected/SkinOther skins.
	resolved, err := store.Skins(false)
	if err != nil {
		t.Fatalf("Skins(false): %v", err)
	}
	if len(resolved[0].Files) != 1 || !resolved[0].SkinINI.Exists {
		t.Fatalf("expected legacy skin files resolved, got %+v", resolved[0])
	}
	if len(resolved[1].Files) != 0 {
		t.Fatalf("expected protected/Argon skin to skip usageList, got %+v", resolved[1])
	}

	// FindSkin resolves the requested skin only.
	sk, err := store.FindSkin(strings.ToUpper(synthUUIDHex("skin-legacy")), false)
	if err != nil || sk == nil || sk.ID != synthUUIDHex("skin-legacy") || len(sk.Files) != 1 {
		t.Fatalf("FindSkin: %+v err=%v", sk, err)
	}
	if got, err := store.FindSkin("missing", false); err != nil || got != nil {
		t.Fatalf("expected nil for missing skin, got %+v err=%v", got, err)
	}

	// Stats computes counts in a single pass.
	stats, err := store.Stats()
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if stats.BeatmapSetsAll != 2 || stats.BeatmapSets != 1 || stats.Beatmaps != 1 || stats.Skins != 2 || stats.Scores != 0 {
		t.Fatalf("unexpected Stats: %+v", stats)
	}

	// FindBeatmapSet prefers setID match over setHash match.
	byIDOverHash, err := store.FindBeatmapSet(synthUUIDHex("set-2"), sha256HexOf("hash-a"))
	if err != nil || byIDOverHash == nil || byIDOverHash.ID != synthUUIDHex("set-2") {
		t.Fatalf("FindBeatmapSet should prefer ID over Hash: got %+v err=%v", byIDOverHash, err)
	}
	withOsu, err := store.FindBeatmapSet(synthUUIDHex("set-1"), "")
	if err != nil || withOsu == nil || !withOsu.HasOsuBeatmap || withOsu.OsuBeatmapCount != 1 {
		t.Fatalf("FindBeatmapSet should populate osu counts: got %+v err=%v", withOsu, err)
	}

	// FindBeatmap with onlineID == 0 must not match rows with NULL/0 OnlineID.
	if got, err := store.FindBeatmap(true, "", 0); err != nil || got != nil {
		t.Fatalf("FindBeatmap(onlineID=0) matched %+v err=%v", got, err)
	}
}

// TestCriticalColumnDecodeFailureReturnsError ensures a decode failure on a
// critical identity column (Skin.ID) is propagated through the existing error
// return values instead of silently yielding empty IDs or nil Find matches.
func TestCriticalColumnDecodeFailureReturnsError(t *testing.T) {
	filesDir := t.TempDir()
	b := newSyntheticRealmBuilder()
	// TypeUUID ID column whose leaf uses the wrong array wtype (a raw
	// wtypeIgnore node), simulating a corrupt or unsupported v24 UUID layout.
	badID := b.node(false, 2, 0, 4, []byte{0, 1, 2, 3})
	b.addTable("class_Skin", 1, []synthCol{
		{name: "ID", typ: realm.TypeUUID, leafRef: badID},
		{name: "DeletePending", typ: realm.TypeBool, leafRef: b.bits(1, []uint64{0})},
	})
	store := openSyntheticStore(t, filesDir, b)

	if _, err := store.Skins(false); err == nil {
		t.Fatal("Skins: expected error for corrupt ID column, got nil")
	}
	if _, err := store.FindSkin(synthUUIDHex("anything"), false); err == nil {
		t.Fatal("FindSkin: expected error for corrupt ID column, got nil")
	}
}

// TestMissingCriticalColumnReturnsError verifies M1: when a required identity or
// matching column is entirely absent from the table spec (schema drift or a
// fixture that omitted it), queries return an error instead of silently yielding
// empty IDs or nil matches. Legal nulls and present-but-corrupt leaves are covered
// by TestCriticalColumnDecodeFailureReturnsError and the nullable/UUID tests.
func TestMissingCriticalColumnReturnsError(t *testing.T) {
	filesDir := t.TempDir()
	b := newSyntheticRealmBuilder()

	// class_Skin with no ID column at all (only DeletePending).
	b.addTable("class_Skin", 1, []synthCol{
		{name: "DeletePending", typ: realm.TypeBool, leafRef: b.bits(1, []uint64{0})},
	})

	// Minimal beatmap/set: class_Beatmap intentionally omits both MD5Hash and
	// OnlineID; the set carries the Beatmaps list so FindBeatmap reaches the
	// per-beatmap matching column reads.
	b.addTable("class_Beatmap", 1, []synthCol{
		{name: "ID", typ: realm.TypeString, leafRef: b.stringRefs([]string{"bm-1"})},
		{name: "Hidden", typ: realm.TypeBool, leafRef: b.bits(1, []uint64{0})},
	})
	bmList := b.bits(16, []uint64{0})
	b.addTable("class_BeatmapSet", 1, []synthCol{
		{name: "ID", typ: realm.TypeString, leafRef: b.stringRefs([]string{"set-1"})},
		{name: "Hash", typ: realm.TypeString, leafRef: b.stringRefs([]string{"set-hash"})},
		{name: "DeletePending", typ: realm.TypeBool, leafRef: b.bits(1, []uint64{0})},
		{name: "Beatmaps", typ: realm.TypeLink, attr: realm.AttrList, leafRef: b.bits(32, []uint64{bmList})},
	})
	// FindBeatmap resolves the metadata table up front; an empty one suffices.
	b.addTable("class_BeatmapMetadata", 0, []synthCol{
		{name: "Title", typ: realm.TypeString, leafRef: b.stringRefs(nil)},
	})

	store := openSyntheticStore(t, filesDir, b)

	if _, err := store.Skins(false); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("Skins with missing ID column: err=%v, want not-found error", err)
	}
	if _, err := store.FindSkin("any-id", false); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("FindSkin with missing ID column: err=%v, want not-found error", err)
	}

	// osuOnly=false skips the Ruleset filter short-circuit before the column read.
	if _, err := store.FindBeatmap(false, "md5-anything", -1); err == nil || !strings.Contains(err.Error(), "MD5Hash") {
		t.Fatalf("FindBeatmap with missing MD5Hash column: err=%v, want MD5Hash error", err)
	}
	if _, err := store.FindBeatmap(false, "", 1001); err == nil || !strings.Contains(err.Error(), "OnlineID") {
		t.Fatalf("FindBeatmap with missing OnlineID column: err=%v, want OnlineID error", err)
	}
}

func TestParseReplayInfoOversized(t *testing.T) {
	dir := t.TempDir()
	huge := filepath.Join(dir, "huge.osr")
	f, err := os.Create(huge)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxReplayFileSize + 1); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()
	if _, err := ParseReplayInfo(huge); err == nil {
		t.Fatal("expected error for oversized replay file")
	}
}

func TestFindByNameNormalizesLeadingSpaces(t *testing.T) {
	files := []FileRef{{Filename: " audio.mp3", Hash: sha256HexOf("a"), Path: "/x"}}
	if got, ok := findByName(files, "audio.mp3"); !ok || got.Filename != " audio.mp3" {
		t.Fatalf("findByName(leading space) = (%+v, %v), want match", got, ok)
	}
}

func TestLoadBeatmapSummaryRejectsSymlinkOSU(t *testing.T) {
	dir := t.TempDir()
	realOSU := filepath.Join(dir, "real.osu")
	if err := os.WriteFile(realOSU, []byte("osu file format v14\n[General]\nMode: 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkOSU := filepath.Join(dir, "link.osu")
	if err := os.Symlink(realOSU, linkOSU); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	bm := Beatmap{
		SetID:        "set-sym",
		SetHash:      sha256HexOf("set-sym"),
		RulesetShort: "osu",
		OSU:          FileRef{Filename: "link.osu", Path: linkOSU},
	}
	if _, err := LoadBeatmapSummary(t.TempDir(), bm); err == nil {
		t.Fatal("expected LoadBeatmapSummary to reject symlinked .osu")
	}
}

func TestScoresLegacyOnlineIDAndCorruptUsageWarning(t *testing.T) {
	filesDir := t.TempDir()
	osrFile := makeSourceFile(t, filesDir, "attached.osr", "local replay bytes")

	b := newSyntheticRealmBuilder()
	b.addTable("class_Ruleset", 1, []synthCol{
		{name: "ShortName", typ: realm.TypeString, leafRef: b.stringRefs([]string{"osu"})},
	})
	b.addTable("class_File", 1, []synthCol{
		{name: "Hash", typ: realm.TypeString, leafRef: b.stringRefs([]string{osrFile.Hash})},
	})
	// Usage row 0: valid link to File key 0. Row 1: null File link.
	// Row 2: non-null dangling link key 999999 -> decode/resolve error.
	b.addTable("class_RealmNamedFileUsage", 3, []synthCol{
		{name: "Filename", typ: realm.TypeString, leafRef: b.stringRefs([]string{"attached.osr", "null.osr", "dangling.osu"})},
		{name: "File", typ: realm.TypeLink, attr: realm.AttrNullable, leafRef: b.bits(32, []uint64{1, 0, 1000000})},
	})
	// Separate table with a non-link File column to verify resolveUsage type check.
	b.addTable("class_TestBadFileLink", 1, []synthCol{
		{name: "Filename", typ: realm.TypeString, leafRef: b.stringRefs([]string{"wrongtype.osu"})},
		{name: "File", typ: realm.TypeString, leafRef: b.stringRefs([]string{"not-a-link"})},
	})

	emptyFiles := b.bits(16, []uint64{})
	attachedFiles := b.bits(16, []uint64{0})
	mixedFiles := b.bits(16, []uint64{0, 1, 2})
	scoreFiles := b.bits(32, []uint64{emptyFiles, attachedFiles, emptyFiles, emptyFiles, mixedFiles})

	b.addTable("class_Score", 5, []synthCol{
		{name: "ID", typ: realm.TypeUUID, leafRef: b.uuidRef([]string{"sc-0", "sc-1", "sc-2", "sc-3", "sc-4"})},
		{name: "BeatmapHash", typ: realm.TypeString, leafRef: b.stringRefs([]string{"", "", "", "", ""})},
		{name: "Hash", typ: realm.TypeString, leafRef: b.stringRefs([]string{"", "", "", "", ""})},
		{name: "OnlineID", typ: realm.TypeInt, leafRef: b.bits(32, []uint64{0, 0, 555, 0, 0})},
		{name: "LegacyOnlineID", typ: realm.TypeInt, leafRef: b.bits(32, []uint64{777, 888, 0, 0, 999})},
		{name: "DeletePending", typ: realm.TypeBool, leafRef: b.bits(1, []uint64{0, 0, 0, 0, 0})},
		{name: "Ruleset", typ: realm.TypeLink, attr: realm.AttrNullable, leafRef: b.bits(16, []uint64{1, 1, 1, 1, 1})},
		{name: "Files", typ: realm.TypeLink, attr: realm.AttrList, leafRef: scoreFiles},
	})

	store := openSyntheticStore(t, filesDir, b)

	// Capture warnings emitted while resolving corrupt usages.
	origOut := log.Writer()
	origFlags := log.Flags()
	var logBuf bytes.Buffer
	log.SetOutput(&logBuf)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(origOut)
		log.SetFlags(origFlags)
	})

	scores, err := store.OsuScoresWithOptions(false, false)
	if err != nil {
		t.Fatalf("OsuScoresWithOptions: %v", err)
	}
	if len(scores) != 5 {
		t.Fatalf("got %d scores, want 5", len(scores))
	}
	if scores[0].LegacyOnlineID != 777 || !scores[0].HasOnlineReplay {
		t.Errorf("score 0 LegacyOnlineID=%d HasOnlineReplay=%v, want 777/true", scores[0].LegacyOnlineID, scores[0].HasOnlineReplay)
	}
	if scores[1].LegacyOnlineID != 888 || scores[1].HasOnlineReplay || !scores[1].Replay.Exists {
		t.Errorf("score 1 (local replay attached) HasOnlineReplay=%v Exists=%v, want false/true", scores[1].HasOnlineReplay, scores[1].Replay.Exists)
	}
	if scores[2].OnlineID != 555 || !scores[2].HasOnlineReplay {
		t.Errorf("score 2 OnlineID=%d HasOnlineReplay=%v, want 555/true", scores[2].OnlineID, scores[2].HasOnlineReplay)
	}
	if scores[3].HasOnlineReplay {
		t.Errorf("score 3 with no online IDs must not have HasOnlineReplay=true")
	}
	// Score 4 references valid usage 0 plus null usage 1 plus corrupt dangling usage 2.
	// It should still resolve usage 0 (.osr exists) and emit warnings for the bad one.
	if !scores[4].Replay.Exists {
		t.Errorf("score 4 should still resolve valid replay among bad usages")
	}
	logged := logBuf.String()
	if !strings.Contains(logged, "WARNING: lazer: skipping unreadable file usage:") {
		t.Fatalf("expected warning log for unreadable file usage, got %q", logged)
	}
	if strings.Contains(logged, "null.osr") {
		t.Fatalf("legal null File link should not log an error warning: %q", logged)
	}

	// Direct resolveUsage checks: null link vs non-link type vs corrupt link key.
	usageTable, err := store.table("class_RealmNamedFileUsage")
	if err != nil {
		t.Fatal(err)
	}
	nullRow, _ := usageTable.Row(1)
	ref, err := store.resolveUsage(nullRow, false)
	if err != nil || ref.Filename != "null.osr" || ref.Path != "" {
		t.Fatalf("null File link resolveUsage = (%+v, %v), want Filename only and nil err", ref, err)
	}
	badTable, err := store.table("class_TestBadFileLink")
	if err != nil {
		t.Fatal(err)
	}
	badRow, _ := badTable.Row(0)
	if _, err := store.resolveUsage(badRow, false); err == nil {
		t.Fatal("non-link File value must return an error from resolveUsage")
	}

	// usageListFiltered also logs and skips unreadable usages.
	logBuf.Reset()
	scoreRow, err := store.table("class_Score")
	if err != nil {
		t.Fatal(err)
	}
	r4, _ := scoreRow.Row(4)
	refs, err := store.usageListFiltered(r4, "Files", map[string]struct{}{"attached.osr": {}}, nil, false)
	if err != nil || len(refs) != 1 || refs[0].Filename != "attached.osr" {
		t.Fatalf("usageListFiltered refs=%+v err=%v", refs, err)
	}
	if !strings.Contains(logBuf.String(), "WARNING: lazer: skipping unreadable file usage:") {
		t.Fatalf("usageListFiltered did not log warning: %q", logBuf.String())
	}
}

func TestRequiredIdentityColumnsRejectNull(t *testing.T) {
	t.Run("Skin ID null returns error", func(t *testing.T) {
		b := newSyntheticRealmBuilder()
		b.addTable("class_Skin", 1, []synthCol{
			{name: "ID", typ: realm.TypeString, attr: realm.AttrNullable, leafRef: b.bits(32, []uint64{0})},
			{name: "DeletePending", typ: realm.TypeBool, leafRef: b.bits(1, []uint64{0})},
		})
		store := openSyntheticStore(t, t.TempDir(), b)
		if _, err := store.Skins(false); err == nil || !strings.Contains(err.Error(), "null") {
			t.Fatalf("Skins with null required ID error = %v, want null-column error", err)
		}
	})

	t.Run("Score ID null returns error", func(t *testing.T) {
		b := newSyntheticRealmBuilder()
		b.addTable("class_Score", 1, []synthCol{
			{name: "ID", typ: realm.TypeString, attr: realm.AttrNullable, leafRef: b.bits(32, []uint64{0})},
			{name: "DeletePending", typ: realm.TypeBool, leafRef: b.bits(1, []uint64{0})},
		})
		store := openSyntheticStore(t, t.TempDir(), b)
		if _, err := store.Scores(false); err == nil || !strings.Contains(err.Error(), "null") {
			t.Fatalf("Scores with null required ID error = %v, want null-column error", err)
		}
	})

	t.Run("BeatmapSet ID null returns error", func(t *testing.T) {
		b := newSyntheticRealmBuilder()
		b.addTable("class_BeatmapSet", 1, []synthCol{
			{name: "ID", typ: realm.TypeString, attr: realm.AttrNullable, leafRef: b.bits(32, []uint64{0})},
			{name: "DeletePending", typ: realm.TypeBool, leafRef: b.bits(1, []uint64{0})},
		})
		store := openSyntheticStore(t, t.TempDir(), b)
		if _, err := store.FindBeatmapSet("missing", ""); err == nil || !strings.Contains(err.Error(), "null") {
			t.Fatalf("FindBeatmapSet with null required ID error = %v, want null-column error", err)
		}
	})

	t.Run("Beatmap ID null returns error", func(t *testing.T) {
		b := newSyntheticRealmBuilder()
		b.addTable("class_BeatmapSet", 1, []synthCol{
			{name: "ID", typ: realm.TypeString, leafRef: b.stringRefs([]string{"set-id"})},
			{name: "Hash", typ: realm.TypeString, leafRef: b.stringRefs([]string{"set-hash"})},
			{name: "OnlineID", typ: realm.TypeInt, leafRef: b.bits(32, []uint64{1})},
		})
		b.addTable("class_Beatmap", 1, []synthCol{
			{name: "ID", typ: realm.TypeString, attr: realm.AttrNullable, leafRef: b.bits(32, []uint64{0})},
			{name: "MD5Hash", typ: realm.TypeString, leafRef: b.stringRefs([]string{"AABBCCDD"})},
			{name: "Hash", typ: realm.TypeString, leafRef: b.stringRefs([]string{"bm-hash"})},
			{name: "OnlineID", typ: realm.TypeInt, leafRef: b.bits(32, []uint64{1})},
		})
		store := openSyntheticStore(t, t.TempDir(), b)
		setT, err := store.table("class_BeatmapSet")
		if err != nil {
			t.Fatal(err)
		}
		bmT, err := store.table("class_Beatmap")
		if err != nil {
			t.Fatal(err)
		}
		setRow, err := setT.Row(0)
		if err != nil {
			t.Fatal(err)
		}
		bmRow, err := bmT.Row(0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.buildBeatmap(setRow, bmRow, nil, false, "osu"); err == nil || !strings.Contains(err.Error(), "ID") || !strings.Contains(err.Error(), "null") {
			t.Fatalf("buildBeatmap with null ID error = %v, want ID null error", err)
		}
	})
}

func newNullableHashBeatmapStore(t *testing.T) *Store {
	t.Helper()
	b := newSyntheticRealmBuilder()
	b.addTable("class_BeatmapMetadata", 0, []synthCol{
		{name: "Title", typ: realm.TypeString, leafRef: b.stringRefs(nil)},
	})
	b.addTable("class_Beatmap", 5, []synthCol{
		{name: "ID", typ: realm.TypeString, leafRef: b.stringRefs([]string{"bm-in-null-set", "bm-null-md5", "bm-null-hash", "bm-valid", "bm-valid-2"})},
		{name: "MD5Hash", typ: realm.TypeString, attr: realm.AttrNullable, leafRef: b.nullableStringRefs(
			[]string{"AAAA1111", "", "BBBB2222", "CCCC3333", "BBBB2222"},
			[]bool{false, true, false, false, false},
		)},
		{name: "Hash", typ: realm.TypeString, attr: realm.AttrNullable, leafRef: b.nullableStringRefs(
			[]string{"HASH-A", "HASH-B", "", "HASH-C", "HASH-D"},
			[]bool{false, false, true, false, false},
		)},
		{name: "OnlineID", typ: realm.TypeInt, leafRef: b.bits(32, []uint64{1001, 1002, 1003, 1004, 1005})},
		{name: "Hidden", typ: realm.TypeBool, leafRef: b.bits(1, []uint64{0, 0, 0, 0, 0})},
	})
	set0BMs := b.bits(16, []uint64{0})
	set1BMs := b.bits(16, []uint64{1, 2, 3})
	set2BMs := b.bits(16, []uint64{4})
	b.addTable("class_BeatmapSet", 3, []synthCol{
		{name: "ID", typ: realm.TypeString, leafRef: b.stringRefs([]string{"set-null-hash", "set-valid", "set-valid-2"})},
		{name: "Hash", typ: realm.TypeString, attr: realm.AttrNullable, leafRef: b.nullableStringRefs(
			[]string{"", "set-hash-1", "set-hash-2"},
			[]bool{true, false, false},
		)},
		{name: "OnlineID", typ: realm.TypeInt, leafRef: b.bits(32, []uint64{500, 600, 700})},
		{name: "DeletePending", typ: realm.TypeBool, leafRef: b.bits(1, []uint64{0, 0, 0})},
		{name: "Beatmaps", typ: realm.TypeLink, attr: realm.AttrList, leafRef: b.bits(32, []uint64{set0BMs, set1BMs, set2BMs})},
		{name: "Files", typ: realm.TypeLink, attr: realm.AttrList, leafRef: b.bits(32, []uint64{0, 0, 0})},
	})
	return openSyntheticStore(t, t.TempDir(), b)
}

func TestNullableHashColumnsTolerated(t *testing.T) {
	t.Run("Beatmap sets and beatmaps skip nullable null hashes", func(t *testing.T) {
		store := newNullableHashBeatmapStore(t)
		logBuf := captureLazerLogs(t)

		sets, err := store.BeatmapSets(false)
		if err != nil {
			t.Fatalf("BeatmapSets with legal null hashes: %v", err)
		}
		if len(sets) != 2 || sets[0].ID != "set-valid" || sets[1].ID != "set-valid-2" {
			t.Fatalf("sets = %+v, want set-valid and set-valid-2 only", sets)
		}
		for _, set := range sets {
			if set.Hash == "" {
				t.Fatalf("returned set %q has an empty hash", set.ID)
			}
		}

		beatmaps, err := store.Beatmaps(false, false)
		if err != nil {
			t.Fatalf("Beatmaps with legal null hashes: %v", err)
		}
		if len(beatmaps) != 2 || beatmaps[0].ID != "bm-valid" || beatmaps[1].ID != "bm-valid-2" {
			t.Fatalf("beatmaps = %+v, want bm-valid and bm-valid-2 only", beatmaps)
		}
		for _, bm := range beatmaps {
			if bm.SetHash == "" || bm.MD5Hash == "" || bm.Hash == "" {
				t.Fatalf("returned beatmap %q has an empty hash: %+v", bm.ID, bm)
			}
		}
		metadataOnly, err := store.BeatmapsWithOptions(false, false, false)
		if err != nil || len(metadataOnly) != 2 || metadataOnly[0].ID != "bm-valid" || metadataOnly[1].ID != "bm-valid-2" {
			t.Fatalf("metadata-only BeatmapsWithOptions with null hashes: got %+v err=%v", metadataOnly, err)
		}
		summaries, err := store.BeatmapSummaries(false, false)
		if err != nil || len(summaries) != 2 || summaries[0].ID != "bm-valid" || summaries[1].ID != "bm-valid-2" {
			t.Fatalf("BeatmapSummaries with null hashes: got %+v err=%v", summaries, err)
		}

		// Nullable null hashes are skipped even when queried by ID; an
		// invalid ID candidate must not mask a valid hash candidate.
		if got, err := store.FindBeatmapSet("set-null-hash", ""); err != nil || got != nil {
			t.Fatalf("FindBeatmapSet by null-hash ID: got %+v err=%v, want nil,nil", got, err)
		}
		if got, err := store.FindBeatmapSet("", "set-hash-1"); err != nil || got == nil || got.ID != "set-valid" {
			t.Fatalf("FindBeatmapSet by hash: got %+v err=%v, want set-valid", got, err)
		}
		if got, err := store.FindBeatmapSet("set-null-hash", "set-hash-2"); err != nil || got == nil || got.ID != "set-valid-2" {
			t.Fatalf("FindBeatmapSet by invalid ID plus valid hash: got %+v err=%v, want set-valid-2", got, err)
		}

		cases := []struct {
			name     string
			md5      string
			onlineID int64
			wantID   string
		}{
			{"null set hash by MD5", "AAAA1111", -1, ""},
			{"null set hash by online ID", "", 1001, ""},
			{"null MD5 by online ID", "", 1002, ""},
			{"null MD5 by MD5", "DDDD4444", -1, ""},
			{"null replay hash by MD5 continues to later set", "BBBB2222", -1, "bm-valid-2"},
			{"null replay hash by online ID", "", 1003, ""},
			{"valid by MD5", "CCCC3333", -1, "bm-valid"},
			{"valid by online ID", "", 1005, "bm-valid-2"},
		}
		for _, tc := range cases {
			got, err := store.FindBeatmap(false, tc.md5, tc.onlineID)
			if err != nil {
				t.Fatalf("%s: FindBeatmap error: %v", tc.name, err)
			}
			if tc.wantID == "" {
				if got != nil {
					t.Fatalf("%s: got %+v, want nil", tc.name, got)
				}
				continue
			}
			if got == nil || got.ID != tc.wantID {
				t.Fatalf("%s: got %+v, want %s", tc.name, got, tc.wantID)
			}
			if got.SetHash == "" || got.MD5Hash == "" || got.Hash == "" {
				t.Fatalf("%s: returned beatmap has an empty hash: %+v", tc.name, got)
			}
		}

		logged := logBuf.String()
		for _, want := range []string{
			"WARNING: lazer: skipping BeatmapSet[0]:",
			"WARNING: lazer: skipping Beatmap key 2 in BeatmapSet[1]:",
			"nullable hash is null",
		} {
			if !strings.Contains(logged, want) {
				t.Fatalf("log missing %q; log=%q", want, logged)
			}
		}
	})

	t.Run("Scores treat null hashes as empty and keep fallbacks", func(t *testing.T) {
		b := newSyntheticRealmBuilder()
		b.addTable("class_Beatmap", 1, []synthCol{
			{name: "ID", typ: realm.TypeString, leafRef: b.stringRefs([]string{"bm-fallback"})},
			{name: "Hash", typ: realm.TypeString, leafRef: b.stringRefs([]string{"FALLBACK-BM-HASH"})},
			{name: "MD5Hash", typ: realm.TypeString, leafRef: b.stringRefs([]string{"FALLBACK-MD5"})},
		})
		b.addTable("class_Score", 4, []synthCol{
			{name: "ID", typ: realm.TypeString, leafRef: b.stringRefs([]string{"score-null-bmhash", "score-null-hash", "score-empty-fallback", "score-valid"})},
			{name: "BeatmapHash", typ: realm.TypeString, attr: realm.AttrNullable, leafRef: b.nullableStringRefs(
				[]string{"", "BEATMAP-HASH", "", "BEATMAP-HASH"},
				[]bool{true, false, false, false},
			)},
			{name: "Hash", typ: realm.TypeString, attr: realm.AttrNullable, leafRef: b.nullableStringRefs(
				[]string{"score-hash-0", "", "score-hash-2", "score-hash-3"},
				[]bool{false, true, false, false},
			)},
			{name: "OnlineID", typ: realm.TypeInt, leafRef: b.bits(32, []uint64{0, 0, 0, 0})},
			{name: "DeletePending", typ: realm.TypeBool, leafRef: b.bits(1, []uint64{0, 0, 0, 0})},
			// Rows 0 and 2 both resolve BeatmapHash through BeatmapInfo whether
			// BeatmapHash is null or present-empty. Row 1 has null Hash and no
			// BeatmapInfo, so it is kept with an empty Hash.
			{name: "BeatmapInfo", typ: realm.TypeLink, attr: realm.AttrNullable, leafRef: b.bits(16, []uint64{1, 0, 1, 0})},
			{name: "Files", typ: realm.TypeLink, attr: realm.AttrList, leafRef: b.bits(32, []uint64{0, 0, 0, 0})},
		})
		store := openSyntheticStore(t, t.TempDir(), b)
		logBuf := captureLazerLogs(t)

		scores, err := store.ScoresWithOptions(false, false)
		if err != nil {
			t.Fatalf("ScoresWithOptions with legal null hashes: %v", err)
		}
		if len(scores) != 4 ||
			scores[0].ID != "score-null-bmhash" ||
			scores[1].ID != "score-null-hash" ||
			scores[2].ID != "score-empty-fallback" ||
			scores[3].ID != "score-valid" {
			t.Fatalf("scores = %+v, want all 4 score rows", scores)
		}
		if scores[0].BeatmapHash != "FALLBACK-BM-HASH" || scores[0].Hash != "score-hash-0" {
			t.Fatalf("null BeatmapHash score = %+v, want BeatmapInfo fallback hash and its own Hash", scores[0])
		}
		if scores[1].BeatmapHash != "BEATMAP-HASH" || scores[1].Hash != "" {
			t.Fatalf("null Hash score = %+v, want BeatmapHash and empty Hash", scores[1])
		}
		if scores[2].BeatmapHash != "FALLBACK-BM-HASH" || scores[2].Hash != "score-hash-2" {
			t.Fatalf("empty BeatmapHash score = %+v, want BeatmapInfo fallback hash and its own Hash", scores[2])
		}
		if scores[3].BeatmapHash != "BEATMAP-HASH" || scores[3].Hash != "score-hash-3" {
			t.Fatalf("valid score = %+v", scores[3])
		}
		if logged := logBuf.String(); strings.Contains(logged, "skipping Score[") {
			t.Fatalf("null-hash scores should not log skip warnings: %q", logged)
		}
	})

	t.Run("Score Hash null without AttrNullable still reads as empty", func(t *testing.T) {
		b := newSyntheticRealmBuilder()
		b.addTable("class_Score", 1, []synthCol{
			{name: "ID", typ: realm.TypeString, leafRef: b.stringRefs([]string{"score-id"})},
			{name: "BeatmapHash", typ: realm.TypeString, leafRef: b.stringRefs([]string{"hash"})},
			{name: "Hash", typ: realm.TypeString, leafRef: b.bits(32, []uint64{0})},
			{name: "OnlineID", typ: realm.TypeInt, leafRef: b.bits(32, []uint64{0})},
			{name: "DeletePending", typ: realm.TypeBool, leafRef: b.bits(1, []uint64{0})},
			{name: "Files", typ: realm.TypeLink, attr: realm.AttrList, leafRef: b.bits(32, []uint64{0})},
		})
		store := openSyntheticStore(t, t.TempDir(), b)
		scores, err := store.Scores(false)
		if err != nil {
			t.Fatalf("Scores with null Hash error = %v, want nil", err)
		}
		if len(scores) != 1 || scores[0].Hash != "" || scores[0].BeatmapHash != "hash" {
			t.Fatalf("scores = %+v, want one score with empty Hash", scores)
		}
	})

	t.Run("nullable non-hash required column stays strict", func(t *testing.T) {
		b := newSyntheticRealmBuilder()
		b.addTable("class_IconTest", 1, []synthCol{
			{name: "Icon", typ: realm.TypeString, attr: realm.AttrNullable, leafRef: b.bits(32, []uint64{0})},
		})
		store := openSyntheticStore(t, t.TempDir(), b)
		tbl, err := store.table("class_IconTest")
		if err != nil {
			t.Fatal(err)
		}
		r, err := tbl.Row(0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := requiredString(r, "Icon"); err == nil || !strings.Contains(err.Error(), "null") {
			t.Fatalf("requiredString(Icon) error = %v, want null-column error", err)
		}
	})
}
