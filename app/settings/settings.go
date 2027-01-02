package settings

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/itchio/lzma"
	"github.com/wieku/danser-go/framework/files"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type defaultsFactory struct{}

var DefaultsFactory = &defaultsFactory{}

type Config struct {
	srcPath       string
	srcData       []byte
	srcRaw        []byte
	pendingCreate bool

	General     *general     `icon:"\uF0AD"`                   // wrench
	Graphics    *graphics    `icon:"\uE163"  liveedit:"false"` // display
	Audio       *audio       `icon:"\uF028"`                   // volume-high
	Input       *input       `icon:"\uF11C"`                   // keyboard
	Gameplay    *gameplay    `icon:"\uF192"`                   // circle-dot
	Skin        *skin        `icon:"\uF1FC"`                   // paintbrush
	Cursor      *cursor      `icon:"\uF245"`                   // arrow-pointer
	Objects     *objects     `icon:"\uF1E0"`                   // share-nodes
	Playfield   *playfield   `icon:"\uF43C"`                   // chess-board
	CursorDance *cursorDance `icon:"\uE599"`                   // worm
	Knockout    *knockout    `icon:"\uF0CB"`                   // list-ol
	Recording   *recording   `icon:"\uF03D"`                   // video
	Debug       *debug       `icon:"\uF188"`                   // bug
	Dance       *danceOld    `json:",omitempty" icon:"\uF5B7"`
}

type CombinedConfig struct {
	Credentials *credentials `icon:"\uF084" label:"Credentials (Global)" liveedit:"false"` // key
	General     *general     `icon:"\uF0AD" liveedit:"false"`                              // wrench
	Graphics    *graphics    `icon:"\uE163"`                                               // display
	Audio       *audio       `icon:"\uF028"`                                               // volume-high
	Input       *input       `icon:"\uF11C"`                                               // keyboard
	Gameplay    *gameplay    `icon:"\uF192"`                                               // circle-dot
	Skin        *skin        `icon:"\uF1FC"`                                               // paintbrush
	Cursor      *cursor      `icon:"\uF245"`                                               // arrow-pointer
	Objects     *objects     `icon:"\uF1E0"`                                               // share-nodes
	Playfield   *playfield   `icon:"\uF43C"`                                               // chess-board
	CursorDance *cursorDance `icon:"\uE599"`                                               // worm
	Knockout    *knockout    `icon:"\uF0CB"`                                               // list-ol
	Recording   *recording   `icon:"\uF03D"`                                               // video
	Debug       *debug       `icon:"\uF188"`                                               // bug
}

func LoadConfig(file *os.File) (*Config, error) {
	if file == nil {
		return nil, fmt.Errorf("SettingsManager: Failed to load settings! Error: file is nil")
	}

	log.Println(fmt.Sprintf(`SettingsManager: Loading "%s"`, file.Name()))

	// Keep the original bytes alongside the decoded settings for guarded saves.
	var raw bytes.Buffer
	data, err := io.ReadAll(files.NewUnicodeReader(io.TeeReader(file, &raw)))
	if err != nil {
		return nil, fmt.Errorf("SettingsManager: Failed to read %s! Error: %s", file.Name(), err)
	}

	config := NewConfigFile()

	config.General.OsuReplaysDir = "" // Clear Replay path, so we can migrate it from Songs if JSON misses it

	config.srcPath = file.Name()
	config.srcData = data
	config.srcRaw = raw.Bytes()

	if err := json.Unmarshal(data, config); err != nil {
		return nil, fmt.Errorf("SettingsManager: Failed to parse %s! Please re-check the file for mistakes. Error: %s", file.Name(), err)
	}

	// JSON nulls mean "use the default here": repair them before the migrations
	// run, since those dereference sections and would panic on a null one. A
	// hand-edited or partially written file then still loads with the rest of
	// its settings intact instead of being discarded.
	repairNullSections(config)

	config.migrateCursorDance()
	config.migrateHitCounterColors()
	config.migrateBlendWeights()

	if config.General.OsuReplaysDir == "" { // Set the replay directory if it hasn't been loaded
		config.General.OsuReplaysDir = filepath.Join(filepath.Dir(config.General.OsuSongsDir), "Replays")
	}

	log.Println(fmt.Sprintf(`SettingsManager: "%s" loaded!`, file.Name()))

	return config, nil
}

