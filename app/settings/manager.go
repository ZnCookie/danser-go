package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/fsnotify/fsnotify"
	"github.com/wieku/danser-go/framework/env"
	"github.com/wieku/danser-go/framework/files"
	"github.com/wieku/danser-go/framework/goroutines"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

var currentConfig *Config
var usingFallbackConfig bool

var filePath string
var watcher *fsnotify.Watcher

var (
	configMu    sync.Mutex
	listenersMu sync.RWMutex
	// preReloadListeners run synchronously under configMu on an unpublished
	// config. See AddPreReloadListener for their full locking contract.
	preReloadListeners []func(*Config)
	reloadListeners    []func()

	reloadDefaultsOnce sync.Once
	reloadDefaults     *Config
)

// srcMetaMu guards Config.srcPath and Config.srcData. When both locks are needed
// the lock order is strictly configMu -> srcMetaMu: srcMetaMu is never held while
// acquiring configMu, and writeSaveAtomic never acquires configMu.
var srcMetaMu sync.Mutex

// saveMu serializes disk writes between package-level Save() and the watcher's
// normalization save so an older Save() cannot overwrite a newer reload. Never
// hold configMu while acquiring saveMu (lock order: saveMu -> configMu -> srcMetaMu).
var saveMu sync.Mutex

// selfWriteMu guards lastSelfWritten and lastSelfWritePath, which record the
// exact bytes this process's settings watcher last wrote for normalization so
// self-induced notifications can skip a redundant second reload. Never acquire
// configMu or srcMetaMu while holding selfWriteMu.
var (
	selfWriteMu       sync.Mutex
	lastSelfWritten   []byte
	lastSelfWritePath string
)

const configReloadDebounce = 200 * time.Millisecond

var (
	settingsConfigDir      = env.ConfigDir
	settingsDataDir        = env.DataDir
	validateReloadConfigFn = validateReloadConfig
)

func initSettings() {
	if err := os.MkdirAll(settingsConfigDir(), 0755); err != nil {
		panic(err)
	}

	migrateSettings()
}

func LoadSettings(version string) bool {
	return loadSettings(version, true)
}

func LoadSettingsNoWatch(version string) bool {
	return loadSettings(version, false)
}

func loadSettings(version string, startWatch bool) bool {
	initSettings()

	configMu.Lock()
	defer configMu.Unlock()

	closeWatcherLocked()
	usingFallbackConfig = false

	fileName := "default"
	if version != "" {
		fileName = version
	}

	fileName += ".json"

	filePath = filepath.Join(settingsConfigDir(), fileName)

	file, err := os.Open(filePath)

	newFile := false

	if os.IsNotExist(err) {
		currentConfig = NewConfigFile()
		currentConfig.pendingCreate = true
		currentConfig.saveStartup(filePath, true)

		newFile = true
	} else if err != nil {
		panic(err)
	} else {
		loaded, loadErr := LoadConfig(file)
		_ = file.Close()

		if loadErr != nil {
			logLoadFallback(filePath, loadErr)
			currentConfig = NewConfigFile()
			usingFallbackConfig = true
		} else {
			if validateErr := validateReloadConfig(loaded); validateErr != nil {
				logLoadFallback(filePath, validateErr)
				currentConfig = NewConfigFile()
				usingFallbackConfig = true
			} else {
				currentConfig = loaded
				currentConfig.saveStartup("", false)
			}
		}
	}

	LoadCredentials()

	currentConfig.attachToGlobals()

	if startWatch && !RECORD {
		setupWatcher(filePath)
	}

	return newFile
}

// UsingFallbackConfig reports whether the last settings load fell back to
// defaults because the existing settings file was invalid. Callers use this to
// apply startup-only display defaults without writing over the invalid file.
func UsingFallbackConfig() bool {
	configMu.Lock()
	defer configMu.Unlock()

	return usingFallbackConfig
}

// logLoadFallback tells the user that the settings file could not be used and
// that danser is running with defaults. The file is left untouched so it can be
// repaired and picked up by the watcher on the next save.
func logLoadFallback(path string, err error) {
	log.Printf("SettingsManager: WARNING: %q could not be loaded, so danser is running with default settings", path)
	log.Printf("SettingsManager: WARNING: the file was left untouched; fix the problem and save it again to reload, or delete it to start from defaults")
	log.Printf("SettingsManager: WARNING: reason: %v", err)
}

func StartWatcher() {
	configMu.Lock()
	defer configMu.Unlock()

	if !RECORD && watcher == nil && filePath != "" {
		setupWatcher(filePath)
	}
}

