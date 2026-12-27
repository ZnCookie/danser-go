package settings

import (
	"encoding/json"
	"fmt"
	"github.com/fsnotify/fsnotify"
	"github.com/wieku/danser-go/framework/env"
	"github.com/wieku/danser-go/framework/files"
	"github.com/wieku/danser-go/framework/goroutines"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

var currentConfig *Config

var filePath string
var watcher *fsnotify.Watcher

var (
	configMu           sync.Mutex
	listenersMu        sync.RWMutex
	preReloadListeners []func(*Config)
	reloadListeners    []func()
)

func initSettings() {
	if err := os.MkdirAll(env.ConfigDir(), 0755); err != nil {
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

	fileName := "default"
	if version != "" {
		fileName = version
	}

	fileName += ".json"

	filePath = filepath.Join(env.ConfigDir(), fileName)

	file, err := os.Open(filePath)

	newFile := false

	if os.IsNotExist(err) {
		currentConfig = NewConfigFile()
		currentConfig.Save(filePath, true)

		newFile = true
	} else if err != nil {
		panic(err)
	} else {
		currentConfig, err = LoadConfig(file)
		if err != nil {
			panic(err)
		}

		file.Close()

		currentConfig.Save("", false) // this is done to save additions from the current format
	}

	LoadCredentials()

	currentConfig.attachToGlobals()

	if startWatch && !RECORD {
		setupWatcher(filePath)
	}

	return newFile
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

	if stripped != "" {
		if err := json.Unmarshal([]byte(stripped), currentConfig); err != nil {
			panic(fmt.Errorf("SettingsManager: Failed to parse the patch! Please re-check the sPatch argument for mistakes and ensure that quotation marks are escaped. Error: %s", err))
		}
	}
}

func setupWatcher(file string) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		log.Fatal(err)
	}

	abs, _ := filepath.Abs(file)

	err = w.Add(abs)
	if err != nil {
		_ = w.Close()
		log.Fatal(err)
	}

	watcher = w

	goroutines.Run(func() {
		for {
			select {
			case event, ok := <-w.Events:
				if !ok {
					return
				}

				if event.Op&fsnotify.Write == fsnotify.Write {
					log.Println("SettingsManager: Detected", file, "modification, reloading...")

					time.Sleep(time.Millisecond * 200)

					if !isActiveWatcher(w) {
						return
					}

					sFile, err := os.Open(event.Name)
					if err != nil {
						log.Println(err)
						continue
					}

					loaded, err := LoadConfig(sFile)
					if err != nil {
						_ = sFile.Close()
						panic(err)
					}

					_ = sFile.Close()

					if !isActiveWatcher(w) {
						return
					}

					loaded.Save("", false)

					applyReloadedConfigForWatcher(w, loaded)
				}
			case err, ok := <-w.Errors:
				if !ok {
					return
				}

				log.Println("error:", err)
			}
		}
	})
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

func applyReloadedConfig(cfg *Config) {
	applyReloadedConfigForWatcher(nil, cfg)
}

// applyReloadedConfigCritical runs the consistency-critical part of a reload while holding
// configMu and reports whether the reload was applied. Locking lives in this helper with a
// deferred unlock so a panic (for example from LoadPatch or a pre-reload listener) cannot
// leave configMu locked and deadlock CloseWatcher. Pre-reload listeners stay inside the
// critical section because they mutate the config before it is published to globals and
// must not interleave with another reload.
func applyReloadedConfigCritical(source *fsnotify.Watcher, cfg *Config, pre []func(*Config)) bool {
	configMu.Lock()
	defer configMu.Unlock()

	if source != nil && watcher != source {
		return false
	}

	previousConfig := currentConfig
	currentConfig = cfg
	applied := false
	defer func() {
		// A panicking patch or pre-reload listener leaves the globals attached
		// to the previous config; restore the matching currentConfig too.
		if !applied {
			currentConfig = previousConfig
		}
	}()

	LoadPatch()

	for _, f := range pre {
		f(currentConfig)
	}

	currentConfig.attachToGlobals()
	applied = true

	return true
}

func applyReloadedConfigForWatcher(source *fsnotify.Watcher, cfg *Config) {
	listenersMu.RLock()
	pre := slices.Clone(preReloadListeners)
	post := slices.Clone(reloadListeners)
	listenersMu.RUnlock()

	if !applyReloadedConfigCritical(source, cfg, pre) {
		return
	}

	for _, f := range post {
		f()
	}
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
	return currentConfig.GetCompressedString()
}

func Save() {
	currentConfig.Save(filePath, false)
}

func GetFormat() *Config {
	return currentConfig
}

func CreateDefault() {
	initSettings()

	currentConfig = NewConfigFile()
	currentConfig.attachToGlobals()
}

func migrateSettings() {
	currentSettings, _ := files.SearchFiles(env.DataDir(), "settings*.json", 0)

	for _, osPathname := range currentSettings {
		destName := filepath.Base(osPathname)

		if destName == "settings.json" {
			destName = "default.json"
		} else {
			destName = strings.TrimPrefix(destName, "settings-")
		}

		err := files.MoveFile(osPathname, filepath.Join(env.ConfigDir(), destName))
		if err != nil {
			panic(err)
		}
	}
}
