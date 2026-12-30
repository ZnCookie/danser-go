//go:build darwin

package launcher

import (
	"errors"
	"log"
	"runtime"
	"sync"
	"unsafe"

	"github.com/Zyko0/go-sdl3/sdl"
	"github.com/ebitengine/purego"

	"github.com/wieku/danser-go/app/i18n"
	"github.com/wieku/danser-go/framework/goroutines"
	"github.com/wieku/danser-go/framework/platform/gcontext"
)

const (
	crashDialogNeedsMainLoop = true

	dialogButtonIDOK  int32 = 1
	dialogButtonIDYes int32 = 1
	dialogButtonIDNo  int32 = 2
)

func isPlatformDialogCancelled(_ error) bool {
	return false
}

// runOnMainThreadWithClosing runs fn on the main thread. Cocoa dialogs must run
// on the main thread, but calling goroutines.CallMain from the main thread or
// after the launcher main loop stopped would deadlock, so check first. When
// allowWhileClosing is true, cross-thread dispatch may still run while
// launcherClosing is set as long as loopDone has not been closed, allowing
// background crash dialogs to appear before shutdown finishes.
func runOnMainThreadWithClosing(fn func(), loopDone <-chan struct{}, allowWhileClosing bool) bool {
	closing := !allowWhileClosing && launcherClosing.Load()
	return dispatchToMainThread(fn, gcontext.IsSDLLoaded(), gcontext.IsMainThread(), closing, loopDone, goroutines.CallMainOrDone)
}

func runOnMainThread(fn func(), loopDone <-chan struct{}) bool {
	return runOnMainThreadWithClosing(fn, loopDone, false)
}

func showMessageBoxWithPolicy(message string, flags sdl.MessageBoxFlags, buttons []sdl.MessageBoxButtonData, allowWhileClosing bool, cb crashDialogCallbacks) int32 {
	var buttonID int32
	message = sanitizeSDLString(message)
	sanitizedButtons := append([]sdl.MessageBoxButtonData(nil), buttons...)
	for i := range sanitizedButtons {
		sanitizedButtons[i].Text = sanitizeSDLString(sanitizedButtons[i].Text)
	}

	if !runOnMainThreadWithClosing(func() {
		runCrashDialogTask(cb, func() {
			var err error
			buttonID, err = sdl.ShowMessageBox(&sdl.MessageBoxData{
				Flags:   flags,
				Title:   "danser-go",
				Message: message,
				Buttons: sanitizedButtons,
			})
			if err != nil {
				log.Printf("Failed to show message box: %v", err)
				buttonID = 0
			}
		})
	}, launcherMainLoopDoneChan(), allowWhileClosing) {
		log.Println(message)
		return 0
	}

	return buttonID
}

func showMessageBox(message string, flags sdl.MessageBoxFlags, buttons []sdl.MessageBoxButtonData) int32 {
	return showMessageBoxWithPolicy(message, flags, buttons, false, crashDialogCallbacks{})
}

func showInfoDialog(message string) {
	showMessageBox(message, sdl.MESSAGEBOX_INFORMATION, []sdl.MessageBoxButtonData{
		{Flags: sdl.MESSAGEBOX_BUTTON_RETURNKEY_DEFAULT, ButtonID: dialogButtonIDOK, Text: i18n.T("OK")},
	})
}

func showErrorDialog(message string) {
	showMessageBox(message, sdl.MESSAGEBOX_ERROR, []sdl.MessageBoxButtonData{
		{Flags: sdl.MESSAGEBOX_BUTTON_RETURNKEY_DEFAULT, ButtonID: dialogButtonIDOK, Text: i18n.T("OK")},
	})
}

func showCrashErrorDialog(message string, cb crashDialogCallbacks) {
	showMessageBoxWithPolicy(message, sdl.MESSAGEBOX_ERROR, []sdl.MessageBoxButtonData{
		{Flags: sdl.MESSAGEBOX_BUTTON_RETURNKEY_DEFAULT, ButtonID: dialogButtonIDOK, Text: i18n.T("OK")},
	}, true, cb)
}

func showYesNoDialog(message string) bool {
	return showMessageBox(message, sdl.MESSAGEBOX_WARNING, []sdl.MessageBoxButtonData{
		{Flags: sdl.MESSAGEBOX_BUTTON_RETURNKEY_DEFAULT, ButtonID: dialogButtonIDYes, Text: i18n.T("Yes")},
		{Flags: sdl.MESSAGEBOX_BUTTON_ESCAPEKEY_DEFAULT, ButtonID: dialogButtonIDNo, Text: i18n.T("No")},
	}) == dialogButtonIDYes
}

