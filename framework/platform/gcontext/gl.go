package gcontext

import "C"
import (
	"fmt"
	"log"
	"os"
	"runtime"
	"strings"
	"unsafe"

	"github.com/go-gl/gl/v3.3-core/gl"

	"github.com/wieku/danser-go/framework/graphics/hacks"
)

// GLInit initializes OpenGL, checks for needed extensions, eventually sets up GPU debug logs
func GLInit(debugLogs bool, additionalExtensions ...string) error {
	log.Println("Initializing OpenGL...")

	err := gl.Init()
	if err != nil {
		return err
	}

	extensionNames, extensions := queryGLExtensions(
		func(pname uint32, data *int32) {
			gl.GetIntegerv(pname, data)
		},
		func(name uint32, index uint32) string {
			ptr := gl.GetStringi(name, index)
			if ptr == nil {
				return ""
			}
			return C.GoString((*C.char)(unsafe.Pointer(ptr)))
		},
	)

	err = extensionCheck(extensions, additionalExtensions)
	if err != nil {
		return err
	}

	var glMajor, glMinor int32
	gl.GetIntegerv(gl.MAJOR_VERSION, &glMajor)
	gl.GetIntegerv(gl.MINOR_VERSION, &glMinor)
	hasGL44 := glMajor > 4 || (glMajor == 4 && glMinor >= 4)
	hasGL45 := glMajor > 4 || (glMajor == 4 && glMinor >= 5)

	hacks.HasBufferStorage = hasGL44 || hasExtension(extensions, "GL_ARB_buffer_storage")
	hacks.HasClearTexture = hasGL44 || hasExtension(extensions, "GL_ARB_clear_texture")
	hacks.HasGetTextureSubImage = hasGL45 || hasExtension(extensions, "GL_ARB_get_texture_sub_image")

	glVendor := C.GoString((*C.char)(unsafe.Pointer(gl.GetString(gl.VENDOR))))
	glRenderer := C.GoString((*C.char)(unsafe.Pointer(gl.GetString(gl.RENDERER))))
	glVersion := C.GoString((*C.char)(unsafe.Pointer(gl.GetString(gl.VERSION))))
	glslVersion := C.GoString((*C.char)(unsafe.Pointer(gl.GetString(gl.SHADING_LANGUAGE_VERSION))))

	lVendor := strings.ToLower(glVendor)

	// HACK HACK HACK: please see github.com/wieku/danser-go/framework/graphics/hacks.IsIntel for more info
	if strings.Contains(lVendor, "intel") {
		hacks.IsIntel = true
	}

	forceAMDHack := false

	if enF, ok := os.LookupEnv("DANSER_FLAGS"); ok && strings.Contains(enF, "AMDHACK") {
		forceAMDHack = true
	}

	// HACK HACK HACK: please see github.com/wieku/danser-go/framework/graphics/hacks.IsOldAMD for more info
	if forceAMDHack || (strings.Contains(lVendor, "amd") || strings.Contains(lVendor, "ati")) &&
		(strings.Contains(glVersion, "15.201.") || strings.Contains(glVersion, "15.200.")) {
		hacks.IsOldAMD = true
	}

	log.Println("GL Vendor:    ", glVendor)
	log.Println("GL Renderer:  ", glRenderer)
	log.Println("GL Version:   ", glVersion)
	log.Println("GLSL Version: ", glslVersion)
	log.Println("GL Extensions:", strings.Join(extensionNames, " "))
	log.Printf("GL Optional Extensions: GL_ARB_buffer_storage=%t, GL_ARB_clear_texture=%t, GL_ARB_get_texture_sub_image=%t",
		hacks.HasBufferStorage, hacks.HasClearTexture, hacks.HasGetTextureSubImage)
	log.Println("OpenGL initialized!")

	if debugLogs {
		gl.Enable(gl.DEBUG_OUTPUT)
		gl.DebugMessageCallback(func(
			source uint32,
			glType uint32,
			id uint32,
			severity uint32,
			length int32,
			message string,
			userParam unsafe.Pointer) {
			log.Println("GL:", message)
		}, gl.Ptr(nil))

		gl.DebugMessageControl(gl.DONT_CARE, gl.DONT_CARE, gl.DONT_CARE, 0, nil, true)
	}

	return nil
}

// queryGLExtensions reads the extension list of the current OpenGL context.
// It avoids SDL_GL_ExtensionSupported so extension checks do not depend on an
// SDL-managed OpenGL context.
func queryGLExtensions(
	getIntegerv func(pname uint32, data *int32),
	getStringi func(name uint32, index uint32) string,
) ([]string, map[string]struct{}) {
	var numExtensions int32
	getIntegerv(gl.NUM_EXTENSIONS, &numExtensions)

	if numExtensions <= 0 {
		return nil, map[string]struct{}{}
	}

	names := make([]string, 0, numExtensions)
	set := make(map[string]struct{}, numExtensions)
	for i := int32(0); i < numExtensions; i++ {
		name := getStringi(gl.EXTENSIONS, uint32(i))
		if name == "" {
			continue
		}
		names = append(names, name)
		set[name] = struct{}{}
	}

	return names, set
}

func hasExtension(extensions map[string]struct{}, name string) bool {
	_, ok := extensions[name]
	return ok
}

func extensionCheck(extensionSet map[string]struct{}, additionalExtensions []string) (ret error) {
	extensions := []string{
		"GL_ARB_direct_state_access",
		"GL_ARB_texture_storage",
		"GL_ARB_vertex_attrib_binding",
	}

	if additionalExtensions != nil {
		extensions = append(extensions, additionalExtensions...)
	}

	var notSupported []string

	for _, ext := range extensions {
		if !hasExtension(extensionSet, ext) {
			notSupported = append(notSupported, ext)
		}
	}

	if len(notSupported) > 0 {
		return extensionCheckError(runtime.GOOS, notSupported)
	}

	return nil
}

func extensionCheckError(goos string, notSupported []string) error {
	switch goos {
	case "linux":
		return fmt.Errorf("your GPU does not support one or more required OpenGL extensions: %s. Please update your graphics drivers/Mesa or upgrade your GPU (you can also try running with MESA_LOADER_DRIVER_OVERRIDE=zink)", notSupported)
	case "darwin":
		return fmt.Errorf("your GPU does not support one or more required OpenGL extensions: %s. Please check that the Zink/KosmicKrisp libraries are present and that VK_DRIVER_FILES, EGL_PLATFORM=surfaceless, MESA_LOADER_DRIVER_OVERRIDE=zink, GALLIUM_DRIVER=zink, MESA_GL_VERSION_OVERRIDE=3.3 and MESA_GLSL_VERSION_OVERRIDE=330 are set correctly (and LIBGL_ALWAYS_SOFTWARE is not set to 1)", notSupported)
	default:
		return fmt.Errorf("your GPU does not support one or more required OpenGL extensions: %s. Please update your graphics drivers or upgrade your GPU", notSupported)
	}
}
