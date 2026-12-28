package launcher

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/wieku/rplpa"

	"github.com/wieku/danser-go/app/beatmap"
	"github.com/wieku/danser-go/app/beatmap/difficulty"
	"github.com/wieku/danser-go/app/i18n"
	"github.com/wieku/danser-go/app/lazer"
	"github.com/wieku/danser-go/app/lazer/realm"
	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/framework/env"
	"github.com/wieku/danser-go/framework/goroutines"
)

func newTestLauncherWithSources(realmPath string) (*launcher, *beatmap.BeatMap, *beatmap.BeatMap) {
	stable := beatmap.NewBeatMap()
	stable.MD5 = "stable-md5"
	stable.Length = 1000

	lazer := beatmap.NewBeatMap()
	lazer.MD5 = "lazer-md5"
	lazer.BaseDir = filepath.Join(env.DataDir(), "lazer-cache", "beatmap-sets", "abc")
	lazer.Length = 1000

	l := &launcher{
		bld:              newBuilder(),
		stableBeatmaps:   []*beatmap.BeatMap{stable},
		stableMapsLoaded: true,
		lazerBeatmaps:    []*beatmap.BeatMap{lazer},
		lazerMapsRealm:   realmPath,
	}

	return l, stable, lazer
}

func TestReconcileSelectedMapPreservesStableReload(t *testing.T) {
	isolateLauncherConfig(t)

	realmPath := filepath.Join(t.TempDir(), "client.realm")
	l, stable, _ := newTestLauncherWithSources(realmPath)
	launcherConfig.ShowLazerMaps = false
	l.applyBeatmapSource(nil)
	l.bld.setMap(stable)
	l.bld.replayPath = "/tmp/replay.osr"
	l.bld.setReplay(&rplpa.Replay{BeatmapMD5: stable.MD5})
	l.bld.knockoutReplays = []*knockoutReplay{{path: "/tmp/replay.osr", included: true}}

	// Simulate a stable DB reload producing a fresh BeatMap object with the same MD5.
	reloaded := beatmap.NewBeatMap()
	reloaded.MD5 = stable.MD5
	reloaded.Length = 2000
	l.stableBeatmaps = []*beatmap.BeatMap{reloaded}
	l.applyBeatmapSource(nil)
	l.reconcileSelectedMap()

	if l.bld.currentMap != reloaded {
		t.Fatalf("currentMap = %p, want reloaded %p", l.bld.currentMap, reloaded)
	}
	if l.bld.replayPath != "/tmp/replay.osr" || l.bld.currentReplay == nil || len(l.bld.knockoutReplays) != 1 {
		t.Errorf("replay selection was lost: path=%q replay=%v knockout=%d", l.bld.replayPath, l.bld.currentReplay, len(l.bld.knockoutReplays))
	}
	if hasFlagValue(l.bld.getArguments(), "-lazerRealm", realmPath) {
		t.Errorf("stable source should not pass -lazerRealm: %v", l.bld.getArguments())
	}
}

func TestReconcileSelectedMapOnSourceSwitch(t *testing.T) {
	isolateLauncherConfig(t)

	realmPath := filepath.Join(t.TempDir(), "client.realm")
	l, stable, lazer := newTestLauncherWithSources(realmPath)
	launcherConfig.ShowLazerMaps = false
	l.applyBeatmapSource(nil)
	l.bld.setMap(stable)

	// Same MD5 exists in both libraries: keep the selection and point at the Lazer map.
	shared := beatmap.NewBeatMap()
	shared.MD5 = "shared-md5"
	shared.BaseDir = filepath.Join(env.DataDir(), "lazer-cache", "beatmap-sets", "shared")
	l.stableBeatmaps = []*beatmap.BeatMap{stable, shared}
	l.lazerBeatmaps = []*beatmap.BeatMap{lazer, shared}
	l.bld.setMap(shared)

	launcherConfig.ShowLazerMaps = true
	l.applyBeatmapSource(nil)
	l.reconcileSelectedMap()

	if l.bld.currentMap != shared {
		t.Fatalf("currentMap = %p, want preserved %p", l.bld.currentMap, shared)
	}
	if !hasFlagValue(l.bld.getArguments(), "-lazerRealm", realmPath) {
		t.Errorf("Lazer source should pass -lazerRealm: %v", l.bld.getArguments())
	}

	// Switch to a source that does not contain the selected map: clear selection.
	l.stableBeatmaps = []*beatmap.BeatMap{stable}
	launcherConfig.ShowLazerMaps = false
	l.applyBeatmapSource(nil)
	l.reconcileSelectedMap()

	if l.bld.currentMap != nil {
		t.Errorf("currentMap = %v, want nil after removing selected map", l.bld.currentMap)
	}
}

func TestFindMapByMD5SwitchesSource(t *testing.T) {
	isolateLauncherConfig(t)
	seedPersistedShowLazerMaps(t, true)

	realmPath := filepath.Join(t.TempDir(), "client.realm")
	l, stable, lazer := newTestLauncherWithSources(realmPath)

	l.applyBeatmapSource(nil)

	bMap, ok := l.findMapByMD5("STABLE-MD5")
	if !ok || bMap != stable {
		t.Fatalf("findMapByMD5(stable) = (%v, %v), want stable", bMap, ok)
	}
	if l.activeLazerSource || l.beatmaps[0] != stable || l.bld.lazerRealm != "" {
		t.Errorf("stable source not activated: activeLazerSource=%v beatmaps=%v realm=%q", l.activeLazerSource, l.beatmaps, l.bld.lazerRealm)
	}
	if !launcherConfig.ShowLazerMaps || !persistedShowLazerMaps(t) {
		t.Errorf("temporary cross-source lookup must not change persisted ShowLazerMaps: cfg=%v disk=%v", launcherConfig.ShowLazerMaps, persistedShowLazerMaps(t))
	}

	bMap, ok = l.findMapByMD5("lazer-md5")
	if !ok || bMap != lazer {
		t.Fatalf("findMapByMD5(lazer) = (%v, %v), want lazer", bMap, ok)
	}
	if !l.activeLazerSource || l.beatmaps[0] != lazer || l.bld.lazerRealm != realmPath {
		t.Errorf("Lazer source not activated: activeLazerSource=%v beatmaps=%v realm=%q", l.activeLazerSource, l.beatmaps, l.bld.lazerRealm)
	}

	if bMap, ok := l.findMapByMD5("missing-md5"); ok || bMap != nil {
		t.Errorf("findMapByMD5(missing) = (%v, %v), want (nil, false)", bMap, ok)
	}
	if !l.activeLazerSource {
		t.Error("unknown MD5 should not change the active source")
	}
}