func showErrorYesNoDialog(message string) bool {
	return showMessageBox(message, sdl.MESSAGEBOX_ERROR, []sdl.MessageBoxButtonData{
		{Flags: sdl.MESSAGEBOX_BUTTON_RETURNKEY_DEFAULT, ButtonID: dialogButtonIDYes, Text: i18n.T("Yes")},
		{Flags: sdl.MESSAGEBOX_BUTTON_ESCAPEKEY_DEFAULT, ButtonID: dialogButtonIDNo, Text: i18n.T("No")},
	}) == dialogButtonIDYes
}

func showCrashErrorYesNoDialog(message string, cb crashDialogCallbacks) bool {
	return showMessageBoxWithPolicy(message, sdl.MESSAGEBOX_ERROR, []sdl.MessageBoxButtonData{
		{Flags: sdl.MESSAGEBOX_BUTTON_RETURNKEY_DEFAULT, ButtonID: dialogButtonIDYes, Text: i18n.T("Yes")},
		{Flags: sdl.MESSAGEBOX_BUTTON_ESCAPEKEY_DEFAULT, ButtonID: dialogButtonIDNo, Text: i18n.T("No")},
	}, true, cb) == dialogButtonIDYes
}

var (
	fileDialogCallbackOnce sync.Once
	fileDialogCallback     sdl.DialogFileCallback
	darwinFileDialogRouter fileDialogRouter
	sdlGetErrorMu          sync.Mutex
	sdlGetErrorFn          func() string
)

func getSDLError() string {
	sdlGetErrorMu.Lock()
	if sdlGetErrorFn == nil {
		addr, err := purego.Dlsym(purego.RTLD_DEFAULT, "SDL_GetError")
		if err != nil {
			sdlGetErrorMu.Unlock()
			return "unknown SDL error"
		}
		if addr != 0 {
			purego.RegisterFunc(&sdlGetErrorFn, addr)
		}
	}
	fn := sdlGetErrorFn
	sdlGetErrorMu.Unlock()
	if fn == nil {
		return "unknown SDL error"
	}
	return fn()
}

// getFileDialogCallback returns a single reusable SDL file dialog callback.
// purego.NewCallback never releases callback slots, so registering one callback
// per dialog would leak them. Unlike go-sdl3's NewDialogFileCallback, calling
// purego.NewCallback directly preserves the distinction between fileList == NULL
// (SDL/Cocoa error) and fileList[0] == NULL (user cancellation).
// The SDL userdata argument carries the request token registered by
// fileDialogRouter, so results are delivered to the request that opened the
// dialog even when callbacks arrive late or asynchronously.
func getFileDialogCallback() sdl.DialogFileCallback {
	fileDialogCallbackOnce.Do(func() {
		fileDialogCallback = sdl.DialogFileCallback(purego.NewCallback(func(userdata uintptr, fileList **byte, _ int32) uintptr {
			files, ok := parseSDLFileList(fileList)
			if !ok {
				log.Printf("SDL file dialog failed: %s", getSDLError())
				if !darwinFileDialogRouter.deliver(userdata, nil, false) {
					log.Printf("SDL file dialog failed: no active request for token %d", userdata)
				}
				return 0
			}
			if !darwinFileDialogRouter.deliver(userdata, files, true) {
				log.Printf("SDL file dialog completed: no active request for token %d", userdata)
			}
			return 0
		}))
	})

	return fileDialogCallback
}

// darwinFileDialogBgSem serializes concurrent background file dialog requests
// without ever blocking the main thread, avoiding AB-BA deadlocks when a
// background caller is waiting on CallMainOrDone while the main thread opens a
// dialog.
var darwinFileDialogBgSem = make(chan struct{}, 1)

func runFileDialog(show func(token uintptr, registerCleanup func(func()))) ([]string, error) {
	return runFileDialogAsync(show, nil)
}

func runFileDialogAsync(show func(token uintptr, registerCleanup func(func())), onAsync func([]string, error)) ([]string, error) {
	onMainThread := gcontext.IsMainThread()
	loopDone := launcherMainLoopDoneChan()
	release, ok := acquireBackgroundFileDialogSlot(darwinFileDialogBgSem, onMainThread, loopDone)
	if !ok {
		log.Printf("File dialog failed: %v", errDialogUnavailable)
		return nil, errDialogUnavailable
	}
	defer release()

	files, err := darwinFileDialogRouter.runWithCallback(onMainThread, loopDone, runOnMainThread, show, onAsync)
	if err != nil && !errors.Is(err, errDialogCancelled) && !errors.Is(err, errFileDialogNoResult) {
		log.Printf("File dialog failed: %v", err)
	}
	return files, err
}

