package utils

import "testing"

func TestParseAndCompareVersion(t *testing.T) {
	ordered := []string{
		"0.0.0-s0",
		"0.0.0",
		"0.0.1000",
		"0.0.4095",
		"0.1.0",
		"0.6.7-s12",
		"0.6.7",
		"0.12.0-s1",
		"0.12.0",
		"0.12.0.1-s1",
		"0.12.0.1",
		"0.12.0.2",
		"0.12.1-s0",
		"0.12.1-s9999",
		"0.12.1-s10000",
		"0.12.1-s32766",
		"0.12.1",
		"0.12.1.1",
		"1.0.0",
		"4095.4095.4095.4095",
	}

	for i := 0; i < len(ordered); i++ {
		vi, err := parseVersion(ordered[i])
		if err != nil {
			t.Fatalf("parseVersion(%q) unexpected error: %v", ordered[i], err)
		}
		if vi.compare(vi) != 0 {
			t.Errorf("%q should compare equal to itself", ordered[i])
		}
		ti := TransformVersion(ordered[i])
		if ti == 0 {
			t.Errorf("TransformVersion(%q) = 0, want non-zero", ordered[i])
		}
		for j := i + 1; j < len(ordered); j++ {
			vj, err := parseVersion(ordered[j])
			if err != nil {
				t.Fatalf("parseVersion(%q) unexpected error: %v", ordered[j], err)
			}
			if vi.compare(vj) >= 0 {
				t.Errorf("expected %q < %q, got compare=%d", ordered[i], ordered[j], vi.compare(vj))
			}
			if vj.compare(vi) <= 0 {
				t.Errorf("expected %q > %q, got compare=%d", ordered[j], ordered[i], vj.compare(vi))
			}
			tj := TransformVersion(ordered[j])
			if ti >= tj {
				t.Errorf("expected TransformVersion(%q) (%d) < TransformVersion(%q) (%d)", ordered[i], ti, ordered[j], tj)
			}
		}
	}

	equalPairs := [][2]string{
		{"0.12.0", "0.12.0.0"},
		{"0.12.0.1", "v0.12.0.1"},
		{"0.4.1b", "0.4.1"},
		{"0.6.7-s12", "0.6.7-snapshot12"},
		{"0.12.1-dev", "0.12.1"},
		{"0.12.1-dev-abc1234", "0.12.1"},
		{"0.12.1-s10000", "0.12.1-snapshot10000"},
	}
	for _, pair := range equalPairs {
		a, err := parseVersion(pair[0])
		if err != nil {
			t.Fatalf("parseVersion(%q) unexpected error: %v", pair[0], err)
		}
		b, err := parseVersion(pair[1])
		if err != nil {
			t.Fatalf("parseVersion(%q) unexpected error: %v", pair[1], err)
		}
		if a.compare(b) != 0 {
			t.Errorf("expected %q == %q, got compare=%d", pair[0], pair[1], a.compare(b))
		}
		ta, tb := TransformVersion(pair[0]), TransformVersion(pair[1])
		if ta == 0 || ta != tb {
			t.Errorf("expected TransformVersion(%q) (%d) == TransformVersion(%q) (%d) != 0", pair[0], ta, pair[1], tb)
		}
	}

	invalid := []string{
		"",
		"invalid",
		"1.2.3.4.5",
		"0.12.x",
		"0.0.4096",
		"4096.0.0",
		"0.0.0.4096",
		"0.0.70000",
		"0.12.1-",
		"0.12.1-s",
		"0.12.1-s+1",
		"0.12.1-s1a",
		"0.12.1-s1-extra",
		"0.12.1-s32767",
		"0.12.1-s99999",
		"0.12.1-snapshot",
		"0.12.1-snapshot32767",
		"0.12.1-snapshotabc",
		"0.12.1-rc1",
		"0.12.1-beta1",
		"0.12.1-zh",
		"0.12.1-stable",
		"0.12.1-device",
		"0.12.1-developer",
		"0.12.1-dev1",
	}
	for _, in := range invalid {
		if _, err := parseVersion(in); err == nil {
			t.Errorf("parseVersion(%q) expected error, got nil", in)
		}
		if got := TransformVersion(in); got != 0 {
			t.Errorf("TransformVersion(%q) = %d, want 0", in, got)
		}
	}
}

func TestClassifyUpdate(t *testing.T) {
	const (
		latestURL   = "https://github.com/ZnCookie/danser-go/releases/tag/v0.12.0"
		releasesURL = "https://github.com/ZnCookie/danser-go/releases"
	)

	cases := []struct {
		name       string
		current    string
		latestTag  string
		wantStatus UpdateStatus
		wantURL    string
		wantErr    bool
	}{
		{
			name:       "short snapshot ahead of release",
			current:    "0.12.0-s12",
			latestTag:  "0.11.9",
			wantStatus: Snapshot,
			wantURL:    releasesURL,
		},
		{
			name:       "long snapshot ahead of release",
			current:    "0.12.0-snapshot12",
			latestTag:  "0.11.9",
			wantStatus: Snapshot,
			wantURL:    releasesURL,
		},
		{
			name:       "short snapshot equal to snapshot tag",
			current:    "0.12.0-s12",
			latestTag:  "0.12.0-s12",
			wantStatus: Snapshot,
			wantURL:    releasesURL,
		},
		{
			name:       "long snapshot equal to short snapshot tag",
			current:    "0.12.0-snapshot12",
			latestTag:  "0.12.0-s12",
			wantStatus: Snapshot,
			wantURL:    releasesURL,
		},
		{
			name:       "short snapshot older than release",
			current:    "0.12.0-s12",
			latestTag:  "0.12.0",
			wantStatus: UpdateAvailable,
			wantURL:    latestURL,
		},
		{
			name:       "long snapshot older than release",
			current:    "0.12.0-snapshot12",
			latestTag:  "0.12.0",
			wantStatus: UpdateAvailable,
			wantURL:    latestURL,
		},
		{
			name:       "release equal to latest",
			current:    "0.12.0",
			latestTag:  "0.12.0",
			wantStatus: UpToDate,
			wantURL:    "",
		},
		{
			name:       "release ahead of latest",
			current:    "0.12.1",
			latestTag:  "0.12.0",
			wantStatus: UpToDate,
			wantURL:    "",
		},
		{
			name:       "release behind latest",
			current:    "0.12.0",
			latestTag:  "0.12.1",
			wantStatus: UpdateAvailable,
			wantURL:    latestURL,
		},
		{
			name:       "invalid latest tag",
			current:    "0.12.0",
			latestTag:  "invalid",
			wantStatus: Failed,
			wantErr:    true,
		},
		{
			name:       "invalid current version",
			current:    "invalid",
			latestTag:  "0.12.0",
			wantStatus: Failed,
			wantErr:    true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, url, err := classifyUpdate(tc.current, tc.latestTag, latestURL)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("classifyUpdate(%q, %q) expected error, got nil", tc.current, tc.latestTag)
				}
			} else if err != nil {
				t.Fatalf("classifyUpdate(%q, %q) unexpected error: %v", tc.current, tc.latestTag, err)
			}
			if status != tc.wantStatus || url != tc.wantURL {
				t.Errorf("classifyUpdate(%q, %q) = (%v, %q), want (%v, %q)", tc.current, tc.latestTag, status, url, tc.wantStatus, tc.wantURL)
			}
		})
	}
}