func TestTrySelectReplayAcrossSources(t *testing.T) {
	isolateLauncherConfig(t)
	seedPersistedShowLazerMaps(t, true)

	realmPath := filepath.Join(t.TempDir(), "client.realm")
	l, stable, lazer := newTestLauncherWithSources(realmPath)

	l.applyBeatmapSource(nil)

	replay := &knockoutReplay{
		path:         "/tmp/stable-replay.osr",
		parsedReplay: &rplpa.Replay{BeatmapMD5: stable.MD5},
		included:     true,
	}

	l.trySelectReplay(replay)

	if launcherConfig.CurrentMode != Replay || l.activeLazerSource {
		t.Errorf("mode/lazer = %v/%v, want Replay/false", launcherConfig.CurrentMode, l.activeLazerSource)
	}
	if !launcherConfig.ShowLazerMaps || !persistedShowLazerMaps(t) {
		t.Errorf("temporary replay selection must not persist ShowLazerMaps change: cfg=%v disk=%v", launcherConfig.ShowLazerMaps, persistedShowLazerMaps(t))
	}
	if l.bld.currentMap != stable || l.bld.replayPath != replay.path || l.bld.currentReplay == nil {
		t.Errorf("stable replay not selected: map=%v path=%q replay=%v", l.bld.currentMap, l.bld.replayPath, l.bld.currentReplay)
	}
	if hasFlagValue(l.bld.getArguments(), "-lazerRealm", realmPath) {
		t.Errorf("stable replay should not pass -lazerRealm: %v", l.bld.getArguments())
	}

	l.trySelectReplay(&knockoutReplay{
		path:         "/tmp/lazer-replay.osr",
		parsedReplay: &rplpa.Replay{BeatmapMD5: lazer.MD5},
		included:     true,
	})

	if !l.activeLazerSource || l.bld.currentMap != lazer {
		t.Errorf("Lazer replay not selected: activeLazerSource=%v map=%v", l.activeLazerSource, l.bld.currentMap)
	}
	if !hasFlagValue(l.bld.getArguments(), "-lazerRealm", realmPath) {
		t.Errorf("Lazer replay should pass -lazerRealm: %v", l.bld.getArguments())
	}
}

func TestGetLazerRealmPathHelpers(t *testing.T) {
	isolateLauncherConfig(t)

	if got := getLazerRealmPath(nil); got != "" {
		t.Errorf("getLazerRealmPath(nil) = %q, want empty", got)
	}
	cfg := settings.NewConfigFile()
	cfg.General.OsuLazerRealmPath = "lazer/client.realm"
	if got, want := getLazerRealmPath(cfg), filepath.Join(env.DataDir(), "lazer", "client.realm"); got != want {
		t.Errorf("getLazerRealmPath(relative) = %q, want %q", got, want)
	}
	cfg.General.OsuLazerRealmPath = ""
	if got := getLazerRealmPath(cfg); got != "" {
		t.Errorf("getLazerRealmPath(empty) = %q, want empty", got)
	}
}

func TestIsSettingsEditorOpen(t *testing.T) {
	isolateLauncherConfig(t)

	l := &launcher{}
	if l.isSettingsEditorOpen() {
		t.Fatal("expected false with nil editor")
	}

	editor := &settingsEditor{popup: newPopup("Settings", popCustom)}
	l.currentEditor = editor
	if l.isSettingsEditorOpen() {
		t.Fatal("expected false when editor is not in popupStack")
	}

	other := newPopup("Other", popDynamic)
	l.popupStack = []iPopup{other}
	if l.isSettingsEditorOpen() {
		t.Fatal("expected false when only another popup is open")
	}

	l.popupStack = append(l.popupStack, editor)
	if !l.isSettingsEditorOpen() {
		t.Fatal("expected true when currentEditor is in popupStack")
	}
}

func TestSwitchBeatmapSourceCachedAndEmptyRealm(t *testing.T) {
	isolateLauncherConfig(t)

	cfg := settings.NewConfigFile()
	realmPath := filepath.Join(t.TempDir(), "client.realm")
	cfg.General.OsuLazerRealmPath = realmPath

	l, stable, lazerMap := newTestLauncherWithSources(cfg.General.GetLazerRealmPath())
	l.currentConfig = cfg
	l.mapsLoaded = true
	launcherConfig.ShowLazerMaps = false
	l.applyBeatmapSource(nil)

	// Cached Lazer beatmaps switch synchronously without clearing mapsLoaded.
	seqBefore := l.lazerLoadSeq
	l.switchBeatmapSource(true)
	if l.lazerLoadSeq != seqBefore+1 {
		t.Errorf("lazerLoadSeq = %d, want %d", l.lazerLoadSeq, seqBefore+1)
	}
	if !l.mapsLoaded {
		t.Error("cached switchBeatmapSource(true) should keep mapsLoaded=true")
	}
	if !launcherConfig.ShowLazerMaps || len(l.beatmaps) != 1 || l.beatmaps[0] != lazerMap {
		t.Errorf("cached Lazer source not activated: ShowLazerMaps=%v beatmaps=%v", launcherConfig.ShowLazerMaps, l.beatmaps)
	}

	// Switching off restores stable source and advances lazerLoadSeq.
	seqBefore = l.lazerLoadSeq
	l.switchBeatmapSource(false)
	if l.lazerLoadSeq != seqBefore+1 {
		t.Errorf("lazerLoadSeq = %d, want %d", l.lazerLoadSeq, seqBefore+1)
	}
	if launcherConfig.ShowLazerMaps || len(l.beatmaps) != 1 || l.beatmaps[0] != stable {
		t.Errorf("stable source not restored: ShowLazerMaps=%v beatmaps=%v", launcherConfig.ShowLazerMaps, l.beatmaps)
	}

	// Empty realm path falls back to stable synchronously and clears lazerMapsErr.
	cfg.General.OsuLazerRealmPath = ""
	l.switchBeatmapSource(true)
	if !l.mapsLoaded {
		t.Error("empty realm switchBeatmapSource(true) should keep mapsLoaded=true")
	}
	if launcherConfig.ShowLazerMaps || l.lazerMapsErr != nil || len(l.beatmaps) != 1 || l.beatmaps[0] != stable {
		t.Errorf("empty realm fallback failed: ShowLazerMaps=%v err=%v beatmaps=%v", launcherConfig.ShowLazerMaps, l.lazerMapsErr, l.beatmaps)
	}

	// Explicitly switching back to stable clears lazerMapsErr.
	l.switchBeatmapSource(false)
	if l.lazerMapsErr != nil {
		t.Errorf("switchBeatmapSource(false) should clear lazerMapsErr, got %v", l.lazerMapsErr)
	}
}

// persistedShowLazerMaps reads ShowLazerMaps from the launcher.json written by
// saveLauncherConfig inside the isolated test config directory.
func persistedShowLazerMaps(t *testing.T) bool {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(env.ConfigDir(), "launcher.json"))
	if err != nil {
		t.Fatalf("read launcher.json: %v", err)
	}

	var persisted struct {
		ShowLazerMaps bool `json:"ShowLazerMaps"`
	}
	if err := json.Unmarshal(data, &persisted); err != nil {
		t.Fatalf("parse launcher.json: %v\n%s", err, data)
	}

	return persisted.ShowLazerMaps
}

// seedPersistedShowLazerMaps sets the isolated toggle and writes launcher.json
// so tests can assert whether a later applyBeatmapSource call rewrote it.
func seedPersistedShowLazerMaps(t *testing.T, show bool) {
	t.Helper()

	launcherConfig.ShowLazerMaps = show
	saveLauncherConfig()

	if got := persistedShowLazerMaps(t); got != show {
		t.Fatalf("seed launcher.json ShowLazerMaps = %v, want %v", got, show)
	}
}