func showOpenFileDialogOrAsync(title, startDir string, onAsync func(string, error), filters ...dialogFilter) (string, error) {
	var asyncCb func([]string, error)
	if onAsync != nil {
		asyncCb = func(files []string, err error) {
			if err != nil {
				onAsync("", err)
				return
			}
			onAsync(files[0], nil)
		}
	}
	// Pass the title via SDL_PROP_FILE_DIALOG_TITLE_STRING so macOS dialogs
	// match the non-darwin Title behavior.
	files, err := runFileDialogAsync(func(token uintptr, registerCleanup func(func())) {
		showSDLFileDialog(token, getFileDialogCallback(), registerCleanup, sdl.FILEDIALOG_OPENFILE, title, startDir, false, filters)
	}, asyncCb)
	if err != nil {
		return "", err
	}

	return files[0], nil
}

func showOpenFilesDialogOrAsync(title, startDir string, onAsync func([]string, error), filters ...dialogFilter) ([]string, error) {
	// Pass the title via SDL_PROP_FILE_DIALOG_TITLE_STRING so macOS dialogs
	// match the non-darwin Title behavior.
	return runFileDialogAsync(func(token uintptr, registerCleanup func(func())) {
		showSDLFileDialog(token, getFileDialogCallback(), registerCleanup, sdl.FILEDIALOG_OPENFILE, title, startDir, true, filters)
	}, onAsync)
}

func showOpenDirectoryDialogOrAsync(title, startDir string, onAsync func(string, error)) (string, error) {
	var asyncCb func([]string, error)
	if onAsync != nil {
		asyncCb = func(files []string, err error) {
			if err != nil {
				onAsync("", err)
				return
			}
			onAsync(files[0], nil)
		}
	}
	// Pass the title via SDL_PROP_FILE_DIALOG_TITLE_STRING so macOS dialogs
	// match the non-darwin Title behavior.
	files, err := runFileDialogAsync(func(token uintptr, registerCleanup func(func())) {
		showSDLFileDialog(token, getFileDialogCallback(), registerCleanup, sdl.FILEDIALOG_OPENFOLDER, title, startDir, false, nil)
	}, asyncCb)
	if err != nil {
		return "", err
	}

	return files[0], nil
}

var (
	sdlSetPointerPropertyMu   sync.Mutex
	sdlSetPointerPropertyAddr uintptr
)

// setSDLDialogPointerProperty calls SDL_SetPointerProperty directly.
// go-sdl3 v0.1.1's PropertiesID.SetPointerProperty panics with
// "not implemented", while SDL accepts filter arrays only as a pointer
// property. go-sdl3 loads SDL with RTLD_GLOBAL, so RTLD_DEFAULT resolves the
// symbol from the already-loaded library without opening a second handle.
func setSDLDialogPointerProperty(props sdl.PropertiesID, name string, value uintptr) bool {
	sdlSetPointerPropertyMu.Lock()
	if sdlSetPointerPropertyAddr == 0 {
		addr, err := purego.Dlsym(purego.RTLD_DEFAULT, "SDL_SetPointerProperty")
		if err != nil {
			log.Printf("Failed to resolve SDL_SetPointerProperty: %v", err)
			sdlSetPointerPropertyMu.Unlock()
			return false
		}
		// Cache only a successfully resolved non-zero address so a transient
		// resolution failure is retried on the next call.
		if addr != 0 {
			sdlSetPointerPropertyAddr = addr
		}
	}
	addr := sdlSetPointerPropertyAddr
	sdlSetPointerPropertyMu.Unlock()
	if addr == 0 {
		return false
	}

	var pinner runtime.Pinner
	defer pinner.Unpin()

	nameBuf := sdlCStringBuffer(name)
	pinner.Pin(unsafe.SliceData(nameBuf))
	namePtr := unsafe.Pointer(unsafe.SliceData(nameBuf))
	ret, _, _ := purego.SyscallN(addr, uintptr(props), uintptr(namePtr), value)
	runtime.KeepAlive(nameBuf)

	return uint8(ret) != 0
}

