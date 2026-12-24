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

func localeToLanguage(val string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(val)), "zh") {
		return LangZhCN
	}
	return LangEn
}

func detectEnvLanguage() (string, bool) {
	// 1. Explicit override via DANSER_LANG
	if val := strings.TrimSpace(os.Getenv("DANSER_LANG")); val != "" && !strings.EqualFold(val, "auto") {
		return localeToLanguage(val), true
	}

	// 2. LC_ALL overrides LANGUAGE, LC_MESSAGES, and LANG when set to a real locale
	if val := strings.TrimSpace(os.Getenv("LC_ALL")); !isIgnoredLocale(val) {
		return localeToLanguage(val), true
	}

	// 3. GNU gettext LANGUAGE preference list (colon-separated)
	if val := strings.TrimSpace(os.Getenv("LANGUAGE")); val != "" {
		for _, part := range strings.Split(val, ":") {
			if isIgnoredLocale(part) {
				continue
			}
			return localeToLanguage(part), true
		}
	}

	// 4. POSIX LC_MESSAGES and LANG fallbacks
	for _, key := range []string{"LC_MESSAGES", "LANG"} {
		if val := strings.TrimSpace(os.Getenv(key)); !isIgnoredLocale(val) {
			return localeToLanguage(val), true
		}
	}

	return "", false
}
