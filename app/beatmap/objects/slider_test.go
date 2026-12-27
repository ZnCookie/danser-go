package objects

import "testing"

func TestNewSliderRepeatCountValidation(t *testing.T) {
	tests := []struct {
		name        string
		repeat      string
		wantNil     bool
		wantRepeat  int
		wantSamples int
	}{
		{name: "negative", repeat: "-1", wantNil: true},
		{name: "large negative", repeat: "-1000", wantNil: true},
		{name: "zero", repeat: "0", wantNil: true},
		{name: "invalid", repeat: "not-a-number", wantNil: true},
		{name: "overflow", repeat: "99999999999999999999", wantNil: true},
		{name: "minimum", repeat: "1", wantRepeat: 1, wantSamples: 2},
		{name: "repeat", repeat: "2", wantRepeat: 2, wantSamples: 3},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := []string{"256", "192", "1000", "2", "0", "L|300:192", tt.repeat, "100", "1", "2:1:5"}

			var got *Slider
			func() {
				defer func() {
					if r := recover(); r != nil {
						t.Fatalf("NewSlider with repeat count %q panicked: %v", tt.repeat, r)
					}
				}()

				got = NewSlider(data)
			}()

			if tt.wantNil {
				if got != nil {
					t.Fatalf("NewSlider with repeat count %q = %+v, want nil", tt.repeat, got)
				}
				return
			}

			if got == nil {
				t.Fatalf("NewSlider with repeat count %q = nil, want slider", tt.repeat)
			}
			if got.RepeatCount != tt.wantRepeat {
				t.Errorf("RepeatCount = %d, want %d", got.RepeatCount, tt.wantRepeat)
			}
			if len(got.samples) != tt.wantSamples {
				t.Errorf("len(samples) = %d, want %d", len(got.samples), tt.wantSamples)
			}
			if len(got.sampleSets) != tt.wantSamples {
				t.Errorf("len(sampleSets) = %d, want %d", len(got.sampleSets), tt.wantSamples)
			}
			if len(got.additionSets) != tt.wantSamples {
				t.Errorf("len(additionSets) = %d, want %d", len(got.additionSets), tt.wantSamples)
			}
		})
	}
}

func TestNewSliderPixelLengthValidation(t *testing.T) {
	tests := []struct {
		name           string
		length         string
		wantNil        bool
		wantLength     float64
		useCurveLength bool
	}{
		{name: "NaN", length: "NaN", wantNil: true},
		{name: "positive infinity", length: "Inf", wantNil: true},
		{name: "negative infinity", length: "-Inf", wantNil: true},
		{name: "negative", length: "-1", wantNil: true},
		{name: "small negative", length: "-0.0001", wantNil: true},
		{name: "zero uses curve length", length: "0", useCurveLength: true},
		{name: "positive", length: "100", wantLength: 100},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := []string{"256", "192", "1000", "2", "0", "L|300:192", "1", tt.length, "1", "2:1:5"}

			var got *Slider
			func() {
				defer func() {
					if r := recover(); r != nil {
						t.Fatalf("NewSlider with pixel length %q panicked: %v", tt.length, r)
					}
				}()

				got = NewSlider(data)
			}()

			if tt.wantNil {
				if got != nil {
					t.Fatalf("NewSlider with pixel length %q = %+v, want nil", tt.length, got)
				}
				return
			}
			if got == nil {
				t.Fatalf("NewSlider with pixel length %q = nil, want slider", tt.length)
			}
			if tt.useCurveLength {
				want := float64(got.multiCurve.GetLength())
				if got.pixelLength != want || got.pixelLength <= 0 {
					t.Errorf("pixelLength = %v, want positive curve length %v", got.pixelLength, want)
				}
			} else if got.pixelLength != tt.wantLength {
				t.Errorf("pixelLength = %v, want %v", got.pixelLength, tt.wantLength)
			}
		})
	}
}