func TestApplyBeatmapSourceTransientErrorPreservesLazerToggle(t *testing.T) {
	isolateLauncherConfig(t)

	realmPath := filepath.Join(t.TempDir(), "client.realm")
	cfg := settings.NewConfigFile()
	cfg.General.OsuLazerRealmPath = realmPath
	if got := cfg.General.GetLazerRealmPath(); got != realmPath {
		t.Fatalf("resolved realm path = %q, want absolute %q", got, realmPath)
	}

	l, stable, _ := newTestLauncherWithSources(realmPath)
	l.currentConfig = cfg
	seedPersistedShowLazerMaps(t, true)

	// A previously successful Lazer load publishes the Lazer list and realm.
	l.applyBeatmapSource(nil)
	if len(l.beatmaps) != 1 || l.bld.lazerRealm != realmPath {
		t.Fatalf("successful setup did not activate Lazer: beatmaps=%v realm=%q", l.beatmaps, l.bld.lazerRealm)
	}

	// A configured realm that fails to load this time (locked by another
	// process, transient I/O, parse error, etc.) is not the unconfigured case.
	transientErr := errors.New("realm is temporarily locked by another process")
	if errors.Is(transientErr, errLazerRealmNotConfigured) {
		t.Fatal("sanity: transient error must not match errLazerRealmNotConfigured")
	}

	// Mirror the load-failure callback: callers clear the loaded index before
	// committing the failed result. applyBeatmapSource records the error.
	l.clearLazerBeatmaps()
	l.applyBeatmapSource(transientErr)

	if !launcherConfig.ShowLazerMaps {
		t.Error("ShowLazerMaps was turned off for a transient configured-realm failure; want it preserved")
	}
	if got := persistedShowLazerMaps(t); !got {
		t.Error("launcher.json ShowLazerMaps was persisted as false; a transient failure must not disable the toggle")
	}
	if len(l.beatmaps) != 1 || l.beatmaps[0] != stable {
		t.Errorf("beatmaps = %v, want stable fallback [%v]", l.beatmaps, stable)
	}
	if l.bld.lazerRealm != "" {
		t.Errorf("bld.lazerRealm = %q, want empty after fallback", l.bld.lazerRealm)
	}
	if l.lazerMapsErr == nil || !errors.Is(l.lazerMapsErr, transientErr) {
		t.Errorf("lazerMapsErr = %v, want transient error %v", l.lazerMapsErr, transientErr)
	}
}

func TestApplyBeatmapSourceNilResultConfiguredPreservesToggle(t *testing.T) {
	isolateLauncherConfig(t)

	realmPath := filepath.Join(t.TempDir(), "client.realm")
	cfg := settings.NewConfigFile()
	cfg.General.OsuLazerRealmPath = realmPath

	l, stable, _ := newTestLauncherWithSources(realmPath)
	l.currentConfig = cfg
	seedPersistedShowLazerMaps(t, true)

	// An anomalous commit with no error but also no loaded Lazer index must not
	// persist ShowLazerMaps=false while a realm path is configured.
	l.clearLazerBeatmaps()
	l.applyBeatmapSource(nil)

	if !launcherConfig.ShowLazerMaps {
		t.Error("ShowLazerMaps was turned off for a nil Lazer result with a configured path; want it preserved")
	}
	if got := persistedShowLazerMaps(t); !got {
		t.Error("launcher.json ShowLazerMaps was persisted as false; a nil result must not disable the toggle")
	}
	if len(l.beatmaps) != 1 || l.beatmaps[0] != stable {
		t.Errorf("beatmaps = %v, want stable fallback [%v]", l.beatmaps, stable)
	}
	if l.bld.lazerRealm != "" {
		t.Errorf("bld.lazerRealm = %q, want empty after fallback", l.bld.lazerRealm)
	}
}

func TestApplyBeatmapSourceNotConfiguredDisablesAndPersists(t *testing.T) {
	isolateLauncherConfig(t)

	realmPath := filepath.Join(t.TempDir(), "client.realm")
	cfg := settings.NewConfigFile()
	cfg.General.OsuLazerRealmPath = realmPath

	l, stable, _ := newTestLauncherWithSources(realmPath)
	l.currentConfig = cfg
	seedPersistedShowLazerMaps(t, true)

	// localizedError is a comparable value type without an Is/Unwrap method, so
	// errors.Is falls back to the interface == comparison and must match.
	if !errors.Is(errLazerRealmNotConfigured, errLazerRealmNotConfigured) {
		t.Fatal("errors.Is must match errLazerRealmNotConfigured for the comparable localizedError value")
	}

	// No realm path configured: switchBeatmapSource passes the sentinel after
	// clearing the index. Enabling Lazer with an empty path is meaningless, so
	// the toggle is turned off and persisted.
	cfg.General.OsuLazerRealmPath = ""
	l.clearLazerBeatmaps()
	l.applyBeatmapSource(errLazerRealmNotConfigured)

	if launcherConfig.ShowLazerMaps {
		t.Error("ShowLazerMaps should be turned off when the realm path is not configured")
	}
	if got := persistedShowLazerMaps(t); got {
		t.Error("launcher.json ShowLazerMaps should be persisted as false for an unconfigured realm path")
	}
	if len(l.beatmaps) != 1 || l.beatmaps[0] != stable {
		t.Errorf("beatmaps = %v, want stable fallback [%v]", l.beatmaps, stable)
	}
	if l.bld.lazerRealm != "" {
		t.Errorf("bld.lazerRealm = %q, want empty after fallback", l.bld.lazerRealm)
	}
	if l.lazerMapsErr != nil {
		t.Errorf("lazerMapsErr = %v, want nil after not-configured fallback", l.lazerMapsErr)
	}
}

func TestWithEnvOverride(t *testing.T) {
	base := []string{"PATH=/usr/bin", "HOME=/tmp/home"}
	added := withEnvOverride(base, lazer.EnvSessionCacheDir, "/tmp/sess1")
	wantAdded := []string{"PATH=/usr/bin", "HOME=/tmp/home", "DANSER_LAZER_CACHE_DIR=/tmp/sess1"}
	if !slices.Equal(added, wantAdded) {
		t.Errorf("added = %v, want %v", added, wantAdded)
	}

	duped := []string{"PATH=/usr/bin", "DANSER_LAZER_CACHE_DIR=/old1", "FOO=bar", "DANSER_LAZER_CACHE_DIR=/old2"}
	replaced := withEnvOverride(duped, lazer.EnvSessionCacheDir, "/tmp/sess2")
	wantReplaced := []string{"PATH=/usr/bin", "DANSER_LAZER_CACHE_DIR=/tmp/sess2", "FOO=bar"}
	if !slices.Equal(replaced, wantReplaced) {
		t.Errorf("replaced = %v, want %v", replaced, wantReplaced)
	}
}

// --- minimal synthetic Realm v24 builder for zero-materialization tests ---

type testRealmBuilder struct {
	buf    bytes.Buffer
	tables []struct {
		name string
		ref  uint64
	}
}

func newTestRealmBuilder() *testRealmBuilder {
	b := &testRealmBuilder{}
	b.buf.Write(make([]byte, 24))
	return b
}

