// Minimal EGL loading for macOS.
//
// Mesa is loaded directly through dlopen/dlsym so this file does not depend on
// EGL headers being installed on the build machine. Only the constants and
// entry points used by gcontext are declared below.

#include "metal_present_darwin.h"

#include <dlfcn.h>
#include <stdarg.h>
#include <stdint.h>
#include <stdio.h>
#include <string.h>

typedef void *EGLDisplay;
typedef void *EGLConfig;
typedef void *EGLSurface;
typedef void *EGLContext;
typedef int32_t EGLint;
typedef uint32_t EGLenum;
typedef uint32_t EGLBoolean;
typedef void (*EGLProc)(void);

#define EGL_DEFAULT_DISPLAY ((void *)0)
#define EGL_NO_DISPLAY ((EGLDisplay)0)
#define EGL_NO_SURFACE ((EGLSurface)0)
#define EGL_NO_CONTEXT ((EGLContext)0)

#define EGL_PLATFORM_SURFACELESS_MESA 0x31DD
#define EGL_OPENGL_API 0x30A2
#define EGL_OPENGL_BIT 0x0008
#define EGL_PBUFFER_BIT 0x0001
#define EGL_SURFACE_TYPE 0x3033
#define EGL_RENDERABLE_TYPE 0x3040
#define EGL_RED_SIZE 0x3024
#define EGL_GREEN_SIZE 0x3023
#define EGL_BLUE_SIZE 0x3022
#define EGL_ALPHA_SIZE 0x3021
#define EGL_DEPTH_SIZE 0x3025
#define EGL_STENCIL_SIZE 0x3026
#define EGL_SAMPLE_BUFFERS 0x3032
#define EGL_SAMPLES 0x3031
#define EGL_NONE 0x3038
#define EGL_WIDTH 0x3057
#define EGL_HEIGHT 0x3056
#define EGL_CONTEXT_MAJOR_VERSION_KHR 0x3098
#define EGL_CONTEXT_MINOR_VERSION_KHR 0x30FB
#define EGL_CONTEXT_OPENGL_PROFILE_MASK_KHR 0x30FD
#define EGL_CONTEXT_OPENGL_CORE_PROFILE_BIT_KHR 0x00000001

typedef EGLDisplay (*PFNEGLGETPLATFORMDISPLAYPROC)(EGLenum platform, void *native_display, const intptr_t *attrib_list);
typedef EGLDisplay (*PFNEGLGETDISPLAYPROC)(void *display_id);
typedef EGLBoolean (*PFNEGLINITIALIZEPROC)(EGLDisplay dpy, EGLint *major, EGLint *minor);
typedef EGLBoolean (*PFNEGLBINDAPIPROC)(EGLenum api);
typedef EGLBoolean (*PFNEGLCHOOSECONFIGPROC)(EGLDisplay dpy, const EGLint *attrib_list, EGLConfig *configs, EGLint config_size, EGLint *num_config);
typedef EGLSurface (*PFNEGLCREATEPBUFFERSURFACEPROC)(EGLDisplay dpy, EGLConfig config, const EGLint *attrib_list);
typedef EGLContext (*PFNEGLCREATECONTEXTPROC)(EGLDisplay dpy, EGLConfig config, EGLContext share_context, const EGLint *attrib_list);
typedef EGLBoolean (*PFNEGLMAKECURRENTPROC)(EGLDisplay dpy, EGLSurface draw, EGLSurface read, EGLContext ctx);
typedef EGLBoolean (*PFNEGLDESTROYSURFACEPROC)(EGLDisplay dpy, EGLSurface surf);
typedef EGLBoolean (*PFNEGLDESTROYCONTEXTPROC)(EGLDisplay dpy, EGLContext ctx);
typedef EGLBoolean (*PFNEGLTERMINATEPROC)(EGLDisplay dpy);
typedef EGLBoolean (*PFNEGLRELEASETHREADPROC)(void);
typedef EGLProc (*PFNEGLGETPROCADDRESSPROC)(const char *procname);
typedef EGLint (*PFNEGLGETERRORPROC)(void);

static char gLastError[1024] = "";
static void *gEGLLibrary = NULL;
static EGLDisplay gDisplay = EGL_NO_DISPLAY;
static EGLConfig gConfig = NULL;
static EGLSurface gSurface = EGL_NO_SURFACE;
static EGLContext gContext = EGL_NO_CONTEXT;
static int gWidth = 0;
static int gHeight = 0;
static int gInitialized = 0;

