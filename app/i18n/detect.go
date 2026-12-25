package i18n

import (
	"os"
	"strings"
)

func isIgnoredLocale(val string) bool {
	switch strings.ToLower(strings.TrimSpace(val)) {
	case "", "c", "posix", "c.utf-8", "c.utf8":
		return true
	default:
		return false
	}
}

func matchSupportedLocale(val string) (string, bool) {
	lower := strings.ToLower(strings.TrimSpace(val))
	switch {
	case strings.HasPrefix(lower, "zh"):
		return LangZhCN, true
	case strings.HasPrefix(lower, "en"):
		return LangEn, true
	default:
		return "", false
	}
}

func localeToLanguage(val string) string {
	if lang, ok := matchSupportedLocale(val); ok {
		return lang
	}
	return LangEn
}

func detectEnvLanguage() (string, bool) {
	// 1. Explicit override via DANSER_LANG
	if val := strings.TrimSpace(os.Getenv("DANSER_LANG")); val != "" && !strings.EqualFold(val, "auto") {
		return localeToLanguage(val), true
	}

	// 2. LC_ALL overrides LANGUAGE, LC_MESSAGES, and LANG whenever set to any non-empty value
	if val := strings.TrimSpace(os.Getenv("LC_ALL")); val != "" {
		return localeToLanguage(val), true
	}

	// 3. GNU gettext LANGUAGE preference list (colon-separated)
	if val := strings.TrimSpace(os.Getenv("LANGUAGE")); val != "" {
		for _, part := range strings.Split(val, ":") {
			if isIgnoredLocale(part) {
				continue
			}
			if lang, ok := matchSupportedLocale(part); ok {
				return lang, true
			}
		}
	}

	// 4. POSIX LC_MESSAGES (explicit message override, including C/POSIX/C.UTF-8)
	if val := strings.TrimSpace(os.Getenv("LC_MESSAGES")); val != "" {
		return localeToLanguage(val), true
	}

	// 5. POSIX LANG fallback (skip C/POSIX/C.UTF-8 so Windows UI language fallback can apply)
	if val := strings.TrimSpace(os.Getenv("LANG")); !isIgnoredLocale(val) {
		return localeToLanguage(val), true
	}

	return "", false
}
