package settings

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestVideoToolboxH264GenerateFFmpegArgs(t *testing.T) {
	tests := []struct {
		name     string
		settings h264VideoToolboxSettings
		want     []string
		wantErr  bool
	}{
		{
			name:     "constant quality with auto profile",
			settings: h264VideoToolboxSettings{RateControl: "cq", Quality: 60, Profile: "auto"},
			want:     []string{"-q:v", "60"},
		},
		{
			name:     "average bitrate with profile",
			settings: h264VideoToolboxSettings{RateControl: "abr", Bitrate: "10M", Profile: "high"},
			want:     []string{"-b:v", "10M", "-profile:v", "high"},
		},
		{
			name:     "constant bitrate with empty profile",
			settings: h264VideoToolboxSettings{RateControl: "cbr", Bitrate: "8M"},
			want:     []string{"-b:v", "8M", "-constant_bit_rate", "1"},
		},
		{
			name:     "average bitrate with empty bitrate",
			settings: h264VideoToolboxSettings{RateControl: "abr"},
			wantErr:  true,
		},
		{
			name:     "constant bitrate with blank bitrate",
			settings: h264VideoToolboxSettings{RateControl: "cbr", Bitrate: "   "},
			wantErr:  true,
		},
		{
			name:     "rate control and bitrate are trimmed",
			settings: h264VideoToolboxSettings{RateControl: " ABR ", Bitrate: " 10M "},
			want:     []string{"-b:v", "10M"},
		},
		{
			name:     "constant bitrate is trimmed",
			settings: h264VideoToolboxSettings{RateControl: " cbr ", Bitrate: " 8M "},
			want:     []string{"-b:v", "8M", "-constant_bit_rate", "1"},
		},
		{
			name:     "additional options appended",
			settings: h264VideoToolboxSettings{RateControl: "cq", Quality: 50, Profile: "constrained_high", AdditionalOptions: "-allow_sw 1"},
			want:     []string{"-q:v", "50", "-profile:v", "constrained_high", "-allow_sw", "1"},
		},
		{
			name:     "quality below range",
			settings: h264VideoToolboxSettings{RateControl: "cq", Quality: 0},
			wantErr:  true,
		},
		{
			name:     "quality above range",
			settings: h264VideoToolboxSettings{RateControl: "cq", Quality: 101},
			wantErr:  true,
		},
		{
			name:     "invalid rate control",
			settings: h264VideoToolboxSettings{RateControl: "crf", Quality: 60},
			wantErr:  true,
		},
		{
			name:     "invalid profile",
			settings: h264VideoToolboxSettings{RateControl: "cq", Quality: 60, Profile: "main10"},
			wantErr:  true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.settings.GenerateFFmpegArgs()
			if tc.wantErr {
				if err == nil {
					t.Fatalf("GenerateFFmpegArgs() = %v, want error", got)
				}
				return
			}

			if err != nil {
				t.Fatalf("GenerateFFmpegArgs() error: %v", err)
			}

			if !slices.Equal(got, tc.want) {
				t.Errorf("GenerateFFmpegArgs() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestVideoToolboxHEVCGenerateFFmpegArgs(t *testing.T) {
	tests := []struct {
		name     string
		settings hevcVideoToolboxSettings
		want     []string
		wantErr  bool
	}{
		{
			name:     "constant quality with auto profile",
			settings: hevcVideoToolboxSettings{RateControl: "cq", Quality: 65, Profile: "auto"},
			want:     []string{"-q:v", "65"},
		},
		{
			name:     "constant bitrate with main profile",
			settings: hevcVideoToolboxSettings{RateControl: "cbr", Bitrate: "12M", Profile: "main"},
			want:     []string{"-b:v", "12M", "-constant_bit_rate", "1", "-profile:v", "main"},
		},
		{
			name:     "average bitrate with additional options",
			settings: hevcVideoToolboxSettings{RateControl: "abr", Bitrate: "20M", AdditionalOptions: "-realtime 0"},
			want:     []string{"-b:v", "20M", "-realtime", "0"},
		},
		{
			name:     "average bitrate with empty bitrate",
			settings: hevcVideoToolboxSettings{RateControl: "abr"},
			wantErr:  true,
		},
		{
			name:     "constant bitrate with blank bitrate",
			settings: hevcVideoToolboxSettings{RateControl: "cbr", Bitrate: " \t "},
			wantErr:  true,
		},
		{
			name:     "rate control and bitrate are trimmed",
			settings: hevcVideoToolboxSettings{RateControl: " CBR ", Bitrate: " 12M "},
			want:     []string{"-b:v", "12M", "-constant_bit_rate", "1"},
		},
		{
			name:     "main10 profile rejected for 8-bit output",
			settings: hevcVideoToolboxSettings{RateControl: "cq", Quality: 65, Profile: "main10"},
			wantErr:  true,
		},
		{
			name:     "invalid rate control",
			settings: hevcVideoToolboxSettings{RateControl: "cqp", Quality: 65},
			wantErr:  true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.settings.GenerateFFmpegArgs()
			if tc.wantErr {
				if err == nil {
					t.Fatalf("GenerateFFmpegArgs() = %v, want error", got)
				}
				return
			}

			if err != nil {
				t.Fatalf("GenerateFFmpegArgs() error: %v", err)
			}

			if !slices.Equal(got, tc.want) {
				t.Errorf("GenerateFFmpegArgs() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRecordingGetEncoderOptionsVideoToolbox(t *testing.T) {
	rec := initRecording()

	rec.Encoder = "h264_videotoolbox"
	if got := rec.GetEncoderOptions(); got != rec.H264VideoToolboxSettings {
		t.Errorf("h264_videotoolbox options = %T, want H264VideoToolboxSettings", got)
	}

	rec.Encoder = "HEVC_VideoToolbox"
	if got := rec.GetEncoderOptions(); got != rec.HEVCVideoToolboxSettings {
		t.Errorf("hevc_videotoolbox options = %T, want HEVCVideoToolboxSettings", got)
	}
}

func TestVideoToolboxEncoderCombo(t *testing.T) {
	field, ok := reflect.TypeOf(recording{}).FieldByName("Encoder")
	if !ok {
		t.Fatal("recording has no Encoder field")
	}

	combo := strings.Split(field.Tag.Get("combo"), ",")

	for _, want := range []string{"h264_videotoolbox|VideoToolbox H.264 (AVC)", "hevc_videotoolbox|VideoToolbox H.265 (HEVC)"} {
		if !slices.Contains(combo, want) {
			t.Errorf("Encoder combo %q missing %q", combo, want)
		}
	}
}

func TestVideoToolboxPixelFormatShowIf(t *testing.T) {
	field, ok := reflect.TypeOf(recording{}).FieldByName("PixelFormat")
	if !ok {
		t.Fatal("recording has no PixelFormat field")
	}

	showIf := field.Tag.Get("showif")
	parts := strings.SplitN(showIf, "=", 2)
	if len(parts) != 2 || parts[0] != "Encoder" {
		t.Fatalf("PixelFormat showif = %q, want Encoder=...", showIf)
	}

	conditions := strings.Split(parts[1], ",")
	for _, encoder := range []string{"h264_videotoolbox", "hevc_videotoolbox"} {
		if !slices.Contains(conditions, "!"+encoder) {
			t.Errorf("PixelFormat showif %q does not hide for %s", showIf, encoder)
		}
	}
}

func TestVideoToolboxDefaultSettings(t *testing.T) {
	rec := initRecording()

	if rec.H264VideoToolboxSettings == nil {
		t.Fatal("H264VideoToolboxSettings default is nil")
	}
	if rec.HEVCVideoToolboxSettings == nil {
		t.Fatal("HEVCVideoToolboxSettings default is nil")
	}

	for name, opts := range map[string]EncoderOptions{
		"h264_videotoolbox": rec.H264VideoToolboxSettings,
		"hevc_videotoolbox": rec.HEVCVideoToolboxSettings,
	} {
		if _, err := opts.GenerateFFmpegArgs(); err != nil {
			t.Errorf("default %s settings do not generate valid args: %v", name, err)
		}
	}
}

func TestLoadConfigVideoToolboxSettings(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	data := `{"Recording":{"Encoder":"hevc_videotoolbox","hevc_videotoolbox":{"RateControl":"abr","Bitrate":"20M","Quality":70,"Profile":"main","AdditionalOptions":"-allow_sw 1"}}}`

	if err := os.WriteFile(configPath, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}

	file, err := os.Open(configPath)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	cfg, err := LoadConfig(file)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}

	if cfg.Recording.Encoder != "hevc_videotoolbox" {
		t.Errorf("Encoder = %q, want hevc_videotoolbox", cfg.Recording.Encoder)
	}

	vt := cfg.Recording.HEVCVideoToolboxSettings
	if vt == nil {
		t.Fatal("HEVCVideoToolboxSettings is nil")
	}
	if vt.RateControl != "abr" || vt.Bitrate != "20M" || vt.Quality != 70 || vt.Profile != "main" || vt.AdditionalOptions != "-allow_sw 1" {
		t.Errorf("HEVCVideoToolboxSettings = %+v, want loaded values", *vt)
	}
	if cfg.Recording.H264VideoToolboxSettings == nil {
		t.Error("H264VideoToolboxSettings default was not preserved")
	}
}
