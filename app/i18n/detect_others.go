//go:build !windows

package i18n

import (
	"os"
	"strings"
)

func detectSystemLanguage() string {
	for _, key := range []string{"DANSER_LANG", "LC_ALL", "LC_MESSAGES", "LANG", "LANGUAGE"} {
		val := strings.TrimSpace(os.Getenv(key))
		if val == "" || val == "C" || val == "POSIX" {
			continue
		}

		// LANGUAGE may contain a colon-separated preference list
		first := strings.Split(val, ":")[0]
		if strings.HasPrefix(strings.ToLower(first), "zh") {
			return LangZhCN
		}

		return LangEn
	}

	return LangEn
}
