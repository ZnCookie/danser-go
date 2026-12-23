package utils

import "testing"

func TestParseAndTransformVersion(t *testing.T) {
	cases := []struct {
		in      string
		want    uint64
		wantErr bool
	}{
		{"0.6.7", 600079999, false},
		{"0.6.7-s12", 600070012, false},
		{"0.6.7-snapshot12", 600070012, false},
		{"0.12.1", 1200019999, false},
		{"v0.12.1", 1200019999, false},
		{"0.12.1-zh", 1200019999, false},
		{"1.0.0", 1000000009999, false},
		{"", 0, true},
		{"invalid", 0, true},
	}

	for _, tc := range cases {
		got, err := parseVersion(tc.in)
		if (err != nil) != tc.wantErr {
			t.Errorf("parseVersion(%q) err = %v, wantErr %v", tc.in, err, tc.wantErr)
			continue
		}
		if got != tc.want {
			t.Errorf("parseVersion(%q) = %d, want %d", tc.in, got, tc.want)
		}
		// Ensure TransformVersion never panics even on invalid inputs
		_ = TransformVersion(tc.in)
	}
}