func LoadPatch() {
	stripped := strings.TrimSpace(JsonPatch)

	if stripped == "" {
		return
	}

	if err := json.Unmarshal([]byte(stripped), currentConfig); err != nil {
		panic(fmt.Errorf("SettingsManager: Failed to parse the patch! Please re-check the sPatch argument for mistakes and ensure that quotation marks are escaped. Error: %s", err))
	}

	var rawFields map[string]json.RawMessage
	_ = json.Unmarshal([]byte(stripped), &rawFields)

	// A patch may set a section to null; repair it right away so migrations do
	// not dereference missing sections, the published globals never point at a
	// missing section, and the reload path does not reject later reloads.
	// Default-nil pointers (Dance, MotionBlur.BlendWeights) stay untouched.
	repairNullSections(currentConfig)

	// Run legacy migrations in the same order as LoadConfig so legacy fields
	// supplied via -sPatch normalize the same way as fields in the file.
	if currentConfig.Dance != nil {
		// Only overwrite modern CursorDance fields whose corresponding legacy
		// Dance fields were actually supplied in the patch, so a partial legacy
		// patch like {"Dance":{"Bezier":...}} preserves existing movers/flags.
		var presentDanceFields map[string]bool
		if danceRaw, ok := findRawJSONField(rawFields, "Dance"); ok {
			var danceMap map[string]json.RawMessage
			if err := json.Unmarshal(danceRaw, &danceMap); err == nil {
				presentDanceFields = make(map[string]bool, len(danceMap))
				for k := range danceMap {
					presentDanceFields[strings.ToLower(k)] = true
				}
			}
		}

		currentConfig.migrateCursorDanceFields(presentDanceFields)

		// If the patch also sets modern CursorDance fields, apply those on top
		// of the migrated legacy values so modern settings win in the patch.
		if currentConfig.CursorDance != nil {
			if cursorRaw, ok := findRawJSONField(rawFields, "CursorDance"); ok {
				if err := json.Unmarshal(cursorRaw, currentConfig.CursorDance); err != nil {
					panic(fmt.Errorf("SettingsManager: Failed to parse the patch! Please re-check the sPatch argument for mistakes and ensure that quotation marks are escaped. Error: %s", err))
				}
			}
		}
	}

	currentConfig.migrateHitCounterColors()
	reapplyRawJSONFields(currentConfig.Gameplay.HitCounter, rawFields, []string{"Gameplay", "HitCounter"}, "Color")

	currentConfig.migrateBlendWeights()
	reapplyRawJSONFields(currentConfig.Recording.MotionBlur, rawFields, []string{"Recording", "MotionBlur"}, "BlendWeights")

	// Repair again in case legacy migrations or an overlaid CursorDance patch
	// introduced null sections; Dance and BlendWeights stay nil by default.
	repairNullSections(currentConfig)
}

// findRawJSONField looks up name in rawFields preferring an exact case match
// and falling back to a deterministic case-insensitive match.
func findRawJSONField(rawFields map[string]json.RawMessage, name string) (json.RawMessage, bool) {
	if len(rawFields) == 0 {
		return nil, false
	}
	if v, ok := rawFields[name]; ok {
		return v, true
	}
	var matches []string
	for k := range rawFields {
		if strings.EqualFold(k, name) {
			matches = append(matches, k)
		}
	}
	if len(matches) == 0 {
		return nil, false
	}
	slices.Sort(matches)
	return rawFields[matches[0]], true
}

// reapplyRawJSONFields overlays modern fields from the patch object at path
// onto target after a legacy migration, excluding legacy field names. This
// mirrors the CursorDance overlay so explicit modern fields in a patch win over
// migrated legacy values (for example HitCounter.Color100 over Color).
func reapplyRawJSONFields(target any, rawFields map[string]json.RawMessage, path []string, excluded ...string) {
	fields := rawFields
	for _, name := range path {
		raw, ok := findRawJSONField(fields, name)
		if !ok {
			return
		}

		var next map[string]json.RawMessage
		if err := json.Unmarshal(raw, &next); err != nil {
			return
		}
		fields = next
	}

	for key := range fields {
		for _, name := range excluded {
			if strings.EqualFold(key, name) {
				delete(fields, key)
				break
			}
		}
	}
	if len(fields) == 0 {
		return
	}

	data, err := json.Marshal(fields)
	if err != nil {
		panic(fmt.Errorf("SettingsManager: Failed to parse the patch! Please re-check the sPatch argument for mistakes and ensure that quotation marks are escaped. Error: %s", err))
	}
	if err := json.Unmarshal(data, target); err != nil {
		panic(fmt.Errorf("SettingsManager: Failed to parse the patch! Please re-check the sPatch argument for mistakes and ensure that quotation marks are escaped. Error: %s", err))
	}
}

// ApplyStartupPatch applies JsonPatch to the freshly loaded config and
// republishes the globals, so a patch that replaced a section pointer cannot
// leave the globals attached to the previous section. It runs at startup, before
// the settings watcher starts, so there are no reload listeners to run.
func ApplyStartupPatch() {
	configMu.Lock()
	defer configMu.Unlock()

	if currentConfig == nil {
		return
	}

	LoadPatch()
	currentConfig.attachToGlobals()
}

// loadWatcherConfig parses and validates the settings file observed by the file
// watcher. If a save is observed mid-write, keep the current settings and
// try again on the next filesystem event.
func loadWatcherConfig(path string) (cfg *Config, ok bool) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("SettingsManager: ignoring invalid config reload of %q, keeping current settings: %v", path, r)
			cfg, ok = nil, false
		}
	}()

	sFile, err := os.Open(path)
	if err != nil {
		log.Printf("SettingsManager: ignoring config reload of %q: %v", path, err)
		return nil, false
	}

	defer func() { _ = sFile.Close() }()

	loaded, err := LoadConfig(sFile)
	if err != nil {
		log.Printf("SettingsManager: ignoring invalid config reload of %q, keeping current settings: %v", path, err)
		return nil, false
	}

	if err := validateReloadConfig(loaded); err != nil {
		log.Printf("SettingsManager: ignoring invalid config reload of %q, keeping current settings: %v", path, err)
		return nil, false
	}

	return loaded, true
}

// hsvPointerType is the pointer type repaired without a per-field default,
// since Statistics entries are slice elements and have no default instance.
var hsvPointerType = reflect.TypeOf((*HSV)(nil))

// defaultForPointerType returns a fresh default for pointer types that the
// config editor also initializes, so a null nested pointer (for example
// Statistics[].Color) becomes the default value instead of an invalid config.
func defaultForPointerType(t reflect.Type) (reflect.Value, bool) {
	switch t {
	case hsvPointerType:
		return reflect.ValueOf(DefaultsFactory.InitHSV()), true
	}

	return reflect.Value{}, false
}