static PFNEGLGETPLATFORMDISPLAYPROC pfn_eglGetPlatformDisplay = NULL;
static PFNEGLGETDISPLAYPROC pfn_eglGetDisplay = NULL;
static PFNEGLINITIALIZEPROC pfn_eglInitialize = NULL;
static PFNEGLBINDAPIPROC pfn_eglBindAPI = NULL;
static PFNEGLCHOOSECONFIGPROC pfn_eglChooseConfig = NULL;
static PFNEGLCREATEPBUFFERSURFACEPROC pfn_eglCreatePbufferSurface = NULL;
static PFNEGLCREATECONTEXTPROC pfn_eglCreateContext = NULL;
static PFNEGLMAKECURRENTPROC pfn_eglMakeCurrent = NULL;
static PFNEGLDESTROYSURFACEPROC pfn_eglDestroySurface = NULL;
static PFNEGLDESTROYCONTEXTPROC pfn_eglDestroyContext = NULL;
static PFNEGLTERMINATEPROC pfn_eglTerminate = NULL;
static PFNEGLRELEASETHREADPROC pfn_eglReleaseThread = NULL;
static PFNEGLGETPROCADDRESSPROC pfn_eglGetProcAddress = NULL;
static PFNEGLGETERRORPROC pfn_eglGetError = NULL;

static void set_egl_error(const char *fmt, ...) {
    va_list ap;
    va_start(ap, fmt);
    vsnprintf(gLastError, sizeof(gLastError), fmt, ap);
    va_end(ap);
}

static unsigned int current_egl_error(void) {
    if (pfn_eglGetError == NULL) {
        return 0;
    }
    return (unsigned int)pfn_eglGetError();
}

static void append_error(char *buf, size_t size, const char *fmt, ...) {
    size_t len = strlen(buf);
    if (len >= size - 1) {
        return;
    }

    va_list ap;
    va_start(ap, fmt);
    vsnprintf(buf + len, size - len, fmt, ap);
    va_end(ap);
}

const char *darwinEGLLastError(void) {
    return gLastError;
}

static void destroy_egl(void) {
    if (gDisplay != EGL_NO_DISPLAY) {
        if (gInitialized && pfn_eglMakeCurrent != NULL) {
            pfn_eglMakeCurrent(gDisplay, EGL_NO_SURFACE, EGL_NO_SURFACE, EGL_NO_CONTEXT);
        }
        if (gInitialized && pfn_eglDestroyContext != NULL && gContext != EGL_NO_CONTEXT) {
            pfn_eglDestroyContext(gDisplay, gContext);
        }
        if (gInitialized && pfn_eglDestroySurface != NULL && gSurface != EGL_NO_SURFACE) {
            pfn_eglDestroySurface(gDisplay, gSurface);
        }
        if (gInitialized && pfn_eglTerminate != NULL) {
            pfn_eglTerminate(gDisplay);
        }
    }

    // Drop the calling thread's EGL state before libEGL is unloaded (the
    // caller clears the entry points and dlcloses right after destroy_egl), so
    // Mesa cannot keep thread-local pointers into the unloaded library. This
    // is optional: some minimal EGL implementations do not export it, and it
    // is safe to call even when no display was ever obtained.
    if (pfn_eglReleaseThread != NULL) {
        pfn_eglReleaseThread();
    }

    gDisplay = EGL_NO_DISPLAY;
    gConfig = NULL;
    gSurface = EGL_NO_SURFACE;
    gContext = EGL_NO_CONTEXT;
    gWidth = 0;
    gHeight = 0;
    gInitialized = 0;
}

static void clear_egl_symbols(void) {
    pfn_eglGetPlatformDisplay = NULL;
    pfn_eglGetDisplay = NULL;
    pfn_eglInitialize = NULL;
    pfn_eglBindAPI = NULL;
    pfn_eglChooseConfig = NULL;
    pfn_eglCreatePbufferSurface = NULL;
    pfn_eglCreateContext = NULL;
    pfn_eglMakeCurrent = NULL;
    pfn_eglDestroySurface = NULL;
    pfn_eglDestroyContext = NULL;
    pfn_eglTerminate = NULL;
    pfn_eglReleaseThread = NULL;
    pfn_eglGetProcAddress = NULL;
    pfn_eglGetError = NULL;
}

