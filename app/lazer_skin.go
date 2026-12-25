package app

import (
	"errors"
	"log"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/wieku/danser-go/app/i18n"
	"github.com/wieku/danser-go/app/lazer"
	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/app/skin"
)

// openLazerSkinStore opens the realm read-only so target skins can be looked up
// via findLazerSkin without statting unrelated skins. Overridden in unit tests.
var openLazerSkinStore = func(realmPath string) (*lazer.Store, error) {
	store, err := lazer.Open(realmPath, "")
	if err != nil {
		return nil, errors.New(i18n.Tf("Failed to open osu!lazer database: %s", err))
	}

	return store, nil
}

// findLazerSkin looks up a single skin from an already-opened store.
// Overridden in unit tests to verify store reuse without reopening client.realm.
var findLazerSkin = func(store *lazer.Store, id string) (*lazer.Skin, error) {
	return store.FindSkin(id, false)
}

// parseLazerSkinID extracts, validates, and lowercases the ID from a "lazer:<ID>" name.
func parseLazerSkinID(name string) (string, bool) {
	if !strings.HasPrefix(name, settings.LazerSkinPrefix) {
		return "", false
	}

	id := strings.TrimPrefix(name, settings.LazerSkinPrefix)
	if err := skin.ValidateLazerSkinID(id); err != nil {
		return "", false
	}

	return strings.ToLower(id), true
}

func materializeLazerSkinFromList(skins []lazer.Skin, name, id string) (string, error) {
	for _, sk := range skins {
		if !strings.EqualFold(sk.ID, id) {
			continue
		}

		res, err := lazer.MaterializeSkin(lazerCacheRoot(), sk)
		if err != nil {
			return "", errors.New(i18n.Tf("Failed to materialize osu!lazer skin %q: %s", name, err))
		}

		return res.Root, nil
	}

	return "", errors.New(i18n.Tf("osu!lazer skin %q not found", name))
}

func resolveLazerSkinRealm(realmOverride string) string {
	if realmPath := strings.TrimSpace(realmOverride); realmPath != "" {
		return realmPath
	}
	return settings.General.GetLazerRealmPath()
}

func sameRealmPath(a, b string) bool {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	if absA, err := filepath.Abs(a); err == nil {
		a = absA
	}
	if absB, err := filepath.Abs(b); err == nil {
		b = absB
	}
	a = filepath.Clean(a)
	b = filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

type lazerSkinTarget struct {
	name string
	id   string
}

// prepareLazerSkins materializes any "lazer:<ID>" CurrentSkin/FallbackSkin
// configured in settings (including -skin overrides) before the skin manager
// first reads them. When realmOverride is non-empty (e.g. from -lazerRealm),
// it takes precedence over settings.General.OsuLazerRealmPath. When preopened
// matches the resolved realm path, it is reused to avoid parsing client.realm
// a second time. Failures are logged and never panic.
func prepareLazerSkins(realmOverride string, preopened *lazer.Store) {
	if settings.Skin == nil {
		return
	}

	var targets []lazerSkinTarget
	seen := make(map[string]struct{}, 2)
	for _, name := range []string{settings.Skin.CurrentSkin, settings.Skin.FallbackSkin} {
		if !strings.HasPrefix(name, settings.LazerSkinPrefix) {
			continue
		}
		id, ok := parseLazerSkinID(name)
		if !ok {
			rawID := strings.TrimPrefix(name, settings.LazerSkinPrefix)
			log.Printf("WARNING: ignoring invalid osu!lazer skin ID %q: %v", name, skin.ValidateLazerSkinID(rawID))
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		targets = append(targets, lazerSkinTarget{name: name, id: id})
	}
	if len(targets) == 0 {
		return
	}

	realmPath := resolveLazerSkinRealm(realmOverride)
	if strings.TrimSpace(realmPath) == "" {
		err := errors.New(i18n.T("osu!lazer realm path is empty"))
		for _, target := range targets {
			log.Println(i18n.Tf("Failed to prepare osu!lazer skin %q: %s", target.name, err))
		}
		return
	}

	var (
		store *lazer.Store
		err   error
	)
	if preopened != nil && sameRealmPath(preopened.RealmPath, realmPath) {
		store = preopened
	} else {
		store, err = openLazerSkinStore(realmPath)
	}
	if err != nil {
		for _, target := range targets {
			log.Println(i18n.Tf("Failed to prepare osu!lazer skin %q: %s", target.name, err))
		}
		return
	}

	skins := make([]lazer.Skin, 0, len(targets))
	for _, target := range targets {
		sk, findErr := findLazerSkin(store, target.id)
		if findErr != nil {
			err = errors.New(i18n.Tf("Failed to read osu!lazer skins: %s", findErr))
			break
		}
		if sk != nil {
			skins = append(skins, *sk)
		}
	}
	if err != nil {
		for _, target := range targets {
			log.Println(i18n.Tf("Failed to prepare osu!lazer skin %q: %s", target.name, err))
		}
		return
	}

	for _, target := range targets {
		root, err := materializeLazerSkinFromList(skins, target.name, target.id)
		if err != nil {
			log.Println(i18n.Tf("Failed to prepare osu!lazer skin %q: %s", target.name, err))
			continue
		}

		log.Printf("Prepared osu!lazer skin %q in %s", target.name, root)
	}
}
