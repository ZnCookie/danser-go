package objects

import "testing"

func TestConstructorsBoundsAndSamples(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("constructor panicked: %v", r)
		}
	}()

	for _, n := range []int{0, 3, 4} {
		short := make([]string, n)
		for i := range short {
			short[i] = "0"
		}
		if obj := CreateObject(short); obj != nil {
			t.Errorf("CreateObject(%d fields) = %v, want nil", n, obj)
		}
		if c := NewCircle(short); c != nil {
			t.Errorf("NewCircle(%d fields) != nil", n)
		}
	}

	sliderShort := []string{"256", "192", "1000", "2", "0", "L|300:192", "1"}
	if s := NewSlider(sliderShort); s != nil {
		t.Error("NewSlider with 7 fields should be nil")
	}

	spinnerShort := []string{"256", "192", "1000", "8", "0"}
	if s := NewSpinner(spinnerShort); s != nil {
		t.Error("NewSpinner with 5 fields should be nil")
	}

	// Short hitSample without ':' must not panic.
	c := NewCircle([]string{"256", "192", "1000", "1", "0", "1"})
	if c == nil {
		t.Fatal("NewCircle returned nil")
	}
	if c.BasicHitSound.SampleSet != 1 || c.BasicHitSound.AdditionSet != 0 {
		t.Errorf("unexpected hit sound info: %+v", c.BasicHitSound)
	}

	s := NewSlider([]string{"256", "192", "1000", "2", "0", "L|300:192", "1", "100", "1", "2:1:5"})
	if s == nil {
		t.Fatal("NewSlider returned nil")
	}
}
