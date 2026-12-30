// Metal presentation bridge for macOS.
//
// Mesa's surfaceless EGL platform renders into an OpenGL Pbuffer (the default
// framebuffer, FBO 0). This file reads the Pbuffer with glReadPixels into a
// double-buffered IOSurface-backed MTLTexture and presents it on SDL3's
// CAMetalLayer with a fullscreen triangle.
//
// Manual reference counting (MRC) is used on purpose: Go compiles both the C
// EGL source and the Objective-C source with the package CFLAGS, so adding
// -fobjc-arc would also be passed to the plain C file.

#import <Foundation/Foundation.h>
#import <Metal/Metal.h>
#import <QuartzCore/QuartzCore.h>
#import <IOSurface/IOSurface.h>
#import <CoreGraphics/CoreGraphics.h>
#import <dispatch/dispatch.h>
#import <dlfcn.h>
#import <errno.h>
#import <math.h>
#import <stdarg.h>
#import <stdint.h>
#import <stdio.h>
#import <string.h>
#import <time.h>

#include "metal_present_darwin.h"

#define IO_SLOTS 2

// OpenGL constants used by the readback path.
enum {
    kGL_NO_ERROR = 0x0000,
    kGL_READ_FRAMEBUFFER = 0x8CA8,
    kGL_READ_FRAMEBUFFER_BINDING = 0x8CAA,
    kGL_PIXEL_PACK_BUFFER = 0x88EB,
    kGL_PIXEL_PACK_BUFFER_BINDING = 0x88ED,
    kGL_PACK_ALIGNMENT = 0x0D05,
    kGL_PACK_ROW_LENGTH = 0x0D02,
    kGL_PACK_SWAP_BYTES = 0x0D00,
    kGL_PACK_SKIP_ROWS = 0x0D03,
    kGL_PACK_SKIP_PIXELS = 0x0D04,
    kGL_BGRA = 0x80E1,
    kGL_UNSIGNED_INT_8_8_8_8_REV = 0x8367,
};

typedef uint32_t (*PFNGLGETERRORPROC)(void);
typedef void (*PFNGLREADPIXELSPROC)(int32_t x, int32_t y, int32_t width, int32_t height, uint32_t format, uint32_t type, void *pixels);
typedef void (*PFNGLGETINTEGERVPROC)(uint32_t pname, int32_t *data);
typedef void (*PFNGLBINDFRAMEBUFFERPROC)(uint32_t target, uint32_t framebuffer);
typedef void (*PFNGLBINDBUFFERPROC)(uint32_t target, uint32_t buffer);
typedef void (*PFNGLPIXELSTOREIPROC)(uint32_t pname, int32_t param);

// The vertex shader starts from top-down screen UVs (v = 0 at the top of the
// window) and flips V before sampling. glReadPixels stores OpenGL's bottom-up
// rows starting at memory row 0, and a Metal texture samples memory row 0 at
// v = 0, so the flip maps the window top to the GL top row and keeps the image
// upright. The fragment shader forces alpha to 1.0 so the macOS window never
// becomes translucent or gray.
static const char *kMetalShaderSource =
    "#include <metal_stdlib>\n"
    "using namespace metal;\n"
    "\n"
    "struct VertexOut {\n"
    "    float4 position [[position]];\n"
    "    float2 uv;\n"
    "};\n"
    "\n"
    "vertex VertexOut fullscreen_vertex(uint vertexID [[vertex_id]]) {\n"
    "    float2 positions[3] = { float2(-1.0, -1.0), float2(3.0, -1.0), float2(-1.0, 3.0) };\n"
    "    float2 pos = positions[vertexID];\n"
    "    VertexOut out;\n"
    "    out.position = float4(pos, 0.0, 1.0);\n"
    "    float2 uv = float2(pos.x * 0.5 + 0.5, 0.5 - pos.y * 0.5);\n"
    "    out.uv = float2(uv.x, 1.0 - uv.y);\n"
    "    return out;\n"
    "}\n"
    "\n"
    "fragment float4 fullscreen_fragment(VertexOut in [[stage_in]], texture2d<float> tex [[texture(0)]]) {\n"
    "    constexpr sampler texSampler(address::clamp_to_edge, filter::linear);\n"
    "    float4 color = tex.sample(texSampler, in.uv);\n"
    "    return float4(color.rgb, 1.0);\n"
    "}\n";

static void *gMetalView = NULL;
static CAMetalLayer *gLayer = nil;
static id<MTLDevice> gDevice = nil;
static id<MTLCommandQueue> gCommandQueue = nil;
static id<MTLRenderPipelineState> gPipelineState = nil;
static IOSurfaceRef gSurfaces[IO_SLOTS] = { NULL, NULL };
static id<MTLTexture> gTextures[IO_SLOTS] = { nil, nil };
static dispatch_semaphore_t gSlotSemaphores[IO_SLOTS] = { nil, nil };
static int gSlotIndex = 0;
static int gPresentWidth = 0;
static int gPresentHeight = 0;
static int gSwapInterval = 1;
static double gFrameInterval = 0.0;
static double gLastPresentTime = 0.0;
static double gRefreshRate = 60.0;
static char gLastError[1024] = "";

