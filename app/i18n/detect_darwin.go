//go:build darwin

package i18n

import (
	"context"
	"time"
)

const (
	appleLanguagesCommandTimeout = 2 * time.Second
	appleLanguagesOutputLimit    = 64 * 1024
)

var (
	darwinPreferredLangCache preferredLanguageCache
)

func detectSystemLanguage() string {
	lang, _ := detectSystemLanguageStatus()
	return lang
}

func detectSystemLanguageStatus() (string, bool) {
	return resolveSystemLanguageStatus(detectDarwinPreferredLanguageStatus)
}

func detectDarwinPreferredLanguageStatus() (string, bool) {
	return darwinPreferredLangCache.resolveStatus(func() (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), appleLanguagesCommandTimeout)
		defer cancel()

		out, err := readCommandOutputLimited(ctx, "/usr/bin/defaults", []string{"read", "-g", "AppleLanguages"}, appleLanguagesOutputLimit)
		if err != nil {
			return "", err
		}

		return string(out), nil
	})
}
