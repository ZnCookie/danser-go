package gcontext

import (
	"os"
	"path/filepath"
	"strings"
)

const (
	graphicsEnvVulkanDriverFiles       = "VK_DRIVER_FILES"
	graphicsEnvVulkanICDFilenames      = "VK_ICD_FILENAMES"
	graphicsEnvLibGLDriversPath        = "LIBGL_DRIVERS_PATH"
	graphicsEnvMesaLoaderOverride      = "MESA_LOADER_DRIVER_OVERRIDE"
	graphicsEnvGalliumDriver           = "GALLIUM_DRIVER"
	graphicsEnvEGLPlatform             = "EGL_PLATFORM"
	graphicsEnvMesaGLVersionOverride   = "MESA_GL_VERSION_OVERRIDE"
	graphicsEnvMesaGLSLVersionOverride = "MESA_GLSL_VERSION_OVERRIDE"
	graphicsICDJSONName                = "kosmickrisp_mesa_icd.json"
	graphicsDriDirName                 = "dri"
	graphicsZinkDriName                = "zink_dri.so"
	graphicsEGLLibraryName             = "libEGL.dylib"
	graphicsMesaLoaderDriverZink       = "zink"
	graphicsEGLPlatformSurfaceless     = "surfaceless"
	graphicsMesaGLVersion33            = "3.3"
	graphicsMesaGLSLVersion330         = "330"
	graphicsNativeDirName              = "native"
	graphicsNativeDarwinDirName        = "darwin-arm64"
)

type graphicsRuntimeSetting struct {
	name  string
	value string
}

// sdlLibraryName returns the SDL3 shared library file name for goos.
func sdlLibraryName(goos string) string {
	switch goos {
	case "windows":
		return "SDL3.dll"
	case "darwin":
		return "libSDL3.dylib"
	default:
		return "libSDL3.so"
	}
}

func isRegularFile(path string, stat func(string) (os.FileInfo, error)) bool {
	info, err := stat(path)
	return err == nil && info != nil && !info.IsDir()
}

func isDirectory(path string, stat func(string) (os.FileInfo, error)) bool {
	info, err := stat(path)
	return err == nil && info != nil && info.IsDir()
}

// hasDriDriver reports whether dir exists and contains a Mesa Zink driver
// artifact (zink_dri.so or libgallium-*.dylib). It accepts both a Mesa dri/
// directory and a flat bundle root directory. This prevents an empty
// libDir/dri directory from shadowing libDir/native/darwin-arm64.
func hasDriDriver(driDir string, stat func(string) (os.FileInfo, error), readDir func(string) ([]os.DirEntry, error)) bool {
	if !isDirectory(driDir, stat) {
		return false
	}
	if isRegularFile(filepath.Join(driDir, graphicsZinkDriName), stat) {
		return true
	}
	entries, err := readDir(driDir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, "libgallium-") && strings.HasSuffix(name, ".dylib") {
			if isRegularFile(filepath.Join(driDir, name), stat) {
				return true
			}
		}
	}
	return false
}

// graphicsCandidateDirs returns the ordered directories used to locate native
// runtime dependencies. Release bundles keep all libraries next to the
// executable (libDir); macOS Dev builds produced by
// scripts/build-deps-macos-arm64.sh place them in
// libDir/native/darwin-arm64. The fallback is macOS-only and is included only
// when that directory exists.
func graphicsCandidateDirs(libDir, goos string, stat func(string) (os.FileInfo, error)) []string {
	dirs := []string{libDir}
	if goos == "darwin" {
		nativeDir := filepath.Join(libDir, graphicsNativeDirName, graphicsNativeDarwinDirName)
		if isDirectory(nativeDir, stat) {
			dirs = append(dirs, nativeDir)
		}
	}
	return dirs
}

// findGraphicsFile returns the first existing regular file named name in the
// candidate directories, or "" when none exists.
func findGraphicsFile(libDir, goos, name string, stat func(string) (os.FileInfo, error)) string {
	for _, dir := range graphicsCandidateDirs(libDir, goos, stat) {
		path := filepath.Join(dir, name)
		if isRegularFile(path, stat) {
			return path
		}
	}
	return ""
}

// resolveEGLLibraryDir returns the directory containing Mesa's libEGL.dylib
// for darwinEGLInit's dlopen. It prefers libDir (Release layout), falls back
// to libDir/native/darwin-arm64 (macOS Dev layout), and returns libDir when
// neither contains libEGL.dylib so egl_darwin.c can try its @rpath fallbacks.
func resolveEGLLibraryDir(libDir, goos string, stat func(string) (os.FileInfo, error)) string {
	if path := findGraphicsFile(libDir, goos, graphicsEGLLibraryName, stat); path != "" {
		return filepath.Dir(path)
	}
	return libDir
}

