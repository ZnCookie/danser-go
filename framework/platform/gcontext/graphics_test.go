package gcontext

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const testEnvLibGLAlwaysSoftware = "LIBGL_ALWAYS_SOFTWARE"

func TestSDLLibraryName(t *testing.T) {
	cases := map[string]string{
		"windows": "SDL3.dll",
		"darwin":  "libSDL3.dylib",
		"linux":   "libSDL3.so",
		"freebsd": "libSDL3.so",
	}

	for goos, want := range cases {
		if got := sdlLibraryName(goos); got != want {
			t.Errorf("sdlLibraryName(%q) = %q, want %q", goos, got, want)
		}
	}
}

func unsetEnv(t *testing.T, name string) {
	t.Helper()

	old, existed := os.LookupEnv(name)
	if err := os.Unsetenv(name); err != nil {
		t.Fatalf("os.Unsetenv(%q) failed: %v", name, err)
	}

	t.Cleanup(func() {
		if existed {
			_ = os.Setenv(name, old)
		} else {
			_ = os.Unsetenv(name)
		}
	})
}

func clearGraphicsEnv(t *testing.T) {
	t.Helper()

	for _, name := range []string{
		graphicsEnvVulkanDriverFiles,
		graphicsEnvVulkanICDFilenames,
		graphicsEnvLibGLDriversPath,
		graphicsEnvMesaLoaderOverride,
		graphicsEnvGalliumDriver,
		graphicsEnvEGLPlatform,
		graphicsEnvMesaGLVersionOverride,
		graphicsEnvMesaGLSLVersionOverride,
		testEnvLibGLAlwaysSoftware,
	} {
		unsetEnv(t, name)
	}
}

func createGraphicsFiles(t *testing.T, libDir string, withDriDir bool) {
	t.Helper()

	if err := os.WriteFile(filepath.Join(libDir, graphicsICDJSONName), []byte("{}"), 0600); err != nil {
		t.Fatalf("failed to create ICD json: %v", err)
	}
	if withDriDir {
		driDir := filepath.Join(libDir, graphicsDriDirName)
		if err := os.Mkdir(driDir, 0700); err != nil {
			t.Fatalf("failed to create dri dir: %v", err)
		}
		if err := os.WriteFile(filepath.Join(driDir, graphicsZinkDriName), []byte{}, 0600); err != nil {
			t.Fatalf("failed to create dri/zink_dri.so: %v", err)
		}
	} else {
		if err := os.WriteFile(filepath.Join(libDir, graphicsZinkDriName), []byte{}, 0600); err != nil {
			t.Fatalf("failed to create zink_dri.so: %v", err)
		}
	}
	if err := os.WriteFile(filepath.Join(libDir, graphicsEGLLibraryName), []byte{}, 0600); err != nil {
		t.Fatalf("failed to create libEGL.dylib: %v", err)
	}
}

func TestPlanGraphicsRuntimeEnvDefaults(t *testing.T) {
	clearGraphicsEnv(t)

	libDir := t.TempDir()
	createGraphicsFiles(t, libDir, true)

	got := planGraphicsRuntimeEnv(libDir, "darwin", true, os.LookupEnv, os.Stat)
	want := []graphicsRuntimeSetting{
		{name: graphicsEnvVulkanDriverFiles, value: filepath.Join(libDir, graphicsICDJSONName)},
		{name: graphicsEnvLibGLDriversPath, value: filepath.Join(libDir, graphicsDriDirName)},
		{name: graphicsEnvMesaLoaderOverride, value: "zink"},
		{name: graphicsEnvGalliumDriver, value: "zink"},
		{name: graphicsEnvEGLPlatform, value: "surfaceless"},
		{name: graphicsEnvMesaGLVersionOverride, value: "3.3"},
		{name: graphicsEnvMesaGLSLVersionOverride, value: "330"},
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("planGraphicsRuntimeEnv() = %#v, want %#v", got, want)
	}
}

func TestPlanGraphicsRuntimeEnvZinkDriFallback(t *testing.T) {
	clearGraphicsEnv(t)

	libDir := t.TempDir()
	createGraphicsFiles(t, libDir, false)

	got := planGraphicsRuntimeEnv(libDir, "darwin", false, os.LookupEnv, os.Stat)
	want := []graphicsRuntimeSetting{
		{name: graphicsEnvVulkanDriverFiles, value: filepath.Join(libDir, graphicsICDJSONName)},
		{name: graphicsEnvLibGLDriversPath, value: libDir},
		{name: graphicsEnvMesaLoaderOverride, value: "zink"},
		{name: graphicsEnvGalliumDriver, value: "zink"},
		{name: graphicsEnvEGLPlatform, value: "surfaceless"},
		{name: graphicsEnvMesaGLVersionOverride, value: "3.3"},
		{name: graphicsEnvMesaGLSLVersionOverride, value: "330"},
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("planGraphicsRuntimeEnv() = %#v, want %#v", got, want)
	}
}