func NewConfigFile() *Config {
	return &Config{
		General:     initGeneral(),
		Graphics:    initGraphics(),
		Audio:       initAudio(),
		Input:       initInput(),
		Gameplay:    initGameplay(),
		Skin:        initSkin(),
		Cursor:      initCursor(),
		Objects:     initObjects(),
		Playfield:   initPlayfield(),
		CursorDance: initCursorDance(),
		Knockout:    initKnockout(),
		Recording:   initRecording(),
		Debug:       initDebug(),
	}
}

func (config *Config) migrateCursorDance() {
	config.migrateCursorDanceFields(nil)
}

// migrateCursorDanceFields migrates legacy Dance fields into CursorDance.
// When present is nil (full config load), all legacy fields overwrite
// CursorDance like the original migration did. When present is non-nil
// (partial -sPatch), only supplied fields overwrite CursorDance values.
// Replacement lists inherit other settings from the existing entries by index.
func (config *Config) migrateCursorDanceFields(present map[string]bool) {
	if config.Dance == nil {
		return
	}

	full := present == nil
	hasField := func(name string) bool {
		return full || present[name]
	}

	dance := config.CursorDance
	legacy := config.Dance
	if hasField("movers") {
		movers := make([]*mover, len(legacy.Movers))
		for i, name := range legacy.Movers {
			entry := mover{}
			if !full && i < len(dance.Movers) && dance.Movers[i] != nil {
				entry = *dance.Movers[i]
			}
			entry.Mover = name
			movers[i] = &entry
		}
		dance.Movers = movers
	}

	setSliderDance := hasField("sliderdance")
	setRandomSliderDance := hasField("randomsliderdance")
	if setSliderDance || setRandomSliderDance {
		for _, entry := range dance.Movers {
			if entry == nil {
				continue
			}
			if setSliderDance {
				entry.SliderDance = legacy.SliderDance
			}
			if setRandomSliderDance {
				entry.RandomSliderDance = legacy.RandomSliderDance
			}
		}
	}

	if hasField("spinners") {
		spinners := make([]*spinner, len(legacy.Spinners))
		for i, name := range legacy.Spinners {
			entry := DefaultsFactory.InitSpinner()
			if !full && i < len(dance.Spinners) && dance.Spinners[i] != nil {
				*entry = *dance.Spinners[i]
			}
			entry.Mover = name
			spinners[i] = entry
		}
		dance.Spinners = spinners
	}

	if hasField("spinnerradius") {
		for _, entry := range dance.Spinners {
			if entry != nil {
				entry.Radius = legacy.SpinnerRadius
			}
		}
	}

	if hasField("battle") {
		config.CursorDance.Battle = config.Dance.Battle
	}
	if hasField("dospinnerstogether") {
		config.CursorDance.DoSpinnersTogether = config.Dance.DoSpinnersTogether
	}
	if hasField("tagsliderdance") {
		config.CursorDance.TAGSliderDance = config.Dance.TAGSliderDance
	}

	if config.Dance.Bezier != nil {
		config.CursorDance.MoverSettings.Bezier = []*bezier{
			config.Dance.Bezier,
		}
	}

	if config.Dance.Flower != nil {
		config.CursorDance.MoverSettings.Flower = []*flower{
			config.Dance.Flower,
		}
	}

	if config.Dance.HalfCircle != nil {
		config.CursorDance.MoverSettings.HalfCircle = []*circular{
			config.Dance.HalfCircle,
		}
	}

	if config.Dance.Spline != nil {
		config.CursorDance.MoverSettings.Spline = []*spline{
			config.Dance.Spline,
		}
	}

	if config.Dance.Momentum != nil {
		config.CursorDance.MoverSettings.Momentum = []*momentum{
			config.Dance.Momentum,
		}
	}

	if config.Dance.ExGon != nil {
		config.CursorDance.MoverSettings.ExGon = []*exgon{
			config.Dance.ExGon,
		}
	}

	config.Dance = nil
}

