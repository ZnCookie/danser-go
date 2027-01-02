package skin

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/framework/env"
	"github.com/wieku/danser-go/framework/math/color"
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
	origLazerSkinsDir := lazerSkinsDir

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
		SetLazerSkinsDir(origLazerSkinsDir)
	})

	settings.General.ResetDirCaches()
	SetLazerSkinsDir("")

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

	for _, bad := range []string{"", "../evil", "a/b", "a\\b", "a:b", "a b", "a\x00b", "CON", "prn", "Aux", "nul", "COM1", "com9", "LPT1", "lpt9"} {
		if err := ValidateLazerSkinID(bad); err == nil {
			t.Errorf("ValidateLazerSkinID(%q) unexpectedly accepted", bad)
		}
		if _, ok := ResolveLazerSkinDir(settings.LazerSkinPrefix + bad); ok {
			t.Errorf("ResolveLazerSkinDir(%q) unexpectedly accepted", bad)
		}
		if _, err := resolveSkinDir(settings.LazerSkinPrefix + bad); err == nil {
			t.Errorf("resolveSkinDir(%q) unexpectedly succeeded", bad)
		}
	}

	if _, ok := ResolveLazerSkinDir("MyStableSkin"); ok {
		t.Error("stable skin name should not resolve as lazer")
	}

	dashed := "A4855E10-83BB-47C4-B570-310B2DD44106"
	gotUUID, ok := ResolveLazerSkinDir(settings.LazerSkinPrefix + dashed)
	wantUUID := filepath.Join(env.DataDir(), "lazer-cache", "skins", "a4855e1083bb47c4b570310b2dd44106")
	if !ok || gotUUID != wantUUID {
		t.Errorf("ResolveLazerSkinDir(dashed UUID) = (%q, %v), want (%q, true)", gotUUID, ok, wantUUID)
	}
}

func TestInvalidLazerSkinDoesNotFallbackToSkinsDir(t *testing.T) {
	setupSkinGlobals(t)

	root := t.TempDir()
	skinsDir := filepath.Join(root, "Skins")
	secretDir := filepath.Join(root, "secret")
	lazerSkins := filepath.Join(root, "lazer-skins")
	SetLazerSkinsDir(lazerSkins)
	settings.General.OsuSkinsDir = skinsDir
	settings.General.ResetDirCaches()

	writeTestSkinDir(t, filepath.Join(skinsDir, "SafeFallback"), "[General]\nName: Safe Fallback\n")
	writeTestSkinDir(t, secretDir, "[General]\nName: Secret\n")
	if runtime.GOOS != "windows" {
		writeTestSkinDir(t, filepath.Join(skinsDir, "lazer:CON"), "[General]\nName: Reserved\n")
	}

	for _, bad := range []string{
		settings.LazerSkinPrefix + "a/../../secret",
		settings.LazerSkinPrefix + "../evil",
		settings.LazerSkinPrefix,
		settings.LazerSkinPrefix + "CON",
	} {
		t.Run(bad, func(t *testing.T) {
			if _, err := resolveSkinDir(bad); err == nil {
				t.Fatalf("resolveSkinDir(%q) unexpectedly succeeded", bad)
			}

			tryLoadSkin(bad, "SafeFallback")
			if CurrentSkin != "SafeFallback" || info == nil || info.Name != "Safe Fallback" {
				t.Errorf("tryLoadSkin(%q) = (%q, %+v), want SafeFallback", bad, CurrentSkin, info)
			}

			info = nil
			settings.Skin.CurrentSkin = "SafeFallback"
			settings.Skin.FallbackSkin = bad
			fallbackPathCache = nil
			checkInit()
			if FallbackSkin != defaultName || fallbackPathCache != nil {
				t.Errorf("checkInit with invalid fallback %q = (%q, %v), want default/nil", bad, FallbackSkin, fallbackPathCache)
			}
		})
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

	skinsCache := t.TempDir()
	SetLazerSkinsDir(skinsCache)

	id := "1234567890abcdef1234567890abcdef"
	cacheDir := filepath.Join(skinsCache, id)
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

	skinsCache := t.TempDir()
	SetLazerSkinsDir(skinsCache)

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
	cacheDir := filepath.Join(skinsCache, validID)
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

func TestGetObjectColorFallsBackForNilComboColor(t *testing.T) {
	origObjects := settings.Objects
	origSkin := settings.Skin
	t.Cleanup(func() {
		settings.Objects = origObjects
		settings.Skin = origSkin
	})

	cfg := settings.NewConfigFile()
	cfg.Skin.UseColorsFromSkin = false
	cfg.Skin.UseBeatmapColors = false
	cfg.Objects.Colors.UseComboColors = true
	cfg.Objects.Colors.UseSkinComboColors = false
	cfg.Objects.Colors.UseBeatmapComboColors = false
	cfg.Objects.Colors.ComboColors = []*settings.HSV{nil}
	settings.Objects = cfg.Objects
	settings.Skin = cfg.Skin

	base := color.NewRGB(0.25, 0.5, 0.75)
	got := GetObjectColor(0, 0, base)

	r, g, b := color.HSVToRGB(0, 1, 1)
	want := color.NewRGB(r, g, b)
	if got != want {
		t.Fatalf("GetObjectColor with a null combo color = %+v, want default color %+v", got, want)
	}
}
