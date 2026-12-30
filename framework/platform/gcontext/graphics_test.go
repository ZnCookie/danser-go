package gcontext

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-gl/gl/v3.3-core/gl"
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

func TestDarwinEGLConstantsMatchKhronosRegistry(t *testing.T) {
	data, err := os.ReadFile("egl_darwin.c")
	if err != nil {
		t.Fatalf("failed to read egl_darwin.c: %v", err)
	}

	// The minimal declarations in egl_darwin.c must match the EGL registry.
	// EGL_CONTEXT_MINOR_VERSION_KHR is 0x30FB; 0x3099 is EGL_MULTISAMPLE_RESOLVE,
	// so using it as the minor version makes eglCreateContext fail with
	// EGL_BAD_ATTRIBUTE (0x3004).
	want := map[string]string{
		"EGL_PLATFORM_SURFACELESS_MESA":           "0x31DD",
		"EGL_OPENGL_API":                          "0x30A2",
		"EGL_OPENGL_BIT":                          "0x0008",
		"EGL_PBUFFER_BIT":                         "0x0001",
		"EGL_SURFACE_TYPE":                        "0x3033",
		"EGL_RENDERABLE_TYPE":                     "0x3040",
		"EGL_RED_SIZE":                            "0x3024",
		"EGL_GREEN_SIZE":                          "0x3023",
		"EGL_BLUE_SIZE":                           "0x3022",
		"EGL_ALPHA_SIZE":                          "0x3021",
		"EGL_DEPTH_SIZE":                          "0x3025",
		"EGL_STENCIL_SIZE":                        "0x3026",
		"EGL_SAMPLE_BUFFERS":                      "0x3032",
		"EGL_SAMPLES":                             "0x3031",
		"EGL_NONE":                                "0x3038",
		"EGL_WIDTH":                               "0x3057",
		"EGL_HEIGHT":                              "0x3056",
		"EGL_CONTEXT_MAJOR_VERSION_KHR":           "0x3098",
		"EGL_CONTEXT_MINOR_VERSION_KHR":           "0x30FB",
		"EGL_CONTEXT_OPENGL_PROFILE_MASK_KHR":     "0x30FD",
		"EGL_CONTEXT_OPENGL_CORE_PROFILE_BIT_KHR": "0x00000001",
	}

	found := make(map[string]bool)
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 || fields[0] != "#define" {
			continue
		}
		name, value := fields[1], fields[2]
		expected, ok := want[name]
		if !ok {
			continue
		}
		found[name] = true
		if !strings.EqualFold(value, expected) {
			t.Errorf("%s = %s, want %s", name, value, expected)
		}
	}

	for name := range want {
		if !found[name] {
			t.Errorf("egl_darwin.c is missing #define %s", name)
		}
	}
}

func TestDarwinMetalPresentGLConstantsMatchGLRegistry(t *testing.T) {
	data, err := os.ReadFile("metal_present_darwin.m")
	if err != nil {
		t.Fatalf("failed to read metal_present_darwin.m: %v", err)
	}

	want := map[string]uint32{
		"kGL_NO_ERROR":                  gl.NO_ERROR,
		"kGL_READ_FRAMEBUFFER":          gl.READ_FRAMEBUFFER,
		"kGL_READ_FRAMEBUFFER_BINDING":  gl.READ_FRAMEBUFFER_BINDING,
		"kGL_PIXEL_PACK_BUFFER":         gl.PIXEL_PACK_BUFFER,
		"kGL_PIXEL_PACK_BUFFER_BINDING": gl.PIXEL_PACK_BUFFER_BINDING,
		"kGL_PACK_ALIGNMENT":            gl.PACK_ALIGNMENT,
		"kGL_PACK_ROW_LENGTH":           gl.PACK_ROW_LENGTH,
		"kGL_PACK_SWAP_BYTES":           gl.PACK_SWAP_BYTES,
		"kGL_PACK_SKIP_ROWS":            gl.PACK_SKIP_ROWS,
		"kGL_PACK_SKIP_PIXELS":          gl.PACK_SKIP_PIXELS,
		"kGL_BGRA":                      gl.BGRA,
		"kGL_UNSIGNED_INT_8_8_8_8_REV":  gl.UNSIGNED_INT_8_8_8_8_REV,
	}

	found := make(map[string]bool)
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "kGL_") || !strings.Contains(trimmed, "=") {
			continue
		}
		parts := strings.SplitN(trimmed, "=", 2)
		name := strings.TrimSpace(parts[0])
		rawVal := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(parts[1]), ","))
		expected, ok := want[name]
		if !ok {
			t.Errorf("metal_present_darwin.m defines unexpected constant %s = %s", name, rawVal)
			continue
		}
		val, err := strconv.ParseUint(rawVal, 0, 32)
		if err != nil {
			t.Errorf("failed to parse %s value %q: %v", name, rawVal, err)
			continue
		}
		found[name] = true
		if uint32(val) != expected {
			t.Errorf("%s = 0x%04X, want 0x%04X", name, val, expected)
		}
	}

	for name := range want {
		if !found[name] {
			t.Errorf("metal_present_darwin.m is missing constant %s", name)
		}
	}
}

