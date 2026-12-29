package i18n

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestNormalizeLanguage(t *testing.T) {
	cases := map[string]string{
		"":         LangAuto,
		"auto":     LangAuto,
		"AUTO":     LangAuto,
		"zh":       LangZhCN,
		"zh-CN":    LangZhCN,
		"zh_CN":    LangZhCN,
		"zh-Hans":  LangZhCN,
		"zhx":      LangEn, // same boundary rule as DANSER_LANG / matchSupportedLocale
		"zh.UTF-8": LangZhCN,
		"en":       LangEn,
		"en-US":    LangEn,
		"enx":      LangEn,
		"fr":       LangEn,
	}

	for in, want := range cases {
		if got := NormalizeLanguage(in); got != want {
			t.Errorf("NormalizeLanguage(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLanguageSwitchingAndTranslation(t *testing.T) {
	origLang := GetConfiguredLanguage()
	t.Cleanup(func() {
		SetLanguage(origLang)
	})

	SetLanguage(LangEn)
	if IsChinese() {
		t.Fatalf("expected English mode")
	}
	if got := T("Select map"); got != "Select map" {
		t.Errorf("English T(\"Select map\") = %q", got)
	}
	if got := SettingLabel("General"); got != "General" {
		t.Errorf("English SettingLabel(\"General\") = %q", got)
	}
	if got := SettingLabelChinese("General"); got != "常规" {
		t.Errorf("English-mode SettingLabelChinese(\"General\") = %q, want 常规", got)
	}
	if got := SettingLabelChinese("NonExistentSettingKey"); got != "" {
		t.Errorf("SettingLabelChinese missing key = %q, want empty", got)
	}

	SetLanguage(LangZhCN)
	if !IsChinese() {
		t.Fatalf("expected Chinese mode")
	}
	if got := T("Select map"); got == "Select map" || got == "" {
		t.Errorf("Chinese T(\"Select map\") not translated: %q", got)
	}
	if got := Tf("%d replays loaded", 5); got != "已加载 5 个回放" {
		t.Errorf("Chinese Tf(\"%%d replays loaded\", 5) = %q", got)
	}
	if got := SettingLabel("General"); got != "常规" {
		t.Errorf("Chinese SettingLabel(\"General\") = %q, want 常规", got)
	}
	if got := SettingTooltip("It's also used in danser replay mode"); got == "It's also used in danser replay mode" {
		t.Errorf("Chinese SettingTooltip not translated")
	}
	if got := SettingCombo("TopLeft"); got != "左上" {
		t.Errorf("Chinese SettingCombo(\"TopLeft\") = %q, want 左上", got)
	}
	if got := SettingDialog("Select osu! Songs directory"); got == "Select osu! Songs directory" {
		t.Errorf("Chinese SettingDialog not translated")
	}
	if got := T("Untranslated fallback key"); got != "Untranslated fallback key" {
		t.Errorf("fallback key should return original string, got %q", got)
	}

	// Verify corrected context-sensitive setting labels
	labelChecks := map[string]string{
		"Offset":             "位置偏移",
		"Mode":               "模式",
		"During intro":       "开场期间",
		"During drain time":  "游玩期间",
		"During breaks":      "休息期间",
		"Shadowed":           "阴影效果",
		"Max range (ms)":     "最大耗时范围 (ms)",
		"Border fill":        "边框填充比例",
		"Inner offset":       "内部明暗偏移",
		"Outer offset":       "外部明暗偏移",
		"Align to the right": "靠右对齐",
	}
	for k, want := range labelChecks {
		if got := SettingLabel(k); got != want {
			t.Errorf("SettingLabel(%q) = %q, want %q", k, got, want)
		}
	}

	// Verify newly added combos
	if got := SettingCombo("heart"); got == "heart" {
		t.Errorf("SettingCombo(\"heart\") not translated")
	}
	if got := SettingCombo("VBR"); got != "动态码率 (VBR)" {
		t.Errorf("SettingCombo(\"VBR\") = %q, want 动态码率 (VBR)", got)
	}
	if got := SettingLabelChinese("General"); got != "常规" {
		t.Errorf("Chinese-mode SettingLabelChinese(\"General\") = %q, want 常规", got)
	}
	if got := T("Target"); got == "Target" {
		t.Errorf("T(\"Target\") not translated")
	}
	if got := T("Cinema"); got == "Cinema" {
		t.Errorf("T(\"Cinema\") not translated")
	}

	// Lazer data source keys must be present in every map.
	for _, key := range []string{
		"Show Lazer maps",
		"Set the osu!lazer database file in Settings -> General to enable",
		"Loading Lazer maps...\nThis may take a while...",
		"Failed to load Lazer maps: %s",
		"Lazer load failed (hover for details)",
		"Retry",
		"Select Lazer replay",
		"Loading Lazer replays...",
		"Selecting Lazer replay...",
		"No local Lazer replays found",
		"No matching Lazer replays found",
		"Failed to load Lazer replays: %s",
		"Failed to select Lazer replay: %s",
		"Unknown beatmap",
		"Beatmap",
		"Player",
		"Accuracy",
		"No local replay file for this score",
		"The beatmap for this Lazer replay is not available",
	} {
		if got := T(key); got == key || got == "" {
			t.Errorf("zhUI missing translation for %q", key)
		}
	}
	for _, key := range []string{
		"Specify the path to osu!lazer's client.realm file. Loads beatmaps from osu!lazer without using or modifying danser's beatmap database",
		"Failed to load osu!lazer beatmap: %s",
		"osu!lazer realm path is empty",
		"Failed to open osu!lazer database: %s",
		"Failed to read osu!lazer beatmaps: %s",
		"Failed to materialize osu!lazer beatmap: %s",
		"Specify -md5 or -id when using -lazerRealm",
		"Beatmap not found in osu!lazer database (md5=%q, id=%d)",
		"Failed to read osu!lazer skins: %s",
		"Failed to materialize osu!lazer skin %q: %s",
		"osu!lazer skin %q not found",
		"Failed to prepare osu!lazer skin %q: %s",
	} {
		if got := T(key); got == key || got == "" {
			t.Errorf("zhCLI missing translation for %q", key)
		}
	}
	if got := T("Accuracy"); got != "准确度" || got != SettingLabel("Accuracy") {
		t.Errorf("zh Accuracy mismatch: T=%q SettingLabel=%q, want 准确度", got, SettingLabel("Accuracy"))
	}
	if got := SettingLabel("osu!lazer database file"); got == "osu!lazer database file" {
		t.Error("zhSettingsLabels missing osu!lazer database file")
	}
	if got := SettingTooltip("Path to client.realm inside the osu!lazer data directory. Enables loading beatmaps, replays, and legacy skins from osu!lazer read-only without modifying Lazer files or Stable folders"); got == "Path to client.realm inside the osu!lazer data directory. Enables loading beatmaps, replays, and legacy skins from osu!lazer read-only without modifying Lazer files or Stable folders" {
		t.Error("zhSettingsTooltips missing osu!lazer realm tooltip")
	}
	if got := SettingLabel("Show Lazer skins"); got == "Show Lazer skins" {
		t.Error("zhSettingsLabels missing Show Lazer skins")
	}
	if got := SettingTooltip("Show legacy skins imported from osu!lazer instead of Stable's Skins folder. New Lazer skin layouts are not supported"); got == "Show legacy skins imported from osu!lazer instead of Stable's Skins folder. New Lazer skin layouts are not supported" {
		t.Error("zhSettingsTooltips missing Show Lazer skins tooltip")
	}
	for _, key := range []string{"Select osu!lazer database file", "osu!lazer database (*.realm)"} {
		if got := SettingDialog(key); got == key {
			t.Errorf("zhSettingsDialogs missing %q", key)
		}
	}
}

func TestDetectAutoEnvFallback(t *testing.T) {
	t.Setenv("DANSER_LANG", "auto")
	t.Setenv("LC_ALL", "")
	t.Setenv("LC_MESSAGES", "")
	t.Setenv("LANGUAGE", "zh_CN:en_US")
	t.Setenv("LANG", "en_US.UTF-8")

	if got := detectSystemLanguage(); got != LangZhCN {
		t.Errorf("detectSystemLanguage() with DANSER_LANG=auto and LANGUAGE=zh_CN = %q, want %q", got, LangZhCN)
	}
}

func TestDetectLocalePrecedence(t *testing.T) {
	cases := []struct {
		name       string
		danserLang string
		lcAll      string
		lcMessages string
		language   string
		lang       string
		want       string
	}{
		{
			name:  "LC_ALL=C.UTF-8 strictly locks to English over LANG=zh_CN.UTF-8",
			lcAll: "C.UTF-8",
			lang:  "zh_CN.UTF-8",
			want:  LangEn,
		},
		{
			name:  "LC_ALL=c.utf8 case-insensitive strictly locks to English over LANG=zh_CN.UTF-8",
			lcAll: "c.utf8",
			lang:  "zh_CN.UTF-8",
			want:  LangEn,
		},
		{
			name:     "LC_ALL=C strictly locks to English over LANGUAGE=zh_CN",
			lcAll:    "C",
			language: "zh_CN",
			want:     LangEn,
		},
		{
			name:       "LC_ALL=POSIX strictly locks to English over LC_MESSAGES=zh_CN.UTF-8",
			lcAll:      "POSIX",
			lcMessages: "zh_CN.UTF-8",
			want:       LangEn,
		},
		{
			name:       "LC_MESSAGES=C strictly locks to English over LANG=zh_CN.UTF-8",
			lcMessages: "C",
			lang:       "zh_CN.UTF-8",
			want:       LangEn,
		},
		{
			name:       "LC_MESSAGES=POSIX strictly locks to English over LANG=zh_CN.UTF-8",
			lcMessages: "POSIX",
			lang:       "zh_CN.UTF-8",
			want:       LangEn,
		},
		{
			name:       "LC_MESSAGES=C.UTF-8 strictly locks to English over LANG=zh_CN.UTF-8",
			lcMessages: "C.UTF-8",
			lang:       "zh_CN.UTF-8",
			want:       LangEn,
		},
		{
			name:       "LANGUAGE overrides LC_MESSAGES",
			lcMessages: "en_US.UTF-8",
			language:   "zh_CN:en_US",
			want:       LangZhCN,
		},
		{
			name:     "LANGUAGE skips leading empty entry",
			language: ":zh_CN",
			want:     LangZhCN,
		},
		{
			name:     "LANGUAGE respects first supported entry",
			language: "en_US:zh_CN",
			want:     LangEn,
		},
		{
			name:     "LANGUAGE skips C/POSIX/C.UTF-8 entries",
			language: "C:POSIX:C.UTF-8:zh_CN",
			want:     LangZhCN,
		},
		{
			name:     "LANGUAGE skips unsupported language ja before zh_CN",
			language: "ja:zh_CN",
			want:     LangZhCN,
		},
		{
			name:     "LANGUAGE skips unsupported language ja before en_US",
			language: "ja:en_US:zh_CN",
			want:     LangEn,
		},
		{
			name:     "LANGUAGE with only unsupported languages falls through to LANG",
			language: "ja:fr",
			lang:     "zh_CN.UTF-8",
			want:     LangZhCN,
		},
		{
			name:     "LC_ALL overrides LANGUAGE",
			lcAll:    "en_US.UTF-8",
			language: "zh_CN",
			want:     LangEn,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DANSER_LANG", tc.danserLang)
			t.Setenv("LC_ALL", tc.lcAll)
			t.Setenv("LC_MESSAGES", tc.lcMessages)
			t.Setenv("LANGUAGE", tc.language)
			t.Setenv("LANG", tc.lang)

			if got := detectSystemLanguage(); got != tc.want {
				t.Errorf("detectSystemLanguage() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDetectEnvLanguageIgnored(t *testing.T) {
	cases := []struct {
		name       string
		danserLang string
		lcAll      string
		lcMessages string
		language   string
		lang       string
	}{
		{
			name: "all unset or empty",
		},
		{
			name:       "DANSER_LANG=auto only",
			danserLang: "auto",
		},
		{
			name: "LANG=C.UTF-8",
			lang: "C.UTF-8",
		},
		{
			name: "LANG=c.utf8",
			lang: "c.utf8",
		},
		{
			name:     "LANGUAGE only ignored entries",
			language: "C:POSIX:C.UTF-8:",
		},
		{
			name:     "LANGUAGE only unsupported entries",
			language: "ja:fr",
		},
		{
			name:       "all env vars auto or ignored POSIX locales",
			danserLang: "AUTO",
			lcAll:      "",
			language:   "C:POSIX:C.UTF-8:",
			lang:       "POSIX",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DANSER_LANG", tc.danserLang)
			t.Setenv("LC_ALL", tc.lcAll)
			t.Setenv("LC_MESSAGES", tc.lcMessages)
			t.Setenv("LANGUAGE", tc.language)
			t.Setenv("LANG", tc.lang)

			if got, ok := detectEnvLanguage(); ok || got != "" {
				t.Errorf("detectEnvLanguage() = (%q, %v), want (\"\", false)", got, ok)
			}
		})
	}
}

func TestDetectEnvLanguageLCAllStrict(t *testing.T) {
	for _, lcAll := range []string{"C", "POSIX", "C.UTF-8", "c.utf8"} {
		t.Run(lcAll, func(t *testing.T) {
			t.Setenv("DANSER_LANG", "")
			t.Setenv("LC_ALL", lcAll)
			t.Setenv("LANGUAGE", "zh_CN")
			t.Setenv("LC_MESSAGES", "zh_CN.UTF-8")
			t.Setenv("LANG", "zh_CN.UTF-8")

			got, ok := detectEnvLanguage()
			if !ok || got != LangEn {
				t.Errorf("detectEnvLanguage() with LC_ALL=%q = (%q, %v), want (%q, true)", lcAll, got, ok, LangEn)
			}
		})
	}
}

func TestDetectEnvLanguageLCMessagesStrict(t *testing.T) {
	for _, lcMsg := range []string{"C", "POSIX", "C.UTF-8", "c.utf8"} {
		t.Run(lcMsg, func(t *testing.T) {
			t.Setenv("DANSER_LANG", "")
			t.Setenv("LC_ALL", "")
			t.Setenv("LANGUAGE", "")
			t.Setenv("LC_MESSAGES", lcMsg)
			t.Setenv("LANG", "zh_CN.UTF-8")

			got, ok := detectEnvLanguage()
			if !ok || got != LangEn {
				t.Errorf("detectEnvLanguage() with LC_MESSAGES=%q = (%q, %v), want (%q, true)", lcMsg, got, ok, LangEn)
			}
		})
	}
}

func TestLazerSkinLabelTranslations(t *testing.T) {
	origLang := GetConfiguredLanguage()
	t.Cleanup(func() { SetLanguage(origLang) })

	cases := []struct {
		key    string
		args   []any
		zhWant string
	}{
		{"%s (Lazer)", []any{"MySkin"}, "MySkin (Lazer 皮肤)"},
		{"%s (Lazer, %s)", []any{"MySkin", "abcd1234"}, "MySkin (Lazer 皮肤, abcd1234)"},
		{"%s (Lazer, hidden)", []any{"MySkin"}, "MySkin (Lazer 皮肤, 已隐藏)"},
		{"%s (Lazer, unavailable)", []any{"MySkin"}, "MySkin (Lazer 皮肤, 不可用)"},
	}

	SetLanguage(LangZhCN)
	for _, tc := range cases {
		if _, ok := zhUI[tc.key]; !ok {
			t.Errorf("zhUI missing key %q", tc.key)
		}
		if got := Tf(tc.key, tc.args...); got != tc.zhWant {
			t.Errorf("Chinese Tf(%q) = %q, want %q", tc.key, got, tc.zhWant)
		}
	}

	SetLanguage(LangEn)
	if got := Tf("%s (Lazer, hidden)", "MySkin"); got != "MySkin (Lazer, hidden)" {
		t.Errorf("English Tf fallback = %q, want %q", got, "MySkin (Lazer, hidden)")
	}
}

func TestSetLanguageDoesNotHoldLockDuringSystemDetection(t *testing.T) {
	origLang := GetConfiguredLanguage()
	mu.Lock()
	origDetector := systemLanguageDetector
	mu.Unlock()
	t.Cleanup(func() {
		mu.Lock()
		systemLanguageDetector = origDetector
		mu.Unlock()
		SetLanguage(origLang)
	})

	SetLanguage(LangEn)

	entered := make(chan struct{})
	release := make(chan struct{})
	mu.Lock()
	systemLanguageDetector = func() (string, bool) {
		// Calling read helpers synchronously inside the detector would deadlock
		// immediately if SetLanguage held mu.Lock().
		if got := GetLanguage(); got != LangEn {
			t.Errorf("GetLanguage() during detection = %q, want %q", got, LangEn)
		}
		if got := T("Select map"); got != "Select map" {
			t.Errorf("T() during detection = %q, want Select map", got)
		}
		close(entered)
		<-release
		return LangZhCN, true
	}
	mu.Unlock()

	done := make(chan struct{})
	go func() {
		SetLanguage(LangAuto)
		close(done)
	}()

	<-entered

	readerDone := make(chan struct{})
	go func() {
		if got := GetLanguage(); got != LangEn {
			t.Errorf("concurrent GetLanguage() = %q, want %q", got, LangEn)
		}
		if got := T("Select map"); got != "Select map" {
			t.Errorf("concurrent T() = %q, want Select map", got)
		}
		close(readerDone)
	}()

	<-readerDone
	close(release)
	<-done

	if got := GetConfiguredLanguage(); got != LangAuto {
		t.Fatalf("GetConfiguredLanguage() = %q, want %q", got, LangAuto)
	}
	if got := GetLanguage(); got != LangZhCN {
		t.Fatalf("GetLanguage() = %q, want %q", got, LangZhCN)
	}
}

func TestSetLanguageAutoDoesNotOverwriteLaterExplicitLanguage(t *testing.T) {
	origLang := GetConfiguredLanguage()
	mu.Lock()
	origDetector := systemLanguageDetector
	mu.Unlock()

	entered := make(chan struct{})
	release := make(chan struct{})
	releaseOnce := sync.OnceFunc(func() { close(release) })
	autoDone := make(chan struct{})
	t.Cleanup(func() {
		// Release the detector and wait for the auto goroutine to exit before
		// restoring globals so it cannot observe a restored detector.
		releaseOnce()
		select {
		case <-autoDone:
		case <-time.After(5 * time.Second):
		}
		mu.Lock()
		systemLanguageDetector = origDetector
		mu.Unlock()
		SetLanguage(origLang)
	})

	SetLanguage(LangEn)

	mu.Lock()
	systemLanguageDetector = func() (string, bool) {
		close(entered)
		<-release
		return LangZhCN, true
	}
	mu.Unlock()

	go func() {
		SetLanguage(LangAuto)
		close(autoDone)
	}()

	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("SetLanguage(LangAuto) did not start system detection")
	}

	explicitDone := make(chan struct{})
	go func() {
		SetLanguage(LangEn)
		close(explicitDone)
	}()

	select {
	case <-explicitDone:
	case <-time.After(5 * time.Second):
		t.Fatal("SetLanguage(LangEn) blocked behind in-flight auto detection")
	}

	releaseOnce()
	select {
	case <-autoDone:
	case <-time.After(5 * time.Second):
		t.Fatal("SetLanguage(LangAuto) did not finish after releasing detection")
	}

	if got := GetConfiguredLanguage(); got != LangEn {
		t.Errorf("GetConfiguredLanguage() = %q, want %q", got, LangEn)
	}
	if got := GetLanguage(); got != LangEn {
		t.Errorf("GetLanguage() = %q, want %q", got, LangEn)
	}
}

// TestGetLanguageAutoConcurrentDetectionReturnsResolvedLanguage reproduces the
// startup race where GetLanguage finishes detecting while a concurrent
// SetLanguage(LangAuto) has already bumped langSeq but has not published
// activeLang yet. GetLanguage must return its resolved language instead of the
// uninitialized "en" placeholder and must not publish its stale result.
func TestGetLanguageAutoConcurrentDetectionReturnsResolvedLanguage(t *testing.T) {
	mu.Lock()
	origConfigured := configuredLang
	origActive := activeLang
	origInit := activeInitialized
	origDetector := systemLanguageDetector
	origSeq := langSeq
	mu.Unlock()
	t.Cleanup(func() {
		mu.Lock()
		configuredLang = origConfigured
		activeLang = origActive
		activeInitialized = origInit
		systemLanguageDetector = origDetector
		langSeq = origSeq
		mu.Unlock()
	})

	aEntered := make(chan struct{})
	aRelease := make(chan struct{})
	bEntered := make(chan struct{})
	bRelease := make(chan struct{})
	aReleaseOnce := sync.OnceFunc(func() { close(aRelease) })
	bReleaseOnce := sync.OnceFunc(func() { close(bRelease) })
	defer aReleaseOnce()
	defer bReleaseOnce()

	var calls atomic.Int32
	mu.Lock()
	configuredLang = LangAuto
	activeLang = LangEn
	activeInitialized = false
	langSeq = 0
	systemLanguageDetector = func() (string, bool) {
		switch calls.Add(1) {
		case 1:
			// A: GetLanguage's lazy detection.
			close(aEntered)
			<-aRelease
		case 2:
			// B: SetLanguage(LangAuto) detection, started after A entered.
			close(bEntered)
			<-bRelease
		default:
			t.Errorf("systemLanguageDetector called more than twice")
		}
		return LangZhCN, true
	}
	mu.Unlock()

	waitFor := func(name string, ch <-chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for %s", name)
		}
	}

	aDone := make(chan string, 1)
	go func() {
		aDone <- GetLanguage()
	}()
	waitFor("GetLanguage detector entry", aEntered)

	bDone := make(chan struct{})
	go func() {
		SetLanguage(LangAuto)
		close(bDone)
	}()
	waitFor("SetLanguage(LangAuto) detector entry", bEntered)

	// B has incremented langSeq but has not published activeLang yet, so
	// activeInitialized is still false. Let A finish first.
	aReleaseOnce()

	var gotA string
	select {
	case gotA = <-aDone:
	case <-time.After(5 * time.Second):
		t.Fatal("GetLanguage did not finish after releasing its detector")
	}
	if gotA != LangZhCN {
		t.Errorf("GetLanguage() = %q during concurrent auto detection, want %q", gotA, LangZhCN)
	}

	mu.RLock()
	activeAfterA := activeLang
	initAfterA := activeInitialized
	mu.RUnlock()
	if activeAfterA != LangEn || initAfterA {
		t.Errorf("stale GetLanguage result published: activeLang=%q activeInitialized=%v, want %q/false", activeAfterA, initAfterA, LangEn)
	}

	bReleaseOnce()
	waitFor("SetLanguage(LangAuto) completion", bDone)

	if got := GetConfiguredLanguage(); got != LangAuto {
		t.Errorf("GetConfiguredLanguage() = %q, want %q", got, LangAuto)
	}
	if got := GetLanguage(); got != LangZhCN {
		t.Errorf("final GetLanguage() = %q, want %q", got, LangZhCN)
	}
}

func TestLazySystemLanguageDetection(t *testing.T) {
	mu.Lock()
	origConfigured := configuredLang
	origActive := activeLang
	origInit := activeInitialized
	origDetector := systemLanguageDetector
	origSeq := langSeq
	mu.Unlock()
	t.Cleanup(func() {
		mu.Lock()
		configuredLang = origConfigured
		activeLang = origActive
		activeInitialized = origInit
		systemLanguageDetector = origDetector
		langSeq = origSeq
		mu.Unlock()
	})

	calls := 0
	mu.Lock()
	configuredLang = LangAuto
	activeLang = LangEn
	activeInitialized = false
	systemLanguageDetector = func() (string, bool) {
		// Must not hold mu when lazily detecting.
		mu.RLock()
		_ = configuredLang
		mu.RUnlock()
		calls++
		return LangZhCN, true
	}
	mu.Unlock()

	SetLanguage(LangEn)
	if calls != 0 {
		t.Fatalf("explicit SetLanguage(LangEn) invoked detector %d times, want 0", calls)
	}
	if got := GetLanguage(); got != LangEn {
		t.Fatalf("GetLanguage() = %q, want %q", got, LangEn)
	}
	if calls != 0 {
		t.Fatalf("GetLanguage() after explicit SetLanguage invoked detector %d times, want 0", calls)
	}

	mu.Lock()
	configuredLang = LangAuto
	activeLang = LangEn
	activeInitialized = false
	mu.Unlock()

	if got := GetLanguage(); got != LangZhCN {
		t.Fatalf("lazy GetLanguage() = %q, want %q", got, LangZhCN)
	}
	if calls != 1 {
		t.Fatalf("lazy GetLanguage() invoked detector %d times, want 1", calls)
	}
	if got := GetLanguage(); got != LangZhCN {
		t.Fatalf("cached GetLanguage() = %q, want %q", got, LangZhCN)
	}
	if calls != 1 {
		t.Fatalf("cached GetLanguage() invoked detector %d times, want 1", calls)
	}
}
