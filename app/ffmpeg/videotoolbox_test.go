package ffmpeg

import (
	"slices"
	"testing"
)

func TestVideoEncoderContainerArgs(t *testing.T) {
	tests := []struct {
		name      string
		encoder   string
		container string
		want      []string
	}{
		{
			name:      "hevc videotoolbox mp4",
			encoder:   "hevc_videotoolbox",
			container: "mp4",
			want:      []string{"-tag:v", "hvc1"},
		},
		{
			name:      "hevc videotoolbox case insensitive",
			encoder:   "HEVC_VideoToolbox",
			container: "MP4",
			want:      []string{"-tag:v", "hvc1"},
		},
		{
			name:      "hevc videotoolbox mkv",
			encoder:   "hevc_videotoolbox",
			container: "mkv",
		},
		{
			name:      "h264 videotoolbox mp4",
			encoder:   "h264_videotoolbox",
			container: "mp4",
		},
		{
			name:      "software hevc mp4",
			encoder:   "libx265",
			container: "mp4",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := videoEncoderContainerArgs(tc.encoder, tc.container)
			if !slices.Equal(got, tc.want) {
				t.Errorf("videoEncoderContainerArgs(%q, %q) = %v, want %v", tc.encoder, tc.container, got, tc.want)
			}
		})
	}
}

func TestResolveVideoOutputPixelFormat(t *testing.T) {
	tests := []struct {
		name        string
		encoder     string
		pixelFormat string
		want        string
	}{
		{
			name:        "h264 videotoolbox forces nv12 over yuv444p",
			encoder:     "h264_videotoolbox",
			pixelFormat: "yuv444p",
			want:        "nv12",
		},
		{
			name:        "h264 videotoolbox forces nv12 over yuv420p",
			encoder:     "h264_videotoolbox",
			pixelFormat: "yuv420p",
			want:        "nv12",
		},
		{
			name:        "hevc videotoolbox forces nv12 over yuv444p",
			encoder:     "hevc_videotoolbox",
			pixelFormat: "YUV444P",
			want:        "nv12",
		},
		{
			name:        "hevc videotoolbox forces nv12 over yuv420p",
			encoder:     "hevc_videotoolbox",
			pixelFormat: "yuv420p",
			want:        "nv12",
		},
		{
			name:        "uppercase videotoolbox encoder still forces nv12",
			encoder:     "HEVC_VideoToolbox",
			pixelFormat: "yuv444p",
			want:        "nv12",
		},
		{
			name:        "prores videotoolbox preserves configured pixel format",
			encoder:     "prores_videotoolbox",
			pixelFormat: "yuva444p10le",
			want:        "yuva444p10le",
		},
		{
			name:        "qsv forces nv12",
			encoder:     "h264_qsv",
			pixelFormat: "yuv444p",
			want:        "nv12",
		},
		{
			name:        "svt-av1 forces yuv420p",
			encoder:     "libsvtav1",
			pixelFormat: "yuv444p",
			want:        "yuv420p",
		},
		{
			name:        "software x264 keeps configured pixel format lowercased",
			encoder:     "libx264",
			pixelFormat: "YUV444P",
			want:        "yuv444p",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveVideoOutputPixelFormat(tc.encoder, tc.pixelFormat); got != tc.want {
				t.Errorf("resolveVideoOutputPixelFormat(%q, %q) = %q, want %q", tc.encoder, tc.pixelFormat, got, tc.want)
			}
		})
	}
}