// repairNullSections replaces JSON nulls with defaults so a hand-edited or
// partially written settings file still loads with the rest of its values
// intact. A null section means "use the default for this section", and a null
// element of a non-index-based pointer slice is dropped. Index-addressed slices
// keep their positions so a null entry does not shift later entries. Pointer
// fields that are nil in the defaults (Dance, MotionBlur.BlendWeights) stay nil.
func defaultConfigTemplate() *Config {
	reloadDefaultsOnce.Do(func() {
		reloadDefaults = NewConfigFile()
	})
	return reloadDefaults
}

// isIndexBasedPointerSlice reports whether a pointer slice is addressed by a
// stable index (for example cursor mover IDs or combo color sets), so null
// entries must stay in place instead of being dropped and shifting the entries
// after them. Consumers fall back to a default for a null entry.
func isIndexBasedPointerSlice(path string) bool {
	switch path {
	case "Gameplay.HitCounter.Color",
		"Objects.Colors.ComboColors",
		"CursorDance.Movers",
		"CursorDance.Spinners",
		"CursorDance.MoverSettings.Bezier",
		"CursorDance.MoverSettings.Flower",
		"CursorDance.MoverSettings.HalfCircle",
		"CursorDance.MoverSettings.Spline",
		"CursorDance.MoverSettings.Momentum",
		"CursorDance.MoverSettings.ExGon",
		"CursorDance.MoverSettings.Linear",
		"CursorDance.MoverSettings.Pippi":
		return true
	}
	return false
}

func repairNullSections(cfg *Config) {
	if cfg == nil {
		return
	}

	// Build a fresh default tree per repair so assigned default pointers never
	// alias shared state and retain all unexported embedded pointers (such as
	// *hudElement / *hudElementOffset / *hudElementPosition).
	defaults := NewConfigFile()
	repairNullValue(reflect.ValueOf(cfg).Elem(), reflect.ValueOf(defaults).Elem(), "", 0)
}

var statisticStructType = reflect.TypeOf(Statistic{})

func defaultForFieldPointer(parentType reflect.Type, fieldName string, fieldType reflect.Type) (reflect.Value, bool) {
	if parentType == statisticStructType && fieldName == "Color" && fieldType == hsvPointerType {
		return reflect.ValueOf(DefaultsFactory.InitStatistic().Color), true
	}
	return defaultForPointerType(fieldType)
}

func repairNullValue(v, def reflect.Value, path string, depth int) {
	// The config nests about five levels deep; the limit only guards against a
	// future self-referential type turning the walk into infinite recursion.
	if depth > 32 || v.Kind() != reflect.Struct {
		return
	}

	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.PkgPath != "" { // unexported field
			continue
		}

		fv := v.Field(i)
		var df reflect.Value
		if def.IsValid() && def.Kind() == reflect.Struct {
			df = def.Field(i)
		}

		name := f.Name
		if path != "" {
			name = path + "." + f.Name
		}

		switch fv.Kind() {
		case reflect.Pointer:
			if fv.IsNil() {
				if df.IsValid() && df.Kind() == reflect.Pointer && !df.IsNil() {
					fv.Set(df)
					continue
				} else if d, ok := defaultForFieldPointer(t, f.Name, fv.Type()); ok {
					fv.Set(d)
				} else {
					continue
				}

				df = fv
			}

			if fv.Elem().Kind() == reflect.Struct {
				repairNullValue(fv.Elem(), derefReloadDefault(df), name, depth+1)
			}
		case reflect.Struct:
			repairNullValue(fv, df, name, depth+1)
		case reflect.Slice:
			elemKind := fv.Type().Elem().Kind()
			if elemKind != reflect.Pointer && elemKind != reflect.Struct {
				continue
			}

			if elemKind == reflect.Pointer && !isIndexBasedPointerSlice(name) {
				hasNil := false
				for j := 0; j < fv.Len(); j++ {
					if fv.Index(j).IsNil() {
						hasNil = true
						break
					}
				}
				if hasNil {
					// A null element has no values to repair, so drop it.
					kept := reflect.MakeSlice(fv.Type(), 0, fv.Len())
					for j := 0; j < fv.Len(); j++ {
						if !fv.Index(j).IsNil() {
							kept = reflect.Append(kept, fv.Index(j))
						}
					}
					fv.Set(kept)
				}
			}

			for j := 0; j < fv.Len(); j++ {
				elem := fv.Index(j)
				if elem.Kind() == reflect.Pointer {
					if elem.IsNil() || elem.Elem().Kind() != reflect.Struct {
						continue
					}

					elem = elem.Elem()
				}

				repairNullValue(elem, reflect.Value{}, name, depth+1)
			}
		}
	}
}

// validateReloadConfig rejects configs in which JSON null replaced a struct
// pointer that is non-nil in NewConfigFile(), set a slice element of pointers to
// null, or set a pointer inside a pointer-slice element to null. repairNullSections
// normally takes care of those first, so this is the last line of defence
// before globals are published (for example after a pre-reload listener ran).
// Every problem is reported, not just the first one.
func validateReloadConfig(cfg *Config) error {
	if cfg == nil {
		return fmt.Errorf("config is nil")
	}

	reloadDefaultsOnce.Do(func() {
		reloadDefaults = NewConfigFile()
	})

	problems := checkReloadNonNilValue(reflect.ValueOf(cfg).Elem(), reflect.ValueOf(reloadDefaults).Elem(), "", 0)
	if len(problems) == 0 {
		return nil
	}

	return fmt.Errorf("%s", strings.Join(problems, "; "))
}

