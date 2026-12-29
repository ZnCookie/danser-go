package i18n

import (
	"os"
	"strings"
	"sync"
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
	if lower == "zh" || strings.HasPrefix(lower, "zh-") || strings.HasPrefix(lower, "zh_") ||
		strings.HasPrefix(lower, "zh.") || strings.HasPrefix(lower, "zh@") {
		return LangZhCN, true
	}
	if lower == "en" || strings.HasPrefix(lower, "en-") || strings.HasPrefix(lower, "en_") ||
		strings.HasPrefix(lower, "en.") || strings.HasPrefix(lower, "en@") {
		return LangEn, true
	}
	return "", false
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

	// 5. POSIX LANG fallback (skip C/POSIX/C.UTF-8 so platform preferred-language fallback can apply)
	if val := strings.TrimSpace(os.Getenv("LANG")); !isIgnoredLocale(val) {
		return localeToLanguage(val), true
	}

	return "", false
}

// preferredLanguageCache caches the result of the first successful probe.
// Failed probes are not cached so a transient command timeout can retry.
// The mutex is never held while probe runs an external command; concurrent
// callers wait on the in-flight probeCall and share its outcome (including
// failure, and returning "" if the probe panicked) instead of probing again.
type probeCall struct {
	done chan struct{}
	lang string
	ok   bool
}

type preferredLanguageCache struct {
	mu       sync.Mutex
	cached   bool
	lang     string
	inFlight *probeCall
	onWait   func()
}

func (c *preferredLanguageCache) resolve(probe func() (string, error)) string {
	lang, _ := c.resolveStatus(probe)
	return lang
}

// resolveStatus is like resolve, but also reports whether the result came from
// a successful probe (including a successful probe that found no supported
// language, returning ("", true)). ok=false means the probe failed or panicked
// in a peer goroutine and its result must not be cached as a final answer.
func (c *preferredLanguageCache) resolveStatus(probe func() (string, error)) (string, bool) {
	c.mu.Lock()
	if c.cached {
		lang := c.lang
		c.mu.Unlock()
		return lang, true
	}
	if call := c.inFlight; call != nil {
		onWait := c.onWait
		c.mu.Unlock()
		if onWait != nil {
			onWait()
		}
		<-call.done
		return call.lang, call.ok
	}
	if probe == nil {
		c.mu.Unlock()
		return "", false
	}

	call := &probeCall{done: make(chan struct{})}
	c.inFlight = call
	c.mu.Unlock()

	// Always release in-flight waiters and clear inFlight, even if probe panics.
	// call.lang is only non-empty on success and call.ok is only set on success;
	// on failure or panic callers sharing this call get ("", false) without
	// re-probing.
	defer func() {
		c.mu.Lock()
		if c.inFlight == call {
			c.inFlight = nil
		}
		close(call.done)
		c.mu.Unlock()
	}()

	output, err := probe()

	c.mu.Lock()
	if err == nil {
		c.lang = preferredLanguageFromAppleLanguages(output)
		c.cached = true
		call.ok = true
	}
	call.lang = c.lang
	lang, ok := call.lang, call.ok
	c.mu.Unlock()
	return lang, ok
}

// resolveSystemLanguage prefers explicit environment language settings, then
// the platform's preferred language list, then English.
func resolveSystemLanguage(preferred func() string) string {
	lang, _ := resolveSystemLanguageStatus(func() (string, bool) {
		if preferred == nil {
			return "", true
		}
		return preferred(), true
	})
	return lang
}

// resolveSystemLanguageStatus prefers explicit environment language settings,
// then the platform's preferred language list, then English. It reports
// ok=false when the platform preferred-language probe failed transiently so
// callers can distinguish a failed lookup from a genuine English fallback.
func resolveSystemLanguageStatus(preferred func() (string, bool)) (string, bool) {
	if lang, ok := detectEnvLanguage(); ok {
		return lang, true
	}

	if preferred != nil {
		lang, ok := preferred()
		if !ok {
			return LangEn, false
		}
		if lang != "" {
			return localeToLanguage(lang), true
		}
	}

	return LangEn, true
}

const (
	maxAppleLanguageEntries = 64
	maxAppleLanguageLength  = 64
)

// parseAppleLanguages extracts language identifiers from the output of
// `defaults read -g AppleLanguages`, for example:
//
//	(
//	    "zh-Hans-CN",
//	    "en-US"
//	)
//
// It accepts quoted and bare entries, skips punctuation and POSIX/C/Base
// locales, and bounds both the number of entries and their length.
func parseAppleLanguages(output string) []string {
	langs := make([]string, 0, 4)

	i := 0
	for i < len(output) && len(langs) < maxAppleLanguageEntries {
		switch output[i] {
		case ' ', '\t', '\r', '\n', '(', ')', ',', ';':
			i++
			continue
		}

		var b strings.Builder
		tooLong := false
		closed := true

		if output[i] == '"' {
			closed = false
			i++
			for i < len(output) {
				ch := output[i]
				if ch == '\\' && i+1 < len(output) {
					if b.Len() < maxAppleLanguageLength {
						b.WriteByte(output[i+1])
					} else {
						tooLong = true
					}
					i += 2
					continue
				}
				if ch == '"' {
					closed = true
					i++
					break
				}
				if b.Len() < maxAppleLanguageLength {
					b.WriteByte(ch)
				} else {
					tooLong = true
				}
				i++
			}
		} else {
			for i < len(output) {
				ch := output[i]
				if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' ||
					ch == '(' || ch == ')' || ch == ',' || ch == ';' {
					break
				}
				if b.Len() < maxAppleLanguageLength {
					b.WriteByte(ch)
				} else {
					tooLong = true
				}
				i++
			}
		}

		if !closed || tooLong {
			continue
		}

		tag := strings.TrimSpace(b.String())
		if tag == "" || isIgnoredLocale(tag) || strings.EqualFold(tag, "base") {
			continue
		}

		langs = append(langs, tag)
	}

	return langs
}

// preferredLanguageFromAppleLanguages returns the first supported language from
// the macOS AppleLanguages preference list.
func preferredLanguageFromAppleLanguages(output string) string {
	for _, tag := range parseAppleLanguages(output) {
		if lang, ok := matchSupportedLocale(tag); ok {
			return lang
		}
	}

	return ""
}
