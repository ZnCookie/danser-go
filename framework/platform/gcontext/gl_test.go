package gcontext

import (
	"reflect"
	"strings"
	"testing"

	"github.com/go-gl/gl/v3.3-core/gl"
)

func TestQueryGLExtensions(t *testing.T) {
	names := []string{"GL_ARB_direct_state_access", "", "GL_ARB_texture_storage"}
	var gotPname uint32
	var gotIndices []uint32

	list, set := queryGLExtensions(
		func(pname uint32, data *int32) {
			gotPname = pname
			*data = int32(len(names))
		},
		func(name uint32, index uint32) string {
			if name != gl.EXTENSIONS {
				t.Errorf("getStringi name = %#x, want %#x", name, gl.EXTENSIONS)
			}
			gotIndices = append(gotIndices, index)
			return names[index]
		},
	)

	if gotPname != gl.NUM_EXTENSIONS {
		t.Errorf("getIntegerv pname = %#x, want %#x", gotPname, gl.NUM_EXTENSIONS)
	}
	if !reflect.DeepEqual(gotIndices, []uint32{0, 1, 2}) {
		t.Errorf("getStringi indices = %v, want [0 1 2]", gotIndices)
	}
	if want := []string{"GL_ARB_direct_state_access", "GL_ARB_texture_storage"}; !reflect.DeepEqual(list, want) {
		t.Errorf("names = %v, want %v", list, want)
	}
	if len(set) != 2 {
		t.Errorf("len(set) = %d, want 2", len(set))
	}
	if !hasExtension(set, "GL_ARB_direct_state_access") || !hasExtension(set, "GL_ARB_texture_storage") {
		t.Errorf("set %v is missing queried extensions", set)
	}
	if hasExtension(set, "GL_ARB_not_present") {
		t.Error("hasExtension() = true for an extension that was not reported")
	}
}

func TestQueryGLExtensionsEmpty(t *testing.T) {
	for _, count := range []int32{0, -1} {
		list, set := queryGLExtensions(
			func(_ uint32, data *int32) {
				*data = count
			},
			func(_ uint32, _ uint32) string {
				t.Fatal("getStringi must not be called without extensions")
				return ""
			},
		)

		if list != nil {
			t.Errorf("count %d: names = %v, want nil", count, list)
		}
		if len(set) != 0 {
			t.Errorf("count %d: len(set) = %d, want 0", count, len(set))
		}
	}
}

func TestExtensionCheck(t *testing.T) {
	required := []string{
		"GL_ARB_direct_state_access",
		"GL_ARB_texture_storage",
		"GL_ARB_vertex_attrib_binding",
	}

	t.Run("all required and additional extensions present", func(t *testing.T) {
		set := make(map[string]struct{})
		for _, ext := range append(append([]string(nil), required...), "GL_ARB_custom_extension") {
			set[ext] = struct{}{}
		}

		if err := extensionCheck(set, []string{"GL_ARB_custom_extension"}); err != nil {
			t.Fatalf("extensionCheck() error = %v, want nil", err)
		}
	})

	t.Run("missing extensions are reported", func(t *testing.T) {
		set := map[string]struct{}{
			"GL_ARB_direct_state_access": {},
		}

		err := extensionCheck(set, []string{"GL_ARB_custom_extension"})
		if err == nil {
			t.Fatal("extensionCheck() error = nil, want missing extension error")
		}

		for _, want := range []string{
			"GL_ARB_texture_storage",
			"GL_ARB_vertex_attrib_binding",
			"GL_ARB_custom_extension",
		} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q does not mention missing extension %q", err.Error(), want)
			}
		}
		if strings.Contains(err.Error(), "GL_ARB_direct_state_access") {
			t.Errorf("error %q mentions a supported extension", err.Error())
		}
	})
}