// unload_egl_library clears all resolved EGL entry points and closes the EGL
// library handle so a later retry reloads from scratch. It does not touch
// gLastError.
static void unload_egl_library(void) {
    clear_egl_symbols();
    if (gEGLLibrary != NULL) {
        dlclose(gEGLLibrary);
        gEGLLibrary = NULL;
    }
}

// darwinEGLShutdown destroys the EGL context and unloads libEGL.dylib. The
// presentation bridge must be shut down first so no GL entry points remain in
// use while the library is being unloaded.
void darwinEGLShutdown(void) {
    destroy_egl();
    unload_egl_library();
    gLastError[0] = '\0';
}

static void *load_egl_library(const char *lib_dir) {
    char candidates[3][4096];
    int count = 0;

    if (lib_dir != NULL && lib_dir[0] != '\0') {
        int written = snprintf(candidates[count], sizeof(candidates[count]), "%s/libEGL.dylib", lib_dir);
        if (written > 0 && (size_t)written < sizeof(candidates[count])) {
            count++;
        }
    }
    snprintf(candidates[count], sizeof(candidates[count]), "@rpath/libEGL.dylib");
    count++;
    snprintf(candidates[count], sizeof(candidates[count]), "libEGL.dylib");
    count++;

    char errors[2048];
    errors[0] = '\0';

    for (int i = 0; i < count; i++) {
        void *handle = dlopen(candidates[i], RTLD_NOW | RTLD_LOCAL);
        if (handle != NULL) {
            return handle;
        }

        const char *err = dlerror();
        append_error(errors, sizeof(errors), "%s%s: %s", (i > 0 ? "; " : ""), candidates[i], (err != NULL ? err : "unknown error"));
    }

    set_egl_error("failed to load libEGL.dylib (%s)", errors);
    return NULL;
}

static int load_egl_symbols(void *handle) {
    pfn_eglGetPlatformDisplay = (PFNEGLGETPLATFORMDISPLAYPROC)dlsym(handle, "eglGetPlatformDisplay");
    pfn_eglGetDisplay = (PFNEGLGETDISPLAYPROC)dlsym(handle, "eglGetDisplay");
    pfn_eglInitialize = (PFNEGLINITIALIZEPROC)dlsym(handle, "eglInitialize");
    pfn_eglBindAPI = (PFNEGLBINDAPIPROC)dlsym(handle, "eglBindAPI");
    pfn_eglChooseConfig = (PFNEGLCHOOSECONFIGPROC)dlsym(handle, "eglChooseConfig");
    pfn_eglCreatePbufferSurface = (PFNEGLCREATEPBUFFERSURFACEPROC)dlsym(handle, "eglCreatePbufferSurface");
    pfn_eglCreateContext = (PFNEGLCREATECONTEXTPROC)dlsym(handle, "eglCreateContext");
    pfn_eglMakeCurrent = (PFNEGLMAKECURRENTPROC)dlsym(handle, "eglMakeCurrent");
    pfn_eglDestroySurface = (PFNEGLDESTROYSURFACEPROC)dlsym(handle, "eglDestroySurface");
    pfn_eglDestroyContext = (PFNEGLDESTROYCONTEXTPROC)dlsym(handle, "eglDestroyContext");
    pfn_eglTerminate = (PFNEGLTERMINATEPROC)dlsym(handle, "eglTerminate");
    // Optional: not every EGL implementation exports eglReleaseThread, and it
    // is only used to drop per-thread state before libEGL is unloaded.
    pfn_eglReleaseThread = (PFNEGLRELEASETHREADPROC)dlsym(handle, "eglReleaseThread");
    pfn_eglGetProcAddress = (PFNEGLGETPROCADDRESSPROC)dlsym(handle, "eglGetProcAddress");
    pfn_eglGetError = (PFNEGLGETERRORPROC)dlsym(handle, "eglGetError");

    if (pfn_eglGetPlatformDisplay == NULL && pfn_eglGetDisplay == NULL) {
        set_egl_error("libEGL.dylib exposes neither eglGetPlatformDisplay nor eglGetDisplay");
        return -1;
    }
    if (pfn_eglInitialize == NULL ||
        pfn_eglBindAPI == NULL ||
        pfn_eglChooseConfig == NULL ||
        pfn_eglCreatePbufferSurface == NULL ||
        pfn_eglCreateContext == NULL ||
        pfn_eglMakeCurrent == NULL ||
        pfn_eglDestroySurface == NULL ||
        pfn_eglDestroyContext == NULL ||
        pfn_eglTerminate == NULL ||
        pfn_eglGetProcAddress == NULL) {
        set_egl_error("libEGL.dylib is missing required EGL entry points");
        return -1;
    }

    return 0;
}