func TestPlanGraphicsRuntimeEnvPrefersDriDirectory(t *testing.T) {
	clearGraphicsEnv(t)

	libDir := t.TempDir()
	createGraphicsFiles(t, libDir, true)
	if err := os.WriteFile(filepath.Join(libDir, graphicsZinkDriName), []byte{}, 0600); err != nil {
		t.Fatalf("failed to create zink_dri.so: %v", err)
	}

	got := planGraphicsRuntimeEnv(libDir, "darwin", false, os.LookupEnv, os.Stat)
	wantDriversPath := filepath.Join(libDir, graphicsDriDirName)

	found := false
	for _, setting := range got {
		if setting.name == graphicsEnvLibGLDriversPath {
			found = true
			if setting.value != wantDriversPath {
				t.Fatalf("%s = %q, want %q", setting.name, setting.value, wantDriversPath)
			}
		}
	}
	if !found {
		t.Fatalf("planGraphicsRuntimeEnv() did not set %s: %#v", graphicsEnvLibGLDriversPath, got)
	}
}

func TestPlanGraphicsRuntimeEnvKeepsUserOverrides(t *testing.T) {
	clearGraphicsEnv(t)

	libDir := t.TempDir()
	createGraphicsFiles(t, libDir, true)

	t.Setenv(graphicsEnvVulkanDriverFiles, "/custom/vk_icd.json")
	t.Setenv(graphicsEnvLibGLDriversPath, "/custom/dri")
	t.Setenv(graphicsEnvMesaLoaderOverride, "llvmpipe")
	t.Setenv(graphicsEnvGalliumDriver, "softpipe")
	t.Setenv(graphicsEnvEGLPlatform, "cocoa")
	t.Setenv(graphicsEnvMesaGLVersionOverride, "4.1")
	t.Setenv(graphicsEnvMesaGLSLVersionOverride, "410")

	for _, offscreen := range []bool{false, true} {
		got := planGraphicsRuntimeEnv(libDir, "darwin", offscreen, os.LookupEnv, os.Stat)
		if len(got) != 0 {
			t.Fatalf("offscreen=%v: planGraphicsRuntimeEnv() = %#v, want no overrides", offscreen, got)
		}

		if v := os.Getenv(graphicsEnvVulkanDriverFiles); v != "/custom/vk_icd.json" {
			t.Fatalf("offscreen=%v: %s was changed to %q", offscreen, graphicsEnvVulkanDriverFiles, v)
		}
		if v := os.Getenv(graphicsEnvLibGLDriversPath); v != "/custom/dri" {
			t.Fatalf("offscreen=%v: %s was changed to %q", offscreen, graphicsEnvLibGLDriversPath, v)
		}
		if v := os.Getenv(graphicsEnvMesaLoaderOverride); v != "llvmpipe" {
			t.Fatalf("offscreen=%v: %s was changed to %q", offscreen, graphicsEnvMesaLoaderOverride, v)
		}
		if v := os.Getenv(graphicsEnvGalliumDriver); v != "softpipe" {
			t.Fatalf("offscreen=%v: %s was changed to %q", offscreen, graphicsEnvGalliumDriver, v)
		}
		if v := os.Getenv(graphicsEnvEGLPlatform); v != "cocoa" {
			t.Fatalf("offscreen=%v: %s was changed to %q", offscreen, graphicsEnvEGLPlatform, v)
		}
		if v := os.Getenv(graphicsEnvMesaGLVersionOverride); v != "4.1" {
			t.Fatalf("offscreen=%v: %s was changed to %q", offscreen, graphicsEnvMesaGLVersionOverride, v)
		}
		if v := os.Getenv(graphicsEnvMesaGLSLVersionOverride); v != "410" {
			t.Fatalf("offscreen=%v: %s was changed to %q", offscreen, graphicsEnvMesaGLSLVersionOverride, v)
		}
	}
}