// planGraphicsRuntimeEnv computes the Mesa Zink/KosmicKrisp environment
// defaults. macOS has no DRM/KMS nodes, so Mesa's surfaceless EGL platform
// cannot use the DRM device probe; eglInitialize falls back to its non-DRM
// software device path. That path selects the Gallium driver from
// GALLIUM_DRIVER, so GALLIUM_DRIVER=zink routes it to Zink's offscreen
// rendering targets using the KosmicKrisp Vulkan device instead of the
// unbuilt llvmpipe/softpipe drivers. LIBGL_ALWAYS_SOFTWARE must not be set:
// Zink also reads it and would then require a VK_PHYSICAL_DEVICE_TYPE_CPU
// device, rejecting KosmicKrisp (an integrated GPU). EGL_PLATFORM=surfaceless
// is always planned for both windowed and offscreen rendering.
// MESA_GL_VERSION_OVERRIDE=3.3 and MESA_GLSL_VERSION_OVERRIDE=330 are planned
// because KosmicKrisp in Mesa 26.3.3 lacks VK_EXT_transform_feedback and
// geometryShader, capping Mesa/Zink's advertised version at OpenGL 2.1 / GLSL
// 1.20 even though it supports the OpenGL 3.3 Core features and extensions
// used by danser-go. On macOS, missing files/directories in libDir are looked
// up in libDir/native/darwin-arm64 as a Dev-build fallback; other platforms
// keep libDir-only lookup. Explicitly set variables are never included in the
// result, and paths that do not exist are skipped. LIBGL_DRIVERS_PATH points at
// the first candidate containing a Zink driver in dri/ or at the top level
// (zink_dri.so or libgallium-*.dylib). VK_DRIVER_FILES is planned
// only when neither VK_DRIVER_FILES nor the legacy VK_ICD_FILENAMES is set.
func planGraphicsRuntimeEnv(libDir, goos string, offscreen bool, lookupEnv func(string) (string, bool), stat func(string) (os.FileInfo, error)) []graphicsRuntimeSetting {
	return planGraphicsRuntimeEnvWithFS(libDir, goos, offscreen, lookupEnv, stat, os.ReadDir)
}

// planGraphicsRuntimeEnvWithFS is planGraphicsRuntimeEnv with an injected
// directory reader so callers and tests can plan the environment without
// touching the real filesystem.
func planGraphicsRuntimeEnvWithFS(libDir, goos string, _ bool, lookupEnv func(string) (string, bool), stat func(string) (os.FileInfo, error), readDir func(string) ([]os.DirEntry, error)) []graphicsRuntimeSetting {
	var settings []graphicsRuntimeSetting

	add := func(name, value string) {
		if _, exists := lookupEnv(name); exists {
			return
		}
		settings = append(settings, graphicsRuntimeSetting{name: name, value: value})
	}

	// VK_ICD_FILENAMES is the legacy Vulkan loader variable. Respect it so an
	// explicit user ICD selection is not shadowed by VK_DRIVER_FILES.
	_, driverFilesSet := lookupEnv(graphicsEnvVulkanDriverFiles)
	_, icdFilenamesSet := lookupEnv(graphicsEnvVulkanICDFilenames)
	if !driverFilesSet && !icdFilenamesSet {
		if icdPath := findGraphicsFile(libDir, goos, graphicsICDJSONName, stat); icdPath != "" {
			settings = append(settings, graphicsRuntimeSetting{name: graphicsEnvVulkanDriverFiles, value: icdPath})
		}
	}

	for _, dir := range graphicsCandidateDirs(libDir, goos, stat) {
		if driDir := filepath.Join(dir, graphicsDriDirName); hasDriDriver(driDir, stat, readDir) {
			add(graphicsEnvLibGLDriversPath, driDir)
			break
		}
		// Mesa 26.3 links Zink into libgallium-*.dylib at the bundle root and
		// skips the dri/zink_dri.so alias, so check top-level zink_dri.so and
		// libgallium-*.dylib as well.
		if hasDriDriver(dir, stat, readDir) {
			add(graphicsEnvLibGLDriversPath, dir)
			break
		}
	}

	add(graphicsEnvMesaLoaderOverride, graphicsMesaLoaderDriverZink)
	add(graphicsEnvGalliumDriver, graphicsMesaLoaderDriverZink)
	add(graphicsEnvEGLPlatform, graphicsEGLPlatformSurfaceless)
	add(graphicsEnvMesaGLVersionOverride, graphicsMesaGLVersion33)
	add(graphicsEnvMesaGLSLVersionOverride, graphicsMesaGLSLVersion330)

	return settings
}
