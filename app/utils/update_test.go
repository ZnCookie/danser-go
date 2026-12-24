package utils

import "testing"

func TestParseAndCompareVersion(t *testing.T) {
	ordered := []string{
		"0.6.7-s12",
		"0.6.7",
		"0.12.0-s1",
		"0.12.0",
		"0.12.0.1-s1",
		"0.12.0.1",
		"0.12.0.2",
		"0.12.1",
		"0.12.1.1",
		"1.0.0",
	}

	for i := 0; i < len(ordered); i++ {
		vi, err := parseVersion(ordered[i])
		if err != nil {
			t.Fatalf("parseVersion(%q) unexpected error: %v", ordered[i], err)
		}
		if vi.compare(vi) != 0 {
			t.Errorf("%q should compare equal to itself", ordered[i])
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
			if TransformVersion(ordered[i]) >= TransformVersion(ordered[j]) {
				t.Errorf("expected TransformVersion(%q) < TransformVersion(%q)", ordered[i], ordered[j])
			}
		}
	}

	equalPairs := [][2]string{
		{"0.12.0", "0.12.0.0"},
		{"0.12.0.1", "v0.12.0.1"},
		{"0.6.7-s12", "0.6.7-snapshot12"},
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
	}

	invalid := []string{"", "invalid", "1.2.3.4.5", "0.12.x"}
	for _, in := range invalid {
		if _, err := parseVersion(in); err == nil {
			t.Errorf("parseVersion(%q) expected error, got nil", in)
		}
		if got := TransformVersion(in); got != 0 {
			t.Errorf("TransformVersion(%q) = %d, want 0", in, got)
		}
	}
}
