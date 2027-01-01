package spinners

import (
	"testing"

	"github.com/wieku/danser-go/app/beatmap/difficulty"
	"github.com/wieku/danser-go/app/beatmap/objects"
	"github.com/wieku/danser-go/app/settings"
)

// An empty or null spinner list (for example from a hand-edited settings file
// or a repaired JSON null) must fall back to the default spinner instead of
// dividing by zero.
func TestSpinnerMoversHandleEmptySpinnerList(t *testing.T) {
	orig := settings.CursorDance.Spinners
	t.Cleanup(func() { settings.CursorDance.Spinners = orig })

	cases := []struct {
		name string
		set  func()
	}{
		{"empty", func() { settings.CursorDance.Spinners = orig[:0] }},
		{"nil", func() { settings.CursorDance.Spinners = nil }},
	}

	for _, tc := range cases {
		for _, moverName := range []string{"heart", "triangle", "square", "cube", "circle"} {
			t.Run(tc.name+"/"+moverName, func(t *testing.T) {
				tc.set()

				mover := GetMoverByName(moverName)
				mover.Init(0, 1000, 0, 1)
				_ = mover.GetPositionAt(500)
			})
		}

		t.Run(tc.name+"/DanceSpinner", func(t *testing.T) {
			tc.set()

			obj := objects.NewSpinner([]string{"256", "192", "1000", "0", "0", "2000"})
			if obj == nil {
				t.Fatal("failed to build the test spinner")
			}

			spinner := NewSpinner(obj, difficulty.NewDifficulty(1, 1, 1, 1), GetMoverCtorByName("circle"), 0)
			if spinner == nil {
				t.Fatal("NewSpinner returned nil")
			}
			if got := spinner.GetPartLen(); got <= 0 {
				t.Fatalf("GetPartLen() = %v, want a positive length", got)
			}
		})
	}
}