func TestMetalPresentSwapErrorIsSlotIndependentAndGLPointersCleared(t *testing.T) {
	data, err := os.ReadFile("metal_present_darwin.m")
	if err != nil {
		t.Fatalf("failed to read metal_present_darwin.m: %v", err)
	}
	// Git on Windows (core.autocrlf) checks out text files with CRLF.
	src := strings.ReplaceAll(string(data), "\r\n", "\n")

	if strings.Contains(src, "Metal presentation slot %d is not initialized") {
		t.Error("metal_present_darwin.m still formats rotating slot index into swap error; dedup will be bypassed")
	}
	const staticErr = `"Metal presentation surface is not initialized"`
	if got := strings.Count(src, staticErr); got != 2 {
		t.Errorf("expected 2 static surface-not-initialized swap error sites, found %d", got)
	}

	shutdownStart := strings.Index(src, "void darwinMetalPresentShutdown(void) {")
	if shutdownStart < 0 {
		t.Fatal("darwinMetalPresentShutdown definition not found")
	}
	shutdownEnd := strings.Index(src[shutdownStart:], "\n}\n")
	if shutdownEnd < 0 {
		t.Fatal("darwinMetalPresentShutdown closing brace not found")
	}
	shutdownBody := src[shutdownStart : shutdownStart+shutdownEnd]
	clearStart := strings.Index(src, "static void clearGLFunctions(void) {")
	if clearStart < 0 {
		t.Fatal("clearGLFunctions definition not found")
	}
	clearEnd := strings.Index(src[clearStart:], "\n}\n")
	if clearEnd < 0 {
		t.Fatal("clearGLFunctions closing brace not found")
	}
	clearBody := src[clearStart : clearStart+clearEnd]
	if !strings.Contains(shutdownBody, "clearGLFunctions();") {
		t.Error("darwinMetalPresentShutdown does not call clearGLFunctions()")
	}
	for _, fn := range []string{"pfn_glGetError", "pfn_glReadPixels", "pfn_glGetIntegerv", "pfn_glBindFramebuffer", "pfn_glBindBuffer", "pfn_glPixelStorei"} {
		if !strings.Contains(shutdownBody, fn+" = NULL;") && !strings.Contains(clearBody, fn+" = NULL;") {
			t.Errorf("darwinMetalPresentShutdown does not clear %s", fn)
		}
	}
}