// showLegacyFileDialog is a fallback when SDL properties cannot be created;
// it still invokes the callback so runFileDialog never blocks. It passes the
// request token as SDL userdata, matching the properties path. Filter strings
// are kept pinned until the dialog callback delivers via registerCleanup.
func showLegacyFileDialog(token uintptr, cb sdl.DialogFileCallback, registerCleanup func(func()), typ sdl.FileDialogType, startDir string, allowMany bool, filters []dialogFilter) {
	loc := sdlDefaultLocation(sanitizeSDLString(startDir))
	if typ == sdl.FILEDIALOG_OPENFOLDER {
		if !showOpenFolderDialogWithUserdata(token, cb, registerCleanup, loc, allowMany) {
			log.Println("SDL_ShowOpenFolderDialog could not be resolved; aborting file dialog")
			darwinFileDialogRouter.deliver(token, nil, false)
		}
		return
	}

	if showOpenFileDialogWithUserdata(token, cb, registerCleanup, filters, loc, allowMany) {
		return
	}

	log.Println("SDL_ShowOpenFileDialog could not be resolved; aborting file dialog")
	darwinFileDialogRouter.deliver(token, nil, false)
}

// showSDLFileDialog configures an SDL3 file dialog whose title, location,
// multi-selection flag, and filters are supplied through dialog properties.
// Filter memory is kept pinned until the dialog callback delivers via
// registerCleanup (or immediately unpinned when filters are not attached).
// The request token is passed to SDL as userdata and echoed back to the
// callback by the SDK.
func showSDLFileDialog(token uintptr, cb sdl.DialogFileCallback, registerCleanup func(func()), typ sdl.FileDialogType, title, startDir string, allowMany bool, filters []dialogFilter) {
	table := prepareSDLDialogFilters(filters)
	pinner := new(runtime.Pinner)
	filtersPinned := false
	defer func() {
		if !filtersPinned {
			pinner.Unpin()
			runtime.KeepAlive(table)
		}
	}()

	props, err := sdl.CreateProperties()
	if err != nil {
		log.Printf("Failed to create file dialog properties: %v", err)
		showLegacyFileDialog(token, cb, registerCleanup, typ, startDir, allowMany, filters)
		return
	}
	defer props.Destroy()

	if title = sanitizeSDLString(title); title != "" {
		if err := props.SetStringProperty(sdlPropFileDialogTitleString, title); err != nil {
			log.Printf("Failed to set file dialog title: %v", err)
		}
	}

	if loc := sdlDefaultLocation(sanitizeSDLString(startDir)); loc != "" {
		if err := props.SetStringProperty(sdlPropFileDialogLocationString, loc); err != nil {
			log.Printf("Failed to set file dialog location: %v", err)
		}
	}

	if allowMany {
		if err := props.SetBooleanProperty(sdlPropFileDialogManyBoolean, true); err != nil {
			log.Printf("Failed to set file dialog many-selection property: %v", err)
		}
	}

	if ptr := table.pin(pinner); ptr != 0 {
		if err := props.SetNumberProperty(sdlPropFileDialogNFiltersNumber, int64(len(table.entries))); err != nil {
			log.Printf("Failed to set file dialog filter count: %v", err)
		} else if !setSDLDialogPointerProperty(props, sdlPropFileDialogFiltersPointer, ptr) {
			log.Printf("Failed to set file dialog filters property")
			_ = props.ClearProperty(sdlPropFileDialogNFiltersNumber)
		} else if registerCleanup != nil {
			filtersPinned = true
			registerCleanup(func() {
				pinner.Unpin()
				runtime.KeepAlive(table)
			})
		}
	}

	// SDL_PROP_FILE_DIALOG_WINDOW_POINTER is intentionally unset so the Cocoa
	// backend runs modally without a sheet window. Even though SDL 3.4.20 calls
	// [dialog runModal] synchronously, the filter table stays pinned until the
	// callback invokes the registered cleanup so an async callback cannot see
	// freed or moved filter memory. props is read synchronously by SDL.
	if !showFileDialogWithPropertiesWithUserdata(token, cb, typ, props) {
		log.Println("SDL_ShowFileDialogWithProperties could not be resolved; aborting file dialog")
		darwinFileDialogRouter.deliver(token, nil, false)
	}
}

// SDL file dialog entry points resolved from the already-loaded SDL3 library.
// go-sdl3 v0.1.1's wrappers hardcode userdata=0, which makes it impossible to
// attribute asynchronous callbacks to a specific request. Each helper returns
// false when the symbol cannot be resolved; the caller logs the failure and
// delivers a failure result to the waiting request through
// darwinFileDialogRouter so the request never waits for a callback that cannot
// arrive.
var (
	sdlDialogFuncMu           sync.Mutex
	sdlShowFileDialogAddr     uintptr
	sdlShowOpenFileDialogAddr uintptr
	sdlShowOpenFolderAddr     uintptr
)