static void *gSDLFallbackHandle = NULL;
static void *(*pfn_SDL_Metal_CreateView)(void *window) = NULL;
static void *(*pfn_SDL_Metal_GetLayer)(void *view) = NULL;
static void (*pfn_SDL_Metal_DestroyView)(void *view) = NULL;

static PFNGLGETERRORPROC pfn_glGetError = NULL;
static PFNGLREADPIXELSPROC pfn_glReadPixels = NULL;
static PFNGLGETINTEGERVPROC pfn_glGetIntegerv = NULL;
static PFNGLBINDFRAMEBUFFERPROC pfn_glBindFramebuffer = NULL;
static PFNGLBINDBUFFERPROC pfn_glBindBuffer = NULL;
static PFNGLPIXELSTOREIPROC pfn_glPixelStorei = NULL;

static void setPresentError(const char *fmt, ...) {
    va_list ap;
    va_start(ap, fmt);
    vsnprintf(gLastError, sizeof(gLastError), fmt, ap);
    va_end(ap);
}

static void setPresentNSError(const char *what, NSError *error) {
    if (error != nil) {
        const char *desc = [[error localizedDescription] UTF8String];
        setPresentError("%s: %s", what, desc != NULL ? desc : "unknown error");
    } else {
        setPresentError("%s", what);
    }
}

const char *darwinMetalPresentLastError(void) {
    return gLastError;
}

static double monotonicSeconds(void) {
    struct timespec ts;
    if (clock_gettime(CLOCK_MONOTONIC, &ts) != 0) {
        return 0.0;
    }
    return (double)ts.tv_sec + (double)ts.tv_nsec / 1000000000.0;
}

// sleepSeconds sleeps for at least the requested duration, retrying when a
// signal interrupts nanosleep. Negative or NaN input is treated as zero.
static void sleepSeconds(double seconds) {
    if (!isfinite(seconds) || !(seconds > 0.0)) {
        return;
    }
    if (seconds > 3600.0) {
        seconds = 3600.0;
    }
    struct timespec ts;
    ts.tv_sec = (time_t)seconds;
    ts.tv_nsec = (long)((seconds - (double)ts.tv_sec) * 1000000000.0);
    if (ts.tv_nsec < 0) {
        ts.tv_nsec = 0;
    } else if (ts.tv_nsec >= 1000000000L) {
        ts.tv_sec += (time_t)(ts.tv_nsec / 1000000000L);
        ts.tv_nsec %= 1000000000L;
    }
    struct timespec rem;
    while (nanosleep(&ts, &rem) == -1 && errno == EINTR) {
        ts = rem;
    }
}

static void destroySurfaces(void) {
    for (int i = 0; i < IO_SLOTS; i++) {
        if (gTextures[i] != nil) {
            [gTextures[i] release];
            gTextures[i] = nil;
        }
        if (gSurfaces[i] != NULL) {
            CFRelease(gSurfaces[i]);
            gSurfaces[i] = NULL;
        }
    }
    // With no surfaces alive, the cached size must no longer claim that
    // textures are ready. Otherwise a failed resize could leave a stale size
    // that short-circuits future resize calls.
    gPresentWidth = 0;
    gPresentHeight = 0;
}

// releaseSDLFallback clears the SDL Metal function pointers before closing the
// fallback library handle they may point into, so the next init resolves them
// again.
static void releaseSDLFallback(void) {
    pfn_SDL_Metal_CreateView = NULL;
    pfn_SDL_Metal_GetLayer = NULL;
    pfn_SDL_Metal_DestroyView = NULL;
    if (gSDLFallbackHandle != NULL) {
        dlclose(gSDLFallbackHandle);
        gSDLFallbackHandle = NULL;
    }
}

// destroyMetalPresent releases the presentation bridge resources. Callers must
// pass release_semaphores == 0 when a slot semaphore may still be owned by an
// in-flight command buffer (for example after darwinMetalPresentWaitIdle()
// timed out): libdispatch aborts in _dispatch_semaphore_dispose when releasing
// a semaphore whose value is below its original value, and a late completion
// handler calling dispatch_semaphore_signal() on a released semaphore would
// access freed memory. In that case the (at most two, tiny) semaphores are
// abandoned deliberately instead of released.
static void destroyMetalPresent(int release_semaphores) {
    destroySurfaces();

    for (int i = 0; i < IO_SLOTS; i++) {
        if (gSlotSemaphores[i] != nil) {
            if (release_semaphores) {
#if !OS_OBJECT_USE_OBJC_RETAIN_RELEASE
                dispatch_release(gSlotSemaphores[i]);
#endif
            }
            gSlotSemaphores[i] = nil;
        }
    }

    if (gPipelineState != nil) {
        [gPipelineState release];
        gPipelineState = nil;
    }
    if (gCommandQueue != nil) {
        [gCommandQueue release];
        gCommandQueue = nil;
    }
    if (gMetalView != NULL) {
        if (pfn_SDL_Metal_DestroyView != NULL) {
            pfn_SDL_Metal_DestroyView(gMetalView);
        }
        gMetalView = NULL;
    }
    gLayer = nil;
    if (gDevice != nil) {
        [gDevice release];
        gDevice = nil;
    }
    gSlotIndex = 0;
    gSwapInterval = 1;
    gFrameInterval = 0.0;
    gLastPresentTime = 0.0;
    gRefreshRate = 60.0;
}