func checkReloadNonNilValue(v, def reflect.Value, path string, depth int) []string {
	// Same depth guard as repairNullValue: the config nests about five levels.
	if depth > 32 || v.Kind() != reflect.Struct {
		return nil
	}

	var problems []string

	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.PkgPath != "" && !(f.Anonymous && f.Type.Kind() == reflect.Pointer) {
			continue
		}

		fv := v.Field(i)
		var df reflect.Value
		if def.IsValid() && def.Kind() == reflect.Struct {
			df = def.Field(i)
		}

		name := f.Name
		if path != "" {
			name = path + "." + f.Name
		}

		switch fv.Kind() {
		case reflect.Pointer:
			if fv.IsNil() {
				if df.IsValid() && df.Kind() == reflect.Pointer && df.IsNil() {
					continue
				}
				problems = append(problems, fmt.Sprintf("field %s must not be null", name))

				continue
			}

			if fv.Elem().Kind() == reflect.Struct {
				// Subtrees whose default pointer is nil (for example Dance or
				// MotionBlur.BlendWeights) are optional legacy structures and
				// repairNullSections leaves their nested pointers nil too, so
				// they are not required to be non-nil. Pointer-slice elements
				// pass an invalid df and keep the strict check below.
				if df.IsValid() && df.Kind() == reflect.Pointer && df.IsNil() {
					continue
				}
				problems = append(problems, checkReloadNonNilValue(fv.Elem(), derefReloadDefault(df), name, depth+1)...)
			}
		case reflect.Struct:
			problems = append(problems, checkReloadNonNilValue(fv, df, name, depth+1)...)
		case reflect.Slice:
			elemKind := fv.Type().Elem().Kind()
			if elemKind != reflect.Pointer && elemKind != reflect.Struct {
				continue
			}

			for j := 0; j < fv.Len(); j++ {
				elem := fv.Index(j)
				elemName := fmt.Sprintf("%s[%d]", name, j)

				if elem.Kind() == reflect.Pointer {
					if elem.IsNil() {
						if isIndexBasedPointerSlice(name) {
							continue
						}
						problems = append(problems, fmt.Sprintf("field %s must not be null", elemName))

						continue
					}
					if elem.Elem().Kind() != reflect.Struct {
						continue
					}
					elem = elem.Elem()
				}

				// Slice elements have no per-element defaults (for example,
				// Gameplay.Statistics defaults to an empty slice), so nested
				// pointers inside pointer-slice elements are required non-nil.
				problems = append(problems, checkReloadNonNilValue(elem, reflect.Value{}, elemName, depth+1)...)
			}
		}
	}

	return problems
}

func derefReloadDefault(v reflect.Value) reflect.Value {
	if v.IsValid() && v.Kind() == reflect.Pointer && !v.IsNil() {
		return v.Elem()
	}
	return reflect.Value{}
}

// applyWatcherReload publishes a validated watcher config and only then persists
// pristine normalization changes, so a reload that is rejected by the patch, a
// pre-reload listener or validation leaves the file on disk untouched. The save
// payload is serialized from the pristine loaded config under configMu before
// LoadPatch and pre-listeners run, so -sPatch and listener-only state never reach
// disk. The atomic write happens after post-listeners outside configMu and is
// skipped if the file on disk changed during the reload. The recover wraps
// LoadPatch, validation and pre-reload listeners so a failing reload cannot
// escape goroutines.Run to the process crash handler.
func applyWatcherReload(w *fsnotify.Watcher, path string, loaded *Config) {
	if !isActiveWatcher(w) {
		return
	}

	var outcome reloadOutcome

	func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("SettingsManager: %s, keeping current settings and watcher active", reloadFailureMessage(path, r))
			}
		}()

		outcome = applyReloadedConfigForWatcher(w, loaded)
	}()

	if !outcome.applied || !outcome.hasSave {
		return
	}

	func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("SettingsManager: the reload of %q was applied, but saving the normalized settings failed: %v", path, r)
			}
		}()

		if !isActiveWatcher(w) {
			return
		}

		// The file may have changed or disappeared during post-reload
		// callbacks. Check it before staging any write, then again at rename.
		if err := verifySettingsFileUnchanged(outcome.save.path, outcome.save.baseline); err != nil {
			if errors.Is(err, errDiskChangedDuringReload) {
				log.Printf("SettingsManager: skipping normalization save of %q because the file changed on disk during reload", outcome.save.path)
			} else {
				log.Printf("SettingsManager: skipping normalization save of %q: %v", outcome.save.path, err)
			}
			return
		}

		saveMu.Lock()
		defer saveMu.Unlock()

		log.Println(fmt.Sprintf(`SettingsManager: Saving settings to "%s"`, outcome.save.path))
		if err := writeSaveAtomicChecked(outcome.save, outcome.save.verifyTarget); err != nil {
			if errors.Is(err, errDiskChangedDuringReload) {
				log.Printf("SettingsManager: skipping normalization save of %q because the file changed on disk during reload", outcome.save.path)
			} else {
				log.Printf("SettingsManager: the reload of %q was applied, but saving the normalized settings failed: %v", path, err)
			}
			return
		}

		// Record the exact bytes just written so the watcher recognizes and
		// skips the self-induced notification(s) for this normalization write.
		selfWriteMu.Lock()
		lastSelfWritten = outcome.save.data
		lastSelfWritePath = outcome.save.path
		selfWriteMu.Unlock()

		// Update srcData/srcRaw/srcPath only after a successful write and only
		// on the config that is still current. Lock order is configMu -> srcMetaMu.
		configMu.Lock()
		if currentConfig == loaded {
			srcMetaMu.Lock()
			loaded.srcData = outcome.save.data
			loaded.srcRaw = outcome.save.data
			loaded.srcPath = outcome.save.path
			loaded.pendingCreate = false
			srcMetaMu.Unlock()
		}
		configMu.Unlock()
	}()
}

var (
	errDiskChangedDuringReload = errors.New("settings changed while preparing the save")
	errSaveTargetAppeared      = errors.New("settings file appeared before the save completed")
)

