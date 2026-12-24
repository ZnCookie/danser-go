package settings

import "testing"

func TestGraphicsSetDefaults(t *testing.T) {
	gr := initGraphics()
	gr.SetDefaults(1920, 1080)

	if gr.Width != 1920 || gr.Height != 1080 {
		t.Fatalf("fullscreen size = %dx%d, want 1920x1080", gr.Width, gr.Height)
	}
	if gr.WindowWidth != 1440 || gr.WindowHeight != 810 {
		t.Fatalf("window size = %dx%d, want 1440x810", gr.WindowWidth, gr.WindowHeight)
	}
}

func TestGraphicsSetDefaultsWithLogical(t *testing.T) {
	cases := []struct {
		name      string
		width     int64
		height    int64
		logicalW  int64
		logicalH  int64
		wantWinW  int64
		wantWinH  int64
	}{
		{
			name:     "100 percent scale",
			width:    1920,
			height:   1080,
			logicalW: 1920,
			logicalH: 1080,
			wantWinW: 1440,
			wantWinH: 810,
		},
		{
			name:     "150 percent fractional scaling",
			width:    2560,
			height:   1440,
			logicalW: 1707,
			logicalH: 960,
			wantWinW: 1280,
			wantWinH: 720,
		},
		{
			name:     "200 percent 4K scaling",
			width:    3840,
			height:   2160,
			logicalW: 1920,
			logicalH: 1080,
			wantWinW: 1440,
			wantWinH: 810,
		},
		{
			name:     "non-positive logical size falls back to physical",
			width:    2560,
			height:   1440,
			logicalW: 0,
			logicalH: -1,
			wantWinW: 1920,
			wantWinH: 1080,
		},
		{
			name:     "logical size larger than physical is clamped",
			width:    1920,
			height:   1080,
			logicalW: 2560,
			logicalH: 1440,
			wantWinW: 1440,
			wantWinH: 810,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gr := initGraphics()
			gr.SetDefaultsWithLogical(tc.width, tc.height, tc.logicalW, tc.logicalH)

			if gr.Width != tc.width || gr.Height != tc.height {
				t.Fatalf("fullscreen size = %dx%d, want %dx%d", gr.Width, gr.Height, tc.width, tc.height)
			}
			if gr.WindowWidth != tc.wantWinW || gr.WindowHeight != tc.wantWinH {
				t.Fatalf("window size = %dx%d, want %dx%d", gr.WindowWidth, gr.WindowHeight, tc.wantWinW, tc.wantWinH)
			}
		})
	}
}
