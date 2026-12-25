package app

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wieku/danser-go/app/i18n"
	"github.com/wieku/danser-go/app/lazer"
	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/framework/env"
)

func TestParseLazerSkinID(t *testing.T) {
	cases := []struct {
		name string
		want string
		ok   bool
	}{
		{"lazer:1234567890abcdef1234567890abcdef", "1234567890abcdef1234567890abcdef", true},
		{"lazer:skin-1_A", "skin-1_a", true},
		{"lazer:ABCDEF12", "abcdef12", true},
		{"default", "", false},
		{"lazer:", "", false},
		{"lazer:../evil", "", false},
		{"lazer:a/b", "", false},
		{"lazer:a\\b", "", false},
		{"lazer:a b", "", false},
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

func TestMaterializeLazerSkinByNameErrors(t *testing.T) {
	env.Init("danser")

	origLang := i18n.GetConfiguredLanguage()
	i18n.SetLanguage(i18n.LangEn)
	t.Cleanup(func() { i18n.SetLanguage(origLang) })

	t.Run("stable name is a no-op", func(t *testing.T) {
		root, err := materializeLazerSkinByName("", "MyStableSkin")
		if err != nil || root != "" {
			t.Errorf("materializeLazerSkinByName(stable) = (%q, %v), want empty", root, err)
		}
	})

	t.Run("empty realm path", func(t *testing.T) {
		_, err := materializeLazerSkinByName("", "lazer:abc123")
		if err == nil || !strings.Contains(err.Error(), "empty") {
			t.Errorf("expected empty realm path error, got %v", err)
		}
	})

	t.Run("missing realm file", func(t *testing.T) {
		_, err := materializeLazerSkinByName(filepath.Join(t.TempDir(), "missing.realm"), "lazer:abc123")
		if err == nil {
			t.Error("expected error for missing realm file")
		}
	})

	t.Run("invalid realm file", func(t *testing.T) {
		dir := t.TempDir()
		realm := filepath.Join(dir, "client.realm")
		if err := os.WriteFile(realm, []byte("not a realm"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, "files"), 0755); err != nil {
			t.Fatal(err)
		}
		if _, err := materializeLazerSkinByName(realm, "lazer:abc123"); err == nil {
			t.Error("expected error for invalid realm file")
		}
	})
}

func TestPrepareLazerSkinsDoesNotPanic(t *testing.T) {
	env.Init("danser")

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
	})

	settings.General.OsuLazerRealmPath = ""
	settings.Skin.CurrentSkin = "default"
	settings.Skin.FallbackSkin = "default"
	prepareLazerSkins("")

	// Lazer-prefixed names with no realm path log a warning and continue.
	settings.Skin.CurrentSkin = "lazer:abc123"
	settings.Skin.FallbackSkin = "lazer:def456"
	prepareLazerSkins("")

	// Non-empty realmOverride is accepted without panicking even when settings path is empty.
	prepareLazerSkins(filepath.Join(t.TempDir(), "missing.realm"))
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

	cacheDir := t.TempDir()
	t.Setenv(lazer.EnvSessionCacheDir, cacheDir)
	initLazerSession()

	origLang := i18n.GetConfiguredLanguage()
	origCurrent := settings.Skin.CurrentSkin
	origFallback := settings.Skin.FallbackSkin
	origLazerPath := settings.General.OsuLazerRealmPath
	origOpen := openLazerSkins
	i18n.SetLanguage(i18n.LangEn)
	t.Cleanup(func() {
		openLazerSkins = origOpen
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
	openLazerSkins = func(realmPath string) ([]lazer.Skin, error) {
		openCalls++
		return []lazer.Skin{skinA, skinB}, nil
	}

	// Non-lazer skins do not open the realm.
	settings.Skin.CurrentSkin = "default"
	settings.Skin.FallbackSkin = "MyStableSkin"
	prepareLazerSkins("/fake/client.realm")
	if openCalls != 0 {
		t.Fatalf("expected 0 realm opens for stable skins, got %d", openCalls)
	}

	// Two distinct lazer skins (with uppercase IDs) open the realm exactly once
	// and materialize to lowercase cache directories.
	settings.Skin.CurrentSkin = settings.LazerSkinPrefix + strings.ToUpper(skinA.ID)
	settings.Skin.FallbackSkin = settings.LazerSkinPrefix + strings.ToUpper(skinB.ID)
	prepareLazerSkins("/fake/client.realm")
	if openCalls != 1 {
		t.Fatalf("expected 1 realm open for two distinct lazer skins, got %d", openCalls)
	}
	for _, id := range []string{skinA.ID, skinB.ID} {
		iniPath := filepath.Join(lazerCacheRoot(), "skins", id, "skin.ini")
		if _, err := os.Stat(iniPath); err != nil {
			t.Fatalf("expected materialized skin.ini at %q: %v", iniPath, err)
		}
	}

	// Case-only duplicates open the realm once as well.
	openCalls = 0
	settings.Skin.CurrentSkin = settings.LazerSkinPrefix + strings.ToUpper(skinA.ID)
	settings.Skin.FallbackSkin = settings.LazerSkinPrefix + skinA.ID
	prepareLazerSkins("/fake/client.realm")
	if openCalls != 1 {
		t.Fatalf("expected 1 realm open for case-only duplicate lazer skins, got %d", openCalls)
	}
}
