package i18n

import (
	"testing"
	"unicode"
)

// motionBlurComboKeys mirrors the combo labels used by BlendFunctionID and
// blendWeights.AutoWeightsID in app/settings/recording.go, in dropdown order.
var motionBlurComboKeys = []string{
	"Flat",
	"Linear",
	"InQuad",
	"OutQuad",
	"InOutQuad",
	"InCubic",
	"OutCubic",
	"InOutCubic",
	"InQuart",
	"OutQuart",
	"InOutQuart",
	"InQuint",
	"OutQuint",
	"InOutQuint",
	"InSine",
	"OutSine",
	"InOutSine",
	"InExpo",
	"OutExpo",
	"InOutExpo",
	"InCirc",
	"OutCirc",
	"InOutCirc",
	"InBack",
	"OutBack",
	"InOutBack",
	"Gauss",
	"GaussSymmetric",
	"PyramidSymmetric",
	"SemiCircle",
}

func hasHan(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func TestMotionBlurComboTranslations(t *testing.T) {
	origLang := GetConfiguredLanguage()
	t.Cleanup(func() {
		SetLanguage(origLang)
	})

	SetLanguage(LangZhCN)

	for _, key := range motionBlurComboKeys {
		t.Run(key, func(t *testing.T) {
			zh, ok := zhSettingsCombos[key]
			if !ok {
				t.Fatalf("zhSettingsCombos missing motion blur combo key %q", key)
			}
			if zh == "" || zh == key {
				t.Fatalf("zhSettingsCombos[%q] = %q, want non-empty Chinese translation", key, zh)
			}
			if !hasHan(zh) {
				t.Errorf("zhSettingsCombos[%q] = %q, want Chinese text", key, zh)
			}

			got := SettingCombo(key)
			if got != zh {
				t.Errorf("SettingCombo(%q) = %q, want %q", key, got, zh)
			}
			if got == key {
				t.Errorf("SettingCombo(%q) returned the untranslated English name", key)
			}
			if !hasHan(got) {
				t.Errorf("SettingCombo(%q) = %q, want Chinese text", key, got)
			}
		})
	}
}

func TestImportingBeatmapsSplashTranslation(t *testing.T) {
	const key = "Importing beatmaps...\nThis may take a while..."
	const wantZh = "正在导入谱面...\n这可能需要一些时间..."

	origLang := GetConfiguredLanguage()
	t.Cleanup(func() {
		SetLanguage(origLang)
	})

	SetLanguage(LangZhCN)
	if got := T(key); got != wantZh {
		t.Errorf("Chinese T(%q) = %q, want %q", key, got, wantZh)
	}

	SetLanguage(LangEn)
	if got := T(key); got != key {
		t.Errorf("English T(%q) = %q, want original English key", key, got)
	}
}
