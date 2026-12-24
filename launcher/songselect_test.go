package launcher

import "testing"

func TestCompareStrings(t *testing.T) {
	tests := []struct {
		name string
		l, r string
		want int
	}{
		{"equal", "abc", "abc", 0},
		{"empty vs empty", "", "", 0},
		{"empty vs non-empty", "", "a", -1},
		{"non-empty vs empty", "a", "", 1},
		{"case insensitive", "abc", "ABC", 0},
		{"mixed case ordering", "apple", "Banana", -1},
		{"mixed case ordering upper first", "Zebra", "apple", 1},
		{"prefix shorter first", "abc", "abcd", -1},
		{"prefix longer first", "abcd", "abc", 1},
		{"cjk equal", "日本語", "日本語", 0},
		{"cjk ordering", "中文", "日本", -1},
		{"cjk prefix", "日本", "日本語", -1},
		{"ascii before cjk", "abc", "日本", -1},
		{"invalid utf8 equal", "a\xffb", "a\xffb", 0},
		{"invalid utf8 ordering", "a\xffb", "a\xffc", -1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := compareStrings(tt.l, tt.r); got != tt.want {
				t.Errorf("compareStrings(%q, %q) = %d, want %d", tt.l, tt.r, got, tt.want)
			}

			if got, rev := compareStrings(tt.l, tt.r), compareStrings(tt.r, tt.l); got != -rev {
				t.Errorf("antisymmetry violated: compareStrings(%q, %q) = %d, compareStrings(%q, %q) = %d", tt.l, tt.r, got, tt.r, tt.l, rev)
			}
		})
	}
}