func verifySettingsFileUnchanged(path string, baseline []byte) error {
	onDisk, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !bytes.Equal(onDisk, baseline) {
		return errDiskChangedDuringReload
	}
	return nil
}

// reloadStageError records which part of a reload failed so the log does not
// blame the settings file for a -sPatch or pre-reload listener failure.
type reloadStageError struct {
	stage string
	err   any
}

// reloadFailureMessage describes a rejected reload and names the stage that
// rejected it.
func reloadFailureMessage(path string, recovered any) string {
	if stageErr, ok := recovered.(reloadStageError); ok {
		switch stageErr.stage {
		case "patch":
			return fmt.Sprintf("ignoring config reload of %q: the -sPatch argument produced an invalid configuration: %v", path, stageErr.err)
		case "pre-listener":
			return fmt.Sprintf("ignoring config reload of %q: a pre-reload listener failed: %v", path, stageErr.err)
		case "validation":
			return fmt.Sprintf("ignoring invalid config reload of %q: validation failed: %v", path, stageErr.err)
		default:
			return fmt.Sprintf("ignoring invalid config reload of %q: %v", path, stageErr.err)
		}
	}

	return fmt.Sprintf("ignoring failed config reload of %q: %v", path, recovered)
}

// setupWatcher watches the directory containing file (and the resolved target's
// directory when file is a symlink) so both in-place saves and atomic renames are
// observed, resyncing watches when directories or symlink targets move. The
// returned channel is closed when the watcher goroutine exits; production callers
// ignore it and only tests use it to join the goroutine. If watching cannot be
// set up, hot reload is disabled with a warning (danser keeps running) and an
// already-closed channel is returned. Callers hold configMu (or set up before
// concurrent use); setupWatcher itself does not lock configMu.
func setupWatcher(file string) <-chan struct{} {
	closedDone := func() <-chan struct{} {
		ch := make(chan struct{})
		close(ch)
		return ch
	}

	w, err := fsnotify.NewWatcher()
	if err != nil {
		log.Printf("SettingsManager: hot reload is disabled; danser will continue running without settings hot reload: %v", err)
		return closedDone()
	}

	abs, err := filepath.Abs(file)
	if err != nil {
		log.Printf("SettingsManager: failed to resolve %q, watching it as given: %v", file, err)
		abs = file
	}

	// These variables are local to this setupWatcher invocation: initialized
	// here before the goroutine starts and afterwards touched only by that one
	// watcher goroutine.
	var (
		watchedDirs  []string
		fallbackDirs []string
		watchedPaths []string
		lastResolved string
	)

	// syncWatches recomputes filepath.EvalSymlinks(abs) (falling back to the
	// previous resolved path, or abs, while a symlink target is temporarily
	// missing), reconciles against w.WatchList() so watches silently dropped by
	// fsnotify on IN_MOVE_SELF/IN_DELETE_SELF are re-added, watches the nearest
	// existing ancestor when a desired directory is temporarily missing, and
	// removes stale watches. It reports whether the directory containing abs is
	// currently watched.
	syncWatches := func() bool {
		resolved := lastResolved
		if r, evalErr := filepath.EvalSymlinks(abs); evalErr == nil && r != "" {
			resolved = r
		} else if r, linkErr := resolveSymlinkTarget(abs); linkErr == nil && r != "" {
			resolved = r
		}
		if resolved == "" {
			resolved = abs
		}
		lastResolved = resolved

		absDir := filepath.Dir(abs)
		desiredDirs := []string{absDir}
		if resDir := filepath.Dir(resolved); resDir != absDir {
			desiredDirs = append(desiredDirs, resDir)
		}

		// Reconcile against fsnotify's actual watch list instead of trusting
		// local state alone: fsnotify removes watches internally when a watched
		// directory is renamed or deleted.
		actualList := w.WatchList()
		active := make(map[string]bool, len(actualList))
		for _, dir := range actualList {
			active[filepath.Clean(dir)] = true
		}

		keepDirs := make([]string, 0, len(desiredDirs)+2)
		newFallbackDirs := make([]string, 0, 2)

		for _, dir := range desiredDirs {
			dir = filepath.Clean(dir)
			if !active[dir] {
				if addErr := w.Add(dir); addErr != nil {
					log.Printf("SettingsManager: warning: failed to watch directory %q for settings hot reload: %v", dir, addErr)
					// Watch the nearest existing ancestor so recreating the
					// missing directory delivers a Create event and recovers.
					if ancestor := nearestExistingAncestor(dir); ancestor != "" {
						if !active[ancestor] {
							if ancErr := w.Add(ancestor); ancErr == nil {
								active[ancestor] = true
							}
						}
						if active[ancestor] {
							if !slices.Contains(keepDirs, ancestor) {
								keepDirs = append(keepDirs, ancestor)
							}
							if !slices.Contains(newFallbackDirs, ancestor) {
								newFallbackDirs = append(newFallbackDirs, ancestor)
							}
						}
					}
					continue
				}
				active[dir] = true
			}
			if !slices.Contains(keepDirs, dir) {
				keepDirs = append(keepDirs, dir)
			}
		}

		for dir := range active {
			if !slices.Contains(keepDirs, dir) {
				_ = w.Remove(dir) // ignore errors on already-deleted watches
				delete(active, dir)
			}
		}

		watchedDirs = watchedDirs[:0]
		for _, dir := range desiredDirs {
			dir = filepath.Clean(dir)
			if active[dir] {
				watchedDirs = append(watchedDirs, dir)
			}
		}
		fallbackDirs = newFallbackDirs

		watchedPaths = watcherConfigPaths(abs, resolved)

		return active[filepath.Clean(absDir)]
	}

	if !syncWatches() {
		_ = w.Close()
		log.Printf("SettingsManager: hot reload is disabled for %q; danser will continue running without watching settings", abs)
		return closedDone()
	}

	selfWriteMu.Lock()
	lastSelfWritten = nil
	lastSelfWritePath = ""
	selfWriteMu.Unlock()

	watcher = w
	done := make(chan struct{})

	goroutines.Run(func() {
		defer close(done)

		// reloadCurrent performs a single debounced read of abs. It returns
		// false when the watcher is no longer active so the goroutine exits and
		// closes done promptly.
		reloadCurrent := func(fromEvent bool) bool {
			if fromEvent {
				time.Sleep(configReloadDebounce)
			}

			if !isActiveWatcher(w) {
				return false
			}

			// A single save usually produces several notifications (truncate,
			// write, chmod, rename); fold file notifications into this one read,
			// but honor any watched-directory rename/remove that arrived during
			// the debounce window so the watch is never silently lost.
			if removedDirs := drainWatcherEvents(w, watchedDirs); len(removedDirs) > 0 {
				for _, dir := range removedDirs {
					_ = w.Remove(dir)
				}
				log.Println("SettingsManager: watched settings directory was moved or removed during debounce, resyncing watches...")
			}
			syncWatches()

			loaded, ok := loadWatcherConfig(abs)
			if !ok {
				return true
			}

			selfWriteMu.Lock()
			selfMatch := len(lastSelfWritten) > 0 &&
				watcherEventMatches(abs, lastSelfWritePath) &&
				bytes.Equal(loaded.srcRaw, lastSelfWritten)
			// Consume the marker after this load. Keeping it after a skipped
			// self-induced event could later suppress a real external save with
			// identical bytes after in-memory settings drift (for example via
			// post-reload fullscreen updates). applyWatcherReload records a new
			// marker if it writes again.
			lastSelfWritten = nil
			lastSelfWritePath = ""
			selfWriteMu.Unlock()

			if selfMatch {
				log.Printf("SettingsManager: skipping self-induced settings reload for %q", abs)
				return true
			}

			applyWatcherReload(w, abs, loaded)
			return true
		}

		for {
			select {
			case event, ok := <-w.Events:
				if !ok {
					return
				}

				// fsnotify delivers a watched directory's own rename/removal
				// with the directory name and removes the watch internally, so
				// forget it locally and resync watches before reloading abs.
				if event.Op&(fsnotify.Rename|fsnotify.Remove) != 0 && watcherEventMatches(event.Name, watchedDirs...) {
					dir := filepath.Clean(event.Name)
					kept := watchedDirs[:0]
					for _, watchedDir := range watchedDirs {
						if watcherEventMatches(dir, watchedDir) {
							_ = w.Remove(watchedDir)
						} else {
							kept = append(kept, watchedDir)
						}
					}
					watchedDirs = kept

					log.Println("SettingsManager: watched settings directory", dir, "was moved or removed, resyncing watches...")
					syncWatches()
					if !reloadCurrent(true) {
						return
					}
					continue
				}

				// When a desired settings directory was missing and we fell back
				// to watching an ancestor, a Create/Rename of a path along abs or
				// lastResolved means the settings directory may be back, and a
				// Remove/Rename of the ancestor itself must drop the dead watch
				// and move the fallback further up.
				if len(fallbackDirs) > 0 && event.Op&(fsnotify.Create|fsnotify.Rename|fsnotify.Remove) != 0 && watcherEventIsAncestorOf(event.Name, watchedPaths...) {
					log.Println("SettingsManager: settings directory ancestor changed, resyncing watches...")
					syncWatches()
					if !reloadCurrent(true) {
						return
					}
					continue
				}

				if !watcherEventMatches(event.Name, watchedPaths...) {
					continue
				}

				if event.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Rename|fsnotify.Remove) == 0 {
					continue
				}

				log.Println("SettingsManager: Detected", file, "modification, reloading...")
				if !reloadCurrent(true) {
					return
				}
			case err, ok := <-w.Errors:
				if !ok {
					return
				}

				// Errors such as fsnotify.ErrEventOverflow mean notifications
				// may have been lost; catch up by reading current state now.
				log.Println("SettingsManager: settings watcher error, catching up on settings file:", err)
				if !reloadCurrent(false) {
					return
				}
			}
		}
	})

	return done
}