func (b *testRealmBuilder) node(inner bool, wtype, width uint8, size uint32, payload []byte) uint64 {
	for b.buf.Len()%8 != 0 {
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

func (b *testRealmBuilder) bits(width uint8, elems []uint64) uint64 {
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

func (b *testRealmBuilder) shortStrings(width int, vals []string) uint64 {
	var p bytes.Buffer
	for _, s := range vals {
		slot := make([]byte, width)
		copy(slot, s)
		slot[width-1] = byte(width - 1 - len(s))
		p.Write(slot)
	}
	return b.node(false, 1, uint8(width), uint32(len(vals)), p.Bytes())
}

func (b *testRealmBuilder) stringRefs(vals []string) uint64 {
	refs := make([]uint64, len(vals))
	for i, s := range vals {
		data := append([]byte(s), 0)
		refs[i] = b.node(false, 2, 0, uint32(len(data)), data)
	}
	return b.bits(32, refs)
}

// testUUIDBytes maps a short fixture label to the 16 stored UUID bytes, so
// launcher fixtures use the same Guid/TypeUUID layout as real lazer IDs.
func testUUIDBytes(label string) [16]byte {
	var slot [16]byte
	copy(slot[:], []byte(label))
	return slot
}

// uuidRef builds a non-null TypeUUID ArrayFixedBytes block leaf.
func (b *testRealmBuilder) uuidRef(labels []string) uint64 {
	const blockSlots = 8
	var payload bytes.Buffer
	for start := 0; start < len(labels); start += blockSlots {
		end := start + blockSlots
		if end > len(labels) {
			end = len(labels)
		}
		payload.WriteByte(0x00) // null bitmap: every ID slot is present
		for i := start; i < end; i++ {
			slot := testUUIDBytes(labels[i])
			payload.Write(slot[:])
		}
	}
	return b.node(false, 1, 1, uint32(payload.Len()), payload.Bytes())
}

type testSynthCol struct {
	name    string
	typ     realm.ColumnType
	attr    realm.ColumnAttr
	leafRef uint64
}

func (b *testRealmBuilder) addTable(name string, rowCount uint64, cols []testSynthCol) {
	types := make([]uint64, len(cols))
	attrs := make([]uint64, len(cols))
	keys := make([]uint64, len(cols))
	names := make([]string, len(cols))
	clusterElems := make([]uint64, 0, len(cols)+1)
	clusterElems = append(clusterElems, (rowCount<<1)|1)
	for i, c := range cols {
		types[i] = uint64(c.typ)
		attrs[i] = uint64(c.attr)
		keys[i] = uint64(i) | (uint64(c.typ) << 16) | (uint64(c.attr) << 22) | (1 << 30)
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
	b.tables = append(b.tables, struct {
		name string
		ref  uint64
	}{name: name, ref: top})
}

func (b *testRealmBuilder) finish() []byte {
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

func writeTestLazerFile(t *testing.T, filesDir string, content []byte) (hash, path string) {
	t.Helper()
	sum := sha256.Sum256(content)
	hash = hex.EncodeToString(sum[:])
	path = filepath.Join(filesDir, hash[:1], hash[:2], hash)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0600); err != nil {
		t.Fatal(err)
	}
	return hash, path
}

func minimalOSU(title, artist, diff, audio, bg string) []byte {
	return []byte("osu file format v14\n\n[General]\nAudioFilename: " + audio + "\nPreviewTime: 0\nMode: 0\n\n[Metadata]\nTitle:" + title + "\nArtist:" + artist + "\nCreator:Tester\nVersion:" + diff + "\nBeatmapID:0\nBeatmapSetID:0\n\n[Difficulty]\nHPDrainRate:5\nCircleSize:4\nOverallDifficulty:8\nApproachRate:9\nSliderMultiplier:1.4\nSliderTickRate:1\n\n[Events]\n0,0,\"" + bg + "\",0,0\n\n[TimingPoints]\n0,500,4,1,0,100,1,0\n\n[HitObjects]\n256,192,0,1,0,0:0:0:0:\n")
}

func TestZeroMaterializationAndOnDemandSingleSet(t *testing.T) {
	isolateLauncherConfig(t)

	lazerDir := t.TempDir()
	filesDir := filepath.Join(lazerDir, "files")

	osu1Hash, _ := writeTestLazerFile(t, filesDir, minimalOSU("Alpha", "Artist1", "Easy", "a1.mp3", "bg1.png"))
	audio1Hash, _ := writeTestLazerFile(t, filesDir, []byte("audio-one"))
	bg1Hash, bg1Path := writeTestLazerFile(t, filesDir, []byte("bg-one"))

	osu2Hash, _ := writeTestLazerFile(t, filesDir, minimalOSU("Beta", "Artist2", "Hard", "a2.mp3", "bg2.png"))
	audio2Hash, _ := writeTestLazerFile(t, filesDir, []byte("audio-two"))
	bg2Hash, _ := writeTestLazerFile(t, filesDir, []byte("bg-two"))

	sum1 := sha256.Sum256([]byte("set1"))
	sum2 := sha256.Sum256([]byte("set2"))
	set1Hash := hex.EncodeToString(sum1[:])
	set2Hash := hex.EncodeToString(sum2[:])

	rb := newTestRealmBuilder()
	rb.addTable("class_Ruleset", 1, []testSynthCol{
		{name: "ShortName", typ: realm.TypeString, leafRef: rb.stringRefs([]string{"osu"})},
	})
	rb.addTable("class_File", 6, []testSynthCol{
		{name: "Hash", typ: realm.TypeString, leafRef: rb.stringRefs([]string{osu1Hash, audio1Hash, bg1Hash, osu2Hash, audio2Hash, bg2Hash})},
	})
	rb.addTable("class_RealmNamedFileUsage", 6, []testSynthCol{
		{name: "File", typ: realm.TypeLink, attr: realm.AttrNullable, leafRef: rb.bits(16, []uint64{1, 2, 3, 4, 5, 6})},
		{name: "Filename", typ: realm.TypeString, leafRef: rb.stringRefs([]string{"alpha.osu", "a1.mp3", "bg1.png", "beta.osu", "a2.mp3", "bg2.png"})},
	})
	rb.addTable("class_BeatmapMetadata", 2, []testSynthCol{
		{name: "Title", typ: realm.TypeString, leafRef: rb.stringRefs([]string{"Alpha", "Beta"})},
		{name: "Artist", typ: realm.TypeString, leafRef: rb.stringRefs([]string{"Artist1", "Artist2"})},
		{name: "AudioFile", typ: realm.TypeString, leafRef: rb.stringRefs([]string{"a1.mp3", "a2.mp3"})},
		{name: "BackgroundFile", typ: realm.TypeString, leafRef: rb.stringRefs([]string{"bg1.png", "bg2.png"})},
	})
	rb.addTable("class_Beatmap", 2, []testSynthCol{
		{name: "ID", typ: realm.TypeUUID, leafRef: rb.uuidRef([]string{"bm-1", "bm-2"})},
		{name: "DifficultyName", typ: realm.TypeString, leafRef: rb.stringRefs([]string{"Easy", "Hard"})},
		{name: "MD5Hash", typ: realm.TypeString, leafRef: rb.stringRefs([]string{"md5-alpha", "md5-beta"})},
		{name: "Hash", typ: realm.TypeString, leafRef: rb.stringRefs([]string{osu1Hash, osu2Hash})},
		{name: "OnlineID", typ: realm.TypeInt, leafRef: rb.bits(32, []uint64{1001, 1002})},
		{name: "Hidden", typ: realm.TypeBool, leafRef: rb.bits(1, []uint64{0, 0})},
		{name: "Ruleset", typ: realm.TypeLink, attr: realm.AttrNullable, leafRef: rb.bits(16, []uint64{1, 1})},
		{name: "Metadata", typ: realm.TypeLink, attr: realm.AttrNullable, leafRef: rb.bits(16, []uint64{1, 2})},
	})
	set1Files := rb.bits(16, []uint64{0, 1, 2})
	set2Files := rb.bits(16, []uint64{3, 4, 5})
	set1Maps := rb.bits(16, []uint64{0})
	set2Maps := rb.bits(16, []uint64{1})
	rb.addTable("class_BeatmapSet", 2, []testSynthCol{
		{name: "ID", typ: realm.TypeUUID, leafRef: rb.uuidRef([]string{"set-1", "set-2"})},
		{name: "Hash", typ: realm.TypeString, leafRef: rb.stringRefs([]string{set1Hash, set2Hash})},
		{name: "OnlineID", typ: realm.TypeInt, leafRef: rb.bits(32, []uint64{500, 600})},
		{name: "DeletePending", typ: realm.TypeBool, leafRef: rb.bits(1, []uint64{0, 0})},
		{name: "Files", typ: realm.TypeLink, attr: realm.AttrList, leafRef: rb.bits(32, []uint64{set1Files, set2Files})},
		{name: "Beatmaps", typ: realm.TypeLink, attr: realm.AttrList, leafRef: rb.bits(32, []uint64{set1Maps, set2Maps})},
	})

	realmPath := filepath.Join(lazerDir, "client.realm")
	if err := os.WriteFile(realmPath, rb.finish(), 0600); err != nil {
		t.Fatal(err)
	}

	dataDir := t.TempDir()
	cacheParent := lazer.CacheRoot(dataDir)
	session := lazer.NewSessionCache(dataDir)
	if _, err := os.Stat(cacheParent); !os.IsNotExist(err) {
		t.Fatalf("NewSessionCache created %s eagerly", cacheParent)
	}

	// Listing summaries must create ZERO files/directories under cacheRoot.
	idx, err := buildLazerBeatmaps(realmPath, session.Root())
	if err != nil {
		t.Fatalf("buildLazerBeatmaps: %v", err)
	}
	if len(idx.maps) != 2 {
		t.Fatalf("got %d maps, want 2", len(idx.maps))
	}
	if _, err := os.Stat(cacheParent); !os.IsNotExist(err) {
		t.Fatalf("buildLazerBeatmaps created cache dir %s", cacheParent)
	}

	l := &launcher{bld: newBuilder(), lazerSession: session}
	l.setLazerBeatmapIndex(realmPath, idx)
	map1, map2 := idx.maps[0], idx.maps[1]

	// Hover thumbnail lookup reads straight from <lazer>/files/... with ZERO materialization.
	if got := l.resolveLazerThumbnailPath(map1); got != bg1Path {
		t.Errorf("resolveLazerThumbnailPath(map1) = %q, want %q", got, bg1Path)
	}
	if _, err := os.Stat(cacheParent); !os.IsNotExist(err) {
		t.Fatalf("resolveLazerThumbnailPath created cache dir %s", cacheParent)
	}

	// On-demand materialization materializes ONLY set 1.
	if err := l.ensureLazerBeatmapMaterialized(map1); err != nil {
		t.Fatalf("ensureLazerBeatmapMaterialized(map1): %v", err)
	}
	set1Dir := filepath.Join(session.Root(), "beatmap-sets", map1.Dir)
	set2Dir := filepath.Join(session.Root(), "beatmap-sets", map2.Dir)
	if _, err := os.Stat(filepath.Join(set1Dir, "alpha.osu")); err != nil {
		t.Errorf("set1 alpha.osu not materialized: %v", err)
	}
	if _, err := os.Stat(set2Dir); !os.IsNotExist(err) {
		t.Errorf("set2 should not be materialized yet, got err=%v", err)
	}

	// Session cleanup removes session dir and empty parent lazer-cache dir.
	if err := session.Cleanup(); err != nil {
		t.Fatalf("session.Cleanup(): %v", err)
	}
	if _, err := os.Stat(session.Root()); !os.IsNotExist(err) {
		t.Errorf("session root still exists after Cleanup: %s", session.Root())
	}
	if _, err := os.Stat(cacheParent); !os.IsNotExist(err) {
		t.Errorf("empty lazer-cache dir still exists after Cleanup: %s", cacheParent)
	}
}

func TestCleanupLauncherSessionsLeavesChildSessionIntact(t *testing.T) {
	isolateLauncherConfig(t)

	launcherSessionMu.Lock()
	prev := activeLauncherSession
	launcherSessionMu.Unlock()
	t.Cleanup(func() {
		launcherSessionMu.Lock()
		activeLauncherSession = prev
		launcherSessionMu.Unlock()
	})

	dataDir := t.TempDir()
	launcherSess := lazer.NewSessionCache(dataDir)
	childSess := lazer.NewSessionCache(dataDir)

	if err := os.MkdirAll(launcherSess.Root(), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(launcherSess.Root(), "launcher.tmp"), []byte("l"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(childSess.Root(), 0755); err != nil {
		t.Fatal(err)
	}
	childFile := filepath.Join(childSess.Root(), "child.tmp")
	if err := os.WriteFile(childFile, []byte("c"), 0600); err != nil {
		t.Fatal(err)
	}

	setLauncherSession(launcherSess)
	cleanupLauncherSessions()

	if _, err := os.Stat(launcherSess.Root()); !os.IsNotExist(err) {
		t.Errorf("launcher session root still exists after cleanupLauncherSessions: %s", launcherSess.Root())
	}
	if data, err := os.ReadFile(childFile); err != nil || string(data) != "c" {
		t.Fatalf("running child session file was disturbed: data=%q err=%v", string(data), err)
	}

	// Simulating child exit still cleans up the child's session cache.
	if err := childSess.Cleanup(); err != nil {
		t.Fatalf("childSess.Cleanup(): %v", err)
	}
	if _, err := os.Stat(childSess.Root()); !os.IsNotExist(err) {
		t.Errorf("child session root still exists after child exit Cleanup: %s", childSess.Root())
	}
}

func TestCleanupLauncherSessionsClosesAudioBeforeCleanup(t *testing.T) {
	launcherSessionMu.Lock()
	prevSession := activeLauncherSession
	launcherSessionMu.Unlock()
	prevClose := closeLauncherAudio

	t.Cleanup(func() {
		launcherSessionMu.Lock()
		activeLauncherSession = prevSession
		launcherSessionMu.Unlock()
		closeLauncherAudio = prevClose
	})

	sess := lazer.NewSessionCache(t.TempDir())
	if err := os.MkdirAll(sess.Root(), 0755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(sess.Root(), "preview.mp3")
	if err := os.WriteFile(marker, []byte("audio"), 0600); err != nil {
		t.Fatal(err)
	}

	closeCalls := 0
	closeLauncherAudio = func() {
		closeCalls++
		if _, err := os.Stat(sess.Root()); err != nil {
			t.Errorf("session root unavailable when closeLauncherAudio ran: %v", err)
		}
		if _, err := os.Stat(marker); err != nil {
			t.Errorf("marker file unavailable when closeLauncherAudio ran: %v", err)
		}
	}

	setLauncherSession(sess)
	cleanupLauncherSessions()

	if closeCalls != 1 {
		t.Fatalf("closeLauncherAudio called %d times, want 1", closeCalls)
	}
	if _, err := os.Stat(sess.Root()); !os.IsNotExist(err) {
		t.Errorf("launcher session root still exists after cleanupLauncherSessions: %s", sess.Root())
	}
}

func buildTestTwoSetRealm(t *testing.T) (realmPath string) {
	t.Helper()

	lazerDir := t.TempDir()
	filesDir := filepath.Join(lazerDir, "files")

	osu1Hash, _ := writeTestLazerFile(t, filesDir, minimalOSU("Alpha", "Artist1", "Easy", "a1.mp3", "bg1.png"))
	audio1Hash, _ := writeTestLazerFile(t, filesDir, []byte("audio-one"))
	bg1Hash, _ := writeTestLazerFile(t, filesDir, []byte("bg-one"))

	osu2Hash, _ := writeTestLazerFile(t, filesDir, minimalOSU("Beta", "Artist2", "Hard", "a2.mp3", "bg2.png"))
	audio2Hash, _ := writeTestLazerFile(t, filesDir, []byte("audio-two"))
	bg2Hash, _ := writeTestLazerFile(t, filesDir, []byte("bg-two"))

	sum1 := sha256.Sum256([]byte("set1-async"))
	sum2 := sha256.Sum256([]byte("set2-async"))
	set1Hash := hex.EncodeToString(sum1[:])
	set2Hash := hex.EncodeToString(sum2[:])

	rb := newTestRealmBuilder()
	rb.addTable("class_Ruleset", 1, []testSynthCol{
		{name: "ShortName", typ: realm.TypeString, leafRef: rb.stringRefs([]string{"osu"})},
	})
	rb.addTable("class_File", 6, []testSynthCol{
		{name: "Hash", typ: realm.TypeString, leafRef: rb.stringRefs([]string{osu1Hash, audio1Hash, bg1Hash, osu2Hash, audio2Hash, bg2Hash})},
	})
	rb.addTable("class_RealmNamedFileUsage", 6, []testSynthCol{
		{name: "File", typ: realm.TypeLink, attr: realm.AttrNullable, leafRef: rb.bits(16, []uint64{1, 2, 3, 4, 5, 6})},
		{name: "Filename", typ: realm.TypeString, leafRef: rb.stringRefs([]string{"alpha.osu", "a1.mp3", "bg1.png", "beta.osu", "a2.mp3", "bg2.png"})},
	})
	rb.addTable("class_BeatmapMetadata", 2, []testSynthCol{
		{name: "Title", typ: realm.TypeString, leafRef: rb.stringRefs([]string{"Alpha", "Beta"})},
		{name: "Artist", typ: realm.TypeString, leafRef: rb.stringRefs([]string{"Artist1", "Artist2"})},
		{name: "AudioFile", typ: realm.TypeString, leafRef: rb.stringRefs([]string{"a1.mp3", "a2.mp3"})},
		{name: "BackgroundFile", typ: realm.TypeString, leafRef: rb.stringRefs([]string{"bg1.png", "bg2.png"})},
	})
	rb.addTable("class_Beatmap", 2, []testSynthCol{
		{name: "ID", typ: realm.TypeUUID, leafRef: rb.uuidRef([]string{"bm-1", "bm-2"})},
		{name: "DifficultyName", typ: realm.TypeString, leafRef: rb.stringRefs([]string{"Easy", "Hard"})},
		{name: "MD5Hash", typ: realm.TypeString, leafRef: rb.stringRefs([]string{"md5-alpha", "md5-beta"})},
		{name: "Hash", typ: realm.TypeString, leafRef: rb.stringRefs([]string{osu1Hash, osu2Hash})},
		{name: "OnlineID", typ: realm.TypeInt, leafRef: rb.bits(32, []uint64{1001, 1002})},
		{name: "Hidden", typ: realm.TypeBool, leafRef: rb.bits(1, []uint64{0, 0})},
		{name: "Ruleset", typ: realm.TypeLink, attr: realm.AttrNullable, leafRef: rb.bits(16, []uint64{1, 1})},
		{name: "Metadata", typ: realm.TypeLink, attr: realm.AttrNullable, leafRef: rb.bits(16, []uint64{1, 2})},
	})
	set1Files := rb.bits(16, []uint64{0, 1, 2})
	set2Files := rb.bits(16, []uint64{3, 4, 5})
	set1Maps := rb.bits(16, []uint64{0})
	set2Maps := rb.bits(16, []uint64{1})
	rb.addTable("class_BeatmapSet", 2, []testSynthCol{
		{name: "ID", typ: realm.TypeUUID, leafRef: rb.uuidRef([]string{"set-1", "set-2"})},
		{name: "Hash", typ: realm.TypeString, leafRef: rb.stringRefs([]string{set1Hash, set2Hash})},
		{name: "OnlineID", typ: realm.TypeInt, leafRef: rb.bits(32, []uint64{500, 600})},
		{name: "DeletePending", typ: realm.TypeBool, leafRef: rb.bits(1, []uint64{0, 0})},
		{name: "Files", typ: realm.TypeLink, attr: realm.AttrList, leafRef: rb.bits(32, []uint64{set1Files, set2Files})},
		{name: "Beatmaps", typ: realm.TypeLink, attr: realm.AttrList, leafRef: rb.bits(32, []uint64{set1Maps, set2Maps})},
	})

	realmPath = filepath.Join(lazerDir, "client.realm")
	if err := os.WriteFile(realmPath, rb.finish(), 0600); err != nil {
		t.Fatal(err)
	}
	return realmPath
}

func TestAsyncMaterializationAndCoalescing(t *testing.T) {
	isolateLauncherConfig(t)

	realmPath := buildTestTwoSetRealm(t)
	dataDir := t.TempDir()
	session := lazer.NewSessionCache(dataDir)
	t.Cleanup(func() { _ = session.Cleanup() })

	idx, err := buildLazerBeatmaps(realmPath, session.Root())
	if err != nil {
		t.Fatalf("buildLazerBeatmaps: %v", err)
	}
	l := &launcher{bld: newBuilder(), lazerSession: session}
	l.setLazerBeatmapIndex(realmPath, idx)

	map1, map2 := idx.maps[0], idx.maps[1]

	// Fast path: non-Lazer map invokes callback synchronously with nil error.
	stable := beatmap.NewBeatMap()
	stableCalled := false
	l.ensureLazerBeatmapMaterializedAsync(stable, func(err error) {
		stableCalled = true
		if err != nil {
			t.Errorf("stable fast path err = %v, want nil", err)
		}
	})
	if !stableCalled {
		t.Fatal("stable fast path did not invoke callback synchronously")
	}
	if l.isLazerSetMaterialized(map1) {
		t.Fatal("map1 should not be marked materialized yet")
	}

	// Coalesce two concurrent async requests for map1 and confirm both receive nil.
	var mu sync.Mutex
	calls := 0
	done := make(chan struct{})
	goroutines.RunMain(func() {
		cb := func(err error) {
			if err != nil {
				t.Errorf("async materialize err = %v, want nil", err)
			}
			mu.Lock()
			calls++
			if calls == 2 {
				close(done)
			}
			mu.Unlock()
		}
		l.ensureLazerBeatmapMaterializedAsync(map1, cb)
		l.ensureLazerBeatmapMaterializedAsync(map1, cb)
		<-done
	})

	if !l.isLazerSetMaterialized(map1) {
		t.Error("map1 should be marked materialized after async completion")
	}
	if l.isLazerSetMaterialized(map2) {
		t.Error("map2 should remain unmaterialized")
	}
	if _, err := os.Stat(filepath.Join(session.Root(), "beatmap-sets", map1.Dir, "alpha.osu")); err != nil {
		t.Errorf("map1 alpha.osu not materialized: %v", err)
	}

	// Fast path: already-materialized Lazer map invokes callback synchronously.
	fastCalled := false
	l.ensureLazerBeatmapMaterializedAsync(map1, func(err error) {
		fastCalled = true
		if err != nil {
			t.Errorf("materialized fast path err = %v, want nil", err)
		}
	})
	if !fastCalled {
		t.Fatal("already-materialized fast path did not invoke callback synchronously")
	}
}

func TestReconcileSelectedMapMaterializesLazerAsync(t *testing.T) {
	isolateLauncherConfig(t)

	realmPath := buildTestTwoSetRealm(t)
	dataDir := t.TempDir()
	session := lazer.NewSessionCache(dataDir)
	t.Cleanup(func() { _ = session.Cleanup() })

	idx, err := buildLazerBeatmaps(realmPath, session.Root())
	if err != nil {
		t.Fatalf("buildLazerBeatmaps: %v", err)
	}
	lazerMap := idx.maps[0]

	stableMap := beatmap.NewBeatMap()
	stableMap.MD5 = lazerMap.MD5

	l := &launcher{
		bld:            newBuilder(),
		lazerSession:   session,
		stableBeatmaps: []*beatmap.BeatMap{stableMap},
		lazerBeatmaps:  idx.maps,
		lazerMapsRealm: realmPath,
		prevMap:        stableMap,
	}
	l.setLazerBeatmapIndex(realmPath, idx)
	l.bld.setMap(stableMap)

	launcherConfig.ShowLazerMaps = true
	l.applyBeatmapSource(nil)

	goroutines.RunMain(func() {
		done := make(chan struct{})
		goroutines.CallMain(func() {
			l.reconcileSelectedMap()
			if l.bld.currentMap != lazerMap {
				t.Errorf("currentMap = %p, want %p", l.bld.currentMap, lazerMap)
			}
			// Simulate Draw() marking prevMap before async materialization finishes.
			l.prevMap = lazerMap

			l.ensureLazerBeatmapMaterializedAsync(lazerMap, func(err error) {
				if err != nil {
					t.Errorf("coalesced materialize err = %v", err)
				}
				close(done)
			})
		})
		<-done
	})

	if !l.isLazerSetMaterialized(lazerMap) {
		t.Fatal("reconcileSelectedMap did not materialize Lazer map")
	}
	if l.prevMap != nil {
		t.Errorf("prevMap = %p, want nil so Draw() reloads background", l.prevMap)
	}
	if _, err := os.Stat(filepath.Join(session.Root(), "beatmap-sets", lazerMap.Dir, "alpha.osu")); err != nil {
		t.Errorf("reconciled alpha.osu not materialized: %v", err)
	}
}

func TestSelectNewestTriggersAsyncMaterialization(t *testing.T) {
	isolateLauncherConfig(t)
	launcherConfig.PreviewSelected = false

	older := beatmap.NewBeatMap()
	older.MD5 = "old"
	older.TimeAdded = 100
	newer := beatmap.NewBeatMap()
	newer.MD5 = "new"
	newer.TimeAdded = 200

	var materialized []*beatmap.BeatMap
	var bgRefreshed []*beatmap.BeatMap
	bld := newBuilder()
	s := newSongSelectPopup(bld, []*beatmap.BeatMap{older, newer})
	s.ensureMaterializedAsync = func(bMap *beatmap.BeatMap, onReady func(error)) {
		materialized = append(materialized, bMap)
		onReady(nil)
	}
	s.onMapMaterialized = func(bMap *beatmap.BeatMap) {
		bgRefreshed = append(bgRefreshed, bMap)
	}

	s.selectNewest()

	if bld.currentMap != newer {
		t.Fatalf("currentMap = %p, want newer %p", bld.currentMap, newer)
	}
	if !slices.Equal(materialized, []*beatmap.BeatMap{newer}) {
		t.Errorf("materialized = %v, want [%v]", materialized, newer)
	}
	if !slices.Equal(bgRefreshed, []*beatmap.BeatMap{newer}) {
		t.Errorf("bgRefreshed = %v, want [%v]", bgRefreshed, newer)
	}
}

func TestStartPreviewCancelsStaleMaterialization(t *testing.T) {
	isolateLauncherConfig(t)

	mapA := beatmap.NewBeatMap()
	mapA.MD5 = "map-a"
	mapB := beatmap.NewBeatMap()
	mapB.MD5 = "map-b"

	pending := make(map[*beatmap.BeatMap]func(error))
	bld := newBuilder()
	s := newSongSelectPopup(bld, []*beatmap.BeatMap{mapA, mapB})
	s.ensureMaterializedAsync = func(bMap *beatmap.BeatMap, onReady func(error)) {
		pending[bMap] = onReady
	}
	s.onMapMaterialized = func(bMap *beatmap.BeatMap) {
		// Background refresh hook receives completed maps; caller checks currentMap.
	}

	// Start preview for A, then switch to B before A finishes.
	s.startPreview(mapA)
	s.stopPreview()
	s.startPreview(mapB)

	if s.pendingPreviewMap != mapB {
		t.Fatalf("pendingPreviewMap = %p, want mapB %p", s.pendingPreviewMap, mapB)
	}

	// Completing stale A must not clear B's pendingPreviewMap.
	pending[mapA](nil)
	if s.pendingPreviewMap != mapB {
		t.Errorf("stale A completion cleared pendingPreviewMap: got %p, want %p", s.pendingPreviewMap, mapB)
	}

	// Stopping cancels B as well.
	s.stopPreview()
	if s.pendingPreviewMap != nil {
		t.Errorf("stopPreview did not clear pendingPreviewMap: got %p", s.pendingPreviewMap)
	}
	pending[mapB](nil)
	if s.PreviewedSong != nil || s.prevMap != nil {
		t.Errorf("cancelled B completion started preview: song=%v prevMap=%v", s.PreviewedSong, s.prevMap)
	}
}

func TestResetSelectedMapClearsReplayAndMods(t *testing.T) {
	isolateLauncherConfig(t)

	l, _, lazerMap := newTestLauncherWithSources(filepath.Join(t.TempDir(), "client.realm"))
	l.bld.setMap(lazerMap)
	l.bld.replayPath = "/tmp/lazer-score.osr"
	l.bld.setReplay(&rplpa.Replay{
		BeatmapMD5: lazerMap.MD5,
		OsuVersion: 30000019,
		Mods:       uint32(difficulty.Hidden | difficulty.DoubleTime),
	})
	l.bld.knockoutReplays = []*knockoutReplay{{path: "/tmp/k.osr", included: true}}
	l.knockoutManager = &knockoutManagerPopup{}
	l.prevMap = lazerMap

	// Sanity check replay state is populated before reset.
	if l.bld.sourceDiff.ScoreVersion == 0 || l.bld.sourceDiff.Mods == difficulty.None || l.bld.baseDiff.Mods == difficulty.None || l.bld.diff.Mods == difficulty.None {
		t.Fatalf("expected replay ScoreVersion and mods to be set before reset: source=%v/%v base=%v/%v diff=%v/%v",
			l.bld.sourceDiff.ScoreVersion, l.bld.sourceDiff.Mods,
			l.bld.baseDiff.ScoreVersion, l.bld.baseDiff.Mods,
			l.bld.diff.ScoreVersion, l.bld.diff.Mods)
	}

	l.resetSelectedMap()

	if l.bld.currentMap != nil || l.bld.currentReplay != nil || l.bld.replayPath != "" || l.bld.knockoutReplays != nil || l.knockoutManager != nil || l.prevMap != nil {
		t.Errorf("resetSelectedMap left stale fields: map=%v replay=%v path=%q knockout=%v mgr=%v prev=%v",
			l.bld.currentMap, l.bld.currentReplay, l.bld.replayPath, l.bld.knockoutReplays, l.knockoutManager, l.prevMap)
	}
	if l.bld.sourceDiff.ScoreVersion != 0 || l.bld.baseDiff.ScoreVersion != 0 || l.bld.diff.ScoreVersion != 0 {
		t.Errorf("resetSelectedMap left ScoreVersion: source=%d base=%d diff=%d",
			l.bld.sourceDiff.ScoreVersion, l.bld.baseDiff.ScoreVersion, l.bld.diff.ScoreVersion)
	}
	if l.bld.sourceDiff.Mods != difficulty.None || l.bld.baseDiff.Mods != difficulty.None || l.bld.diff.Mods != difficulty.None {
		t.Errorf("resetSelectedMap left mods: source=%v base=%v diff=%v",
			l.bld.sourceDiff.Mods, l.bld.baseDiff.Mods, l.bld.diff.Mods)
	}
}

func TestLocalizedErrorTracksLanguageChanges(t *testing.T) {
	origLang := i18n.GetLanguage()
	t.Cleanup(func() { i18n.SetLanguage(origLang) })

	i18n.SetLanguage(i18n.LangEn)
	enMsg := errLazerRealmNotConfigured.Error()
	if enMsg != "Set the osu!lazer database file in Settings -> General to enable" {
		t.Fatalf("en err = %q", enMsg)
	}

	i18n.SetLanguage(i18n.LangZhCN)
	zhMsg := errLazerRealmNotConfigured.Error()
	if zhMsg == enMsg || zhMsg == "" {
		t.Fatalf("zh err not translated: %q", zhMsg)
	}

	i18n.SetLanguage(i18n.LangEn)
	if got := errLazerNoLocalReplay.Error(); got != "No local replay file for this score" {
		t.Errorf("en errLazerNoLocalReplay = %q", got)
	}
	if got := errLazerBeatmapUnavailable.Error(); got != "The beatmap for this Lazer replay is not available" {
		t.Errorf("en errLazerBeatmapUnavailable = %q", got)
	}
}

func TestSplashTextConcurrency(t *testing.T) {
	l := &launcher{}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(2)
		go func(id int) {
			defer wg.Done()
			for range 100 {
				l.setSplashText("loading " + string(rune('a'+id)))
			}
		}(i)
		go func() {
			defer wg.Done()
			for range 100 {
				_ = l.getSplashText()
			}
		}()
	}
	wg.Wait()
}

func TestMarkLazerSetMaterializedIfGen(t *testing.T) {
	l := &launcher{}
	l.setLazerBeatmapIndex("realm-a", lazerBeatmapIndex{})
	gen := l.lazerMatGen

	l.markLazerSetMaterializedIfGen("set-1", gen-1)
	if l.lazerMaterializedSets["set-1"] {
		t.Fatal("stale generation should not mark set materialized")
	}

	l.markLazerSetMaterializedIfGen("set-1", gen)
	if !l.lazerMaterializedSets["set-1"] {
		t.Fatal("matching generation should mark set materialized")
	}
}

func TestHelperSleepProcess(t *testing.T) {
	if os.Getenv("DANSER_TEST_HELPER_SLEEP") != "1" {
		return
	}
	time.Sleep(30 * time.Second)
	os.Exit(0)
}

func TestKillAndWaitChildCleansUpSession(t *testing.T) {
	dataDir := t.TempDir()
	sess := lazer.NewSessionCache(dataDir)
	if err := os.MkdirAll(sess.Root(), 0755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(sess.Root(), "child.tmp")
	if err := os.WriteFile(marker, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperSleepProcess$")
	cmd.Env = append(os.Environ(), "DANSER_TEST_HELPER_SLEEP=1")
	prepareDanserCmd(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		_ = sess.Cleanup()
		close(done)
	}()

	l := &launcher{
		danserCmd:          cmd,
		activeChildCmd:     cmd,
		activeChildSession: sess,
		activeChildDone:    done,
	}
	curCmd, curSess, curDone := l.getActiveChild()
	if !l.killDanser(curCmd) {
		t.Fatal("killDanser returned false for matching cmd")
	}
	waitAndCleanupChild(curSess, curDone, 3*time.Second)
	if !l.clearActiveChild(curCmd) {
		t.Fatal("clearActiveChild returned false for matching cmd")
	}

	if _, err := os.Stat(sess.Root()); !os.IsNotExist(err) {
		t.Errorf("child session root still exists after kill/waitAndCleanupChild: %s", sess.Root())
	}
}

func TestShouldShowStableDBError(t *testing.T) {
	cases := []struct {
		name      string
		showLazer bool
		realmPath string
		want      bool
	}{
		{"stable mode", false, "", true},
		{"stable mode with realm configured", false, "/path/client.realm", true},
		{"lazer mode with empty realm", true, "", true},
		{"lazer mode with whitespace realm", true, "   ", true},
		{"lazer mode with configured realm", true, "/path/client.realm", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldShowStableDBError(tc.showLazer, tc.realmPath); got != tc.want {
				t.Errorf("shouldShowStableDBError(%v, %q) = %v, want %v", tc.showLazer, tc.realmPath, got, tc.want)
			}
		})
	}
}

func TestCleanupLauncherSessionsRunsHookBeforeCleanup(t *testing.T) {
	dataDir := t.TempDir()
	sess := lazer.NewSessionCache(dataDir)
	if err := os.MkdirAll(sess.Root(), 0o755); err != nil {
		t.Fatal(err)
	}

	origAudio := closeLauncherAudio
	t.Cleanup(func() {
		closeLauncherAudio = origAudio
		setLauncherCleanupHook(nil)
		setLauncherSession(nil)
	})

	var order []string
	setLauncherSession(sess)
	setLauncherCleanupHook(func() {
		order = append(order, "hook")
		if _, err := os.Stat(sess.Root()); err != nil {
			t.Errorf("session dir missing during cleanup hook: %v", err)
		}
	})
	closeLauncherAudio = func() {
		order = append(order, "audio")
	}

	cleanupLauncherSessions()

	wantOrder := []string{"hook", "audio"}
	if !slices.Equal(order, wantOrder) {
		t.Fatalf("cleanup order = %v, want %v", order, wantOrder)
	}
	if _, err := os.Stat(sess.Root()); !os.IsNotExist(err) {
		t.Fatalf("session dir still exists after cleanup: %v", err)
	}
}

func TestResolveBeatmapBgPathContainmentAndCase(t *testing.T) {
	root := t.TempDir()
	setDir := filepath.Join(root, "setA")
	if err := os.MkdirAll(setDir, 0o755); err != nil {
		t.Fatal(err)
	}
	bgFile := filepath.Join(setDir, "BG.jpg")
	if err := os.WriteFile(bgFile, []byte("img"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "secret.jpg"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	bMap := beatmap.NewBeatMap()
	bMap.BaseDir = root
	bMap.Dir = "setA"
	bMap.Bg = "./bg.jpg"
	if got := resolveBeatmapBgPath(bMap); got != bgFile {
		t.Errorf("resolveBeatmapBgPath(./bg.jpg) = %q, want %q", got, bgFile)
	}

	bMap.Bg = "../secret.jpg"
	if got := resolveBeatmapBgPath(bMap); got != "" {
		t.Errorf("resolveBeatmapBgPath(../secret.jpg) = %q, want empty", got)
	}

	bMap.Bg = ""
	if got := resolveBeatmapBgPath(bMap); got != "" {
		t.Errorf("resolveBeatmapBgPath(empty) = %q, want empty", got)
	}
}

func TestCancelPendingWatchLaunchAndPreviewStop(t *testing.T) {
	isolateLauncherConfig(t)

	l := &launcher{
		bld:        newBuilder(),
		mapsLoaded: true,
		selectWindow: &songSelectPopup{
			pendingPreviewMap: beatmap.NewBeatMap(),
			previewSeq:        1,
		},
	}

	// Pending watch launch cancels cleanly and resets danserRunning when no child started yet.
	l.danserRunning = true
	cancelCh := l.beginPendingWatchLaunch()
	l.cancelPendingWatchLaunch()
	select {
	case <-cancelCh:
	default:
		t.Fatal("cancelPendingWatchLaunch did not close pending cancel channel")
	}
	if l.isDanserRunning() {
		t.Error("danserRunning = true after canceling pending watch launch")
	}
	if l.consumePendingWatchLaunch(cancelCh) {
		t.Error("consumePendingWatchLaunch succeeded after cancel")
	}

	// activateBeatmapSource stops pending preview.
	l.activateBeatmapSource(false, false)
	if l.selectWindow.pendingPreviewMap != nil || l.selectWindow.previewSeq == 1 {
		t.Fatalf("activateBeatmapSource did not stop preview: pending=%v seq=%d", l.selectWindow.pendingPreviewMap, l.selectWindow.previewSeq)
	}
}
