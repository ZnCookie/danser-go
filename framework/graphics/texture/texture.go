package texture

import (
	"runtime"
	"unsafe"

	"github.com/go-gl/gl/v3.3-core/gl"

	"github.com/wieku/danser-go/framework/graphics/hacks"
	color2 "github.com/wieku/danser-go/framework/math/color"
)

type Filter int32

var Filtering = struct {
	Nearest,
	Linear,
	MipMap,
	MipMapNearestNearest,
	MipMapLinearNearest,
	MipMapNearestLinear,
	MipMapLinearLinear Filter
}{gl.NEAREST, gl.LINEAR, gl.LINEAR_MIPMAP_LINEAR, gl.NEAREST_MIPMAP_NEAREST, gl.LINEAR_MIPMAP_NEAREST, gl.NEAREST_MIPMAP_LINEAR, gl.LINEAR_MIPMAP_LINEAR}

type Texture interface {
	GetID() uint32
	GetWidth() int32
	GetHeight() int32
	GetRegion() TextureRegion
	GetLayers() int32
	SetFiltering(min, mag Filter)
	Bind(loc uint)
	GetLocation() uint
	Dispose()
}

type TextureRegion struct {
	Texture        Texture
	U1, U2, V1, V2 float32
	Width, Height  float32
	Layer          int32
}

type textureStore struct {
	id                             uint32
	binding                        uint
	layers, width, height, mipmaps int32
	format                         Format
	min, mag                       Filter
	disposed                       bool
}

func newStore(layerNum, width, height int, format Format, mipmaps int) *textureStore {
	store := new(textureStore)

	gl.CreateTextures(gl.TEXTURE_2D_ARRAY, 1, &store.id)

	store.layers = int32(layerNum)
	store.width = int32(width)
	store.height = int32(height)
	store.format = format

	if mipmaps < 1 {
		mipmaps = 1
	}
	store.mipmaps = int32(mipmaps)

	gl.TextureStorage3D(store.id, store.mipmaps, format.InternalFormat(), store.width, store.height, store.layers)
	gl.TextureParameteri(store.id, gl.TEXTURE_BASE_LEVEL, 0)
	gl.TextureParameteri(store.id, gl.TEXTURE_MAX_LEVEL, store.mipmaps-1)
	gl.TextureParameteri(store.id, gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE)
	gl.TextureParameteri(store.id, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE)

	if mipmaps > 1 {
		store.SetFiltering(Filtering.MipMap, Filtering.Linear)
	} else {
		store.SetFiltering(Filtering.Linear, Filtering.Linear)
	}

	return store
}

func (store *textureStore) SetData(x, y, width, height, layer int, data []uint8, generateMipmaps bool) {
	if len(data) != width*height*store.format.Size() {
		panic("Wrong number of pixels given!")
	}

	amdHack := store.binding == 0 && hacks.IsOldAMD

	if amdHack {
		gl.BindTextureUnit(11, store.id)
	}

	gl.TextureSubImage3D(store.id, 0, int32(x), int32(y), int32(layer), int32(width), int32(height), 1, store.format.Format(), store.format.Type(), gl.Ptr(data))

	if amdHack {
		gl.BindTextureUnit(uint32(store.binding), store.id)
	}

	if store.mipmaps > 1 && generateMipmaps {
		gl.GenerateTextureMipmap(store.id)
	}
}

func (store *textureStore) SetDataBuf(x, y, width, height, layer int, rowWidth int, ptr uintptr, generateMipmaps bool) {
	amdHack := store.binding == 0 && hacks.IsOldAMD

	if amdHack {
		gl.BindTextureUnit(11, store.id)
	}

	gl.PixelStorei(gl.UNPACK_ROW_LENGTH, int32(rowWidth))

	gl.TextureSubImage3D(store.id, 0, int32(x), int32(y), int32(layer), int32(width), int32(height), 1, store.format.Format(), store.format.Type(), gl.Ptr(ptr))

	gl.PixelStorei(gl.UNPACK_ROW_LENGTH, 0)

	if amdHack {
		gl.BindTextureUnit(uint32(store.binding), store.id)
	}

	if store.mipmaps > 1 && generateMipmaps {
		gl.GenerateTextureMipmap(store.id)
	}
}

