package video

import (
	"math"
	"testing"
)

func TestParseRateValidInput(t *testing.T) {
	tests := []struct {
		name string
		rate string
		want float64
	}{
		{name: "fraction", rate: "30000/1001", want: 30000.0 / 1001.0},
		{name: "integer", rate: "60", want: 60},
		{name: "decimal", rate: "29.97", want: 29.97},
		{name: "unit fraction", rate: "1/2", want: 0.5},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseRate(tt.rate)
			if math.Abs(got-tt.want) > 1e-9 {
				t.Errorf("parseRate(%q) = %v, want %v", tt.rate, got, tt.want)
			}
		})
	}
}

func TestParseRateRejectsNonFinite(t *testing.T) {
	tests := []struct {
		name string
		rate string
	}{
		{name: "zero divisor", rate: "0/0"},
		{name: "fps over zero", rate: "30/0"},
		{name: "one over zero", rate: "1/0"},
		{name: "nan", rate: "NaN"},
		{name: "positive infinity", rate: "Inf"},
		{name: "negative infinity", rate: "-Inf"},
		{name: "overflowing numerator", rate: "1e400/1"},
		{name: "overflowing denominator", rate: "30/1e400"},
		{name: "empty denominator", rate: "1/"},
		{name: "not a number", rate: "not-a-number"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseRate(tt.rate)
			if got != 0 {
				t.Errorf("parseRate(%q) = %v, want 0", tt.rate, got)
			}
			if math.IsNaN(got) || math.IsInf(got, 0) {
				t.Errorf("parseRate(%q) = %v, want a finite fallback", tt.rate, got)
			}
		})
	}
}

func TestMetadataFromProbeRejectsNoVideoStreams(t *testing.T) {
	tests := []struct {
		name string
		data *probeOutput
	}{
		{name: "nil output", data: nil},
		{name: "empty output", data: &probeOutput{}},
		{name: "format without streams", data: &probeOutput{Format: format{FormatName: "mp4", Duration: "10"}}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := metadataFromProbe(tt.data); got != nil {
				t.Errorf("metadataFromProbe() = %+v, want nil", got)
			}
		})
	}
}

func TestMetadataFromProbeFrameRateFallbacks(t *testing.T) {
	tests := []struct {
		name string
		avg  string
		r    string
		want float64
	}{
		{name: "min of valid rates", avg: "30000/1001", r: "60/1", want: 30000.0 / 1001.0},
		{name: "invalid avg uses valid r", avg: "0/0", r: "30/1", want: 30},
		{name: "invalid r uses valid avg", avg: "60/1", r: "0/0", want: 60},
		{name: "both zero over zero use defaults", avg: "0/0", r: "0/0", want: 1000},
		{name: "nan r uses default", avg: "60/1", r: "NaN", want: 60},
		{name: "infinite avg uses default", avg: "1/0", r: "30/1", want: 30},
		{name: "unset rates use defaults", avg: "", r: "", want: 1000},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := &probeOutput{Streams: []stream{{
				Width:        1280,
				Height:       720,
				PixFmt:       "yuv420p",
				AvgFramerate: tt.avg,
				Framerate:    tt.r,
				Duration:     "10",
			}}}

			got := metadataFromProbe(data)
			if got == nil {
				t.Fatal("metadataFromProbe() = nil, want metadata")
			}
			if math.IsNaN(got.FPS) || math.IsInf(got.FPS, 0) {
				t.Errorf("FPS = %v, want a finite value", got.FPS)
			}
			if math.Abs(got.FPS-tt.want) > 1e-9 {
				t.Errorf("FPS = %v, want %v", got.FPS, tt.want)
			}
		})
	}
}

func TestMetadataFromProbeParsesStreamFields(t *testing.T) {
	data := &probeOutput{
		Streams: []stream{{
			Width:        1920,
			Height:       1080,
			PixFmt:       "yuv420p",
			AvgFramerate: "30/1",
			Framerate:    "30/1",
		}},
		Format: format{FormatName: "mov,mp4,m4a,3gp,3g2,mj2", Duration: "12.5"},
	}

	got := metadataFromProbe(data)
	if got == nil {
		t.Fatal("metadataFromProbe() = nil, want metadata")
	}
	if got.Width != 1920 || got.Height != 1080 {
		t.Errorf("size = %dx%d, want 1920x1080", got.Width, got.Height)
	}
	if got.FPS != 30 {
		t.Errorf("FPS = %v, want 30", got.FPS)
	}
	if got.Duration != 12.5 {
		t.Errorf("Duration = %v, want 12.5", got.Duration)
	}
	if got.PixFmt != "yuv420p" {
		t.Errorf("PixFmt = %q, want yuv420p", got.PixFmt)
	}
	if !got.IsMOV {
		t.Error("IsMOV = false, want true")
	}
}
