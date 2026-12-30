#ifndef DANSER_METAL_PRESENT_DARWIN_H
#define DANSER_METAL_PRESENT_DARWIN_H

#ifdef __cplusplus
extern "C" {
#endif

// All functions in this header must be called on the main thread (the
// AppKit/SDL main thread). Go callers enforce this once SDL is loaded.

// EGL / OpenGL context management (egl_darwin.c).
int darwinEGLInit(const char *lib_dir, int width, int height, int request_msaa, int *used_msaa);
int darwinEGLResize(int width, int height);
void *darwinEGLGetProcAddress(const char *name);
const char *darwinEGLLastError(void);
void darwinEGLShutdown(void);

// Metal presentation bridge (metal_present_darwin.m).
int darwinMetalPresentInit(const char *sdl_library_path, void *sdl_window, int width, int height);
// Callers must invoke darwinMetalPresentWaitIdle() before resizing.
int darwinMetalPresentResize(int width, int height);
// darwinMetalPresentSwap returns 0 on a presented frame, 1 when the frame was
// skipped (hidden/occluded window, no drawable), and -1 on failure.
int darwinMetalPresentSwap(void);
// darwinMetalPresentWaitIdle returns 0 when all slots became idle, or -1 if a
// slot semaphore timed out.
int darwinMetalPresentWaitIdle(void);
void darwinMetalPresentThrottle(void);
void darwinMetalPresentShutdown(void);
void darwinMetalPresentSetSwapInterval(int interval, double refresh_rate);
const char *darwinMetalPresentLastError(void);

#ifdef __cplusplus
}
#endif

#endif
