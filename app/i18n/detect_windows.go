//go:build windows

package i18n

import "golang.org/x/sys/windows"

var (
	kernel32DLL              = windows.NewLazySystemDLL("kernel32.dll")
	procGetUserDefaultUILang = kernel32DLL.NewProc("GetUserDefaultUILanguage")
)

func detectSystemLanguage() string {
	if lang, ok := detectEnvLanguage(); ok {
		return lang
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

func detectSystemLanguageStatus() (string, bool) {
	return detectSystemLanguage(), true
}