// resolveSDL resolves SDL_Metal_CreateView/SDL_Metal_GetLayer/SDL_Metal_DestroyView.
// go-sdl3 v0.1.1's Window.Metal_CreateView wrapper panics with "not implemented"
// and it does not export Go wrappers for Metal_GetLayer/Metal_DestroyView, so
// resolve the SDL3 C symbols directly. go-sdl3 loads libSDL3 with RTLD_GLOBAL,
// so RTLD_DEFAULT works; the explicit library path is a fallback.
static int resolveSDL(const char *sdl_library_path) {
    if (pfn_SDL_Metal_CreateView == NULL) {
        pfn_SDL_Metal_CreateView = (void *(*)(void *))dlsym(RTLD_DEFAULT, "SDL_Metal_CreateView");
    }
    if (pfn_SDL_Metal_GetLayer == NULL) {
        pfn_SDL_Metal_GetLayer = (void *(*)(void *))dlsym(RTLD_DEFAULT, "SDL_Metal_GetLayer");
    }
    if (pfn_SDL_Metal_DestroyView == NULL) {
        pfn_SDL_Metal_DestroyView = (void (*)(void *))dlsym(RTLD_DEFAULT, "SDL_Metal_DestroyView");
    }

    if (pfn_SDL_Metal_CreateView == NULL || pfn_SDL_Metal_GetLayer == NULL || pfn_SDL_Metal_DestroyView == NULL) {
        const char *path = (sdl_library_path != NULL && sdl_library_path[0] != '\0') ? sdl_library_path : "libSDL3.dylib";
        void *handle = gSDLFallbackHandle;
        if (handle == NULL) {
            handle = dlopen(path, RTLD_NOW | RTLD_LOCAL);
        }
        if (handle == NULL) {
            const char *err = dlerror();
            pfn_SDL_Metal_CreateView = NULL;
            pfn_SDL_Metal_GetLayer = NULL;
            pfn_SDL_Metal_DestroyView = NULL;
            setPresentError("failed to resolve SDL_Metal_* entry points and failed to load %s: %s", path, (err != NULL ? err : "unknown error"));
            return -1;
        }
        gSDLFallbackHandle = handle;

        // Resolve all three symbols together from the fallback library so
        // CreateView/GetLayer/DestroyView never mix handles across loads.
        pfn_SDL_Metal_CreateView = (void *(*)(void *))dlsym(handle, "SDL_Metal_CreateView");
        pfn_SDL_Metal_GetLayer = (void *(*)(void *))dlsym(handle, "SDL_Metal_GetLayer");
        pfn_SDL_Metal_DestroyView = (void (*)(void *))dlsym(handle, "SDL_Metal_DestroyView");
    }

    if (pfn_SDL_Metal_CreateView == NULL || pfn_SDL_Metal_GetLayer == NULL || pfn_SDL_Metal_DestroyView == NULL) {
        // Never keep function pointers or an open handle when any required
        // entry point is missing.
        releaseSDLFallback();
        setPresentError("libSDL3 does not export SDL_Metal_CreateView/SDL_Metal_GetLayer/SDL_Metal_DestroyView");
        return -1;
    }

    return 0;
}

static int resolveGLFunctions(void) {
    pfn_glGetError = (PFNGLGETERRORPROC)darwinEGLGetProcAddress("glGetError");
    pfn_glReadPixels = (PFNGLREADPIXELSPROC)darwinEGLGetProcAddress("glReadPixels");
    pfn_glGetIntegerv = (PFNGLGETINTEGERVPROC)darwinEGLGetProcAddress("glGetIntegerv");
    pfn_glBindFramebuffer = (PFNGLBINDFRAMEBUFFERPROC)darwinEGLGetProcAddress("glBindFramebuffer");
    pfn_glBindBuffer = (PFNGLBINDBUFFERPROC)darwinEGLGetProcAddress("glBindBuffer");
    pfn_glPixelStorei = (PFNGLPIXELSTOREIPROC)darwinEGLGetProcAddress("glPixelStorei");

    if (pfn_glGetError == NULL ||
        pfn_glReadPixels == NULL ||
        pfn_glGetIntegerv == NULL ||
        pfn_glBindFramebuffer == NULL ||
        pfn_glBindBuffer == NULL ||
        pfn_glPixelStorei == NULL) {
        setPresentError("failed to resolve OpenGL readback functions through eglGetProcAddress");
        return -1;
    }

    return 0;
}

