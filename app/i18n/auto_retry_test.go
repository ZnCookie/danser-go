package i18n

import (
	"context"
	"sync"
	"testing"
	"time"
)

func isolateI18nAutoRetryState(t *testing.T) {
	t.Helper()

	mu.Lock()
	origConfigured := configuredLang
	origActive := activeLang
	origInit := activeInitialized
	origRetryAfter := autoRetryAfter
	origCooldown := autoLanguageRetryCooldown
	origDetector := systemLanguageDetector
	origSeq := langSeq
	mu.Unlock()

	t.Cleanup(func() {
		mu.Lock()
		configuredLang = origConfigured
		activeLang = origActive
		activeInitialized = origInit
		autoRetryAfter = origRetryAfter
		autoLanguageRetryCooldown = origCooldown
		systemLanguageDetector = origDetector
		langSeq = origSeq
		mu.Unlock()
	})

	t.Setenv("DANSER_LANG", "")
	t.Setenv("LC_ALL", "")
	t.Setenv("LANGUAGE", "")
	t.Setenv("LC_MESSAGES", "")
	t.Setenv("LANG", "")
}

func TestPreferredLanguageCacheResolveStatus(t *testing.T) {
	var cache preferredLanguageCache
	calls := 0
	probe := func() (string, error) {
		calls++
		if calls == 1 {
			return "", context.DeadlineExceeded
		}
		return "(\n    \"zh-Hans-CN\"\n)", nil
	}

	if lang, ok := cache.resolveStatus(probe); lang != "" || ok {
		t.Fatalf("failed resolveStatus() = (%q, %v), want (\"\", false)", lang, ok)
	}
	if lang, ok := cache.resolveStatus(probe); lang != LangZhCN || !ok {
		t.Fatalf("retry resolveStatus() = (%q, %v), want (%q, true)", lang, ok, LangZhCN)
	}
	if lang, ok := cache.resolveStatus(probe); lang != LangZhCN || !ok || calls != 2 {
		t.Fatalf("cached resolveStatus() = (%q, %v) calls=%d, want (%q, true) calls=2", lang, ok, calls, LangZhCN)
	}

	var unsupportedCache preferredLanguageCache
	if lang, ok := unsupportedCache.resolveStatus(func() (string, error) { return "(\n)", nil }); lang != "" || !ok {
		t.Fatalf("successful empty resolveStatus() = (%q, %v), want (\"\", true)", lang, ok)
	}
	if lang, ok := unsupportedCache.resolveStatus(probe); lang != "" || !ok {
		t.Fatalf("cached empty resolveStatus() = (%q, %v), want cached (\"\", true)", lang, ok)
	}
}

func TestResolveSystemLanguageStatusDistinguishesFailureFromFallback(t *testing.T) {
	isolateI18nAutoRetryState(t)

	if lang, ok := resolveSystemLanguageStatus(func() (string, bool) { return "", false }); lang != LangEn || ok {
		t.Fatalf("failed preferred = (%q, %v), want (%q, false)", lang, ok, LangEn)
	}
	if lang, ok := resolveSystemLanguageStatus(func() (string, bool) { return "", true }); lang != LangEn || !ok {
		t.Fatalf("unsupported preferred = (%q, %v), want (%q, true)", lang, ok, LangEn)
	}
	if lang, ok := resolveSystemLanguageStatus(func() (string, bool) { return "zh-Hans-CN", true }); lang != LangZhCN || !ok {
		t.Fatalf("zh preferred = (%q, %v), want (%q, true)", lang, ok, LangZhCN)
	}

	t.Setenv("LANG", "zh_CN.UTF-8")
	preferredCalled := false
	if lang, ok := resolveSystemLanguageStatus(func() (string, bool) { preferredCalled = true; return "", false }); lang != LangZhCN || !ok {
		t.Fatalf("env override = (%q, %v), want (%q, true)", lang, ok, LangZhCN)
	}
	if preferredCalled {
		t.Fatal("preferred probe must not run when environment already resolves language")
	}
}