// drainWatcherEvents discards file notifications that queued up while the
// debounce timer was running, returning any watched directories that received
// Rename or Remove events so the caller can drop and re-add their watches.
func drainWatcherEvents(w *fsnotify.Watcher, watchedDirs []string) []string {
	var removedDirs []string
	for {
		select {
		case event, ok := <-w.Events:
			if !ok {
				return removedDirs
			}
			if event.Op&(fsnotify.Rename|fsnotify.Remove) != 0 && watcherEventMatches(event.Name, watchedDirs...) {
				dir := filepath.Clean(event.Name)
				if !slices.Contains(removedDirs, dir) {
					removedDirs = append(removedDirs, dir)
				}
			}
		default:
			return removedDirs
		}
	}
}

func nearestExistingAncestor(dir string) string {
	cur := filepath.Clean(dir)
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		if info, err := os.Stat(parent); err == nil && info.IsDir() {
			return parent
		}
		cur = parent
	}
}

// watcherEventIsAncestorOf reports whether eventName equals or is an ancestor
// directory of any path in targets (used to detect recreation of a missing
// settings directory when watching a fallback parent).
func watcherEventIsAncestorOf(eventName string, targets ...string) bool {
	if eventName == "" {
		return false
	}
	eventClean := filepath.Clean(eventName)
	for _, target := range targets {
		if target == "" {
			continue
		}
		cur := filepath.Clean(target)
		for {
			if watcherEventMatches(eventClean, cur) {
				return true
			}
			parent := filepath.Dir(cur)
			if parent == cur {
				break
			}
			cur = parent
		}
	}
	return false
}