// clearGLFunctions drops all GL entry points so stale function pointers into an
// unloaded EGL library cannot be called later.
static void clearGLFunctions(void) {
    pfn_glGetError = NULL;
    pfn_glReadPixels = NULL;
    pfn_glGetIntegerv = NULL;
    pfn_glBindFramebuffer = NULL;
    pfn_glBindBuffer = NULL;
    pfn_glPixelStorei = NULL;
}

static int createPipeline(void) {
    @autoreleasepool {
        NSError *error = nil;
        NSString *source = [NSString stringWithUTF8String:kMetalShaderSource];
        id<MTLLibrary> library = [gDevice newLibraryWithSource:source options:nil error:&error];
        if (library == nil) {
            setPresentNSError("failed to compile embedded Metal shader", error);
            return -1;
        }

        id<MTLFunction> vertexFunction = [library newFunctionWithName:@"fullscreen_vertex"];
        id<MTLFunction> fragmentFunction = [library newFunctionWithName:@"fullscreen_fragment"];
        if (vertexFunction == nil || fragmentFunction == nil) {
            setPresentError("embedded Metal shader is missing fullscreen_vertex/fullscreen_fragment");
            if (vertexFunction != nil) {
                [vertexFunction release];
            }
            if (fragmentFunction != nil) {
                [fragmentFunction release];
            }
            [library release];
            return -1;
        }

        MTLRenderPipelineDescriptor *descriptor = [[MTLRenderPipelineDescriptor alloc] init];
        descriptor.vertexFunction = vertexFunction;
        descriptor.fragmentFunction = fragmentFunction;
        descriptor.colorAttachments[0].pixelFormat = MTLPixelFormatBGRA8Unorm;

        id<MTLRenderPipelineState> pipeline = [gDevice newRenderPipelineStateWithDescriptor:descriptor error:&error];
        [descriptor release];
        [vertexFunction release];
        [fragmentFunction release];
        [library release];

        if (pipeline == nil) {
            setPresentNSError("failed to create Metal render pipeline state", error);
            return -1;
        }

        gPipelineState = pipeline;
    }

    return 0;
}

static int configureLayer(CAMetalLayer *layer, int width, int height) {
    if (layer == nil) {
        setPresentError("CAMetalLayer is nil");
        return -1;
    }

    layer.device = gDevice;
    layer.pixelFormat = MTLPixelFormatBGRA8Unorm;
    layer.framebufferOnly = YES;
    layer.opaque = YES;
    layer.drawableSize = CGSizeMake((CGFloat)width, (CGFloat)height);
    layer.contentsScale = 1.0;
    layer.displaySyncEnabled = (gSwapInterval != 0) ? YES : NO;

    return 0;
}

static int recreateSurfaces(int width, int height) {
    // destroySurfaces invalidates gPresentWidth/gPresentHeight, so every
    // failure path below leaves the size cache marked as not ready.
    destroySurfaces();

    if (gDevice == nil) {
        setPresentError("Metal device is not initialized");
        return -1;
    }

    for (int i = 0; i < IO_SLOTS; i++) {
        @autoreleasepool {
            NSDictionary *properties = @{
                (id)kIOSurfaceWidth: @(width),
                (id)kIOSurfaceHeight: @(height),
                (id)kIOSurfaceBytesPerElement: @(4),
                (id)kIOSurfacePixelFormat: @(0x42475241), // 'BGRA'
            };

            IOSurfaceRef surface = IOSurfaceCreate((CFDictionaryRef)properties);
            if (surface == NULL) {
                setPresentError("IOSurfaceCreate(%dx%d) failed", width, height);
                destroySurfaces();
                return -1;
            }
            gSurfaces[i] = surface;

            MTLTextureDescriptor *descriptor = [[MTLTextureDescriptor alloc] init];
            descriptor.textureType = MTLTextureType2D;
            descriptor.pixelFormat = MTLPixelFormatBGRA8Unorm;
            descriptor.width = (NSUInteger)width;
            descriptor.height = (NSUInteger)height;
            // macOS defaults to MTLStorageModeManaged, which keeps a
            // device-private copy that must be reconciled explicitly. Shared
            // storage makes the CPU glReadPixels writes visible to the GPU.
            descriptor.storageMode = MTLStorageModeShared;
            descriptor.usage = MTLTextureUsageShaderRead;

            id<MTLTexture> texture = [gDevice newTextureWithDescriptor:descriptor iosurface:surface plane:0];
            [descriptor release];
            if (texture == nil) {
                setPresentError("failed to create IOSurface-backed Metal texture for %dx%d slot %d", width, height, i);
                destroySurfaces();
                return -1;
            }
            gTextures[i] = texture;
        }
    }

    gPresentWidth = width;
    gPresentHeight = height;

    return 0;
}

