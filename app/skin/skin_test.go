package skin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/framework/env"
)

func setupSkinGlobals(t *testing.T) {
	t.Helper()

	origCurrent := CurrentSkin
	origFallback := FallbackSkin
	origInfo := info
	origSkinPathCache := skinPathCache
	origFallbackPathCache := fallbackPathCache
	origSkinsDir := settings.General.OsuSkinsDir
	origCfgCurrent := settings.Skin.CurrentSkin
	origCfgFallback := settings.Skin.FallbackSkin

	t.Cleanup(func() {
		CurrentSkin = origCurrent
		FallbackSkin = origFallback
		info = origInfo
		skinPathCache = origSkinPathCache
		fallbackPathCache = origFallbackPathCache
		settings.General.OsuSkinsDir = origSkinsDir
		settings.General.ResetDirCaches()
		settings.Skin.CurrentSkin = origCfgCurrent
		settings.Skin.FallbackSkin = origCfgFallback
	})

	settings.General.ResetDirCaches()

	env.Init("danser")
}

func TestValidateLazerSkinIDAndResolveDir(t *testing.T) {
	setupSkinGlobals(t)

	valid := []string{"1234567890abcdef1234567890abcdef", "skin-1", "A_B", "c3f"}
	for _, id := range valid {
		if err := ValidateLazerSkinID(id); err != nil {
			t.Errorf("ValidateLazerSkinID(%q) = %v", id, err)
		}
		got, ok := ResolveLazerSkinDir(settings.LazerSkinPrefix + id)
		want := filepath.Join(env.DataDir(), "lazer-cache", "skins", strings.ToLower(id))
		if !ok || got != want {
			t.Errorf("ResolveLazerSkinDir(%q) = (%q, %v), want (%q, true)", id, got, ok, want)
		}
	}

	for _, bad := range []string{"", "../evil", "a/b", "a\\b", "a:b", "a b", "a\x00b"} {
		if err := ValidateLazerSkinID(bad); err == nil {
			t.Errorf("ValidateLazerSkinID(%q) unexpectedly accepted", bad)
		}
		if _, ok := ResolveLazerSkinDir(settings.LazerSkinPrefix + bad); ok {
			t.Errorf("ResolveLazerSkinDir(%q) unexpectedly accepted", bad)
		}
	}

	if _, ok := ResolveLazerSkinDir("MyStableSkin"); ok {
		t.Error("stable skin name should not resolve as lazer")
	}
}

func writeTestSkinDir(t *testing.T, root, ini string) {
	t.Helper()
	if err := os.MkdirAll(root, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "skin.ini"), []byte(ini), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestTryLoadSkinLazerPrefix(t *testing.T) {
	setupSkinGlobals(t)

	id := "1234567890abcdef1234567890abcdef"
	cacheDir := filepath.Join(env.DataDir(), "lazer-cache", "skins", id)
	t.Cleanup(func() { _ = os.RemoveAll(cacheDir) })
	writeTestSkinDir(t, cacheDir, "[General]\nName: Synthetic Lazer Skin\nAuthor: Tester\n")

	tryLoadSkin(settings.LazerSkinPrefix+id, "default")

	if CurrentSkin != settings.LazerSkinPrefix+id || FallbackSkin != "default" {
		t.Errorf("CurrentSkin/FallbackSkin = %q/%q", CurrentSkin, FallbackSkin)
	}
	if info == nil || info.Name != "Synthetic Lazer Skin" || info.Author != "Tester" {
		t.Fatalf("skin info not loaded from lazer cache: %+v", info)
	}
	if skinPathCache == nil {
		t.Fatal("skinPathCache is nil")
	}
	if _, err := skinPathCache.GetFile("skin.ini"); err != nil {
		t.Errorf("skin.ini not found in lazer cache: %v", err)
	}
}

func TestTryLoadSkinLazerFallback(t *testing.T) {
	setupSkinGlobals(t)

	stableDir := t.TempDir()
	settings.General.OsuSkinsDir = stableDir
	settings.General.ResetDirCaches()
	writeTestSkinDir(t, filepath.Join(stableDir, "StableFallback"), "[General]\nName: Stable Fallback\n")

	// A missing lazer cache falls back to a stable skin.
	tryLoadSkin(settings.LazerSkinPrefix+"missing123", "StableFallback")
	if CurrentSkin != "StableFallback" || info == nil || info.Name != "Stable Fallback" {
		t.Errorf("stable fallback failed: CurrentSkin=%q info=%+v", CurrentSkin, info)
	}

	// A missing lazer cache can also fall back to another lazer:<ID> skin.
	validID := "abc123def456"
	cacheDir := filepath.Join(env.DataDir(), "lazer-cache", "skins", validID)
	t.Cleanup(func() { _ = os.RemoveAll(cacheDir) })
	writeTestSkinDir(t, cacheDir, "[General]\nName: Lazer Fallback\n")

	tryLoadSkin(settings.LazerSkinPrefix+"missing123", settings.LazerSkinPrefix+validID)
	if CurrentSkin != settings.LazerSkinPrefix+validID || info == nil || info.Name != "Lazer Fallback" {
		t.Errorf("lazer fallback failed: CurrentSkin=%q info=%+v", CurrentSkin, info)
	}

	// checkInit uses resolveSkinDir for the fallback skin path too.
	info = nil
	settings.Skin.CurrentSkin = "StableFallback"
	settings.Skin.FallbackSkin = settings.LazerSkinPrefix + validID
	checkInit()
	if FallbackSkin != settings.LazerSkinPrefix+validID || fallbackPathCache == nil {
		t.Errorf("checkInit fallback path = %q cache=%v", FallbackSkin, fallbackPathCache)
	}
}

func TestSetLazerSkinsDirOverride(t *testing.T) {
	setupSkinGlobals(t)
	t.Cleanup(func() { SetLazerSkinsDir("") })

	customDir := filepath.Join(t.TempDir(), "session-skins")
	SetLazerSkinsDir(customDir)

	id := "session123"
	got, ok := ResolveLazerSkinDir(settings.LazerSkinPrefix + id)
	want := filepath.Join(customDir, id)
	if !ok || got != want {
		t.Fatalf("ResolveLazerSkinDir with override = (%q, %v), want (%q, true)", got, ok, want)
	}

	SetLazerSkinsDir("")
	got, ok = ResolveLazerSkinDir(settings.LazerSkinPrefix + id)
	wantDefault := filepath.Join(env.DataDir(), "lazer-cache", "skins", id)
	if !ok || got != wantDefault {
		t.Fatalf("ResolveLazerSkinDir after reset = (%q, %v), want (%q, true)", got, ok, wantDefault)
	}
}
