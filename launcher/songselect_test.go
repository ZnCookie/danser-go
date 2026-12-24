package launcher

import (
	"testing"
	"unicode"
	"unicode/utf8"
)

type compareStringsTestCase struct {
	name string
	l, r string
	want int
}

var compareStringsTests = []compareStringsTestCase{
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
	{"invalid utf8 matches rune error", "\xff", "\uFFFD", 0},
	{"invalid utf8 not skipped", "a\xffb", "ab", 1},
	{"invalid utf8 greater than ascii", "\xff", "z", 1},
	{"different invalid utf8 bytes equal", "\xff", "\xfe", 0},
	{"invalid utf8 suffix matches rune error", "a\xff", "a\uFFFD", 0},
	{"truncated multibyte utf8 matches two rune errors", "\xe4\xb8", "\uFFFD\uFFFD", 0},
	{"unicode latin case insensitive", "Äpfel", "äpfel", 0},
	{"unicode turkish dotted capital I lowers below Z", "İ", "Z", -1},
	{"unicode greek case insensitive", "Ωmega", "ωmega", 0},
	{"unicode cyrillic case insensitive", "Привет", "привет", 0},
	{
		"long beatmap dir equal",
		"1234567 Artist - Very Long Beatmap Title (Difficulty)",
		"1234567 Artist - Very Long Beatmap Title (Difficulty)",
		0,
	},
	{
		"long beatmap dir case insensitive equal",
		"1234567 Artist - Very Long Beatmap Title (Difficulty)",
		"1234567 artist - very long beatmap title (difficulty)",
		0,
	},
	{
		"long beatmap dir differing near end",
		"1234567 Artist - Very Long Beatmap Title (Difficulty A)",
		"1234567 Artist - Very Long Beatmap Title (Difficulty B)",
		-1,
	},
	{
		"long beatmap dir prefix",
		"1234567 Artist - Very Long Beatmap Title",
		"1234567 Artist - Very Long Beatmap Title (Difficulty)",
		-1,
	},
}

func compareStringsRuneReference(l, r string) int {
	lR := []rune(l)
	rR := []rune(r)

	for i := 0; i < len(lR) && i < len(rR); i++ {
		cL := unicode.ToLower(lR[i])
		cR := unicode.ToLower(rR[i])

		if cL < cR {
			return -1
		} else if cL > cR {
			return 1
		}
	}

	if len(lR) == len(rR) {
		return 0
	}

	if len(lR) > len(rR) {
		return 1
	}

	return -1
}

func TestCompareStrings(t *testing.T) {
	for _, tt := range compareStringsTests {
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

func TestCompareStringsMatchesRuneReference(t *testing.T) {
	for _, tt := range compareStringsTests {
		t.Run(tt.name, func(t *testing.T) {
			if got, want := compareStrings(tt.l, tt.r), compareStringsRuneReference(tt.l, tt.r); got != want {
				t.Errorf("compareStrings(%q, %q) = %d, rune reference = %d", tt.l, tt.r, got, want)
			}

			if got, want := compareStrings(tt.r, tt.l), compareStringsRuneReference(tt.r, tt.l); got != want {
				t.Errorf("compareStrings(%q, %q) = %d, rune reference = %d", tt.r, tt.l, got, want)
			}
		})
	}

	t.Run("no allocations for long strings", func(t *testing.T) {
		l := "1234567 Artist - Very Long Beatmap Title (Difficulty)"
		r := "1234567 artist - very long beatmap title (difficulty)"

		if utf8.RuneCountInString(l) <= 32 || utf8.RuneCountInString(r) <= 32 {
			t.Fatalf("expected strings longer than 32 runes, got %d and %d", utf8.RuneCountInString(l), utf8.RuneCountInString(r))
		}

		var sink int
		allocs := testing.AllocsPerRun(100, func() {
			sink = compareStrings(l, r)
		})
		if sink != 0 {
			t.Fatalf("compareStrings(%q, %q) = %d, want 0", l, r, sink)
		}
		if allocs != 0 {
			t.Errorf("compareStrings allocated %.2f times per run for strings > 32 runes, want 0", allocs)
		}
	})
}