func (config *Config) migrateHitCounterColors() {
	colors := config.Gameplay.HitCounter.Color
	if len(colors) == 0 {
		// An empty (or missing) list carries no legacy color table, so the
		// per-hit colors stay as they are.
		config.Gameplay.HitCounter.Color = nil
		return
	}

	// pick wraps around the legacy list and falls back to the default
	// white hit-counter color for null entries, matching initGameplay, so a
	// hand-edited list cannot leave a null color behind. Each field gets its
	// own copy so duplicate legacy entries do not alias after migration.
	pick := func(idx int) *HSV {
		if c := colors[idx%len(colors)]; c != nil {
			copied := *c
			return &copied
		}

		return &HSV{Hue: 0, Saturation: 0, Value: 1}
	}

	idx := 0

	if config.Gameplay.HitCounter.Show300 {
		config.Gameplay.HitCounter.Color300 = pick(idx)
		idx++
	}

	config.Gameplay.HitCounter.Color100 = pick(idx)
	idx++

	config.Gameplay.HitCounter.Color50 = pick(idx)
	idx++

	config.Gameplay.HitCounter.ColorMiss = pick(idx)
	idx++

	if config.Gameplay.HitCounter.ShowSliderBreaks {
		config.Gameplay.HitCounter.ColorSB = pick(idx)
		idx++
	}

	config.Gameplay.HitCounter.Color = nil
}

func (config *Config) migrateBlendWeights() {
	if config.Recording.MotionBlur.BlendWeights == nil {
		return
	}

	config.Recording.MotionBlur.BlendFunctionID = config.Recording.MotionBlur.BlendWeights.AutoWeightsID
	config.Recording.MotionBlur.GaussWeightsMult = config.Recording.MotionBlur.BlendWeights.GaussWeightsMult

	config.Recording.MotionBlur.BlendWeights = nil
}

func (config *Config) attachToGlobals() {
	General = config.General
	Graphics = config.Graphics
	Audio = config.Audio
	Input = config.Input
	Gameplay = config.Gameplay
	Skin = config.Skin
	Cursor = config.Cursor
	Objects = config.Objects
	Playfield = config.Playfield
	CursorDance = config.CursorDance
	Knockout = config.Knockout
	Recording = config.Recording
	Debug = config.Debug
}

func (config *Config) GetCombined() *CombinedConfig {
	return &CombinedConfig{
		Credentials: Credentails,
		General:     config.General,
		Graphics:    config.Graphics,
		Audio:       config.Audio,
		Input:       config.Input,
		Gameplay:    config.Gameplay,
		Skin:        config.Skin,
		Cursor:      config.Cursor,
		Objects:     config.Objects,
		Playfield:   config.Playfield,
		CursorDance: config.CursorDance,
		Knockout:    config.Knockout,
		Recording:   config.Recording,
		Debug:       config.Debug,
	}
}

// pendingSave is a serialized settings document ready to be written. Preparing
// it separately from writing lets the settings watcher serialize a config while
// it is still private (under configMu) and only touch the file after the reload
// has been published, so runtime writes to the published settings cannot race
// with the JSON marshalling. baseline holds the source bytes used to detect
// external edits before writing normalized settings back to disk.
type pendingSave struct {
	path       string
	data       []byte
	baseline   []byte
	createOnly bool
}

// verifyTarget checks that the staged write still points at the active settings
// file and that its contents still match the settings we loaded.
func (save pendingSave) verifyTarget(target string) error {
	resolved, err := resolveSymlinkTarget(save.path)
	if err != nil {
		return err
	}
	if resolved != target {
		return errDiskChangedDuringReload
	}
	return verifySettingsFileUnchanged(target, save.baseline)
}

// prepareSave returns the destination path and serialized document when the
// config differs from the last loaded or saved data. It does not write to disk.
// The caller must ensure config is not mutated concurrently with this call.
func (config *Config) prepareSave(path string, forceSave bool) (pendingSave, bool) {
	srcMetaMu.Lock()
	srcPath := config.srcPath
	srcData := config.srcData
	srcRaw := config.srcRaw
	pendingCreate := config.pendingCreate
	srcMetaMu.Unlock()

	if strings.TrimSpace(path) == "" {
		path = srcPath
	}

	if strings.TrimSpace(path) == "" {
		// The config never came from a file (for example a startup fallback
		// after an invalid settings file). Writing it would replace the file the
		// user still has to fix.
		log.Println("SettingsManager: not saving settings because there is no settings file to write to")

		return pendingSave{}, false
	}

	data, err := json.MarshalIndent(config, "", "\t")
	if err != nil {
		panic(err)
	}

	if !forceSave && sameSettingsData(data, srcData) { // Don't rewrite the file unless necessary
		return pendingSave{}, false
	}

	baseline := srcRaw
	if baseline == nil {
		baseline = srcData
	}

	return pendingSave{
		path:       path,
		data:       data,
		baseline:   baseline,
		createOnly: pendingCreate && srcPath == "",
	}, true
}