func TestAutoLanguageProbeFailureDoesNotCacheFallbackAsInitialized(t *testing.T) {
	t.Run("explicit auto backs off then recovers", func(t *testing.T) {
		isolateI18nAutoRetryState(t)
		mu.Lock()
		autoLanguageRetryCooldown = time.Hour
		mu.Unlock()

		calls := 0
		mu.Lock()
		systemLanguageDetector = func() (string, bool) {
			calls++
			if calls == 1 {
				return LangEn, false
			}
			return LangZhCN, true
		}
		mu.Unlock()

		SetLanguage(LangAuto)
		if got := GetConfiguredLanguage(); got != LangAuto {
			t.Fatalf("GetConfiguredLanguage() = %q, want %q", got, LangAuto)
		}
		mu.RLock()
		initAfterFailure := activeInitialized
		mu.RUnlock()
		if initAfterFailure {
			t.Fatal("failed probe marked activeInitialized=true, want false")
		}

		// Simulate many UI frames reading translations during cooldown: none
		// may spawn another detector call.
		for i := 0; i < 50; i++ {
			if got := GetLanguage(); got != LangEn {
				t.Fatalf("fallback GetLanguage() = %q, want %q", got, LangEn)
			}
		}
		if calls != 1 {
			t.Fatalf("detector calls during cooldown = %d, want 1 (no per-frame retry storm)", calls)
		}

		// Expire cooldown without sleeping so the next read retries.
		mu.Lock()
		autoRetryAfter = time.Now().Add(-time.Millisecond)
		mu.Unlock()

		if got := GetLanguage(); got != LangZhCN {
			t.Fatalf("GetLanguage() after cooldown = %q, want %q", got, LangZhCN)
		}
		if calls != 2 {
			t.Fatalf("detector calls after retry = %d, want 2", calls)
		}
		mu.RLock()
		initAfterRecovery, retryAfter := activeInitialized, autoRetryAfter
		mu.RUnlock()
		if !initAfterRecovery || !retryAfter.IsZero() {
			t.Fatalf("recovered state activeInitialized=%v autoRetryAfter=%v, want true/zero", initAfterRecovery, retryAfter)
		}
	})

	t.Run("lazy GetLanguage failure recovers and caches genuine English", func(t *testing.T) {
		isolateI18nAutoRetryState(t)
		calls := 0
		mu.Lock()
		configuredLang = LangAuto
		activeLang = LangEn
		activeInitialized = false
		autoRetryAfter = time.Time{}
		autoLanguageRetryCooldown = time.Hour
		systemLanguageDetector = func() (string, bool) {
			calls++
			if calls == 1 {
				return LangEn, false
			}
			return LangEn, true
		}
		mu.Unlock()

		if got := GetLanguage(); got != LangEn {
			t.Fatalf("first GetLanguage() = %q, want %q fallback", got, LangEn)
		}
		if got := GetLanguage(); got != LangEn || calls != 1 {
			t.Fatalf("cooldown GetLanguage() = %q calls=%d, want %q calls=1", got, calls, LangEn)
		}

		mu.Lock()
		autoRetryAfter = time.Now().Add(-time.Millisecond)
		mu.Unlock()
		if got := GetLanguage(); got != LangEn {
			t.Fatalf("retry GetLanguage() = %q, want %q", got, LangEn)
		}
		mu.RLock()
		initGenuineEn := activeInitialized
		mu.RUnlock()
		if !initGenuineEn || calls != 2 {
			t.Fatalf("genuine English result must be cached: activeInitialized=%v calls=%d", initGenuineEn, calls)
		}
	})

	t.Run("explicit auto bypasses cooldown and explicit language clears it", func(t *testing.T) {
		isolateI18nAutoRetryState(t)
		calls := 0
		mu.Lock()
		autoLanguageRetryCooldown = time.Hour
		systemLanguageDetector = func() (string, bool) {
			calls++
			if calls == 1 {
				return LangEn, false
			}
			return LangZhCN, true
		}
		mu.Unlock()

		SetLanguage(LangAuto)
		firstGot := GetLanguage()
		if firstGot != LangEn || calls != 1 {
			t.Fatalf("first auto failed probe = %q calls=%d, want %q calls=1", firstGot, calls, LangEn)
		}
		// Manual retry via SetLanguage(auto) must not wait for cooldown.
		SetLanguage(LangAuto)
		if got := GetLanguage(); got != LangZhCN || calls != 2 {
			t.Fatalf("manual auto retry = %q calls=%d, want %q calls=2", got, calls, LangZhCN)
		}

		// Put state back into failed cooldown, then switch to explicit language.
		mu.Lock()
		systemLanguageDetector = func() (string, bool) { calls++; return LangEn, false }
		mu.Unlock()
		SetLanguage(LangAuto)
		SetLanguage(LangZhCN)
		mu.RLock()
		retryAfter, initExplicit := autoRetryAfter, activeInitialized
		mu.RUnlock()
		if !retryAfter.IsZero() || !initExplicit {
			t.Fatalf("explicit SetLanguage left retryAfter=%v init=%v, want zero/true", retryAfter, initExplicit)
		}
	})

	t.Run("concurrent readers during cooldown do not spawn concurrent detectors", func(t *testing.T) {
		isolateI18nAutoRetryState(t)
		var muCalls sync.Mutex
		calls := 0
		mu.Lock()
		autoLanguageRetryCooldown = time.Hour
		systemLanguageDetector = func() (string, bool) {
			muCalls.Lock()
			calls++
			muCalls.Unlock()
			return LangEn, false
		}
		mu.Unlock()

		SetLanguage(LangAuto)

		var wg sync.WaitGroup
		for i := 0; i < 32; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if got := GetLanguage(); got != LangEn {
					t.Errorf("concurrent GetLanguage() = %q, want %q", got, LangEn)
				}
			}()
		}
		wg.Wait()

		muCalls.Lock()
		defer muCalls.Unlock()
		if calls != 1 {
			t.Fatalf("concurrent readers during cooldown caused %d detector calls, want 1", calls)
		}
	})
}
