//go:build !windows

package i18n

func detectSystemLanguage() string {
	if lang, ok := detectEnvLanguage(); ok {
		return lang
	}

	return LangEn
}