static int choose_egl_config(int request_msaa, int *used_msaa) {
    EGLint num_configs = 0;
    EGLConfig config = NULL;

    if (request_msaa) {
        EGLint msaa_attribs[] = {
            EGL_SURFACE_TYPE, EGL_PBUFFER_BIT,
            EGL_RENDERABLE_TYPE, EGL_OPENGL_BIT,
            EGL_RED_SIZE, 8,
            EGL_GREEN_SIZE, 8,
            EGL_BLUE_SIZE, 8,
            EGL_ALPHA_SIZE, 8,
            EGL_DEPTH_SIZE, 24,
            EGL_STENCIL_SIZE, 8,
            EGL_SAMPLE_BUFFERS, 1,
            EGL_SAMPLES, 4,
            EGL_NONE,
        };

        if (pfn_eglChooseConfig(gDisplay, msaa_attribs, &config, 1, &num_configs) && num_configs > 0) {
            gConfig = config;
            if (used_msaa != NULL) {
                *used_msaa = 1;
            }
            return 0;
        }
    }

    EGLint attribs[] = {
        EGL_SURFACE_TYPE, EGL_PBUFFER_BIT,
        EGL_RENDERABLE_TYPE, EGL_OPENGL_BIT,
        EGL_RED_SIZE, 8,
        EGL_GREEN_SIZE, 8,
        EGL_BLUE_SIZE, 8,
        EGL_ALPHA_SIZE, 8,
        EGL_DEPTH_SIZE, 24,
        EGL_STENCIL_SIZE, 8,
        EGL_NONE,
    };

    num_configs = 0;
    config = NULL;
    if (!pfn_eglChooseConfig(gDisplay, attribs, &config, 1, &num_configs) || num_configs <= 0) {
        set_egl_error("eglChooseConfig(RGBA8/Depth24/Stencil8/Pbuffer/OpenGL) failed (EGL error 0x%04x)", current_egl_error());
        return -1;
    }

    gConfig = config;
    if (used_msaa != NULL) {
        *used_msaa = 0;
    }
    return 0;
}