func TestDarwinNativeFailuresReleaseResources(t *testing.T) {
	readSource := func(name string) string {
		t.Helper()
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("failed to read %s: %v", name, err)
		}
		return strings.ReplaceAll(string(data), "\r\n", "\n")
	}
	functionBody := func(t *testing.T, src, signature string) string {
		t.Helper()
		start := strings.Index(src, signature)
		if start < 0 {
			t.Fatalf("function %q not found", signature)
		}
		end := strings.Index(src[start:], "\n}\n")
		if end < 0 {
			t.Fatalf("closing brace for %q not found", signature)
		}
		return src[start : start+end]
	}

	egl := readSource("egl_darwin.c")
	eglInit := functionBody(t, egl, "int darwinEGLInit(const char *lib_dir, int width, int height, int request_msaa, int *used_msaa) {")
	if strings.Count(eglInit, "unload_egl_library();") < 8 {
		t.Errorf("darwinEGLInit has %d unload_egl_library() calls, want one per failure path", strings.Count(eglInit, "unload_egl_library();"))
	}
	if !strings.Contains(egl, "static void unload_egl_library(void) {") {
		t.Error("egl_darwin.c is missing unload_egl_library")
	}

	metal := readSource("metal_present_darwin.m")
	metalInit := functionBody(t, metal, "int darwinMetalPresentInit(const char *sdl_library_path, void *sdl_window, int width, int height) {")
	returnCount := strings.Count(metalInit, "return -1;")
	if returnCount == 0 {
		t.Fatal("darwinMetalPresentInit has no failure returns")
	}
	if got := strings.Count(metalInit, "releaseSDLFallback();"); got != returnCount {
		t.Errorf("darwinMetalPresentInit has %d releaseSDLFallback() calls, want %d matching failure paths", got, returnCount)
	}
	if !strings.Contains(metal, "static void releaseSDLFallback(void) {") {
		t.Error("metal_present_darwin.m is missing releaseSDLFallback")
	}
	swap := functionBody(t, metal, "int darwinMetalPresentSwap(void) {")
	if !strings.Contains(swap, "Metal presentation bridge is not initialized") {
		t.Error("darwinMetalPresentSwap does not report an uninitialized bridge distinctly")
	}
	if strings.Contains(swap, "return 0;\n    }") {
		t.Error("darwinMetalPresentSwap still returns 0 (success) for an uninitialized bridge")
	}
}

