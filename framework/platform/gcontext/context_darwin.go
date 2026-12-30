//go:build darwin

package gcontext

/*
#cgo darwin LDFLAGS: -framework Metal -framework QuartzCore -framework IOSurface -framework CoreGraphics -framework Foundation
#include <stdlib.h>
#include "metal_present_darwin.h"
*/
import "C"

import (
	"fmt"
	"log"
	"os"
	"runtime"
	"unsafe"

	"github.com/Zyko0/go-sdl3/sdl"

	"github.com/wieku/danser-go/framework/env"
)

// platformConfigureWindowGraphics is a no-op on macOS: windowed rendering uses
// SDL_WINDOW_METAL and the OpenGL context is created by Mesa's surfaceless EGL
// platform instead of SDL's Cocoa OpenGL backend.
func platformConfigureWindowGraphics(_ OptionalProps) {}

func platformWindowGraphicsFlag() sdl.WindowFlags {
	if offscreenCtx {
		// Do not request SDL_WINDOW_OPENGL or SDL_WINDOW_METAL for offscreen
		// recording/screenshot windows.
		return 0
	}
	return sdl.WINDOW_METAL
}

func platformCreateWindow(title string, width, height int, flags sdl.WindowFlags) (*sdl.Window, error) {
	if offscreenCtx {
		// On macOS, SDL3's offscreen video driver exposes GL_CreateContext, so
		// SDL_CreateWindow auto-adds SDL_WINDOW_OPENGL when no graphics flag is
		// set and fails loading a desktop GL/EGL library. Marking the window as
		// using an external graphics context skips SDL's GL loader so
		// platformCreateGLContext can create the Mesa surfaceless EGL context.
		propID, err := sdl.CreateProperties()
		if err != nil {
			return nil, err
		}
		defer propID.Destroy()

		if err := populateExternalGraphicsWindowProperties(propID, title, width, height, flags); err != nil {
			return nil, err
		}
		return sdl.CreateWindowWithProperties(propID)
	}

	return sdl.CreateWindow(title, width, height, platformWindowGraphicsFlag()|flags)
}

// requireMainThread panics when op is called off the main thread after SDL has
// been loaded. The Metal present bridge and EGL window handling must run on
// the AppKit/SDL main thread.
func requireMainThread(op string) {
	if IsSDLLoaded() && !IsMainThread() {
		panic(fmt.Sprintf("%s must be called on the main thread", op))
	}
}

func platformCreateGLContext(window *sdl.Window, width, height int, props OptionalProps) {
	requireMainThread("platformCreateGLContext")

	w, h := width, height
	if windowWidth, windowHeight, err := window.Size(); err == nil && windowWidth > 0 && windowHeight > 0 {
		w, h = int(windowWidth), int(windowHeight)
	}

	libDir := env.LibDir()
	eglLibDir := C.CString(resolveEGLLibraryDir(libDir, runtime.GOOS, os.Stat))
	defer C.free(unsafe.Pointer(eglLibDir))

	requestMSAA := props.BuiltinMSAA && offscreenCtx
	if props.BuiltinMSAA && !offscreenCtx {
		log.Println("macOS EGL: disabling builtin MSAA for windowed Metal present readback")
	}

	var usedMSAA C.int
	if C.darwinEGLInit(eglLibDir, C.int(w), C.int(h), cIntBool(requestMSAA), &usedMSAA) != 0 {
		panic(fmt.Sprintf("Failed to initialize macOS EGL context: %s", C.GoString(C.darwinEGLLastError())))
	}

	if requestMSAA && usedMSAA == 0 {
		log.Println("macOS EGL: 4x MSAA config unavailable, falling back to non-MSAA config")
	}

	if offscreenCtx {
		return
	}

	// go-sdl3 v0.1.1's Window.Metal_CreateView wrapper panics with "not
	// implemented" and the package does not export Metal_GetLayer or
	// Metal_DestroyView wrappers, so metal_present_darwin.m resolves
	// SDL_Metal_CreateView/SDL_Metal_GetLayer/SDL_Metal_DestroyView from the
	// already loaded libSDL3.dylib.
	sdlPath := C.CString(resolveSDLLibraryPath(libDir, runtime.GOOS, os.Stat))
	defer C.free(unsafe.Pointer(sdlPath))

	darwinPresent.reset()
	if C.darwinMetalPresentInit(sdlPath, unsafe.Pointer(window), C.int(w), C.int(h)) != 0 {
		errMsg := C.GoString(C.darwinMetalPresentLastError())
		C.darwinEGLShutdown()
		darwinPresent.reset()
		panic(fmt.Sprintf("Failed to initialize macOS Metal present bridge: %s", errMsg))
	}

	darwinPresent.markInitialized(w, h)
}

// darwinEGLProcAddress resolves an OpenGL entry point through the loaded Mesa
// libEGL.dylib, avoiding Apple's native OpenGL.framework.
func darwinEGLProcAddress(name string) unsafe.Pointer {
	cName := C.CString(name)
	defer C.free(unsafe.Pointer(cName))
	return C.darwinEGLGetProcAddress(cName)
}

func cIntBool(value bool) C.int {
	if value {
		return 1
	}
	return 0
}

// platformDestroyWindowGraphics tears down the Metal present bridge and the
// Mesa EGL context before the SDL window is destroyed. The Metal view
// references the SDL window, so it must be released first; EGL is shut down
// last after all Metal readbacks have completed.
//
// Invariant: callers must not invoke go-gl functions between this call and a
// subsequent GLInit(), because darwinEGLShutdown unloads libEGL.dylib.
func platformDestroyWindowGraphics() {
	requireMainThread("platformDestroyWindowGraphics")
	C.darwinMetalPresentShutdown()
	C.darwinEGLShutdown()
	darwinPresent.reset()
}
