package app

import (
	"flag"
	"testing"
)

func TestPrescanLangFlag(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		wantLang string
		wantOK   bool
	}{
		{
			name:   "empty args",
			args:   nil,
			wantOK: false,
		},
		{
			name:     "single dash space form",
			args:     []string{"-lang", "zh-CN"},
			wantLang: "zh-CN",
			wantOK:   true,
		},
		{
			name:     "double dash equals form",
			args:     []string{"--lang=en"},
			wantLang: "en",
			wantOK:   true,
		},
		{
			name:     "single dash equals form",
			args:     []string{"-lang=zh-CN"},
			wantLang: "zh-CN",
			wantOK:   true,
		},
		{
			name:     "multiple lang flags last wins",
			args:     []string{"-lang", "en", "--lang=zh-CN"},
			wantLang: "zh-CN",
			wantOK:   true,
		},
		{
			name:     "bool flag before lang",
			args:     []string{"-record", "-lang", "zh-CN"},
			wantLang: "zh-CN",
			wantOK:   true,
		},
		{
			name:   "value flag consuming -lang as its value",
			args:   []string{"-t", "-lang", "en"},
			wantOK: false,
		},
		{
			name:   "value flag consuming -lang=en as its value",
			args:   []string{"-out", "-lang=en"},
			wantOK: false,
		},
		{
			name:   "lazerRealm consuming -lang as its value",
			args:   []string{"-lazerRealm", "-lang", "zh-CN"},
			wantOK: false,
		},
		{
			name:     "lazerRealm before lang",
			args:     []string{"-lazerRealm", "/tmp/client.realm", "-lang", "zh-CN"},
			wantLang: "zh-CN",
			wantOK:   true,
		},
		{
			name:   "double dash terminator stops scan",
			args:   []string{"--", "-lang", "en"},
			wantOK: false,
		},
		{
			name:   "positional arg stops scan",
			args:   []string{"positional", "-lang", "en"},
			wantOK: false,
		},
		{
			name:   "dangling -lang without value",
			args:   []string{"-lang"},
			wantOK: false,
		},
		{
			name:     "value flag with separate value before lang",
			args:     []string{"-title", "song", "-lang", "zh-CN"},
			wantLang: "zh-CN",
			wantOK:   true,
		},
		{
			name:   "single dash terminator stops scan",
			args:   []string{"-", "-lang", "en"},
			wantOK: false,
		},
		{
			name:   "triple dash stops scan",
			args:   []string{"---lang=en"},
			wantOK: false,
		},
		{
			name:   "leading equals stops scan",
			args:   []string{"-=en"},
			wantOK: false,
		},
		{
			name:     "value flag with equals before lang",
			args:     []string{"-t=foo", "-lang", "zh-CN"},
			wantLang: "zh-CN",
			wantOK:   true,
		},
		{
			name:     "bool flag with equals before lang",
			args:     []string{"-record=false", "-lang", "zh-CN"},
			wantLang: "zh-CN",
			wantOK:   true,
		},
		{
			name:   "double dash value flag consuming -lang=en",
			args:   []string{"--title", "-lang=en"},
			wantOK: false,
		},
		{
			name:     "empty lang equals form",
			args:     []string{"-lang="},
			wantLang: "",
			wantOK:   true,
		},
		{
			name:     "valid lang followed by trailing dangling lang",
			args:     []string{"-lang", "zh-CN", "-lang"},
			wantLang: "zh-CN",
			wantOK:   true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotLang, gotOK := prescanLangFlag(tc.args)
			if gotOK != tc.wantOK || gotLang != tc.wantLang {
				t.Errorf("prescanLangFlag(%v) = (%q, %v), want (%q, %v)", tc.args, gotLang, gotOK, tc.wantLang, tc.wantOK)
			}
		})
	}
}

func TestValueTakingFlagsMatchesRegisteredFlags(t *testing.T) {
	type boolFlag interface {
		IsBoolFlag() bool
	}

	var precise bool
	fs := flag.NewFlagSet("danser", flag.ContinueOnError)
	registerFlags(fs, "auto", &precise)

	registeredValueFlags := make(map[string]struct{})
	fs.VisitAll(func(f *flag.Flag) {
		if bf, ok := f.Value.(boolFlag); ok && bf.IsBoolFlag() {
			if _, exists := valueTakingFlags[f.Name]; exists {
				t.Errorf("bool flag %q must not be in valueTakingFlags", f.Name)
			}
			return
		}

		registeredValueFlags[f.Name] = struct{}{}
		if _, exists := valueTakingFlags[f.Name]; !exists {
			t.Errorf("non-bool flag %q is missing from valueTakingFlags", f.Name)
		}
	})

	for name := range valueTakingFlags {
		if _, exists := registeredValueFlags[name]; !exists {
			t.Errorf("valueTakingFlags contains unknown or non-value flag %q", name)
		}
	}
}
