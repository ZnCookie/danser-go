//go:build darwin

package gcontext

import "github.com/go-gl/gl/v3.3-core/gl"

// initGL initializes the OpenGL bindings. go-gl's default darwin loader uses
// dlsym(RTLD_DEFAULT, ...), which resolves Apple's native OpenGL 4.1 instead
// of Mesa Zink, so resolve entry points through the loaded Mesa libEGL.dylib.
func initGL() error {
	return gl.InitWithProcAddrFunc(darwinEGLProcAddress)
}