func TestPlanGraphicsRuntimeEnvRespectsLegacyVKICDFilenames(t *testing.T) {
	clearGraphicsEnv(t)

	libDir := t.TempDir()
	createGraphicsFiles(t, libDir, true)

	// Only the legacy variable is set; the planner must not add VK_DRIVER_FILES
	// on top of it.
	t.Setenv(graphicsEnvVulkanICDFilenames, "/custom/legacy_icd.json")
	if _, exists := os.LookupEnv(graphicsEnvVulkanDriverFiles); exists {
		t.Fatalf("%s should be unset before the test", graphicsEnvVulkanDriverFiles)
	}

	got := planGraphicsRuntimeEnv(libDir, "darwin", false, os.LookupEnv, os.Stat)
	for _, setting := range got {
		if setting.name == graphicsEnvVulkanDriverFiles {
			t.Fatalf("%s was planned even though %s is set: %#v", graphicsEnvVulkanDriverFiles, graphicsEnvVulkanICDFilenames, got)
		}
	}
	if v := os.Getenv(graphicsEnvVulkanICDFilenames); v != "/custom/legacy_icd.json" {
		t.Fatalf("%s was changed to %q", graphicsEnvVulkanICDFilenames, v)
	}
	// The remaining runtime defaults still follow the bundled layout.
	foundDri := false
	for _, setting := range got {
		if setting.name == graphicsEnvLibGLDriversPath {
			foundDri = true
		}
	}
	if !foundDri {
		t.Fatalf("planGraphicsRuntimeEnv() lost %s: %#v", graphicsEnvLibGLDriversPath, got)
	}
}

func TestPlanGraphicsRuntimeEnvTreatsEmptyValueAsSet(t *testing.T) {
	clearGraphicsEnv(t)

	libDir := t.TempDir()
	createGraphicsFiles(t, libDir, true)
	t.Setenv(graphicsEnvVulkanDriverFiles, "")
	t.Setenv(graphicsEnvGalliumDriver, "")
	t.Setenv(graphicsEnvEGLPlatform, "")
	t.Setenv(graphicsEnvMesaGLVersionOverride, "")
	t.Setenv(graphicsEnvMesaGLSLVersionOverride, "")

	got := planGraphicsRuntimeEnv(libDir, "darwin", false, os.LookupEnv, os.Stat)
	for _, setting := range got {
		if setting.name == graphicsEnvVulkanDriverFiles {
			t.Fatalf("%s was planned even though it is explicitly set to empty", graphicsEnvVulkanDriverFiles)
		}
		if setting.name == graphicsEnvGalliumDriver {
			t.Fatalf("%s was planned even though it is explicitly set to empty", graphicsEnvGalliumDriver)
		}
		if setting.name == graphicsEnvEGLPlatform {
			t.Fatalf("%s was planned even though it is explicitly set to empty", graphicsEnvEGLPlatform)
		}
		if setting.name == graphicsEnvMesaGLVersionOverride {
			t.Fatalf("%s was planned even though it is explicitly set to empty", graphicsEnvMesaGLVersionOverride)
		}
		if setting.name == graphicsEnvMesaGLSLVersionOverride {
			t.Fatalf("%s was planned even though it is explicitly set to empty", graphicsEnvMesaGLSLVersionOverride)
		}
	}
}

func TestPlanGraphicsRuntimeEnvSkipsMissingFiles(t *testing.T) {
	clearGraphicsEnv(t)

	libDir := t.TempDir()

	got := planGraphicsRuntimeEnv(libDir, "darwin", false, os.LookupEnv, os.Stat)
	want := []graphicsRuntimeSetting{
		{name: graphicsEnvMesaLoaderOverride, value: "zink"},
		{name: graphicsEnvGalliumDriver, value: "zink"},
		{name: graphicsEnvEGLPlatform, value: "surfaceless"},
		{name: graphicsEnvMesaGLVersionOverride, value: "3.3"},
		{name: graphicsEnvMesaGLSLVersionOverride, value: "330"},
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("planGraphicsRuntimeEnv() = %#v, want %#v", got, want)
	}
}

func TestPlanGraphicsRuntimeEnvNeverSetsLibGLAlwaysSoftware(t *testing.T) {
	clearGraphicsEnv(t)

	libDir := t.TempDir()
	createGraphicsFiles(t, libDir, true)

	for _, offscreen := range []bool{false, true} {
		got := planGraphicsRuntimeEnv(libDir, "darwin", offscreen, os.LookupEnv, os.Stat)
		for _, setting := range got {
			if setting.name == testEnvLibGLAlwaysSoftware {
				t.Fatalf("offscreen=%v: %s must not be set: %#v", offscreen, testEnvLibGLAlwaysSoftware, got)
			}
			if setting.name == graphicsEnvGalliumDriver && setting.value != "zink" {
				t.Fatalf("offscreen=%v: %s = %q, want zink", offscreen, graphicsEnvGalliumDriver, setting.value)
			}
		}
		if _, exists := os.LookupEnv(testEnvLibGLAlwaysSoftware); exists {
			t.Fatalf("offscreen=%v: %s should remain unset", offscreen, testEnvLibGLAlwaysSoftware)
		}
	}
}

