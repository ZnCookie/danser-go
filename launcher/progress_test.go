package launcher

import (
	"math"
	"testing"
)

func TestParseRecordProgressLine(t *testing.T) {
	t.Run("valid lines", func(t *testing.T) {
		cases := []struct {
			name         string
			line         string
			wantStatus   string
			wantProgress float32
			wantSpeedTxt string
			wantSpeedVal float64
			wantETA      string
		}{
			{
				name:         "standard log with timestamp",
				line:         "2026/12/24 22:00:00 Progress: 45%, Speed: 2.34x, ETA: 0:15",
				wantStatus:   "45%",
				wantProgress: 0.45,
				wantSpeedTxt: "2.34x",
				wantSpeedVal: 2.34,
				wantETA:      "0:15",
			},
			{
				name:         "multi-hour ETA keeps all colons",
				line:         "Progress: 100%, Speed: 0.75x, ETA: 1:02:03",
				wantStatus:   "100%",
				wantProgress: 1.0,
				wantSpeedTxt: "0.75x",
				wantSpeedVal: 0.75,
				wantETA:      "1:02:03",
			},
			{
				name:         "zero percent",
				line:         "Progress: 0%, Speed: 1.00x, ETA: 0:00",
				wantStatus:   "0%",
				wantProgress: 0.0,
				wantSpeedTxt: "1.00x",
				wantSpeedVal: 1.0,
				wantETA:      "0:00",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				status, progress, speedTxt, speedVal, eta, ok := parseRecordProgressLine(tc.line)
				if !ok {
					t.Fatalf("parseRecordProgressLine(%q) = ok=false, want true", tc.line)
				}
				if status != tc.wantStatus {
					t.Errorf("status = %q, want %q", status, tc.wantStatus)
				}
				if math.Abs(float64(progress-tc.wantProgress)) > 1e-6 {
					t.Errorf("progress = %v, want %v", progress, tc.wantProgress)
				}
				if speedTxt != tc.wantSpeedTxt {
					t.Errorf("speedTxt = %q, want %q", speedTxt, tc.wantSpeedTxt)
				}
				if math.Abs(speedVal-tc.wantSpeedVal) > 1e-9 {
					t.Errorf("speedVal = %v, want %v", speedVal, tc.wantSpeedVal)
				}
				if eta != tc.wantETA {
					t.Errorf("eta = %q, want %q", eta, tc.wantETA)
				}
			})
		}
	})

	t.Run("malformed or unrelated lines do not panic and return false", func(t *testing.T) {
		badLines := []string{
			"",
			"Progress",
			"Progress:",
			"Progress: 50%",
			"Progress: 50%, Speed: 2.00x",
			"Progress: 50%, Speed:, ETA: 0:10",
			"Progress: %, Speed: 2.00x, ETA: 0:10",
			"Progress: 50, Speed: 2.00x, ETA: 0:10",
			"Progress: 50%, Speed: 2.00, ETA: 0:10",
			"Progress: 50%, Speed: x, ETA: 0:10",
			"Progress: 50%, Speed: 2.00x, ETA:",
			"Progress: 50%, Speed: 2.00x, ETA",
			"Progress: abc%, Speed: 2.00x, ETA: 0:10",
			"Progress: 50%, Speed: abcx, ETA: 0:10",
			"Progress: 50%, Other: 2.00x, ETA: 0:10",
			"Progress: 50%, Speed: 2.00x, Other: 0:10",
			"[ffmpeg] Progress report without commas",
			"Downloading Progress: 100%, done, ok",
		}

		for _, line := range badLines {
			if _, _, _, _, _, ok := parseRecordProgressLine(line); ok {
				t.Errorf("parseRecordProgressLine(%q) = ok=true, want false", line)
			}
		}
	})
}
