package i18n

import (
	"fmt"
	"strings"
	"sync"
)

const (
	LangAuto = "auto"
	LangEn   = "en"
	LangZhCN = "zh-CN"
)

var (
	mu                     sync.RWMutex
	configuredLang         = LangAuto
	activeLang             = LangEn
	systemLanguageDetector = detectSystemLanguage
	langSeq                uint64
)

func init() {
	activeLang = detectSystemLanguage()
}

// NormalizeLanguage normalizes a language tag into one of LangAuto, LangEn, or LangZhCN.
func NormalizeLanguage(lang string) string {
	l := strings.ToLower(strings.TrimSpace(lang))
	switch {
	case l == "" || l == "auto":
		return LangAuto
	case strings.HasPrefix(l, "zh"):
		return LangZhCN
	case strings.HasPrefix(l, "en"):
		return LangEn
	default:
		return LangEn
	}
}

// SetLanguage sets the configured language ("auto", "en", or "zh-CN") and updates the active language.
func SetLanguage(lang string) {
	norm := NormalizeLanguage(lang)

	mu.Lock()
	langSeq++
	seq := langSeq
	detector := systemLanguageDetector

	if norm != LangAuto {
		configuredLang = norm
		activeLang = norm
		mu.Unlock()
		return
	}
	mu.Unlock()

	if detector == nil {
		detector = detectSystemLanguage
	}
	resolved := detector()

	mu.Lock()
	defer mu.Unlock()

	// Only publish a resolved "auto" language if no later SetLanguage call
	// superseded this one while detection was running outside the lock.
	if langSeq == seq {
		configuredLang = norm
		activeLang = resolved
	}
}

// GetConfiguredLanguage returns the configured language ("auto", "en", or "zh-CN").
func GetConfiguredLanguage() string {
	mu.RLock()
	defer mu.RUnlock()

	return configuredLang
}

// GetLanguage returns the active resolved language ("en" or "zh-CN").
func GetLanguage() string {
	mu.RLock()
	defer mu.RUnlock()

	return activeLang
}

// IsChinese reports whether the currently active language is Simplified Chinese.
func IsChinese() bool {
	return GetLanguage() == LangZhCN
}

// T translates an English UI or CLI string to the active language.
// If the active language is English or no translation exists, it returns en.
func T(en string) string {
	if !IsChinese() {
		return en
	}

	if v, ok := zhUI[en]; ok {
		return v
	}

	if v, ok := zhCLI[en]; ok {
		return v
	}

	return en
}

// Tf translates a format string and formats it with args.
func Tf(en string, args ...any) string {
	return fmt.Sprintf(T(en), args...)
}

// SettingLabel returns the localized label for the active language.
func SettingLabel(en string) string {
	if !IsChinese() {
		return en
	}

	if v, ok := zhSettingsLabels[en]; ok {
		return v
	}

	if v, ok := zhUI[en]; ok {
		return v
	}

	return en
}

// SettingLabelChinese returns the Simplified Chinese label regardless of the active language,
// or an empty string if no Chinese translation exists. Used for bilingual settings search.
func SettingLabelChinese(en string) string {
	if v, ok := zhSettingsLabels[en]; ok {
		return v
	}

	if v, ok := zhUI[en]; ok {
		return v
	}

	return ""
}

// SettingTooltip translates a settings field tooltip.
func SettingTooltip(en string) string {
	if !IsChinese() {
		return en
	}

	if v, ok := zhSettingsTooltips[en]; ok {
		return v
	}

	return en
}

// SettingCombo translates a settings dropdown option label.
func SettingCombo(en string) string {
	if !IsChinese() {
		return en
	}

	if v, ok := zhSettingsCombos[en]; ok {
		return v
	}

	if v, ok := zhSettingsLabels[en]; ok {
		return v
	}

	return en
}

// SettingDialog translates file/directory dialog titles, filters, and wiki button labels in settings.
func SettingDialog(en string) string {
	if !IsChinese() {
		return en
	}

	if v, ok := zhSettingsDialogs[en]; ok {
		return v
	}

	if v, ok := zhUI[en]; ok {
		return v
	}

	return en
}

// LanguageOption represents a selectable language in the launcher UI.
type LanguageOption struct {
	Code string
}

// AvailableLanguages returns the list of selectable language options.
func AvailableLanguages() []LanguageOption {
	return []LanguageOption{
		{Code: LangAuto},
		{Code: LangZhCN},
		{Code: LangEn},
	}
}

// LanguageDisplayName returns a human-readable display name for a language code.
func LanguageDisplayName(code string) string {
	switch NormalizeLanguage(code) {
	case LangAuto:
		if IsChinese() {
			return "跟随系统 (Auto)"
		}
		return "Auto (System)"
	case LangZhCN:
		return "简体中文"
	case LangEn:
		return "English"
	default:
		return "English"
	}
}
