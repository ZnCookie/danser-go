package app

import "testing"

func TestStartupUsesDisplayDefaults(t *testing.T) {
	cases := []struct {
		name             string
		newSettings      bool
		fallbackSettings bool
		want             bool
	}{
		{"new settings", true, false, true},
		{"invalid file fallback", false, true, true},
		{"existing valid settings", false, false, false},
		{"new settings cannot also be fallback", true, true, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := startupUsesDisplayDefaults(tc.newSettings, tc.fallbackSettings); got != tc.want {
				t.Fatalf("startupUsesDisplayDefaults(%v, %v) = %v, want %v",
					tc.newSettings, tc.fallbackSettings, got, tc.want)
			}
		})
	}
}

func TestApplyReplayBeatmapOverride(t *testing.T) {
	cases := []struct {
		name      string
		replayMD5 string
		initMD5   string
		initID    int64
		wantMD5   string
		wantID    int64
	}{
		{
			name:      "replay with md5 overrides caller md5 and id",
			replayMD5: "replay-hash",
			initMD5:   "caller-hash",
			initID:    12345,
			wantMD5:   "replay-hash",
			wantID:    -1,
		},
		{
			name:      "replay with md5 overrides default id",
			replayMD5: "replay-hash",
			initMD5:   "",
			initID:    -1,
			wantMD5:   "replay-hash",
			wantID:    -1,
		},
		{
			name:      "empty replay md5 keeps caller md5 fallback",
			replayMD5: "",
			initMD5:   "caller-lazer-hash",
			initID:    -1,
			wantMD5:   "caller-lazer-hash",
			wantID:    -1,
		},
		{
			name:      "empty replay md5 keeps caller id when md5 empty",
			replayMD5: "",
			initMD5:   "",
			initID:    98765,
			wantMD5:   "",
			wantID:    98765,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			md5, id := tc.initMD5, tc.initID
			applyReplayBeatmapOverride(tc.replayMD5, &md5, &id)
			if md5 != tc.wantMD5 || id != tc.wantID {
				t.Fatalf("got md5=%q id=%d, want md5=%q id=%d", md5, id, tc.wantMD5, tc.wantID)
			}
		})
	}
}