func TestPlanGraphicsRuntimeEnvKeepsExplicitLibGLAlwaysSoftwareZero(t *testing.T) {
	clearGraphicsEnv(t)

	libDir := t.TempDir()
	createGraphicsFiles(t, libDir, true)
	t.Setenv(testEnvLibGLAlwaysSoftware, "0")

	got := planGraphicsRuntimeEnv(libDir, "darwin", false, os.LookupEnv, os.Stat)
	for _, setting := range got {
		if setting.name == testEnvLibGLAlwaysSoftware {
			t.Fatalf("%s was planned even though explicitly set: %#v", testEnvLibGLAlwaysSoftware, got)
		}
	}
	if v := os.Getenv(testEnvLibGLAlwaysSoftware); v != "0" {
		t.Fatalf("%s was changed to %q", testEnvLibGLAlwaysSoftware, v)
	}
	want := []graphicsRuntimeSetting{
		{name: graphicsEnvVulkanDriverFiles, value: filepath.Join(libDir, graphicsICDJSONName)},
		{name: graphicsEnvLibGLDriversPath, value: filepath.Join(libDir, graphicsDriDirName)},
		{name: graphicsEnvMesaLoaderOverride, value: "zink"},
		{name: graphicsEnvGalliumDriver, value: "zink"},
		{name: graphicsEnvEGLPlatform, value: "surfaceless"},
		{name: graphicsEnvMesaGLVersionOverride, value: "3.3"},
		{name: graphicsEnvMesaGLSLVersionOverride, value: "330"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("planGraphicsRuntimeEnv() = %#v, want %#v", got, want)
	}
}

func TestPlanGraphicsRuntimeEnvDarwinNativeFallback(t *testing.T) {
	clearGraphicsEnv(t)

	libDir := t.TempDir()
	nativeDir := filepath.Join(libDir, graphicsNativeDirName, graphicsNativeDarwinDirName)
	if err := os.MkdirAll(nativeDir, 0700); err != nil {
		t.Fatalf("failed to create native dir: %v", err)
	}
	createGraphicsFiles(t, nativeDir, true)

	got := planGraphicsRuntimeEnv(libDir, "darwin", false, os.LookupEnv, os.Stat)
	want := []graphicsRuntimeSetting{
		{name: graphicsEnvVulkanDriverFiles, value: filepath.Join(nativeDir, graphicsICDJSONName)},
		{name: graphicsEnvLibGLDriversPath, value: filepath.Join(nativeDir, graphicsDriDirName)},
		{name: graphicsEnvMesaLoaderOverride, value: "zink"},
		{name: graphicsEnvGalliumDriver, value: "zink"},
		{name: graphicsEnvEGLPlatform, value: "surfaceless"},
		{name: graphicsEnvMesaGLVersionOverride, value: "3.3"},
		{name: graphicsEnvMesaGLSLVersionOverride, value: "330"},
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("planGraphicsRuntimeEnv() = %#v, want %#v", got, want)
	}
}

func TestPlanGraphicsRuntimeEnvPrefersLibDirOverNativeFallback(t *testing.T) {
	clearGraphicsEnv(t)

	libDir := t.TempDir()
	createGraphicsFiles(t, libDir, false)

	nativeDir := filepath.Join(libDir, graphicsNativeDirName, graphicsNativeDarwinDirName)
	if err := os.MkdirAll(nativeDir, 0700); err != nil {
		t.Fatalf("failed to create native dir: %v", err)
	}
	createGraphicsFiles(t, nativeDir, true)

	got := planGraphicsRuntimeEnv(libDir, "darwin", false, os.LookupEnv, os.Stat)
	want := []graphicsRuntimeSetting{
		{name: graphicsEnvVulkanDriverFiles, value: filepath.Join(libDir, graphicsICDJSONName)},
		{name: graphicsEnvLibGLDriversPath, value: libDir},
		{name: graphicsEnvMesaLoaderOverride, value: "zink"},
		{name: graphicsEnvGalliumDriver, value: "zink"},
		{name: graphicsEnvEGLPlatform, value: "surfaceless"},
		{name: graphicsEnvMesaGLVersionOverride, value: "3.3"},
		{name: graphicsEnvMesaGLSLVersionOverride, value: "330"},
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("planGraphicsRuntimeEnv() = %#v, want %#v", got, want)
	}
}

func TestPlanGraphicsRuntimeEnvNativeFallbackPerFile(t *testing.T) {
	clearGraphicsEnv(t)

	libDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(libDir, graphicsICDJSONName), []byte("{}"), 0600); err != nil {
		t.Fatalf("failed to create ICD json: %v", err)
	}

	nativeDir := filepath.Join(libDir, graphicsNativeDirName, graphicsNativeDarwinDirName)
	if err := os.MkdirAll(nativeDir, 0700); err != nil {
		t.Fatalf("failed to create native dir: %v", err)
	}
	nativeDri := filepath.Join(nativeDir, graphicsDriDirName)
	if err := os.Mkdir(nativeDri, 0700); err != nil {
		t.Fatalf("failed to create native dri dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(nativeDri, graphicsZinkDriName), []byte{}, 0600); err != nil {
		t.Fatalf("failed to create native dri/zink_dri.so: %v", err)
	}

	got := planGraphicsRuntimeEnv(libDir, "darwin", false, os.LookupEnv, os.Stat)
	want := []graphicsRuntimeSetting{
		{name: graphicsEnvVulkanDriverFiles, value: filepath.Join(libDir, graphicsICDJSONName)},
		{name: graphicsEnvLibGLDriversPath, value: filepath.Join(nativeDir, graphicsDriDirName)},
		{name: graphicsEnvMesaLoaderOverride, value: "zink"},
		{name: graphicsEnvGalliumDriver, value: "zink"},
		{name: graphicsEnvEGLPlatform, value: "surfaceless"},
		{name: graphicsEnvMesaGLVersionOverride, value: "3.3"},
		{name: graphicsEnvMesaGLSLVersionOverride, value: "330"},
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("planGraphicsRuntimeEnv() = %#v, want %#v", got, want)
	}
}

func TestPlanGraphicsRuntimeEnvUserEnvBeatsNativeFallback(t *testing.T) {
	clearGraphicsEnv(t)

	libDir := t.TempDir()
	nativeDir := filepath.Join(libDir, graphicsNativeDirName, graphicsNativeDarwinDirName)
	if err := os.MkdirAll(nativeDir, 0700); err != nil {
		t.Fatalf("failed to create native dir: %v", err)
	}
	createGraphicsFiles(t, nativeDir, true)

	t.Setenv(graphicsEnvVulkanDriverFiles, "/custom/vk_icd.json")
	t.Setenv(graphicsEnvLibGLDriversPath, "/custom/dri")
	t.Setenv(graphicsEnvGalliumDriver, "custom-zink")

	got := planGraphicsRuntimeEnv(libDir, "darwin", false, os.LookupEnv, os.Stat)
	for _, setting := range got {
		if setting.name == graphicsEnvVulkanDriverFiles || setting.name == graphicsEnvLibGLDriversPath || setting.name == graphicsEnvGalliumDriver {
			t.Fatalf("%s was planned even though explicitly set: %#v", setting.name, got)
		}
	}
	if v := os.Getenv(graphicsEnvVulkanDriverFiles); v != "/custom/vk_icd.json" {
		t.Fatalf("%s was changed to %q", graphicsEnvVulkanDriverFiles, v)
	}
	if v := os.Getenv(graphicsEnvLibGLDriversPath); v != "/custom/dri" {
		t.Fatalf("%s was changed to %q", graphicsEnvLibGLDriversPath, v)
	}
	if v := os.Getenv(graphicsEnvGalliumDriver); v != "custom-zink" {
		t.Fatalf("%s was changed to %q", graphicsEnvGalliumDriver, v)
	}
}

func TestPlanGraphicsRuntimeEnvNoNativeFallbackOutsideDarwin(t *testing.T) {
	clearGraphicsEnv(t)

	libDir := t.TempDir()
	nativeDir := filepath.Join(libDir, graphicsNativeDirName, graphicsNativeDarwinDirName)
	if err := os.MkdirAll(nativeDir, 0700); err != nil {
		t.Fatalf("failed to create native dir: %v", err)
	}
	createGraphicsFiles(t, nativeDir, true)

	got := planGraphicsRuntimeEnv(libDir, "linux", false, os.LookupEnv, os.Stat)
	want := []graphicsRuntimeSetting{
		{name: graphicsEnvMesaLoaderOverride, value: "zink"},
		{name: graphicsEnvGalliumDriver, value: "zink"},
		{name: graphicsEnvEGLPlatform, value: "surfaceless"},
		{name: graphicsEnvMesaGLVersionOverride, value: "3.3"},
		{name: graphicsEnvMesaGLSLVersionOverride, value: "330"},
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("planGraphicsRuntimeEnv() = %#v, want %#v", got, want)
	}
}

func TestResolveEGLLibraryDir(t *testing.T) {
	libDir := t.TempDir()
	if got := resolveEGLLibraryDir(libDir, "darwin", os.Stat); got != libDir {
		t.Fatalf("resolveEGLLibraryDir() with no files = %q, want %q", got, libDir)
	}

	nativeDir := filepath.Join(libDir, graphicsNativeDirName, graphicsNativeDarwinDirName)
	if err := os.MkdirAll(nativeDir, 0700); err != nil {
		t.Fatalf("failed to create native dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(nativeDir, graphicsEGLLibraryName), []byte{}, 0600); err != nil {
		t.Fatalf("failed to create native libEGL.dylib: %v", err)
	}

	if got := resolveEGLLibraryDir(libDir, "darwin", os.Stat); got != nativeDir {
		t.Fatalf("resolveEGLLibraryDir() fallback = %q, want %q", got, nativeDir)
	}
	if got := resolveEGLLibraryDir(libDir, "linux", os.Stat); got != libDir {
		t.Fatalf("resolveEGLLibraryDir() on linux = %q, want %q", got, libDir)
	}

	if err := os.WriteFile(filepath.Join(libDir, graphicsEGLLibraryName), []byte{}, 0600); err != nil {
		t.Fatalf("failed to create root libEGL.dylib: %v", err)
	}
	if got := resolveEGLLibraryDir(libDir, "darwin", os.Stat); got != libDir {
		t.Fatalf("resolveEGLLibraryDir() root priority = %q, want %q", got, libDir)
	}
}

func TestPlanGraphicsRuntimeEnvEGLPlatformForBothModes(t *testing.T) {
	for _, offscreen := range []bool{false, true} {
		t.Run(map[bool]string{false: "windowed", true: "offscreen"}[offscreen], func(t *testing.T) {
			clearGraphicsEnv(t)

			libDir := t.TempDir()
			createGraphicsFiles(t, libDir, true)

			got := planGraphicsRuntimeEnv(libDir, "darwin", offscreen, os.LookupEnv, os.Stat)
			found := false
			for _, setting := range got {
				if setting.name == graphicsEnvEGLPlatform {
					found = true
					if setting.value != graphicsEGLPlatformSurfaceless {
						t.Fatalf("%s = %q, want %q", setting.name, setting.value, graphicsEGLPlatformSurfaceless)
					}
				}
			}
			if !found {
				t.Fatalf("offscreen=%v: planGraphicsRuntimeEnv() did not set %s: %#v", offscreen, graphicsEnvEGLPlatform, got)
			}
		})
	}
}

func TestExtensionCheckErrorDarwinHints(t *testing.T) {
	err := extensionCheckError("darwin", []string{"GL_ARB_direct_state_access"})
	if err == nil {
		t.Fatal("extensionCheckError returned nil")
	}

	msg := err.Error()
	for _, want := range []string{"GL_ARB_direct_state_access", "Zink/KosmicKrisp", "VK_DRIVER_FILES", "EGL_PLATFORM=surfaceless", "MESA_LOADER_DRIVER_OVERRIDE=zink", "GALLIUM_DRIVER=zink", "MESA_GL_VERSION_OVERRIDE=3.3", "MESA_GLSL_VERSION_OVERRIDE=330"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error message %q does not mention %q", msg, want)
		}
	}
}

func TestExtensionCheckErrorLinuxHint(t *testing.T) {
	err := extensionCheckError("linux", []string{"GL_ARB_texture_storage"})
	if err == nil {
		t.Fatal("extensionCheckError returned nil")
	}

	if !strings.Contains(err.Error(), "MESA_LOADER_DRIVER_OVERRIDE=zink") {
		t.Fatalf("linux error message lost Mesa hint: %q", err.Error())
	}
}

func TestPlanGraphicsRuntimeEnvSkipsEmptyDriDir(t *testing.T) {
	clearGraphicsEnv(t)

	libDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(libDir, graphicsDriDirName), 0700); err != nil {
		t.Fatalf("failed to create empty dri dir: %v", err)
	}
	nativeDir := filepath.Join(libDir, graphicsNativeDirName, graphicsNativeDarwinDirName)
	nativeDri := filepath.Join(nativeDir, graphicsDriDirName)
	if err := os.MkdirAll(nativeDri, 0700); err != nil {
		t.Fatalf("failed to create native dri dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(nativeDri, "libgallium-26.3.3.dylib"), []byte{}, 0600); err != nil {
		t.Fatalf("failed to create native libgallium dylib: %v", err)
	}

	settings := planGraphicsRuntimeEnv(libDir, "darwin", false, os.LookupEnv, os.Stat)
	var got string
	for _, s := range settings {
		if s.name == graphicsEnvLibGLDriversPath {
			got = s.value
			break
		}
	}
	if got != nativeDri {
		t.Fatalf("%s = %q, want %q", graphicsEnvLibGLDriversPath, got, nativeDri)
	}
}

func TestHasDriDriverHandlesGlobMetacharacters(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "dri[test]1")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatalf("failed to create dri dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "libgallium-26.3.3.dylib"), []byte{}, 0600); err != nil {
		t.Fatalf("failed to create libgallium dylib: %v", err)
	}
	if !hasDriDriver(dir, os.Stat, os.ReadDir) {
		t.Fatalf("hasDriDriver(%q) = false, want true", dir)
	}
}

