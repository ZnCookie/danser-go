package i18n

import (
	"context"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseAppleLanguages(t *testing.T) {
	cases := []struct {
		name   string
		output string
		want   []string
	}{
		{
			name:   "multiline plist list",
			output: "(\n    \"zh-Hans-CN\",\n    \"en-US\"\n)\n",
			want:   []string{"zh-Hans-CN", "en-US"},
		},
		{
			name:   "single line list with bare entries",
			output: `("zh-Hans", en-US, Base)`,
			want:   []string{"zh-Hans", "en-US"},
		},
		{
			name:   "ignores C and POSIX locales",
			output: "(\n\tC,\n\tPOSIX,\n\t\"ja-JP\",\n\t\"zh-Hant-TW\"\n)",
			want:   []string{"ja-JP", "zh-Hant-TW"},
		},
		{
			name:   "empty list",
			output: "(\n)\n",
			want:   []string{},
		},
		{
			name:   "escaped quotes",
			output: `("zh-Hans\"CN")`,
			want:   []string{`zh-Hans"CN`},
		},
		{
			name:   "overlong quoted entry is skipped, later entries kept",
			output: "(\n    \"" + "zh-" + strings.Repeat("x", 100) + "\",\n    \"zh-Hans-CN\"\n)\n",
			want:   []string{"zh-Hans-CN"},
		},
		{
			name:   "overlong bare entry is skipped, later entries kept",
			output: "(" + "zh-" + strings.Repeat("x", 100) + ", en-US)",
			want:   []string{"en-US"},
		},
		{
			name:   "63 char garbage prefix is skipped instead of truncating to a prefix",
			output: "(\"" + strings.Repeat("x", 63) + "zh-Hans-CN\", \"en-US\")",
			want:   []string{"en-US"},
		},
		{
			name:   "entry at exact max length is kept",
			output: "(\"" + strings.Repeat("a", 64) + "\", en-US)",
			want:   []string{strings.Repeat("a", 64), "en-US"},
		},
		{
			name:   "unterminated quoted string is skipped",
			output: `("zh`,
			want:   []string{},
		},
		{
			name:   "unterminated trailing quoted string keeps earlier complete entries",
			output: `("en-US", "zh`,
			want:   []string{"en-US"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseAppleLanguages(tc.output)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("parseAppleLanguages(%q) = %#v, want %#v", tc.output, got, tc.want)
			}
		})
	}
}

func TestPreferredLanguageFromAppleLanguages(t *testing.T) {
	cases := []struct {
		name   string
		output string
		want   string
	}{
		{
			name:   "chinese first",
			output: "(\n    \"zh-Hans-CN\",\n    \"en-US\"\n)",
			want:   LangZhCN,
		},
		{
			name:   "english first",
			output: "(\n    \"en-GB\",\n    \"zh-Hans-CN\"\n)",
			want:   LangEn,
		},
		{
			name:   "skips unsupported entries",
			output: "(\n    \"ja-JP\",\n    \"zh-Hans\"\n)",
			want:   LangZhCN,
		},
		{
			name:   "empty list falls back to empty string",
			output: "(\n)",
			want:   "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := preferredLanguageFromAppleLanguages(tc.output); got != tc.want {
				t.Errorf("preferredLanguageFromAppleLanguages(%q) = %q, want %q", tc.output, got, tc.want)
			}
		})
	}
}

