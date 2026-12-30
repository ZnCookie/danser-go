//go:build !darwin

package gcontext

import (
	"testing"

	"github.com/Zyko0/go-sdl3/sdl"
)

func TestPlatformWindowGraphicsFlagOthers(t *testing.T) {
	if got := platformWindowGraphicsFlag(); got != sdl.WINDOW_OPENGL {
		t.Fatalf("platformWindowGraphicsFlag() = %#x, want %#x", got, sdl.WINDOW_OPENGL)
	}
}
