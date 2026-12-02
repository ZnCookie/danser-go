package i18n

import "testing"

func TestNormalizeLanguage(t *testing.T) {
	cases := map[string]string{
		"":        LangAuto,
		"auto":    LangAuto,
		"AUTO":    LangAuto,
		"zh":      LangZhCN,
		"zh-CN":   LangZhCN,
		"zh_CN":   LangZhCN,
		"zh-Hans": LangZhCN,
		"en":      LangEn,
		"en-US":   LangEn,
		"fr":      LangEn,
	}

	for in, want := range cases {
		if got := NormalizeLanguage(in); got != want {
			t.Errorf("NormalizeLanguage(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLanguageSwitchingAndTranslation(t *testing.T) {
	SetLanguage(LangEn)
	if IsChinese() {
		t.Fatalf("expected English mode")
	}
	if got := T("Select map"); got != "Select map" {
		t.Errorf("English T(\"Select map\") = %q", got)
	}
	if got := SettingLabel("General"); got != "General" {
		t.Errorf("English SettingLabel(\"General\") = %q", got)
	}

	SetLanguage(LangZhCN)
	if !IsChinese() {
		t.Fatalf("expected Chinese mode")
	}
	if got := T("Select map"); got == "Select map" || got == "" {
		t.Errorf("Chinese T(\"Select map\") not translated: %q", got)
	}
	if got := Tf("%d replays loaded", 5); got != "已加载 5 个回放" {
		t.Errorf("Chinese Tf(\"%%d replays loaded\", 5) = %q", got)
	}
	if got := SettingLabel("General"); got != "常规" {
		t.Errorf("Chinese SettingLabel(\"General\") = %q, want 常规", got)
	}
	if got := SettingTooltip("It's also used in danser replay mode"); got == "It's also used in danser replay mode" {
		t.Errorf("Chinese SettingTooltip not translated")
	}
	if got := SettingCombo("TopLeft"); got != "左上" {
		t.Errorf("Chinese SettingCombo(\"TopLeft\") = %q, want 左上", got)
	}
	if got := SettingDialog("Select osu! Songs directory"); got == "Select osu! Songs directory" {
		t.Errorf("Chinese SettingDialog not translated")
	}
	if got := T("Untranslated fallback key"); got != "Untranslated fallback key" {
		t.Errorf("fallback key should return original string, got %q", got)
	}
}
