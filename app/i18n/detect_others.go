//go:build !windows && !darwin

package i18n

func detectSystemLanguage() string {
	if lang, ok := detectEnvLanguage(); ok {
		return lang
	}

	return LangEn
}

func detectSystemLanguageStatus() (string, bool) {
	return detectSystemLanguage(), true
}