int darwinMetalPresentInit(const char *sdl_library_path, void *sdl_window, int width, int height) {
    @autoreleasepool {
        gLastError[0] = '\0';

        if (width < 1) {
            width = 1;
        }
        if (height < 1) {
            height = 1;
        }

        // Rebuild cleanly when initialized more than once (for example after a
        // window is recreated). Wait for in-flight presents before releasing the
        // old textures and device. Only release the old slot semaphores when
        // every slot became idle; otherwise abandon them so a late completion
        // handler cannot signal a freed semaphore.
        int waitOK = darwinMetalPresentWaitIdle() == 0;
        destroyMetalPresent(waitOK ? 1 : 0);

        if (sdl_window == NULL) {
            setPresentError("SDL window is NULL");
            clearGLFunctions();
            releaseSDLFallback();
            return -1;
        }

        if (resolveSDL(sdl_library_path) != 0) {
            destroyMetalPresent(1);
            clearGLFunctions();
            releaseSDLFallback();
            return -1;
        }

        gMetalView = pfn_SDL_Metal_CreateView(sdl_window);
        if (gMetalView == NULL) {
            setPresentError("SDL_Metal_CreateView returned NULL");
            destroyMetalPresent(1);
            clearGLFunctions();
            releaseSDLFallback();
            return -1;
        }

        gLayer = (CAMetalLayer *)pfn_SDL_Metal_GetLayer(gMetalView);
        if (gLayer == nil) {
            setPresentError("SDL_Metal_GetLayer returned NULL");
            destroyMetalPresent(1);
            clearGLFunctions();
            releaseSDLFallback();
            return -1;
        }

        gDevice = MTLCreateSystemDefaultDevice();
        if (gDevice == nil) {
            setPresentError("MTLCreateSystemDefaultDevice returned nil");
            destroyMetalPresent(1);
            clearGLFunctions();
            releaseSDLFallback();
            return -1;
        }

        gCommandQueue = [gDevice newCommandQueue];
        if (gCommandQueue == nil) {
            setPresentError("failed to create Metal command queue");
            destroyMetalPresent(1);
            clearGLFunctions();
            releaseSDLFallback();
            return -1;
        }

        if (createPipeline() != 0) {
            destroyMetalPresent(1);
            clearGLFunctions();
            releaseSDLFallback();
            return -1;
        }

        if (resolveGLFunctions() != 0) {
            destroyMetalPresent(1);
            clearGLFunctions();
            releaseSDLFallback();
            return -1;
        }

        // No frame has been submitted yet, so every semaphore created here is
        // idle (value == original value) and safe to release on failure.
        for (int i = 0; i < IO_SLOTS; i++) {
            gSlotSemaphores[i] = dispatch_semaphore_create(1);
            if (gSlotSemaphores[i] == nil) {
                setPresentError("failed to create Metal presentation semaphore");
                destroyMetalPresent(1);
                clearGLFunctions();
                releaseSDLFallback();
                return -1;
            }
        }

        if (configureLayer(gLayer, width, height) != 0) {
            destroyMetalPresent(1);
            clearGLFunctions();
            releaseSDLFallback();
            return -1;
        }

        if (recreateSurfaces(width, height) != 0) {
            destroyMetalPresent(1);
            clearGLFunctions();
            releaseSDLFallback();
            return -1;
        }

        gSlotIndex = 0;
        gFrameInterval = 0.0;
        gLastPresentTime = 0.0;

        return 0;
    }
}

static int surfacesReady(int width, int height) {
    if (gPresentWidth != width || gPresentHeight != height) {
        return 0;
    }
    for (int i = 0; i < IO_SLOTS; i++) {
        if (gSurfaces[i] == NULL || gTextures[i] == nil) {
            return 0;
        }
    }
    return 1;
}

int darwinMetalPresentResize(int width, int height) {
    if (width < 1) {
        width = 1;
    }
    if (height < 1) {
        height = 1;
    }

    if (gLayer == nil) {
        setPresentError("Metal layer is not initialized");
        return -1;
    }

    if (surfacesReady(width, height)) {
        return 0;
    }

    @autoreleasepool {
        if (recreateSurfaces(width, height) != 0) {
            return -1;
        }

        gLayer.drawableSize = CGSizeMake((CGFloat)width, (CGFloat)height);
    }

    return 0;
}

// kSemaphoreWaitTimeout bounds main-thread waits for a Metal completion handler.
// A healthy GPU completes a presentation in milliseconds; if the device is lost
// or a completion handler never fires, blocking forever would freeze the AppKit
// main loop. On timeout the wait did not consume the semaphore count, so callers
// must not signal it (that would inflate the count); swap reports an error and
// retries on a later frame.
static const int64_t kSemaphoreWaitTimeoutNanoseconds = 2LL * 1000 * 1000 * 1000;