int darwinEGLInit(const char *lib_dir, int width, int height, int request_msaa, int *used_msaa) {
    if (used_msaa != NULL) {
        *used_msaa = 0;
    }
    gLastError[0] = '\0';

    if (gDisplay != EGL_NO_DISPLAY) {
        destroy_egl();
    }

    if (gEGLLibrary == NULL) {
        gEGLLibrary = load_egl_library(lib_dir);
        if (gEGLLibrary == NULL) {
            return -1;
        }
    }

    if (load_egl_symbols(gEGLLibrary) != 0) {
        // Never keep stale entry points or an open handle after a failed
        // symbol resolution; a later retry must reload from scratch.
        destroy_egl();
        unload_egl_library();
        return -1;
    }

    if (pfn_eglGetPlatformDisplay != NULL) {
        gDisplay = pfn_eglGetPlatformDisplay(EGL_PLATFORM_SURFACELESS_MESA, EGL_DEFAULT_DISPLAY, NULL);
    }
    if (gDisplay == EGL_NO_DISPLAY && pfn_eglGetDisplay != NULL) {
        gDisplay = pfn_eglGetDisplay(EGL_DEFAULT_DISPLAY);
    }
    if (gDisplay == EGL_NO_DISPLAY) {
        set_egl_error("could not obtain an EGLDisplay (eglGetPlatformDisplay(EGL_PLATFORM_SURFACELESS_MESA) and eglGetDisplay failed, EGL error 0x%04x)", current_egl_error());
        destroy_egl();
        unload_egl_library();
        return -1;
    }

    EGLint major = 0;
    EGLint minor = 0;
    if (!pfn_eglInitialize(gDisplay, &major, &minor)) {
        set_egl_error("eglInitialize failed (EGL error 0x%04x)", current_egl_error());
        destroy_egl();
        unload_egl_library();
        return -1;
    }
    gInitialized = 1;

    if (!pfn_eglBindAPI(EGL_OPENGL_API)) {
        set_egl_error("eglBindAPI(EGL_OPENGL_API) failed (EGL error 0x%04x)", current_egl_error());
        destroy_egl();
        unload_egl_library();
        return -1;
    }

    if (choose_egl_config(request_msaa, used_msaa) != 0) {
        destroy_egl();
        unload_egl_library();
        return -1;
    }

    if (width < 1) {
        width = 1;
    }
    if (height < 1) {
        height = 1;
    }

    EGLint pbuffer_attribs[] = {
        EGL_WIDTH, width,
        EGL_HEIGHT, height,
        EGL_NONE,
    };
    gSurface = pfn_eglCreatePbufferSurface(gDisplay, gConfig, pbuffer_attribs);
    if (gSurface == EGL_NO_SURFACE) {
        set_egl_error("eglCreatePbufferSurface(%dx%d) failed (EGL error 0x%04x)", width, height, current_egl_error());
        destroy_egl();
        unload_egl_library();
        return -1;
    }

    EGLint context_attribs[] = {
        EGL_CONTEXT_MAJOR_VERSION_KHR, 3,
        EGL_CONTEXT_MINOR_VERSION_KHR, 3,
        EGL_CONTEXT_OPENGL_PROFILE_MASK_KHR, EGL_CONTEXT_OPENGL_CORE_PROFILE_BIT_KHR,
        EGL_NONE,
    };
    gContext = pfn_eglCreateContext(gDisplay, gConfig, EGL_NO_CONTEXT, context_attribs);
    if (gContext == EGL_NO_CONTEXT) {
        set_egl_error("eglCreateContext(OpenGL 3.3 Core) failed (EGL error 0x%04x)", current_egl_error());
        destroy_egl();
        unload_egl_library();
        return -1;
    }

    if (!pfn_eglMakeCurrent(gDisplay, gSurface, gSurface, gContext)) {
        set_egl_error("eglMakeCurrent failed (EGL error 0x%04x)", current_egl_error());
        destroy_egl();
        unload_egl_library();
        return -1;
    }

    gWidth = width;
    gHeight = height;

    return 0;
}

int darwinEGLResize(int width, int height) {
    if (width < 1) {
        width = 1;
    }
    if (height < 1) {
        height = 1;
    }

    if (!gInitialized || gDisplay == EGL_NO_DISPLAY || gConfig == NULL || gContext == EGL_NO_CONTEXT) {
        set_egl_error("EGL is not initialized");
        return -1;
    }

    if (width == gWidth && height == gHeight && gSurface != EGL_NO_SURFACE) {
        gLastError[0] = '\0';
        return 0;
    }

    EGLint pbuffer_attribs[] = {
        EGL_WIDTH, width,
        EGL_HEIGHT, height,
        EGL_NONE,
    };
    EGLSurface newSurface = pfn_eglCreatePbufferSurface(gDisplay, gConfig, pbuffer_attribs);
    if (newSurface == EGL_NO_SURFACE) {
        set_egl_error("eglCreatePbufferSurface(%dx%d) failed (EGL error 0x%04x)", width, height, current_egl_error());
        return -1;
    }

    if (!pfn_eglMakeCurrent(gDisplay, newSurface, newSurface, gContext)) {
        set_egl_error("eglMakeCurrent after resize to %dx%d failed (EGL error 0x%04x)", width, height, current_egl_error());
        pfn_eglDestroySurface(gDisplay, newSurface);
        return -1;
    }

    if (gSurface != EGL_NO_SURFACE) {
        pfn_eglDestroySurface(gDisplay, gSurface);
    }
    gSurface = newSurface;
    gWidth = width;
    gHeight = height;
    gLastError[0] = '\0';

    return 0;
}

void *darwinEGLGetProcAddress(const char *name) {
    if (pfn_eglGetProcAddress == NULL || name == NULL) {
        return NULL;
    }

    EGLProc proc = pfn_eglGetProcAddress(name);
    return (void *)(uintptr_t)proc;
}