func (store *textureStore) Bind(loc uint) {
	store.binding = loc

	gl.BindTextureUnit(uint32(loc), store.id)
}

func (store *textureStore) uploadAllLayers(ptr unsafe.Pointer) {
	var prevAlignment int32
	gl.GetIntegerv(gl.UNPACK_ALIGNMENT, &prevAlignment)
	if prevAlignment != 1 {
		gl.PixelStorei(gl.UNPACK_ALIGNMENT, 1)
	}

	amdHack := store.binding == 0 && hacks.IsOldAMD
	rebindUnit0 := false
	if amdHack {
		var prevTex0 int32
		gl.GetIntegeri_v(gl.TEXTURE_BINDING_2D_ARRAY, 0, &prevTex0)
		rebindUnit0 = uint32(prevTex0) == store.id
		gl.BindTextureUnit(11, store.id)
	}

	for layer := int32(0); layer < store.layers; layer++ {
		gl.TextureSubImage3D(store.id, 0, 0, 0, layer, store.width, store.height, 1, store.format.Format(), store.format.Type(), ptr)
	}

	if rebindUnit0 {
		gl.BindTextureUnit(0, store.id)
	}

	if prevAlignment != 1 {
		gl.PixelStorei(gl.UNPACK_ALIGNMENT, prevAlignment)
	}
}

func (store *textureStore) Clear() {
	if hacks.HasClearTexture {
		gl.ClearTexImage(store.id, 0, store.format.Format(), store.format.Type(), gl.Ptr(nil))
		return
	}

	if store.width <= 0 || store.height <= 0 || store.layers <= 0 {
		return
	}

	bytesPerComponent := 1
	if store.format.Type() == gl.FLOAT {
		bytesPerComponent = 4
	}

	data := make([]uint8, int(store.width)*int(store.height)*store.format.Size()*bytesPerComponent)
	store.uploadAllLayers(gl.Ptr(data))
	runtime.KeepAlive(data)
}

func (store *textureStore) ClearColor(clearColor color2.Color) {
	if hacks.HasClearTexture {
		clr := clearColor.ToIntArray()

		gl.ClearTexImage(store.id, 0, store.format.Format(), store.format.Type(), gl.Ptr(&clr[0]))
		return
	}

	if store.width <= 0 || store.height <= 0 || store.layers <= 0 {
		return
	}

	if clearColor == (color2.Color{}) {
		store.Clear()
		return
	}

	pixelCount := int(store.width) * int(store.height)
	channels := store.format.Size()

	if store.format.Type() == gl.FLOAT {
		data := make([]float32, pixelCount*channels)
		src := [4]float32{clearColor.R, clearColor.G, clearColor.B, clearColor.A}
		copy(data[:channels], src[:channels])

		for filled := channels; filled < len(data); filled *= 2 {
			copy(data[filled:], data[:filled])
		}

		store.uploadAllLayers(gl.Ptr(data))
		runtime.KeepAlive(data)
		return
	}

	clr := clearColor.ToIntArray()
	var pixel [4]uint8
	switch store.format {
	case BGR:
		pixel[0], pixel[1], pixel[2] = clr[2], clr[1], clr[0]
	case BGRA:
		pixel[0], pixel[1], pixel[2], pixel[3] = clr[2], clr[1], clr[0], clr[3]
	default:
		copy(pixel[:], clr)
	}

	data := make([]uint8, pixelCount*channels)
	copy(data[:channels], pixel[:channels])

	for filled := channels; filled < len(data); filled *= 2 {
		copy(data[filled:], data[:filled])
	}

	store.uploadAllLayers(gl.Ptr(data))
	runtime.KeepAlive(data)
}

func (store *textureStore) SetFiltering(min, mag Filter) {
	store.min = min
	store.mag = mag

	gl.TextureParameteri(store.id, gl.TEXTURE_MIN_FILTER, int32(min))
	gl.TextureParameteri(store.id, gl.TEXTURE_MAG_FILTER, int32(mag))
}

func (store *textureStore) Dispose() {
	if !store.disposed {
		gl.DeleteTextures(1, &store.id)
	}

	store.disposed = true
}
