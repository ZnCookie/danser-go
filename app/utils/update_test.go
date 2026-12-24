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