// writeSaveAtomic writes save.data to a temporary file in the destination's
// directory and renames it over the destination so readers never see a partially
// written file. It never takes configMu or touches srcData/srcPath. Symlinked
// targets are resolved so saving through a symlink updates the target file
// instead of replacing the symlink with a regular file.
func writeSaveAtomic(save pendingSave) error {
	return writeSaveAtomicChecked(save, nil)
}

// resolveSymlinkTarget resolves symlinks in path, including dangling symlinks
// whose final target does not exist yet, so writes target the linked location
// rather than replacing the symlink with a regular file.
func resolveSymlinkTarget(path string) (string, error) {
	if resolved, err := filepath.EvalSymlinks(path); err == nil && resolved != "" {
		return resolved, nil
	}

	cur := path
	const maxHops = 40
	for i := 0; i < maxHops; i++ {
		info, err := os.Lstat(cur)
		if err != nil {
			// Reached a non-existent target (or parent); return the target path.
			return cur, nil
		}
		if info.Mode()&os.ModeSymlink == 0 {
			return cur, nil
		}
		link, err := os.Readlink(cur)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(link) {
			link = filepath.Join(filepath.Dir(cur), link)
		}
		cur = filepath.Clean(link)
	}

	return "", fmt.Errorf("too many levels of symbolic links resolving %q", path)
}

// writeSaveAtomicChecked behaves like writeSaveAtomic and runs beforeRename
// immediately prior to every rename attempt, including retries, so callers can
// narrow the TOCTOU window against concurrent external writes.
func writeSaveAtomicChecked(save pendingSave, beforeRename func(target string) error) error {
	target, err := resolveSymlinkTarget(save.path)
	if err != nil {
		return err
	}

	existingMode := os.FileMode(0)
	preserveMode := false
	if info, err := os.Stat(target); err == nil {
		existingMode = info.Mode().Perm()
		preserveMode = true
	}

	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}

	tmp, err := createSaveTemp(dir, preserveMode)
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	// Removing an already-renamed path is a harmless no-op; on every failure
	// path above the rename this cleans up the temporary file.
	defer func() { _ = os.Remove(tmpName) }()

	if _, err := tmp.Write(save.data); err != nil {
		_ = tmp.Close()
		return err
	}
	if preserveMode {
		if err := tmp.Chmod(existingMode); err != nil {
			_ = tmp.Close()
			return err
		}
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	// A config that was never associated with a file may only create one: if
	// another process created the target after the startup write failed, keep
	// that file instead of replacing it with defaults. The guard runs before
	// every rename attempt so an external write during a retry backoff is not
	// overwritten either.
	guard := func() error {
		if beforeRename != nil {
			if err := beforeRename(target); err != nil {
				return err
			}
		}

		if save.createOnly {
			if _, err := os.Lstat(target); err == nil {
				return errSaveTargetAppeared
			} else if !os.IsNotExist(err) {
				return err
			}
		}

		return nil
	}

	return renameAtomicFileChecked(tmpName, target, guard)
}

// createSaveTemp keeps staged replacements private until their original mode
// is restored. For new settings files, the creation mode of 0644 is subject
// to the process umask.
func createSaveTemp(dir string, replacingExisting bool) (*os.File, error) {
	if replacingExisting {
		return os.CreateTemp(dir, ".danser-settings-*.tmp")
	}

	for i := 0; i < 100; i++ {
		var suffix [8]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return nil, err
		}

		name := filepath.Join(dir, ".danser-settings-"+hex.EncodeToString(suffix[:])+".tmp")
		f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0644)
		if err == nil {
			return f, nil
		}
		if !os.IsExist(err) {
			return nil, err
		}
	}

	return nil, fmt.Errorf("failed to create temporary settings file in %q", dir)
}