// Semaphore timeout logs are throttled: Swap() waits on a slot every frame and
// darwinMetalPresentWaitIdle() checks every slot, so a hung GPU would otherwise
// print a line per frame. The first timeout is reported immediately; repeated
// timeouts only log again after the interval. Main-thread only, like all other
// bridge state.
static const double kSemaphoreTimeoutLogIntervalSeconds = 30.0;
static double gLastSemaphoreTimeoutLog = 0.0;

static int waitSlotSemaphore(dispatch_semaphore_t sem, const char *context) {
    if (sem == nil) {
        return 0;
    }
    dispatch_time_t deadline = dispatch_time(DISPATCH_TIME_NOW, kSemaphoreWaitTimeoutNanoseconds);
    if (dispatch_semaphore_wait(sem, deadline) == 0) {
        return 0;
    }
    double now = monotonicSeconds();
    if (gLastSemaphoreTimeoutLog == 0.0 || now - gLastSemaphoreTimeoutLog >= kSemaphoreTimeoutLogIntervalSeconds) {
        gLastSemaphoreTimeoutLog = now;
        fprintf(stderr, "danser-go: Metal presentation semaphore timed out (%s); continuing after %.0fs\n",
                context, (double)kSemaphoreWaitTimeoutNanoseconds / 1e9);
    }
    return -1;
}

int darwinMetalPresentWaitIdle(void) {
    int waited[IO_SLOTS] = {0, 0};
    int timedOut = 0;
    for (int i = 0; i < IO_SLOTS; i++) {
        if (gSlotSemaphores[i] != nil) {
            if (waitSlotSemaphore(gSlotSemaphores[i], "wait idle") == 0) {
                waited[i] = 1;
            } else {
                timedOut = 1;
            }
        }
    }
    // Only restore the count for semaphores that were actually acquired; a
    // timed-out wait did not consume the count and must not inflate it.
    for (int i = 0; i < IO_SLOTS; i++) {
        if (waited[i] && gSlotSemaphores[i] != nil) {
            dispatch_semaphore_signal(gSlotSemaphores[i]);
        }
    }
    return timedOut ? -1 : 0;
}

// darwinMetalPresentThrottle sleeps one presentation period on the calling
// thread when presentation is enabled. swap_darwin.go calls it when a frame is
// skipped (minimized/hidden window), so the main loop cannot spin at full speed
// and interval >= 2 throttling from the launcher is preserved.
void darwinMetalPresentThrottle(void) {
    if (gSwapInterval == 0) {
        sleepSeconds(0.001);
        return;
    }
    double interval = (gSwapInterval > 1) ? (double)gSwapInterval : 1.0;
    double rate = (gRefreshRate > 0.0) ? gRefreshRate : 60.0;
    sleepSeconds(interval / rate);
}

// darwinMetalPresentShutdown releases every Metal resource owned by the
// presentation bridge.
void darwinMetalPresentShutdown(void) {
    @autoreleasepool {
        int waitOK = darwinMetalPresentWaitIdle() == 0;
        if (!waitOK) {
            fprintf(stderr, "danser-go: Metal present wait timed out during shutdown; releasing bridge resources without releasing the slot semaphores\n");
        }
        // Release the slot semaphores only when every slot became idle. A slot
        // that timed out may still have an in-flight command buffer whose
        // completion handler will signal the semaphore, so releasing it here
        // could crash libdispatch or signal a freed object.
        destroyMetalPresent(waitOK ? 1 : 0);
        // Drop GL entry points before EGL is shut down so stale function pointers
        // into an unloaded libEGL cannot be called on a later window recreation.
        clearGLFunctions();
        // The function pointers may point into the fallback library, so drop
        // them before closing the handle. The next init resolves them again.
        releaseSDLFallback();
        gLastError[0] = '\0';
    }
}

void darwinMetalPresentSetSwapInterval(int interval, double refresh_rate) {
    // Always remember a valid refresh rate so skipped presentations can sleep
    // one display period even when the interval itself did not change.
    if (isfinite(refresh_rate) && refresh_rate > 0.0) {
        gRefreshRate = refresh_rate;
    }

    // The launcher calls this every frame. Keep gLastPresentTime intact unless
    // the interval actually changes, otherwise interval >= 2 throttling would
    // never engage.
    if (interval == gSwapInterval) {
        if (gSwapInterval >= 2) {
            double rate = (gRefreshRate > 0.0) ? gRefreshRate : 60.0;
            gFrameInterval = (double)gSwapInterval / rate;
        }
        return;
    }

    gSwapInterval = interval;

    @autoreleasepool {
        if (gLayer != nil) {
            gLayer.displaySyncEnabled = (gSwapInterval != 0) ? YES : NO;
        }
    }

    if (gSwapInterval >= 2) {
        double rate = (gRefreshRate > 0.0) ? gRefreshRate : 60.0;
        gFrameInterval = (double)gSwapInterval / rate;
    } else {
        gFrameInterval = 0.0;
    }

    gLastPresentTime = 0.0;
}

