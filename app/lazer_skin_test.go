package app

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wieku/danser-go/app/i18n"
	"github.com/wieku/danser-go/app/lazer"
	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/app/skin"
	"github.com/wieku/danser-go/framework/env"
)

func TestParseLazerSkinID(t *testing.T) {
	cases := []struct {
		name string
		want string
		ok   bool
	}{
		{"lazer:1234567890abcdef1234567890abcdef", "1234567890abcdef1234567890abcdef", true},
		{"lazer:A4855E10-83BB-47C4-B570-310B2DD44106", "a4855e1083bb47c4b570310b2dd44106", true},
		{"lazer:skin-1_A", "skin-1_a", true},
		{"lazer:ABCDEF12", "abcdef12", true},
		{"default", "", false},
		{"lazer:", "", false},
		{"lazer:../evil", "", false},
		{"lazer:a/b", "", false},
		{"lazer:a\\b", "", false},
		{"lazer:a b", "", false},
		{"lazer:CON", "", false},
		{"lazer:nul", "", false},
		{"lazer:COM1", "", false},
		{"lazer:lpt9", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := parseLazerSkinID(tc.name)
			if got != tc.want || ok != tc.ok {
				t.Errorf("parseLazerSkinID(%q) = (%q, %v), want (%q, %v)", tc.name, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestMaterializeLazerSkinFromListNotFound(t *testing.T) {
	env.Init("danser")

	origLang := i18n.GetConfiguredLanguage()
	i18n.SetLanguage(i18n.LangEn)
	t.Cleanup(func() { i18n.SetLanguage(origLang) })

	if _, err := materializeLazerSkinFromList(nil, "lazer:abc123", "abc123"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("expected not found error, got %v", err)
	}
}

func TestPrepareLazerSkinsDoesNotPanic(t *testing.T) {
	env.Init("danser")
	cleanupLazerSession()

	origLang := i18n.GetConfiguredLanguage()
	origCurrent := settings.Skin.CurrentSkin
	origFallback := settings.Skin.FallbackSkin
	origLazerPath := settings.General.OsuLazerRealmPath
	i18n.SetLanguage(i18n.LangEn)
	t.Cleanup(func() {
		i18n.SetLanguage(origLang)
		settings.Skin.CurrentSkin = origCurrent
		settings.Skin.FallbackSkin = origFallback
		settings.General.OsuLazerRealmPath = origLazerPath
		cleanupLazerSession()
	})

	settings.General.OsuLazerRealmPath = ""
	settings.Skin.CurrentSkin = "default"
	settings.Skin.FallbackSkin = "default"
	prepareLazerSkins("", nil)

	// Invalid lazer-prefixed names log a warning and never open the realm.
	settings.Skin.CurrentSkin = "lazer:../evil"
	settings.Skin.FallbackSkin = "lazer:CON"
	prepareLazerSkins("", nil)

	// Lazer-prefixed names with no realm path log a warning and continue.
	settings.Skin.CurrentSkin = "lazer:abc123"
	settings.Skin.FallbackSkin = "lazer:def456"
	prepareLazerSkins("", nil)

	// Non-empty realmOverride is accepted without panicking even when settings path is empty.
	prepareLazerSkins(filepath.Join(t.TempDir(), "missing.realm"), nil)
}

func TestResolveLazerSkinRealmPrecedence(t *testing.T) {
	origLazerPath := settings.General.OsuLazerRealmPath
	t.Cleanup(func() { settings.General.OsuLazerRealmPath = origLazerPath })

	settings.General.OsuLazerRealmPath = "/configured/client.realm"
	if got := resolveLazerSkinRealm(""); got != settings.General.GetLazerRealmPath() {
		t.Errorf("empty override got %q, want configured path %q", got, settings.General.GetLazerRealmPath())
	}
	if got := resolveLazerSkinRealm("   "); got != settings.General.GetLazerRealmPath() {
		t.Errorf("whitespace override got %q, want configured path %q", got, settings.General.GetLazerRealmPath())
	}
	if got := resolveLazerSkinRealm(" /override/client.realm "); got != "/override/client.realm" {
		t.Errorf("non-empty override got %q, want %q", got, "/override/client.realm")
	}
}

func TestPureStableLazerSkinResolutionWithoutSession(t *testing.T) {
	env.Init("danser")
	cleanupLazerSession()

	origCurrent := settings.Skin.CurrentSkin
	origFallback := settings.Skin.FallbackSkin
	origLazerPath := settings.General.OsuLazerRealmPath
	t.Cleanup(func() {
		settings.Skin.CurrentSkin = origCurrent
		settings.Skin.FallbackSkin = origFallback
		settings.General.OsuLazerRealmPath = origLazerPath
		cleanupLazerSession()
	})
	t.Setenv(lazer.EnvSessionCacheDir, "")

	defaultSkinsDir := filepath.Join(env.DataDir(), "lazer-cache", "skins")
	checkDefaultDir := func(label string) {
		t.Helper()
		lazerSessionMu.Lock()
		hasSession := appLazerSession != nil
		lazerSessionMu.Unlock()
		if hasSession {
			t.Fatalf("%s: appLazerSession initialized unexpectedly", label)
		}
		got, ok := skin.ResolveLazerSkinDir("lazer:abcdef")
		want := filepath.Join(defaultSkinsDir, "abcdef")
		if !ok || got != want || strings.Contains(got, "session-") {
			t.Fatalf("%s: ResolveLazerSkinDir = (%q, %v), want (%q, true) without session-", label, got, ok, want)
		}
	}

	// Pure Stable startup with no -lazerRealm and stable skins must not initialize a session.
	settings.General.OsuLazerRealmPath = ""
	settings.Skin.CurrentSkin = "default"
	settings.Skin.FallbackSkin = "MyStableSkin"
	skin.SetLazerSkinsDir("")
	checkDefaultDir("pure stable initial state")
	prepareLazerSkins("", nil)
	checkDefaultDir("after prepareLazerSkins with stable skins")

	// A lazer: target without any configured realm also must not initialize a session.
	settings.Skin.CurrentSkin = "lazer:abcdef"
	prepareLazerSkins("", nil)
	checkDefaultDir("after prepareLazerSkins with lazer target and empty realm")
	settings.Skin.CurrentSkin = "lazer:../invalid"
	prepareLazerSkins(filepath.Join(t.TempDir(), "client.realm"), nil)
	checkDefaultDir("after prepareLazerSkins with invalid lazer target")

	// A valid lazer: target with a non-empty realm initializes the lazy session
	// and points skin resolution at that session's skins directory.
	settings.Skin.CurrentSkin = "lazer:abcdef"
	prepareLazerSkins(filepath.Join(t.TempDir(), "missing.realm"), nil)
	lazerSessionMu.Lock()
	s := appLazerSession
	lazerSessionMu.Unlock()
	if s == nil {
		t.Fatal("expected initLazerSession for valid lazer target with non-empty realm")
	}
	if got, ok := skin.ResolveLazerSkinDir("lazer:abcdef"); !ok || got != filepath.Join(s.SkinsDir(), "abcdef") {
		t.Fatalf("ResolveLazerSkinDir with session = (%q, %v), want under %q", got, ok, s.SkinsDir())
	}
}

func makeTestLazerSkin(t *testing.T, srcDir, id, name string) lazer.Skin {
	t.Helper()
	content := []byte("[General]\nName: " + name + "\n")
	sum := sha256.Sum256(content)
	hash := hex.EncodeToString(sum[:])
	p := filepath.Join(srcDir, id+"-skin.ini")
	if err := os.WriteFile(p, content, 0o644); err != nil {
		t.Fatal(err)
	}
	return lazer.Skin{
		ID:              id,
		Name:            name,
		Hash:            hash,
		Kind:            lazer.SkinLegacy,
		LegacySupported: true,
		FileCount:       1,
		Files:           []lazer.FileRef{{Filename: "skin.ini", Hash: hash, Path: p, Exists: true}},
	}
}

func TestPrepareLazerSkinsOpensRealmOnceAndMatchesCaseInsensitively(t *testing.T) {
	env.Init("danser")
	cleanupLazerSession()

	cacheDir := filepath.Join(lazer.CacheRoot(env.DataDir()), "session-test-skins")
	t.Setenv(lazer.EnvSessionCacheDir, cacheDir)
	t.Setenv(lazer.EnvSessionCacheToken, "test-skins-session-token")
	initLazerSession()

	origLang := i18n.GetConfiguredLanguage()
	origCurrent := settings.Skin.CurrentSkin
	origFallback := settings.Skin.FallbackSkin
	origLazerPath := settings.General.OsuLazerRealmPath
	origOpen := openLazerSkinStore
	origFind := findLazerSkin
	i18n.SetLanguage(i18n.LangEn)
	t.Cleanup(func() {
		openLazerSkinStore = origOpen
		findLazerSkin = origFind
		i18n.SetLanguage(origLang)
		settings.Skin.CurrentSkin = origCurrent
		settings.Skin.FallbackSkin = origFallback
		settings.General.OsuLazerRealmPath = origLazerPath
		cleanupLazerSession()
	})

	srcDir := t.TempDir()
	skinA := makeTestLazerSkin(t, srcDir, "a1b2c3d4e5f6", "Skin A")
	skinB := makeTestLazerSkin(t, srcDir, "f6e5d4c3b2a1", "Skin B")

	openCalls := 0
	findCalls := 0
	openedStore := &lazer.Store{RealmPath: "/fake/client.realm"}
	openLazerSkinStore = func(realmPath string) (*lazer.Store, error) {
		openCalls++
		return openedStore, nil
	}
	findLazerSkin = func(store *lazer.Store, id string) (*lazer.Skin, error) {
		findCalls++
		switch {
		case strings.EqualFold(id, skinA.ID):
			cp := skinA
			return &cp, nil
		case strings.EqualFold(id, skinB.ID):
			cp := skinB
			return &cp, nil
		default:
			return nil, nil
		}
	}

	// Non-lazer skins do not open the realm.
	settings.Skin.CurrentSkin = "default"
	settings.Skin.FallbackSkin = "MyStableSkin"
	prepareLazerSkins("/fake/client.realm", nil)
	if openCalls != 0 || findCalls != 0 {
		t.Fatalf("expected (0 opens, 0 finds) for stable skins, got (%d, %d)", openCalls, findCalls)
	}

	// Two distinct lazer skins (with uppercase IDs) open the realm exactly once,
	// look up only the target IDs via findLazerSkin, and materialize to lowercase cache directories.
	settings.Skin.CurrentSkin = settings.LazerSkinPrefix + strings.ToUpper(skinA.ID)
	settings.Skin.FallbackSkin = settings.LazerSkinPrefix + strings.ToUpper(skinB.ID)
	prepareLazerSkins("/fake/client.realm", nil)
	if openCalls != 1 || findCalls != 2 {
		t.Fatalf("expected (1 open, 2 finds) for two distinct lazer skins, got (%d, %d)", openCalls, findCalls)
	}
	for _, id := range []string{skinA.ID, skinB.ID} {
		iniPath := filepath.Join(lazerCacheRoot(), "skins", id, "skin.ini")
		if _, err := os.Stat(iniPath); err != nil {
			t.Fatalf("expected materialized skin.ini at %q: %v", iniPath, err)
		}
	}

	// Case-only duplicates open the realm once and look up the single ID once.
	openCalls = 0
	findCalls = 0
	settings.Skin.CurrentSkin = settings.LazerSkinPrefix + strings.ToUpper(skinA.ID)
	settings.Skin.FallbackSkin = settings.LazerSkinPrefix + skinA.ID
	prepareLazerSkins("/fake/client.realm", nil)
	if openCalls != 1 || findCalls != 1 {
		t.Fatalf("expected (1 open, 1 find) for case-only duplicate lazer skins, got (%d, %d)", openCalls, findCalls)
	}

	// Pre-opened store matching realm path is reused without calling openLazerSkinStore.
	realmPath := filepath.Join(t.TempDir(), "client.realm")
	preopened := &lazer.Store{RealmPath: realmPath}
	openCalls = 0
	findCalls = 0
	findLazerSkin = func(store *lazer.Store, id string) (*lazer.Skin, error) {
		findCalls++
		if store != preopened {
			t.Fatalf("findLazerSkin called with unexpected store")
		}
		switch {
		case strings.EqualFold(id, skinA.ID):
			cp := skinA
			return &cp, nil
		case strings.EqualFold(id, skinB.ID):
			cp := skinB
			return &cp, nil
		default:
			return nil, nil
		}
	}
	settings.Skin.CurrentSkin = settings.LazerSkinPrefix + strings.ToUpper(skinA.ID)
	settings.Skin.FallbackSkin = settings.LazerSkinPrefix + strings.ToUpper(skinB.ID)
	prepareLazerSkins("  "+realmPath+"  ", preopened)
	if openCalls != 0 {
		t.Fatalf("expected 0 realm opens when preopened store matches, got %d", openCalls)
	}
	if findCalls != 2 {
		t.Fatalf("expected 2 FindSkin calls on preopened store, got %d", findCalls)
	}

	// Configured realm path matching preopened store also reuses it.
	openCalls = 0
	findCalls = 0
	settings.General.OsuLazerRealmPath = realmPath
	prepareLazerSkins("", preopened)
	if openCalls != 0 || findCalls != 2 {
		t.Fatalf("expected (0 opens, 2 finds) for matching configured realm, got (%d, %d)", openCalls, findCalls)
	}

	// Mismatched realm path falls back to openLazerSkinStore and queries only target skins.
	openCalls = 0
	findCalls = 0
	findLazerSkin = func(store *lazer.Store, id string) (*lazer.Skin, error) {
		findCalls++
		if store != openedStore {
			t.Fatalf("findLazerSkin called with unexpected store on mismatch")
		}
		switch {
		case strings.EqualFold(id, skinA.ID):
			cp := skinA
			return &cp, nil
		case strings.EqualFold(id, skinB.ID):
			cp := skinB
			return &cp, nil
		default:
			return nil, nil
		}
	}
	prepareLazerSkins(filepath.Join(t.TempDir(), "other.realm"), preopened)
	if openCalls != 1 || findCalls != 2 {
		t.Fatalf("expected (1 open, 2 finds) for mismatched realm, got (%d, %d)", openCalls, findCalls)
	}

	// Failure looking up FallbackSkin must not prevent CurrentSkin from being materialized.
	skinC := makeTestLazerSkin(t, srcDir, "a4855e1083bb47c4b570310b2dd44106", "Skin C")
	findLazerSkin = func(store *lazer.Store, id string) (*lazer.Skin, error) {
		if strings.EqualFold(id, skinC.ID) {
			cp := skinC
			return &cp, nil
		}
		return nil, errors.New("corrupt fallback skin files")
	}
	settings.Skin.CurrentSkin = settings.LazerSkinPrefix + "a4855e10-83bb-47c4-b570-310b2dd44106"
	settings.Skin.FallbackSkin = settings.LazerSkinPrefix + "deadbeef9999"
	prepareLazerSkins("/fake/client.realm", nil)
	iniPath := filepath.Join(lazerCacheRoot(), "skins", skinC.ID, "skin.ini")
	if _, err := os.Stat(iniPath); err != nil {
		t.Fatalf("expected CurrentSkin materialized despite FallbackSkin error at %q: %v", iniPath, err)
	}
}
