package settings

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/wieku/danser-go/framework/env"
)

func TestSkinOptionsOverrideAndToggle(t *testing.T) {
	env.Init("danser")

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

// GetSkinsDir caches the resolved directory keyed by the raw OsuSkinsDir and
// DataDir, so updating OsuSkinsDir (via SetSkinsDir or direct assignment)
// immediately makes the new directory visible to SkinOptions without serving a
// stale cached path.
func TestSkinOptionsFollowSkinsDirAfterReset(t *testing.T) {
	env.Init("danser")

	origSkinsDir := General.OsuSkinsDir
	origSkinPath := skinPath
	origSkinCache := slices.Clone(skinCache)
	origOverride := SkinOptionsOverride
	t.Cleanup(func() {
		General.SetSkinsDir(origSkinsDir)
		skinPath = origSkinPath
		skinCache = origSkinCache
		SkinOptionsOverride = origOverride
		General.ResetDirCaches()
	})

	SkinOptionsOverride = nil

	dirA := t.TempDir()
	dirB := t.TempDir()

	for _, dir := range []struct{ path, skin string }{{dirA, "OldSkin"}, {dirB, "NewSkin"}} {
		if err := os.Mkdir(filepath.Join(dir.path, dir.skin), 0755); err != nil {
			t.Fatal(err)
		}
	}

	General.SetSkinsDir(dirA)
	skinPath = ""

	if got := DefaultsFactory.SkinOptions(); !slices.Equal(got, []string{"default", "OldSkin"}) {
		t.Fatalf("SkinOptions() = %v, want [default OldSkin]", got)
	}

	// Updating OsuSkinsDir refreshes the cache automatically on the next read.
	General.SetSkinsDir(dirB)
	if got := DefaultsFactory.SkinOptions(); !slices.Equal(got, []string{"default", "NewSkin"}) {
		t.Fatalf("SkinOptions() after SetSkinsDir = %v, want [default NewSkin]", got)
	}
}

func TestResetSkinsDirCacheKeepsOtherDirCaches(t *testing.T) {
	env.Init("danser")

	origSongsDir := General.OsuSongsDir
	origSkinsDir := General.OsuSkinsDir
	origReplaysDir := General.OsuReplaysDir
	t.Cleanup(func() {
		General.OsuSongsDir = origSongsDir
		General.OsuSkinsDir = origSkinsDir
		General.OsuReplaysDir = origReplaysDir
		General.ResetDirCaches()
	})

	General.OsuSongsDir = t.TempDir()
	General.OsuSkinsDir = t.TempDir()
	General.OsuReplaysDir = t.TempDir()
	General.ResetDirCaches()

	_ = General.GetSongsDir()
	_ = General.GetSkinsDir()
	_ = General.GetReplaysDir()
	General.dirMu.RLock()
	songsCache := General.songsDir
	replaysCache := General.replaysDir
	General.dirMu.RUnlock()

	General.SetSkinsDir(t.TempDir())

	General.dirMu.RLock()
	gotSkins := General.skinsDir
	gotSongs := General.songsDir
	gotReplays := General.replaysDir
	General.dirMu.RUnlock()

	if gotSkins != nil {
		t.Fatal("SetSkinsDir did not clear the skins cache")
	}
	if gotSongs != songsCache || gotReplays != replaysCache {
		t.Fatal("SetSkinsDir must not invalidate songs/replays caches")
	}
}

func TestGeneralDirCacheConcurrentSetAndGet(t *testing.T) {
	env.Init("danser")

	g := &general{OsuSkinsDir: t.TempDir()}
	initial := g.OsuSkinsDir
	dirA := t.TempDir()
	dirB := t.TempDir()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 500; i++ {
			if i%2 == 0 {
				g.SetSkinsDir(dirA)
			} else {
				g.SetSkinsDir(dirB)
			}
		}
		g.SetSkinsDir(dirB)
	}()

	for i := 0; i < 500; i++ {
		got := g.GetSkinsDir()
		if got != initial && got != dirA && got != dirB {
			t.Fatalf("unexpected skins dir %q", got)
		}
	}
	<-done

	if got := g.GetSkinsDir(); got != dirB {
		t.Fatalf("final GetSkinsDir() = %q, want %q (must not retain stale cached dir)", got, dirB)
	}
}