static int readPixelsToIOSurface(IOSurfaceRef surface, int width, int height) {
    if (pfn_glGetError == NULL ||
        pfn_glReadPixels == NULL ||
        pfn_glGetIntegerv == NULL ||
        pfn_glBindFramebuffer == NULL ||
        pfn_glBindBuffer == NULL ||
        pfn_glPixelStorei == NULL) {
        setPresentError("OpenGL readback functions are not initialized");
        return -1;
    }

    size_t rowBytes = IOSurfaceGetBytesPerRow(surface);
    if (width <= 0 || height <= 0 || rowBytes < (size_t)width * 4 || (rowBytes % 4) != 0) {
        setPresentError("Invalid IOSurface dimensions %dx%d or rowBytes %zu", width, height, rowBytes);
        return -1;
    }

    int32_t prevReadFramebuffer = 0;
    int32_t prevPackBuffer = 0;
    int32_t prevPackAlignment = 4;
    int32_t prevPackRowLength = 0;
    int32_t prevPackSkipRows = 0;
    int32_t prevPackSkipPixels = 0;
    int32_t prevPackSwapBytes = 0;

    pfn_glGetIntegerv(kGL_READ_FRAMEBUFFER_BINDING, &prevReadFramebuffer);
    pfn_glGetIntegerv(kGL_PIXEL_PACK_BUFFER_BINDING, &prevPackBuffer);
    pfn_glGetIntegerv(kGL_PACK_ALIGNMENT, &prevPackAlignment);
    pfn_glGetIntegerv(kGL_PACK_ROW_LENGTH, &prevPackRowLength);
    pfn_glGetIntegerv(kGL_PACK_SKIP_ROWS, &prevPackSkipRows);
    pfn_glGetIntegerv(kGL_PACK_SKIP_PIXELS, &prevPackSkipPixels);
    pfn_glGetIntegerv(kGL_PACK_SWAP_BYTES, &prevPackSwapBytes);

    // Drain any pre-existing GL errors before touching GL state so errors
    // raised by the state changes below are reported instead of swallowed.
    // Log each drained error so rendering errors are not silently lost.
    for (int i = 0; i < 64; i++) {
        uint32_t drainedErr = pfn_glGetError();
        if (drainedErr == kGL_NO_ERROR) {
            break;
        }
        fprintf(stderr, "danser-go: Metal present draining pre-existing GL error 0x%04x\n", drainedErr);
    }

    if (rowBytes / 4 > (size_t)INT32_MAX) {
        setPresentError("IOSurface rowBytes exceeds GL_PACK_ROW_LENGTH limit");
        return -1;
    }

    // Read from the default framebuffer (the EGL Pbuffer) into the IOSurface.
    // Callers must leave FBO 0's default GL_READ_BUFFER valid (not GL_NONE).
    pfn_glBindFramebuffer(kGL_READ_FRAMEBUFFER, 0);
    pfn_glBindBuffer(kGL_PIXEL_PACK_BUFFER, 0);
    pfn_glPixelStorei(kGL_PACK_ALIGNMENT, 4);
    pfn_glPixelStorei(kGL_PACK_ROW_LENGTH, (int32_t)(rowBytes / 4));
    pfn_glPixelStorei(kGL_PACK_SKIP_ROWS, 0);
    pfn_glPixelStorei(kGL_PACK_SKIP_PIXELS, 0);
    pfn_glPixelStorei(kGL_PACK_SWAP_BYTES, 0);

    int result = 0;
    if (IOSurfaceLock(surface, 0, NULL) != 0) {
        setPresentError("IOSurfaceLock failed");
        result = -1;
    } else {
        void *baseAddress = IOSurfaceGetBaseAddress(surface);
        if (baseAddress == NULL) {
            IOSurfaceUnlock(surface, 0, NULL);
            setPresentError("IOSurfaceGetBaseAddress returned NULL");
            result = -1;
        } else {
            pfn_glReadPixels(0, 0, width, height, kGL_BGRA, kGL_UNSIGNED_INT_8_8_8_8_REV, baseAddress);
            uint32_t glErr = pfn_glGetError();
            IOSurfaceUnlock(surface, 0, NULL);
            if (glErr != kGL_NO_ERROR) {
                setPresentError("glReadPixels failed with GL error 0x%04x", glErr);
                result = -1;
            }
        }
    }

    // Restore every GL state touched above so danser-go's GL state caches stay
    // valid.
    pfn_glBindFramebuffer(kGL_READ_FRAMEBUFFER, (uint32_t)prevReadFramebuffer);
    pfn_glBindBuffer(kGL_PIXEL_PACK_BUFFER, (uint32_t)prevPackBuffer);
    pfn_glPixelStorei(kGL_PACK_ALIGNMENT, prevPackAlignment);
    pfn_glPixelStorei(kGL_PACK_ROW_LENGTH, prevPackRowLength);
    pfn_glPixelStorei(kGL_PACK_SKIP_ROWS, prevPackSkipRows);
    pfn_glPixelStorei(kGL_PACK_SKIP_PIXELS, prevPackSkipPixels);
    pfn_glPixelStorei(kGL_PACK_SWAP_BYTES, prevPackSwapBytes);

    return result;
}