func resolveSDLDialogAddr(cache *uintptr, name string) uintptr {
	sdlDialogFuncMu.Lock()
	defer sdlDialogFuncMu.Unlock()
	if *cache != 0 {
		return *cache
	}
	addr, err := purego.Dlsym(purego.RTLD_DEFAULT, name)
	if err != nil || addr == 0 {
		log.Printf("Failed to resolve %s: %v", name, err)
		return 0
	}
	*cache = addr
	return addr
}

// showFileDialogWithPropertiesWithUserdata calls SDL_ShowFileDialogWithProperties
// with the request token as userdata. Returns false if the symbol is unavailable.
func showFileDialogWithPropertiesWithUserdata(token uintptr, cb sdl.DialogFileCallback, typ sdl.FileDialogType, props sdl.PropertiesID) bool {
	addr := resolveSDLDialogAddr(&sdlShowFileDialogAddr, "SDL_ShowFileDialogWithProperties")
	if addr == 0 {
		return false
	}
	purego.SyscallN(addr, uintptr(typ), uintptr(cb), token, uintptr(props))
	return true
}

// showOpenFileDialogWithUserdata calls SDL_ShowOpenFileDialog with the request
// token as userdata. Returns false if the symbol is unavailable. Filter and
// location strings stay pinned until the callback delivers via registerCleanup.
func showOpenFileDialogWithUserdata(token uintptr, cb sdl.DialogFileCallback, registerCleanup func(func()), filters []dialogFilter, defaultLocation string, allowMany bool) bool {
	addr := resolveSDLDialogAddr(&sdlShowOpenFileDialogAddr, "SDL_ShowOpenFileDialog")
	if addr == 0 {
		return false
	}

	table := prepareSDLDialogFilters(filters)
	var locBuf []byte
	if loc := sanitizeSDLString(defaultLocation); loc != "" {
		locBuf = sdlCStringBuffer(loc)
	}

	pinner := new(runtime.Pinner)
	filtersPinned := false
	defer func() {
		if !filtersPinned {
			pinner.Unpin()
			runtime.KeepAlive(table)
			runtime.KeepAlive(locBuf)
		}
	}()

	ptr := table.pin(pinner)
	var locPtr *byte
	if len(locBuf) > 0 {
		pinner.Pin(unsafe.SliceData(locBuf))
		locPtr = unsafe.SliceData(locBuf)
	}

	if registerCleanup != nil && (ptr != 0 || locPtr != nil) {
		filtersPinned = true
		registerCleanup(func() {
			pinner.Unpin()
			runtime.KeepAlive(table)
			runtime.KeepAlive(locBuf)
		})
	}

	purego.SyscallN(
		addr,
		uintptr(cb),
		token,
		0,
		ptr,
		uintptr(len(table.entries)),
		uintptr(unsafe.Pointer(locPtr)),
		boolToUintptr(allowMany),
	)
	return true
}

// showOpenFolderDialogWithUserdata calls SDL_ShowOpenFolderDialog with the
// request token as userdata. Returns false if the symbol is unavailable. The
// location string stays pinned until the callback delivers via registerCleanup.
func showOpenFolderDialogWithUserdata(token uintptr, cb sdl.DialogFileCallback, registerCleanup func(func()), defaultLocation string, allowMany bool) bool {
	addr := resolveSDLDialogAddr(&sdlShowOpenFolderAddr, "SDL_ShowOpenFolderDialog")
	if addr == 0 {
		return false
	}

	var locBuf []byte
	if sanitized := sanitizeSDLString(defaultLocation); sanitized != "" {
		locBuf = sdlCStringBuffer(sanitized)
	}

	pinner := new(runtime.Pinner)
	locPinned := false
	defer func() {
		if !locPinned {
			pinner.Unpin()
			runtime.KeepAlive(locBuf)
		}
	}()

	var locPtr *byte
	if len(locBuf) > 0 {
		pinner.Pin(unsafe.SliceData(locBuf))
		locPtr = unsafe.SliceData(locBuf)
	}

	if registerCleanup != nil && locPtr != nil {
		locPinned = true
		registerCleanup(func() {
			pinner.Unpin()
			runtime.KeepAlive(locBuf)
		})
	}

	purego.SyscallN(addr, uintptr(cb), token, 0, uintptr(unsafe.Pointer(locPtr)), boolToUintptr(allowMany))
	return true
}

func boolToUintptr(b bool) uintptr {
	if b {
		return 1
	}
	return 0
}
