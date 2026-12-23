//go:build !windows

package i18n

import (
	"os"
	"strings"
)

func detectSystemLanguage() string {
	for _, key := range []string{"DANSER_LANG", "LC_ALL", "LC_MESSAGES", "LANGUAGE", "LANG"} {
		val := strings.TrimSpace(os.Getenv(key))
		if val == "" || val == "C" || val == "POSIX" {
			continue
		}

		// LANGUAGE may contain a colon-separated preference list
		first := strings.TrimSpace(strings.Split(val, ":")[0])
		lower := strings.ToLower(first)
		if key == "DANSER_LANG" && lower == "auto" {
			continue
		}

		if strings.HasPrefix(lower, "zh") {
			return LangZhCN
		}

		return LangEn
	}

	return LangEn
}