func TestMatchSupportedLocaleBoundaries(t *testing.T) {
	cases := []struct {
		name   string
		input  string
		want   string
		wantOK bool
	}{
		{name: "zh-Hans-CN", input: "zh-Hans-CN", want: LangZhCN, wantOK: true},
		{name: "zh_CN.UTF-8", input: "zh_CN.UTF-8", want: LangZhCN, wantOK: true},
		{name: "zh", input: "zh", want: LangZhCN, wantOK: true},
		{name: "zh@variant", input: "zh@variant", want: LangZhCN, wantOK: true},
		{name: "en-US", input: "en-US", want: LangEn, wantOK: true},
		{name: "en", input: "en", want: LangEn, wantOK: true},
		{name: "en_GB", input: "en_GB", want: LangEn, wantOK: true},
		{name: "zhx is not Chinese", input: "zhx", wantOK: false},
		{name: "eo is not English", input: "eo", wantOK: false},
		{name: "eno is not English", input: "eno", wantOK: false},
		{name: "empty", input: "", wantOK: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := matchSupportedLocale(tc.input)
			if ok != tc.wantOK || got != tc.want {
				t.Errorf("matchSupportedLocale(%q) = (%q, %v), want (%q, %v)", tc.input, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestPreferredLanguageCacheRetriesAfterFailure(t *testing.T) {
	var cache preferredLanguageCache

	attempts := 0
	probe := func() (string, error) {
		attempts++
		if attempts == 1 {
			return "", context.DeadlineExceeded
		}
		return "(\n    \"zh-Hans-CN\",\n    \"en-US\"\n)", nil
	}

	if got := cache.resolve(probe); got != "" {
		t.Fatalf("first resolve() = %q, want empty after failure", got)
	}
	if got := cache.resolve(probe); got != LangZhCN {
		t.Fatalf("second resolve() = %q, want %q", got, LangZhCN)
	}
	if got := cache.resolve(probe); got != LangZhCN {
		t.Fatalf("cached resolve() = %q, want %q", got, LangZhCN)
	}
	if attempts != 2 {
		t.Errorf("probe calls = %d, want 2 (success is cached)", attempts)
	}
}

func TestPreferredLanguageCacheCachesSuccessfulEmptyResult(t *testing.T) {
	var cache preferredLanguageCache

	attempts := 0
	probe := func() (string, error) {
		attempts++
		return "(\n)", nil
	}

	if got := cache.resolve(probe); got != "" {
		t.Fatalf("first resolve() = %q, want empty for unsupported list", got)
	}
	if got := cache.resolve(probe); got != "" {
		t.Fatalf("cached resolve() = %q, want empty", got)
	}
	if attempts != 1 {
		t.Errorf("probe calls = %d, want 1 (successful empty probe is cached)", attempts)
	}
}

func TestPreferredLanguageCacheDoesNotHoldMutexDuringProbe(t *testing.T) {
	var cache preferredLanguageCache
	probeStarted := make(chan struct{})
	releaseProbe := make(chan struct{})
	resultCh := make(chan string, 1)

	go func() {
		resultCh <- cache.resolve(func() (string, error) {
			close(probeStarted)
			<-releaseProbe
			return "(\n    \"zh-Hans-CN\"\n)", nil
		})
	}()

	<-probeStarted
	if !cache.mu.TryLock() {
		close(releaseProbe)
		t.Fatal("resolve() held preferredLanguageCache.mu while external probe was running")
	}
	cache.mu.Unlock()
	close(releaseProbe)

	select {
	case got := <-resultCh:
		if got != LangZhCN {
			t.Fatalf("resolve() = %q, want %q", got, LangZhCN)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("resolve() did not finish after probe was released")
	}
}

func TestPreferredLanguageCacheConcurrentResolveSingleFlight(t *testing.T) {
	var cache preferredLanguageCache
	var calls atomic.Int32

	probe := func() (string, error) {
		calls.Add(1)
		time.Sleep(10 * time.Millisecond)
		return "(\n    \"en-US\"\n)", nil
	}

	const goroutines = 8
	results := make(chan string, goroutines)
	for i := 0; i < goroutines; i++ {
		go func() {
			results <- cache.resolve(probe)
		}()
	}
	for i := 0; i < goroutines; i++ {
		select {
		case got := <-results:
			if got != LangEn {
				t.Fatalf("concurrent resolve() = %q, want %q", got, LangEn)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("concurrent resolve() timed out")
		}
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("probe ran %d times, want 1 (single-flight while probe outside lock)", got)
	}
}

func TestNormalizeLanguageMatchesLocaleBoundary(t *testing.T) {
	for _, tag := range []string{"zhx", "enx", "zh-CN", "zh-Hans", "zh.UTF-8", "zh@foo", "en_US"} {
		want := localeToLanguage(tag)
		if got := NormalizeLanguage(tag); got != want {
			t.Errorf("NormalizeLanguage(%q) = %q, want %q (matching localeToLanguage)", tag, got, want)
		}
	}

	t.Setenv("DANSER_LANG", "zhx")
	got, ok := detectEnvLanguage()
	if !ok || got != NormalizeLanguage("zhx") {
		t.Errorf("DANSER_LANG=zhx -> (%q, %v), NormalizeLanguage(zhx) = %q; want consistent fallback", got, ok, NormalizeLanguage("zhx"))
	}
}

func TestResolveSystemLanguage(t *testing.T) {
	clearEnv := func(t *testing.T) {
		t.Helper()
		for _, name := range []string{"DANSER_LANG", "LC_ALL", "LANGUAGE", "LC_MESSAGES", "LANG"} {
			t.Setenv(name, "")
		}
	}

	t.Run("environment wins over preferred list", func(t *testing.T) {
		clearEnv(t)
		t.Setenv("LC_ALL", "zh_CN.UTF-8")

		if got := resolveSystemLanguage(func() string { return LangEn }); got != LangZhCN {
			t.Fatalf("resolveSystemLanguage() = %q, want %q", got, LangZhCN)
		}
	})

	t.Run("preferred list used when environment is unset", func(t *testing.T) {
		clearEnv(t)

		if got := resolveSystemLanguage(func() string { return LangZhCN }); got != LangZhCN {
			t.Fatalf("resolveSystemLanguage() = %q, want %q", got, LangZhCN)
		}
	})

	t.Run("auto preferred value resolves to English", func(t *testing.T) {
		clearEnv(t)

		if got := resolveSystemLanguage(func() string { return LangAuto }); got != LangEn {
			t.Fatalf("resolveSystemLanguage() = %q, want %q", got, LangEn)
		}
	})

	t.Run("empty preferred list falls back to English", func(t *testing.T) {
		clearEnv(t)

		if got := resolveSystemLanguage(func() string { return "" }); got != LangEn {
			t.Fatalf("resolveSystemLanguage() = %q, want %q", got, LangEn)
		}
	})

	t.Run("nil preferred provider falls back to English", func(t *testing.T) {
		clearEnv(t)

		if got := resolveSystemLanguage(nil); got != LangEn {
			t.Fatalf("resolveSystemLanguage() = %q, want %q", got, LangEn)
		}
	})
}

func TestPreferredLanguageCacheSharesInFlightFailureWithoutReprobing(t *testing.T) {
	var cache preferredLanguageCache
	var calls atomic.Int32

	probe1Started := make(chan struct{})
	releaseProbe1 := make(chan struct{})
	neverReleaseExtra := make(chan struct{})
	t.Cleanup(func() { close(neverReleaseExtra) })

	probe1 := func() (string, error) {
		calls.Add(1)
		close(probe1Started)
		<-releaseProbe1
		return "", context.DeadlineExceeded
	}
	// Any concurrent caller that mistakenly re-probes after failure will block
	// here instead of resolving, making the bug fail loudly via timeout.
	extraProbe := func() (string, error) {
		calls.Add(1)
		<-neverReleaseExtra
		return "", context.DeadlineExceeded
	}

	// Ensure all concurrent waiters have joined the in-flight probe before
	// releasing probe1.
	const waiters = 6
	startGate := make(chan struct{})
	waiting := make(chan struct{}, waiters)
	waiterResults := make(chan string, waiters)
	cache.onWait = func() {
		waiting <- struct{}{}
	}
	firstDone := make(chan string, 1)
	go func() { firstDone <- cache.resolve(probe1) }()
	<-probe1Started

	for i := 0; i < waiters; i++ {
		go func() {
			<-startGate
			waiterResults <- cache.resolve(extraProbe)
		}()
	}
	close(startGate)
	for i := 0; i < waiters; i++ {
		select {
		case <-waiting:
		case <-time.After(time.Second):
			t.Fatalf("waiter %d did not join in-flight probe", i)
		}
	}
	close(releaseProbe1)

	select {
	case got := <-firstDone:
		if got != "" {
			t.Fatalf("first resolve() = %q, want empty on failure", got)
		}
	case <-time.After(time.Second):
		t.Fatal("first resolve() did not return after failure")
	}

	timeout := time.After(time.Second)
	for i := 0; i < waiters; i++ {
		select {
		case got := <-waiterResults:
			if got != "" {
				t.Fatalf("waiter %d resolve() = %q, want empty shared failure", i, got)
			}
		case <-timeout:
			t.Fatalf("waiter %d re-probed after in-flight failure and deadlocked (calls=%d)", i, calls.Load())
		}
	}

	if got := calls.Load(); got != 1 {
		t.Fatalf("probe calls = %d, want 1 (in-flight failure shared by all waiters)", got)
	}

	// A later (non-concurrent) call after failure must retry and succeed.
	// Also verify resolve() does not panic / misbehave on nil probe after failure.
	if got := cache.resolve(nil); got != "" {
		t.Fatalf("resolve(nil) after failure = %q, want empty", got)
	}
	if got := cache.resolve(func() (string, error) {
		return "(\n    \"zh-Hans-CN\"\n)", nil
	}); got != LangZhCN {
		t.Fatalf("later resolve() = %q, want %q (retry after failure)", got, LangZhCN)
	}
}

func TestPreferredLanguageCacheProbePanicUnblocksWaitersAndRecoversState(t *testing.T) {
	var cache preferredLanguageCache
	waiterJoined := make(chan struct{}, 1)
	cache.onWait = func() {
		waiterJoined <- struct{}{}
	}

	probeStarted := make(chan struct{})
	releasePanic := make(chan struct{})
	panickedVal := make(chan any, 1)
	firstReturned := make(chan string, 1)
	go func() {
		defer func() { panickedVal <- recover() }()
		got := cache.resolve(func() (string, error) {
			close(probeStarted)
			<-releasePanic
			panic("boom in defaults")
		})
		firstReturned <- got
	}()

	<-probeStarted

	waiterDone := make(chan string, 1)
	go func() {
		waiterDone <- cache.resolve(func() (string, error) {
			return "", context.DeadlineExceeded
		})
	}()
	select {
	case <-waiterJoined:
	case <-time.After(time.Second):
		t.Fatal("waiter did not join in-flight probe before panic release")
	}
	close(releasePanic)

	select {
	case v := <-panickedVal:
		if v != "boom in defaults" {
			t.Fatalf("recovered panic = %v, want 'boom in defaults'", v)
		}
	case <-time.After(time.Second):
		t.Fatal("panicking resolve did not propagate panic after cleanup")
	}

	select {
	case got := <-waiterDone:
		if got != "" {
			t.Fatalf("waiter resolve() = %q, want empty after peer probe panic", got)
		}
	case <-time.After(time.Second):
		t.Fatal("waiter remained deadlocked after probe panic")
	}

	select {
	case <-firstReturned:
		t.Fatal("panicking resolve unexpectedly returned normally")
	default:
	}

	cache.mu.Lock()
	inFlight := cache.inFlight
	cached := cache.cached
	cache.mu.Unlock()
	if inFlight != nil {
		t.Fatal("inFlight was not cleared after probe panic")
	}
	if cached {
		t.Fatal("panicking probe must not mark cache as cached")
	}

	// Subsequent resolve with a working probe must still succeed and cache.
	if got := cache.resolve(func() (string, error) {
		return "(\n    \"zh-Hans-CN\"\n)", nil
	}); got != LangZhCN {
		t.Fatalf("resolve after panic = %q, want %q", got, LangZhCN)
	}
}
