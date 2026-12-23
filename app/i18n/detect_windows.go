//go:build windows

package i18n

import (
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

var (
	kernel32DLL              = windows.NewLazySystemDLL("kernel32.dll")
	procGetUserDefaultUILang = kernel32DLL.NewProc("GetUserDefaultUILanguage")
)

func detectSystemLanguage() string {
	for _, key := range []string{"DANSER_LANG", "LC_ALL", "LANG"} {
		val := strings.TrimSpace(os.Getenv(key))
		if val == "" {
			continue
		}

		lower := strings.ToLower(val)
		if key == "DANSER_LANG" && lower == "auto" {
			continue
		}

		if strings.HasPrefix(lower, "zh") {
			return LangZhCN
		}

		return LangEn
	}

	if err := procGetUserDefaultUILang.Find(); err == nil {
		langID, _, _ := procGetUserDefaultUILang.Call()
		// Primary language ID is lower 10 bits; LANG_CHINESE is 0x04
		if (langID & 0x3FF) == 0x04 {
			return LangZhCN
		}
	}

	return LangEn
}
