package settings

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestSkinOptionsOverrideAndToggle(t *testing.T) {
	origSkinPath := skinPath
	origSkinCache := slices.Clone(skinCache)
	origOverride := SkinOptionsOverride
	origSkinsDir := General.OsuSkinsDir
	t.Cleanup(func() {
		skinPath = origSkinPath
		skinCache = origSkinCache
		SkinOptionsOverride = origOverride
		General.OsuSkinsDir = origSkinsDir
		General.ResetDirCaches()
	})

	skinsDir := t.TempDir()
	for _, name := range []string{"Beta", "Alpha"} {
		if err := os.Mkdir(filepath.Join(skinsDir, name), 0755); err != nil {
			t.Fatal(err)
		}
	}
	General.OsuSkinsDir = skinsDir
	General.ResetDirCaches()
	skinPath = ""

	SkinOptionsOverride = nil
	stable := DefaultsFactory.SkinOptions()
	if !slices.Equal(stable, []string{"default", "Alpha", "Beta"}) {
		t.Fatalf("stable SkinOptions() = %v, want [default Alpha Beta]", stable)
	}

	SkinOptionsOverride = func() ([]string, bool) {
		return []string{"default", "lazer:abc123|My Lazer Skin (Lazer)"}, true
	}
	got := DefaultsFactory.SkinOptions()
	if !slices.Equal(got, []string{"default", "lazer:abc123|My Lazer Skin (Lazer)"}) {
		t.Errorf("override SkinOptions() = %v, want Lazer options", got)
	}

	// Returning false restores the stable list immediately.
	SkinOptionsOverride = func() ([]string, bool) { return nil, false }
	if got := DefaultsFactory.SkinOptions(); !slices.Equal(got, stable) {
		t.Errorf("disabled override SkinOptions() = %v, want %v", got, stable)
	}
}

func TestSkinUseLazerSkinsDefaultsFalse(t *testing.T) {
	cfg := NewConfigFile()
	if cfg.Skin.UseLazerSkins {
		t.Error("UseLazerSkins should default to false")
	}
	if got := LazerSkinPrefix; got != "lazer:" {
		t.Errorf("LazerSkinPrefix = %q, want lazer:", got)
	}
}
