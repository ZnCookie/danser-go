package viewport

import "github.com/go-gl/gl/v3.3-core/gl"

var viewportStack [][4]int32
var scissorStack [][4]int32

// currentViewport and currentScissor cache the GL viewport/scissor state to avoid
// glGetIntegerv round-trips on every Push. This cache is only valid if ALL viewport
// and scissor changes go through this package: direct gl.Viewport/gl.Scissor calls
// elsewhere will desync it. ClearStack invalidates the cache so the next Push
// re-reads the actual GL state.
var (
	currentViewport [4]int32
	currentScissor  [4]int32
	initialised     bool
)

func initState() {
	if initialised {
		return
	}

	gl.GetIntegerv(gl.VIEWPORT, &currentViewport[0])
	gl.GetIntegerv(gl.SCISSOR_BOX, &currentScissor[0])

	initialised = true
}

func Push(width, height int) {
	PushPos(0, 0, width, height)
}

func PushPos(x, y, width, height int) {
	if width < 0 {
		width = 0
	}
	if height < 0 {
		height = 0
	}

	initState()

	viewportStack = append(viewportStack, currentViewport)
	currentViewport = [4]int32{int32(x), int32(y), int32(width), int32(height)}

	gl.Viewport(currentViewport[0], currentViewport[1], currentViewport[2], currentViewport[3])

	PushScissorPos(x, y, width, height)
}

func PushScissor(width, height int) {
	PushScissorPos(0, 0, width, height)
}

func PushScissorPos(x, y, width, height int) {
	if width < 0 {
		width = 0
	}
	if height < 0 {
		height = 0
	}

	initState()

	scissorStack = append(scissorStack, currentScissor)
	currentScissor = [4]int32{int32(x), int32(y), int32(width), int32(height)}

	gl.Scissor(currentScissor[0], currentScissor[1], currentScissor[2], currentScissor[3])
}

func PopScissor() {
	scissor := scissorStack[len(scissorStack)-1]
	scissorStack = scissorStack[:len(scissorStack)-1]

	currentScissor = scissor

	gl.Scissor(scissor[0], scissor[1], scissor[2], scissor[3])
}

func Pop() {
	PopScissor()

	viewport := viewportStack[len(viewportStack)-1]
	viewportStack = viewportStack[:len(viewportStack)-1]

	currentViewport = viewport

	gl.Viewport(viewport[0], viewport[1], viewport[2], viewport[3])
}

// ClearStack resets both stacks and invalidates the cached GL state.
// It must only be called at a frame boundary, when no Push/PushScissor is outstanding.
func ClearStack() {
	viewportStack = viewportStack[:0]
	scissorStack = scissorStack[:0]
	initialised = false
}