var (
	renameFileFn           = os.Rename
	isTransientRenameErrFn = isTransientRenameErr
	renameRetryWait        = time.Sleep
	renameRetryBackoffs    = []time.Duration{
		10 * time.Millisecond,
		20 * time.Millisecond,
		40 * time.Millisecond,
		80 * time.Millisecond,
	}
)

// renameAtomicFile replaces target with tmpName, retrying briefly on transient
// Windows sharing/access errors caused by external editors, sync clients, or
// antivirus scanners holding the target file open.
func renameAtomicFile(tmpName, target string) error {
	return renameAtomicFileChecked(tmpName, target, nil)
}

// renameAtomicFileChecked behaves like renameAtomicFile and runs beforeRename
// before every rename attempt, including retries, so a caller's TOCTOU check is
// re-evaluated after each backoff.
func renameAtomicFileChecked(tmpName, target string, beforeRename func() error) error {
	for attempt := 0; ; attempt++ {
		if beforeRename != nil {
			if err := beforeRename(); err != nil {
				return err
			}
		}

		err := renameFileFn(tmpName, target)
		if err == nil || !isTransientRenameErrFn(err) {
			return err
		}

		if attempt >= len(renameRetryBackoffs) {
			return err
		}

		renameRetryWait(renameRetryBackoffs[attempt])
	}
}

// writeSaveErr persists a document produced by prepareSave and records it as
// the last saved state only after the disk write succeeds. It must not take
// configMu so callers already holding configMu (such as loadSettings) cannot
// deadlock.
func (config *Config) writeSaveErr(save pendingSave, beforeRename func(string) error) error {
	log.Println(fmt.Sprintf(`SettingsManager: Saving settings to "%s"`, save.path))

	if err := writeSaveAtomicChecked(save, beforeRename); err != nil {
		if errors.Is(err, errSaveTargetAppeared) {
			srcMetaMu.Lock()
			config.pendingCreate = false
			srcMetaMu.Unlock()
		}
		return err
	}

	srcMetaMu.Lock()
	config.srcData = save.data
	config.srcRaw = save.data
	config.srcPath = save.path
	config.pendingCreate = false
	srcMetaMu.Unlock()

	return nil
}

func (config *Config) Save(path string, forceSave bool) {
	save, ok := config.prepareSave(path, forceSave)
	if !ok {
		return
	}

	if err := config.writeSaveErr(save, nil); err != nil {
		panic(err)
	}
}

// saveStartup persists normalization or initial settings at startup, logging a
// warning instead of terminating the process if the write fails.
func (config *Config) saveStartup(path string, forceSave bool) {
	save, ok := config.prepareSave(path, forceSave)
	if !ok {
		return
	}

	var beforeRename func(string) error
	if !save.createOnly {
		beforeRename = save.verifyTarget
	}
	if err := config.writeSaveErr(save, beforeRename); err != nil {
		switch {
		case errors.Is(err, errSaveTargetAppeared):
			log.Printf("SettingsManager: not saving settings to %q because a file appeared there; keeping its contents", save.path)
		case errors.Is(err, errDiskChangedDuringReload):
			log.Printf("SettingsManager: skipping startup normalization save of %q because the file changed on disk", save.path)
		default:
			log.Printf("SettingsManager: WARNING: failed to save settings to %q: %v", save.path, err)
		}
	}
}

// sameSettingsData reports whether two settings documents carry the same
// values. The file on disk may use different indentation or a trailing newline
// than the marshaller produces, and rewriting it for that alone would fire
// another watcher event and reload for nothing.
func sameSettingsData(marshalled, onDisk []byte) bool {
	if bytes.Equal(marshalled, onDisk) {
		return true
	}

	var compactedMarshalled, compactedOnDisk bytes.Buffer
	if err := json.Compact(&compactedMarshalled, marshalled); err != nil {
		return false
	}
	if err := json.Compact(&compactedOnDisk, onDisk); err != nil {
		return false
	}

	return bytes.Equal(compactedMarshalled.Bytes(), compactedOnDisk.Bytes())
}

func (config *Config) GetCompressedString() string {
	data, err := json.MarshalIndent(config, "", "\t")
	if err != nil {
		panic(err)
	}

	buf := new(bytes.Buffer)

	writer := lzma.NewWriter(buf)

	_, _ = writer.Write(data)
	_ = writer.Close()

	return base64.StdEncoding.EncodeToString(buf.Bytes())
}