func TestDarwinMetalPresentSemaphoreWaitsAreBounded(t *testing.T) {
	data, err := os.ReadFile("metal_present_darwin.m")
	if err != nil {
		t.Fatalf("failed to read metal_present_darwin.m: %v", err)
	}
	src := strings.ReplaceAll(string(data), "\r\n", "\n")

	if strings.Contains(src, "DISPATCH_TIME_FOREVER") {
		t.Error("metal_present_darwin.m must not wait on Metal semaphores forever on the main thread")
	}
	if !strings.Contains(src, "waitSlotSemaphore(sem, \"acquire slot\")") {
		t.Error("darwinMetalPresentSwap does not wait for its slot semaphore with a timeout")
	}
	if !strings.Contains(src, "kSemaphoreWaitTimeoutNanoseconds") {
		t.Error("metal_present_darwin.m is missing a semaphore wait timeout constant")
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

// TestDarwinMetalPresentSemaphoreReleaseContract guards the GPU timeout path:
// a slot whose wait timed out may still have an in-flight command buffer, so
// releasing its semaphore can abort libdispatch or signal a freed object.
func TestDarwinMetalPresentSemaphoreReleaseContract(t *testing.T) {
	data, err := os.ReadFile("metal_present_darwin.m")
	if err != nil {
		t.Fatalf("failed to read metal_present_darwin.m: %v", err)
	}
	src := strings.ReplaceAll(string(data), "\r\n", "\n")

	functionBody := func(t *testing.T, signature string) string {
		t.Helper()
		start := strings.Index(src, signature)
		if start < 0 {
			t.Fatalf("function %q not found", signature)
		}
		end := strings.Index(src[start:], "\n}\n")
		if end < 0 {
			t.Fatalf("closing brace for %q not found", signature)
		}
		return src[start : start+end]
	}

	destroy := functionBody(t, "static void destroyMetalPresent(int release_semaphores) {")
	releaseGuard := strings.Index(destroy, "if (release_semaphores)")
	if releaseGuard < 0 {
		t.Fatal("destroyMetalPresent does not check release_semaphores")
	}
	releaseCall := strings.Index(destroy, "dispatch_release(")
	if releaseCall < 0 {
		t.Fatal("destroyMetalPresent no longer releases slot semaphores")
	}
	if releaseCall < releaseGuard {
		t.Error("destroyMetalPresent calls dispatch_release() without checking release_semaphores")
	}
	if !strings.Contains(destroy, "gSlotSemaphores[i] = nil;") {
		t.Error("destroyMetalPresent does not clear the abandoned semaphore pointer")
	}
	if strings.Contains(src, "destroyMetalPresent();") {
		t.Error("metal_present_darwin.m still calls destroyMetalPresent() without a semaphore release flag")
	}

	// matchingBrace returns the index of the closing brace matching openBrace.
	matchingBrace := func(s string, openBrace int) int {
		depth := 0
		for i := openBrace; i < len(s); i++ {
			switch s[i] {
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					return i
				}
			}
		}
		return -1
	}

	// poolWrapsBody verifies that a function body's first statement is an
	// @autoreleasepool block whose matching close brace ends the body. Inner
	// pools and formatting changes are allowed.
	poolWrapsBody := func(fn string) bool {
		brace := strings.Index(fn, "{")
		if brace < 0 {
			return false
		}
		inner := strings.TrimSpace(fn[brace+1:])
		if !strings.HasPrefix(inner, "@autoreleasepool") {
			return false
		}
		poolBrace := strings.Index(inner, "{")
		if poolBrace < 0 {
			return false
		}
		closeBrace := matchingBrace(inner, poolBrace)
		return closeBrace >= 0 && strings.TrimSpace(inner[closeBrace+1:]) == ""
	}

	// idleGatedDestroy verifies that the first destroyMetalPresent after
	// darwinMetalPresentWaitIdle() passes a `<expr> ? 1 : 0` argument rather
	// than an unconditional literal 1. Variable names and spacing are free.
	idleGatedDestroy := func(fn string) bool {
		waitIdx := strings.Index(fn, "darwinMetalPresentWaitIdle()")
		if waitIdx < 0 {
			return false
		}
		rest := fn[waitIdx:]
		callIdx := strings.Index(rest, "destroyMetalPresent(")
		if callIdx < 0 {
			return false
		}
		argStart := callIdx + len("destroyMetalPresent(")
		argEnd := strings.Index(rest[argStart:], ")")
		if argEnd < 0 {
			return false
		}
		arg := strings.Join(strings.Fields(rest[argStart:argStart+argEnd]), "")
		return strings.HasSuffix(arg, "?1:0") && len(arg) > len("?1:0")
	}

	shutdown := functionBody(t, "void darwinMetalPresentShutdown(void) {")
	if !poolWrapsBody(shutdown) {
		t.Error("darwinMetalPresentShutdown body is not wrapped in @autoreleasepool")
	}
	if !idleGatedDestroy(shutdown) {
		t.Error("darwinMetalPresentShutdown does not gate semaphore release on the wait result")
	}

	init := functionBody(t, "int darwinMetalPresentInit(const char *sdl_library_path, void *sdl_window, int width, int height) {")
	if !poolWrapsBody(init) {
		t.Error("darwinMetalPresentInit body is not wrapped in @autoreleasepool from the start")
	}
	if !idleGatedDestroy(init) {
		t.Error("darwinMetalPresentInit does not gate old semaphore release on the wait result")
	}

	setInterval := functionBody(t, "void darwinMetalPresentSetSwapInterval(int interval, double refresh_rate) {")
	poolIdx := strings.Index(setInterval, "@autoreleasepool")
	writeIdx := strings.Index(setInterval, "gLayer.displaySyncEnabled =")
	if poolIdx < 0 || writeIdx < 0 || writeIdx < poolIdx {
		t.Error("darwinMetalPresentSetSwapInterval does not wrap the displaySyncEnabled write in @autoreleasepool")
	} else {
		poolBrace := strings.Index(setInterval[poolIdx:], "{")
		poolEnd := -1
		if poolBrace >= 0 {
			poolEnd = matchingBrace(setInterval, poolIdx+poolBrace)
		}
		if poolEnd < 0 || poolEnd < writeIdx {
			t.Error("gLayer.displaySyncEnabled write is outside the @autoreleasepool scope")
		}
	}

	wait := functionBody(t, "static int waitSlotSemaphore(dispatch_semaphore_t sem, const char *context) {")
	if !strings.Contains(wait, "dispatch_semaphore_wait(sem, deadline) == 0") {
		t.Error("waitSlotSemaphore no longer reports a successful wait as 0")
	}
	compactWait := strings.Join(strings.Fields(wait), "")
	throttle := strings.Index(compactWait, ">=kSemaphoreTimeoutLogIntervalSeconds")
	timeoutLog := strings.Index(compactWait, "fprintf(stderr")
	if throttle < 0 || timeoutLog < 0 || timeoutLog < throttle {
		t.Error("waitSlotSemaphore timeout logging is not throttled by kSemaphoreTimeoutLogIntervalSeconds")
	}
	if strings.Contains(wait, "dispatch_semaphore_signal") {
		t.Error("waitSlotSemaphore must not signal a semaphore it failed to acquire")
	}
}

func TestDarwinEGLReleaseThreadIsResolvedAndCalledBeforeUnload(t *testing.T) {
	data, err := os.ReadFile("egl_darwin.c")
	if err != nil {
		t.Fatalf("failed to read egl_darwin.c: %v", err)
	}
	src := strings.ReplaceAll(string(data), "\r\n", "\n")

	if !strings.Contains(src, "typedef EGLBoolean (*PFNEGLRELEASETHREADPROC)(void);") {
		t.Error("egl_darwin.c is missing the PFNEGLRELEASETHREADPROC typedef")
	}
	if !strings.Contains(src, "static PFNEGLRELEASETHREADPROC pfn_eglReleaseThread = NULL;") {
		t.Error("egl_darwin.c is missing the pfn_eglReleaseThread pointer")
	}

	functionBody := func(t *testing.T, signature string) string {
		t.Helper()
		start := strings.Index(src, signature)
		if start < 0 {
			t.Fatalf("function %q not found", signature)
		}
		end := strings.Index(src[start:], "\n}\n")
		if end < 0 {
			t.Fatalf("closing brace for %q not found", signature)
		}
		return src[start : start+end]
	}

	load := functionBody(t, "static int load_egl_symbols(void *handle) {")
	if !strings.Contains(load, `dlsym(handle, "eglReleaseThread")`) {
		t.Error("load_egl_symbols does not resolve eglReleaseThread")
	}
	if strings.Contains(load, "pfn_eglReleaseThread == NULL") {
		t.Error("eglReleaseThread must be optional and must not fail initialization when missing")
	}

	clear := functionBody(t, "static void clear_egl_symbols(void) {")
	if !strings.Contains(clear, "pfn_eglReleaseThread = NULL;") {
		t.Error("clear_egl_symbols does not clear pfn_eglReleaseThread")
	}

	destroy := functionBody(t, "static void destroy_egl(void) {")
	if !strings.Contains(destroy, "if (pfn_eglReleaseThread != NULL)") {
		t.Error("destroy_egl does not null-check pfn_eglReleaseThread")
	}
	terminate := strings.Index(destroy, "pfn_eglTerminate(gDisplay);")
	releaseThread := strings.Index(destroy, "pfn_eglReleaseThread();")
	if releaseThread < 0 {
		t.Fatal("destroy_egl does not call eglReleaseThread")
	}
	if terminate < 0 || releaseThread < terminate {
		t.Error("destroy_egl must call eglReleaseThread after eglTerminate")
	}

	unload := functionBody(t, "static void unload_egl_library(void) {")
	clearIdx := strings.Index(unload, "clear_egl_symbols();")
	closeIdx := strings.Index(unload, "dlclose(gEGLLibrary);")
	if clearIdx < 0 || closeIdx < 0 || clearIdx > closeIdx {
		t.Error("unload_egl_library must clear EGL symbols before dlclose")
	}
	shutdown := functionBody(t, "void darwinEGLShutdown(void) {")
	destroyIdx := strings.Index(shutdown, "destroy_egl();")
	unloadIdx := strings.Index(shutdown, "unload_egl_library();")
	if destroyIdx < 0 || unloadIdx < 0 || destroyIdx > unloadIdx {
		t.Error("darwinEGLShutdown must destroy EGL (releasing the thread) before unloading libEGL")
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
