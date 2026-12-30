//go:build !darwin

package gcontext

import "github.com/Zyko0/go-sdl3/sdl"

// platformConfigureWindowGraphics sets the SDL OpenGL attributes used when the
// window and its GL context are created.
func platformConfigureWindowGraphics(props OptionalProps) {
	_ = sdl.GL_SetAttribute(sdl.GL_FRAMEBUFFER_SRGB_CAPABLE, 1)
	_ = sdl.GL_SetAttribute(sdl.GL_CONTEXT_MAJOR_VERSION, 3)
	_ = sdl.GL_SetAttribute(sdl.GL_CONTEXT_MINOR_VERSION, 3)
	_ = sdl.GL_SetAttribute(sdl.GL_CONTEXT_PROFILE_MASK, sdl.GL_CONTEXT_PROFILE_CORE)

	if props.BuiltinMSAA {
		_ = sdl.GL_SetAttribute(sdl.GL_MULTISAMPLEBUFFERS, 1)
		_ = sdl.GL_SetAttribute(sdl.GL_MULTISAMPLESAMPLES, 4)
	}
}

func platformWindowGraphicsFlag() sdl.WindowFlags {
	return sdl.WINDOW_OPENGL
}

func platformCreateWindow(title string, width, height int, flags sdl.WindowFlags) (*sdl.Window, error) {
	return sdl.CreateWindow(title, width, height, platformWindowGraphicsFlag()|flags)
}

func platformCreateGLContext(window *sdl.Window, _ int, _ int, _ OptionalProps) {
	if _, err := sdl.GL_CreateContext(window); err != nil {
		panic(err)
	}
}

func platformSyncWindowSize() {}

// platformInvalidateSwapInterval is a no-op on non-macOS platforms, where
// swap interval is applied directly by SDL or per-frame on Windows.
func platformInvalidateSwapInterval() {}

// platformDestroyWindowGraphics tears down window-owned graphics resources
// when the window is recreated. SDL owns the openGL context on non-macOS
// platforms, so there is nothing to release here.
func platformDestroyWindowGraphics() {}