func TestPlanGraphicsRuntimeEnvTopLevelLibGallium(t *testing.T) {
	clearGraphicsEnv(t)

	libDir := filepath.Join(t.TempDir(), "bundle[arm64]")
	if err := os.MkdirAll(libDir, 0700); err != nil {
		t.Fatalf("failed to create libDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(libDir, graphicsICDJSONName), []byte("{}"), 0600); err != nil {
		t.Fatalf("failed to create ICD json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(libDir, "libgallium-26.3.3.dylib"), []byte{}, 0600); err != nil {
		t.Fatalf("failed to create libgallium dylib: %v", err)
	}

	got := planGraphicsRuntimeEnv(libDir, "darwin", false, os.LookupEnv, os.Stat)
	want := []graphicsRuntimeSetting{
		{name: graphicsEnvVulkanDriverFiles, value: filepath.Join(libDir, graphicsICDJSONName)},
		{name: graphicsEnvLibGLDriversPath, value: libDir},
		{name: graphicsEnvMesaLoaderOverride, value: "zink"},
		{name: graphicsEnvGalliumDriver, value: "zink"},
		{name: graphicsEnvEGLPlatform, value: "surfaceless"},
		{name: graphicsEnvMesaGLVersionOverride, value: "3.3"},
		{name: graphicsEnvMesaGLSLVersionOverride, value: "330"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("planGraphicsRuntimeEnv() = %#v, want %#v", got, want)
	}
}

func TestPlanGraphicsRuntimeEnvTopLevelLibGalliumNativeFallback(t *testing.T) {
	clearGraphicsEnv(t)

	libDir := t.TempDir()
	// An empty dri directory and unrelated files in libDir must not shadow the
	// native fallback's top-level libgallium-*.dylib.
	if err := os.Mkdir(filepath.Join(libDir, graphicsDriDirName), 0700); err != nil {
		t.Fatalf("failed to create empty dri dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(libDir, graphicsICDJSONName), []byte("{}"), 0600); err != nil {
		t.Fatalf("failed to create ICD json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(libDir, "libgallium-26.3.3.dylib.disabled"), []byte{}, 0600); err != nil {
		t.Fatalf("failed to create unrelated file: %v", err)
	}

	nativeDir := filepath.Join(libDir, graphicsNativeDirName, graphicsNativeDarwinDirName)
	if err := os.MkdirAll(nativeDir, 0700); err != nil {
		t.Fatalf("failed to create native dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(nativeDir, "libgallium-26.3.3.dylib"), []byte{}, 0600); err != nil {
		t.Fatalf("failed to create native libgallium dylib: %v", err)
	}

	got := planGraphicsRuntimeEnv(libDir, "darwin", true, os.LookupEnv, os.Stat)
	var driversPath string
	for _, s := range got {
		if s.name == graphicsEnvLibGLDriversPath {
			driversPath = s.value
		}
	}
	if driversPath != nativeDir {
		t.Fatalf("%s = %q, want %q (settings: %#v)", graphicsEnvLibGLDriversPath, driversPath, nativeDir, got)
	}
}

func TestPlanGraphicsRuntimeEnvTopLevelLibGalliumNonDarwinIgnoresNativeFallback(t *testing.T) {
	clearGraphicsEnv(t)

	libDir := t.TempDir()
	nativeDir := filepath.Join(libDir, graphicsNativeDirName, graphicsNativeDarwinDirName)
	if err := os.MkdirAll(nativeDir, 0700); err != nil {
		t.Fatalf("failed to create native dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(nativeDir, "libgallium-26.3.3.dylib"), []byte{}, 0600); err != nil {
		t.Fatalf("failed to create native libgallium dylib: %v", err)
	}

	got := planGraphicsRuntimeEnv(libDir, "linux", false, os.LookupEnv, os.Stat)
	for _, s := range got {
		if s.name == graphicsEnvLibGLDriversPath {
			t.Fatalf("%s planned on linux from darwin native dir: %#v", graphicsEnvLibGLDriversPath, got)
		}
	}

	// A top-level libgallium dylib directly in libDir is still found if present.
	if err := os.WriteFile(filepath.Join(libDir, "libgallium-26.3.3.dylib"), []byte{}, 0600); err != nil {
		t.Fatalf("failed to create libDir libgallium dylib: %v", err)
	}
	got = planGraphicsRuntimeEnv(libDir, "linux", false, os.LookupEnv, os.Stat)
	var driversPath string
	for _, s := range got {
		if s.name == graphicsEnvLibGLDriversPath {
			driversPath = s.value
		}
	}
	if driversPath != libDir {
		t.Fatalf("linux libDir %s = %q, want %q", graphicsEnvLibGLDriversPath, driversPath, libDir)
	}
}

type fakeGraphicsFileInfo struct {
	name  string
	isDir bool
}

func (f fakeGraphicsFileInfo) Name() string       { return f.name }
func (f fakeGraphicsFileInfo) Size() int64        { return 0 }
func (f fakeGraphicsFileInfo) Mode() fs.FileMode  { return 0 }
func (f fakeGraphicsFileInfo) ModTime() time.Time { return time.Time{} }
func (f fakeGraphicsFileInfo) IsDir() bool        { return f.isDir }
func (f fakeGraphicsFileInfo) Sys() any           { return nil }

type fakeGraphicsDirEntry struct {
	name  string
	isDir bool
}

func (e fakeGraphicsDirEntry) Name() string      { return e.name }
func (e fakeGraphicsDirEntry) IsDir() bool       { return e.isDir }
func (e fakeGraphicsDirEntry) Type() fs.FileMode { return 0 }
func (e fakeGraphicsDirEntry) Info() (fs.FileInfo, error) {
	return fakeGraphicsFileInfo{name: e.name, isDir: e.isDir}, nil
}

// TestHasDriDriverUsesInjectedReadDir verifies that driver discovery only
// consults the injected stat/readDir callbacks. The virtual paths do not exist
// on disk, so any fallback to os.Stat/os.ReadDir would fail the lookup.
func TestHasDriDriverUsesInjectedReadDir(t *testing.T) {
	// Build virtual paths with filepath.Join so Windows and POSIX agree on
	// separators when planGraphicsRuntimeEnvWithFS joins the dri directory.
	virtualLibDir := filepath.Join(string(filepath.Separator), "virtual", "danser", "lib[arm64]")
	virtualDriDir := filepath.Join(virtualLibDir, "dri")
	libGalliumPath := filepath.Join(virtualDriDir, "libgallium-26.3.3.dylib")
	files := map[string]fakeGraphicsFileInfo{
		virtualLibDir:  {name: "lib[arm64]", isDir: true},
		virtualDriDir:  {name: "dri", isDir: true},
		libGalliumPath: {name: "libgallium-26.3.3.dylib"},
	}
	stat := func(path string) (os.FileInfo, error) {
		if info, ok := files[path]; ok {
			return info, nil
		}
		return nil, os.ErrNotExist
	}
	entries := map[string][]os.DirEntry{
		virtualDriDir: {fakeGraphicsDirEntry{name: "libgallium-26.3.3.dylib"}},
	}
	readDir := func(path string) ([]os.DirEntry, error) {
		if got, ok := entries[path]; ok {
			return got, nil
		}
		return nil, os.ErrNotExist
	}

	if !hasDriDriver(virtualDriDir, stat, readDir) {
		t.Fatalf("hasDriDriver(%q) with injected callbacks = false, want true", virtualDriDir)
	}
	if hasDriDriver(virtualDriDir, stat, func(string) ([]os.DirEntry, error) {
		return nil, errors.New("readdir failed")
	}) {
		t.Fatal("hasDriDriver() = true when readDir failed, want false")
	}

	clearGraphicsEnv(t)
	got := planGraphicsRuntimeEnvWithFS(virtualLibDir, "darwin", false, os.LookupEnv, stat, readDir)
	var driversPath string
	for _, setting := range got {
		if setting.name == graphicsEnvLibGLDriversPath {
			driversPath = setting.value
		}
	}
	if driversPath != virtualDriDir {
		t.Fatalf("%s = %q, want %q (settings: %#v)", graphicsEnvLibGLDriversPath, driversPath, virtualDriDir, got)
	}
}
