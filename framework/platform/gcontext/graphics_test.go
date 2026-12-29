package gcontext

import (
	"strings"
	"testing"
)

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