func watcherEventMatches(eventName string, watchedPaths ...string) bool {
	if eventName == "" {
		return false
	}

	eventName = filepath.Clean(eventName)
	for _, watchedPath := range watchedPaths {
		if watchedPath == "" {
			continue
		}

		if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
			if strings.EqualFold(eventName, watchedPath) {
				return true
			}
		} else if eventName == watchedPath {
			return true
		}
	}

	return false
}

func watcherConfigPaths(path, resolved string) []string {
	paths := []string{path}
	if path == resolved {
		return paths
	}
	paths = append(paths, resolved)

	dir, resolvedDir := filepath.Dir(path), filepath.Dir(resolved)
	name, resolvedName := filepath.Base(path), filepath.Base(resolved)
	if dir == resolvedDir || name == resolvedName {
		return paths
	}

	// On Linux, fsnotify reuses a single watch for directories that name the
	// same inode. Either directory path can prefix events for both files.
	dirInfo, err := os.Stat(dir)
	if err != nil {
		return paths
	}
	if resolvedInfo, err := os.Stat(resolvedDir); err == nil && os.SameFile(dirInfo, resolvedInfo) {
		paths = append(paths, filepath.Join(dir, resolvedName), filepath.Join(resolvedDir, name))
	}
	return paths
}

func isActiveWatcher(w *fsnotify.Watcher) bool {
	configMu.Lock()
	defer configMu.Unlock()

	return w != nil && watcher == w
}

func closeWatcherLocked() {
	if watcher != nil {
		if err := watcher.Close(); err != nil {
			log.Println(err)
		}

		watcher = nil
	}
}

func CloseWatcher() {
	configMu.Lock()
	defer configMu.Unlock()

	closeWatcherLocked()
}

// reloadOutcome describes a reload attempt. save carries the pristine serialized
// settings prepared before LoadPatch and pre-listeners mutate the config, so a
// watcher reload can persist normalization after publishing without racing
// runtime settings writes or persisting patch/listener-only values.
type reloadOutcome struct {
	applied bool
	save    pendingSave
	hasSave bool
}

func applyReloadedConfig(cfg *Config) {
	_ = applyReloadedConfigForWatcher(nil, cfg)
}

// applyReloadedConfigCritical runs the consistency-critical part of a reload while holding
// configMu. It returns a reloadOutcome carrying whether the reload was applied and, for
// watcher reloads, the serialized pristine settings to persist after publishing. Locking
// lives in this helper with a deferred unlock so a panic (for example from LoadPatch or a
// pre-reload listener) cannot leave configMu locked and deadlock CloseWatcher. Pre-reload
// listeners stay inside the critical section because they mutate the config before it is
// published to globals and must not interleave with another reload.
func applyReloadedConfigCritical(source *fsnotify.Watcher, cfg *Config, pre []func(*Config)) reloadOutcome {
	configMu.Lock()
	defer configMu.Unlock()

	if source != nil && watcher != source {
		return reloadOutcome{}
	}

	// Serialize the pristine loaded config before publishing cfg to
	// currentConfig, before LoadPatch and before pre-listeners run. This keeps
	// -sPatch values and transient listener mutations out of the file written
	// back to disk, while cfg is still private to this goroutine so marshalling
	// cannot race with runtime settings writes.
	outcome := reloadOutcome{}
	if source != nil {
		outcome.save, outcome.hasSave = cfg.prepareSave("", false)
	}

	previousConfig := currentConfig
	currentConfig = cfg
	applied := false
	defer func() {
		// A panicking patch, pre-reload listener or failed validation leaves the
		// globals attached to the previous config; restore currentConfig too.
		if !applied {
			currentConfig = previousConfig

			if previousConfig != nil {
				previousConfig.attachToGlobals()
			}
		}
	}()

	func() {
		defer func() {
			if r := recover(); r != nil {
				panic(reloadStageError{stage: "patch", err: r})
			}
		}()

		LoadPatch()
	}()

	for _, f := range pre {
		func() {
			defer func() {
				if r := recover(); r != nil {
					panic(reloadStageError{stage: "pre-listener", err: r})
				}
			}()

			f(currentConfig)
		}()
	}

	// LoadPatch or a pre-reload listener may inject null sections; repair and
	// validate again before publishing to globals so the defer above can roll
	// back cleanly.
	repairNullSections(currentConfig)

	if err := validateReloadConfigFn(currentConfig); err != nil {
		panic(reloadStageError{stage: "validation", err: err})
	}

	currentConfig.attachToGlobals()
	applied = true

	outcome.applied = true

	return outcome
}

func applyReloadedConfigForWatcher(source *fsnotify.Watcher, cfg *Config) reloadOutcome {
	listenersMu.RLock()
	pre := slices.Clone(preReloadListeners)
	post := slices.Clone(reloadListeners)
	listenersMu.RUnlock()

	outcome := applyReloadedConfigCritical(source, cfg, pre)
	if !outcome.applied {
		return outcome
	}

	for _, f := range post {
		func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("SettingsManager: post-reload listener failed after the new settings were applied: %v", r)
				}
			}()
			f()
		}()
	}

	return outcome
}

// UpdateFullscreenSize publishes a shallow copy of currentConfig.Graphics with updated
// fullscreen dimensions so previously published *graphics structs are not mutated in place
// (eliminating field-level races and width/height tearing). Note that the package-global
// Graphics pointer itself remains unsynchronized per upstream's attachToGlobals() design;
// full pointer-level -race freedom would require atomic.Pointer or a synchronized getter.
func UpdateFullscreenSize(width, height int64) bool {
	if width <= 0 || height <= 0 {
		return false
	}

	configMu.Lock()
	defer configMu.Unlock()

	if currentConfig == nil || currentConfig.Graphics == nil || !currentConfig.Graphics.Fullscreen {
		return false
	}
	if currentConfig.Graphics.Width == width && currentConfig.Graphics.Height == height {
		return false
	}

	updated := *currentConfig.Graphics
	updated.Width = width
	updated.Height = height
	currentConfig.Graphics = &updated
	Graphics = &updated
	return true
}