// darwinMetalPresentSwap returns 0 on a presented frame, 1 when the frame was
// skipped (hidden/occluded window, no drawable), and -1 on failure.
int darwinMetalPresentSwap(void) {
    if (gLayer == nil || gPipelineState == nil || gCommandQueue == nil) {
        setPresentError("Metal presentation bridge is not initialized");
        return -1;
    }

    @autoreleasepool {
        if (gFrameInterval > 0.0) {
            double now = monotonicSeconds();
            if (gLastPresentTime > 0.0) {
                double waitSeconds = gFrameInterval - (now - gLastPresentTime);
                if (waitSeconds > 0.0) {
                    sleepSeconds(waitSeconds);
                }
            }
            gLastPresentTime = monotonicSeconds();
        }

        int slot = gSlotIndex;
        gSlotIndex = (gSlotIndex + 1) % IO_SLOTS;

        // Keep this message independent of the rotating slot index so Go-side
        // identical-message deduplication suppresses repeated failures.
        dispatch_semaphore_t sem = gSlotSemaphores[slot];
        if (sem == nil) {
            setPresentError("Metal presentation surface is not initialized");
            return -1;
        }

        if (waitSlotSemaphore(sem, "acquire slot") != 0) {
            // The wait timed out without consuming the semaphore count, so do not
            // signal it here (that would inflate the count). Report the failure
            // and let the next frame try again.
            setPresentError("Metal presentation timed out waiting for an in-flight frame");
            return -1;
        }

        IOSurfaceRef surface = gSurfaces[slot];
        id<MTLTexture> texture = gTextures[slot];
        if (surface == NULL || texture == nil) {
            dispatch_semaphore_signal(sem);
            setPresentError("Metal presentation surface is not initialized");
            return -1;
        }

        // Acquire the drawable before reading back the framebuffer so hidden or
        // occluded windows skip the full-frame glReadPixels copy.
        id<CAMetalDrawable> drawable = [gLayer nextDrawable];
        if (drawable == nil || drawable.texture == nil) {
            // The window may be hidden, minimized, or occluded; skip this frame.
            // With display-synchronized presentation and no throttled frame
            // interval, sleep one display period so this path cannot spin the
            // CPU/GPU at 100%.
            dispatch_semaphore_signal(sem);
            if (gFrameInterval <= 0.0) {
                if (gSwapInterval != 0) {
                    double rate = (gRefreshRate > 0.0) ? gRefreshRate : 60.0;
                    sleepSeconds(1.0 / rate);
                } else {
                    sleepSeconds(0.001);
                }
            }
            return 1;
        }

        if (readPixelsToIOSurface(surface, gPresentWidth, gPresentHeight) != 0) {
            dispatch_semaphore_signal(sem);
            return -1;
        }

        MTLRenderPassDescriptor *pass = [MTLRenderPassDescriptor renderPassDescriptor];
        pass.colorAttachments[0].texture = drawable.texture;
        pass.colorAttachments[0].loadAction = MTLLoadActionClear;
        pass.colorAttachments[0].storeAction = MTLStoreActionStore;
        pass.colorAttachments[0].clearColor = MTLClearColorMake(0.0, 0.0, 0.0, 1.0);

        id<MTLCommandBuffer> commandBuffer = [gCommandQueue commandBuffer];
        if (commandBuffer == nil) {
            dispatch_semaphore_signal(sem);
            setPresentError("failed to create Metal command buffer");
            return -1;
        }
        id<MTLRenderCommandEncoder> encoder = [commandBuffer renderCommandEncoderWithDescriptor:pass];
        if (encoder == nil) {
            dispatch_semaphore_signal(sem);
            setPresentError("failed to create Metal render command encoder");
            return -1;
        }
        [encoder setRenderPipelineState:gPipelineState];
        [encoder setFragmentTexture:texture atIndex:0];
        [encoder drawPrimitives:MTLPrimitiveTypeTriangle vertexStart:0 vertexCount:3];
        [encoder endEncoding];

        [commandBuffer presentDrawable:drawable];
        [commandBuffer addCompletedHandler:^(id<MTLCommandBuffer> completedBuffer) {
            (void)completedBuffer;
            dispatch_semaphore_signal(sem);
        }];
        [commandBuffer commit];
    }

    return 0;
}
