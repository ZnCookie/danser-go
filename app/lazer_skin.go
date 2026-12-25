package app

import (
	"errors"
	"log"
	"strings"

	"github.com/wieku/danser-go/app/i18n"
	"github.com/wieku/danser-go/app/lazer"
	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/app/skin"
)

// openLazerSkins opens the realm read-only and returns all skins. Overridden
// in unit tests to verify single-open behavior and case-insensitive matching.
var openLazerSkins = func(realmPath string) ([]lazer.Skin, error) {
	store, err := lazer.Open(realmPath, "")
	if err != nil {
		return nil, errors.New(i18n.Tf("Failed to open osu!lazer database: %s", err))
	}

	skins, err := store.Skins(false)
	if err != nil {
		return nil, errors.New(i18n.Tf("Failed to read osu!lazer skins: %s", err))
	}

	return skins, nil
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

// materializeLazerSkinByName opens the configured realm read-only and
// materializes the skin matching "lazer:<ID>" into lazerCacheRoot().
func materializeLazerSkinByName(realmPath, name string) (string, error) {
	id, ok := parseLazerSkinID(name)
	if !ok {
		return "", nil
	}

	if strings.TrimSpace(realmPath) == "" {
		return "", errors.New(i18n.T("osu!lazer realm path is empty"))
	}

	skins, err := openLazerSkins(realmPath)
	if err != nil {
		return "", err
	}

	return materializeLazerSkinFromList(skins, name, id)
}

func resolveLazerSkinRealm(realmOverride string) string {
	if realmPath := strings.TrimSpace(realmOverride); realmPath != "" {
		return realmPath
	}
	return settings.General.GetLazerRealmPath()
}

type lazerSkinTarget struct {
	name string
	id   string
}

// prepareLazerSkins materializes any "lazer:<ID>" CurrentSkin/FallbackSkin
// configured in settings (including -skin overrides) before the skin manager
// first reads them. When realmOverride is non-empty (e.g. from -lazerRealm),
// it takes precedence over settings.General.OsuLazerRealmPath. Failures are
// logged and never panic.
func prepareLazerSkins(realmOverride string) {
	if settings.Skin == nil {
		return
	}

	var targets []lazerSkinTarget
	seen := make(map[string]struct{}, 2)
	for _, name := range []string{settings.Skin.CurrentSkin, settings.Skin.FallbackSkin} {
		id, ok := parseLazerSkinID(name)
		if !ok {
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

	skins, err := openLazerSkins(realmPath)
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