// AddPreReloadListener registers a callback run synchronously under configMu on
// the unpublished new config before it is attached to the package globals.
// Because configMu is a non-reentrant mutex held by the caller, pre-reload
// listeners must not call settings functions that acquire configMu (such as
// UpdateFullscreenSize, CloseWatcher, StartWatcher, package Save or
// GetCompressedString) and must not block waiting on the main thread via
// goroutines.CallMain, which would deadlock if the main thread is waiting on a
// settings lock. Callbacks that need to perform engine/main-thread work should
// register post-reload listeners with AddReloadListener instead and dispatch
// work to the main thread from there.
func AddPreReloadListener(f func(*Config)) {
	listenersMu.Lock()
	preReloadListeners = append(preReloadListeners, f)
	listenersMu.Unlock()
}

func AddReloadListener(f func()) {
	listenersMu.Lock()
	reloadListeners = append(reloadListeners, f)
	listenersMu.Unlock()
}

func GetCompressedString() string {
	configMu.Lock()
	defer configMu.Unlock()

	if currentConfig == nil {
		return ""
	}

	return currentConfig.GetCompressedString()
}

// Save persists currentConfig outside configMu during the disk write so file IO
// does not block readers/updaters, marshalling under configMu so concurrent
// runtime updates (for example UpdateFullscreenSize) cannot race with JSON
// encoding.
func Save() {
	if _, err := saveCurrent(false); err != nil {
		panic(err)
	}
}

// SaveStartup persists monitor-derived defaults if the settings file is still
// unchanged. It logs a warning on write errors so startup can continue.
func SaveStartup() {
	if path, err := saveCurrent(true); err != nil {
		log.Printf("SettingsManager: WARNING: failed to save settings to %q: %v", path, err)
	}
}

// saveCurrent is the shared implementation of Save and SaveStartup. Saves that
// are intentionally skipped are logged and reported as no error.
func saveCurrent(verifyDisk bool) (string, error) {
	saveMu.Lock()
	defer saveMu.Unlock()

	var (
		cfg  *Config
		save pendingSave
		ok   bool
	)

	func() {
		configMu.Lock()
		defer configMu.Unlock()

		cfg = currentConfig
		targetPath := filePath
		if cfg == nil {
			log.Printf("SettingsManager: not saving settings because %q could not be loaded; repair or delete the file before saving", targetPath)
			return
		}

		srcMetaMu.Lock()
		srcPath := cfg.srcPath
		pendingCreate := cfg.pendingCreate
		srcMetaMu.Unlock()

		if srcPath == "" && !pendingCreate {
			// The current config did not come from a file (startup fallback after an
			// invalid settings file). Writing defaults over the file the user still
			// has to fix would lose their settings for good.
			log.Printf("SettingsManager: not saving settings because %q could not be loaded; repair or delete the file before saving", targetPath)
			return
		}

		save, ok = cfg.prepareSave(targetPath, pendingCreate && srcPath == "")
	}()

	if !ok {
		return "", nil
	}

	log.Println(fmt.Sprintf(`SettingsManager: Saving settings to "%s"`, save.path))
	beforeRename := func(target string) error {
		configMu.Lock()
		stale := currentConfig != cfg
		configMu.Unlock()
		if stale {
			return errDiskChangedDuringReload
		}
		if verifyDisk && !save.createOnly {
			return save.verifyTarget(target)
		}
		return nil
	}
	if err := writeSaveAtomicChecked(save, beforeRename); err != nil {
		if errors.Is(err, errDiskChangedDuringReload) {
			log.Printf("SettingsManager: skipping save to %q because settings changed during the save", save.path)
			return "", nil
		}
		if errors.Is(err, errSaveTargetAppeared) {
			configMu.Lock()
			if currentConfig == cfg {
				srcMetaMu.Lock()
				cfg.pendingCreate = false
				srcMetaMu.Unlock()
			}
			configMu.Unlock()
			log.Printf("SettingsManager: not saving settings to %q because a file appeared there; keeping its contents", save.path)
			return "", nil
		}
		return save.path, err
	}

	// Record the written state under srcMetaMu only after the atomic write
	// succeeded and only if cfg is still current. Lock order: saveMu -> configMu -> srcMetaMu.
	configMu.Lock()
	if currentConfig == cfg {
		srcMetaMu.Lock()
		cfg.srcData = save.data
		cfg.srcRaw = save.data
		cfg.srcPath = save.path
		cfg.pendingCreate = false
		srcMetaMu.Unlock()
	}
	configMu.Unlock()

	return save.path, nil
}

func GetFormat() *Config {
	return currentConfig
}

func CreateDefault() {
	initSettings()

	configMu.Lock()
	currentConfig = NewConfigFile()
	usingFallbackConfig = false
	configMu.Unlock()

	currentConfig.attachToGlobals()
}

func migrateSettings() {
	currentSettings, _ := files.SearchFiles(settingsDataDir(), "settings*.json", 0)

	for _, osPathname := range currentSettings {
		destName := filepath.Base(osPathname)

		if destName == "settings.json" {
			destName = "default.json"
		} else {
			destName = strings.TrimPrefix(destName, "settings-")
		}

		err := files.MoveFile(osPathname, filepath.Join(settingsConfigDir(), destName))
		if err != nil {
			panic(err)
		}
	}
}
