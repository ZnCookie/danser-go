package app

import "testing"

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
