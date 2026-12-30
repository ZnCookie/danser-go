//go:build !darwin

package gcontext

import "github.com/go-gl/gl/v3.3-core/gl"

func initGL() error {
	return gl.Init()
}
