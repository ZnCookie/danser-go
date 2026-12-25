package launcher

import (
	"log"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wieku/danser-go/app/lazer"
	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/app/skin"
)

type lazerSkinCacheKey struct {
	realmPath string
	exists    bool
	modTime   time.Time
	size      int64
}

// lazerSkinOptionsProvider supplies combo options for skin settings when
// UseLazerSkins is enabled. Both successes and failures are cached by realm
// path, existence, mtime, and size so the settings editor does not reopen the
// Realm file or spam logs on every frame.
type lazerSkinOptionsProvider struct {
	getConfig func() *settings.Config

	mu            sync.Mutex
	key           lazerSkinCacheKey
	hasCache      bool
	cachedOptions []string
	valid         bool
	lastErr       string
}

// buildLazerSkinOptions converts lazer Skin rows into combo entries of the form
// "lazer:<ID>|<Name> (Lazer)". Only user legacy skins with files are eligible.
// Names containing "##" are sanitized for ImGui, and duplicate display names
// (case-insensitive) are disambiguated with a short ID suffix.
func buildLazerSkinOptions(skins []lazer.Skin) []string {
	type skinEntry struct {
		id      string
		name    string
		lowName string
		shortID string
	}

	eligible := make([]skinEntry, 0, len(skins))
	nameCounts := make(map[string]int, len(skins))
	shortCounts := make(map[string]int, len(skins))

	for _, sk := range skins {
		if sk.Kind != lazer.SkinLegacy || sk.Protected || len(sk.Files) == 0 {
			continue
		}
		if err := skin.ValidateLazerSkinID(sk.ID); err != nil {
			continue
		}

		name := strings.TrimSpace(sk.Name)
		if name == "" {
			name = sk.ID
		}
		name = sanitizeImGuiLabel(name)
		lowName := strings.ToLower(name)
		shortID := sk.ID
		if len(shortID) > 8 {
			shortID = shortID[:8]
		}

		eligible = append(eligible, skinEntry{
			id:      sk.ID,
			name:    name,
			lowName: lowName,
			shortID: shortID,
		})
		nameCounts[lowName]++
		shortCounts[lowName+"\x00"+strings.ToLower(shortID)]++
	}

	opts := make([]string, 0, len(eligible)+1)
	for _, entry := range eligible {
		label := entry.name + " (Lazer)"
		if nameCounts[entry.lowName] > 1 {
			suffix := entry.shortID
			if shortCounts[entry.lowName+"\x00"+strings.ToLower(entry.shortID)] > 1 {
				suffix = entry.id
			}
			label = entry.name + " (Lazer, " + suffix + ")"
		}
		opts = append(opts, settings.LazerSkinPrefix+entry.id+"|"+label)
	}

	slices.SortFunc(opts, func(a, b string) int {
		va, la, okA := strings.Cut(a, "|")
		if !okA {
			la = va
		}
		vb, lb, okB := strings.Cut(b, "|")
		if !okB {
			lb = vb
		}

		if c := strings.Compare(strings.ToLower(la), strings.ToLower(lb)); c != 0 {
			return c
		}
		return strings.Compare(va, vb)
	})

	return append([]string{"default"}, opts...)
}

func (p *lazerSkinOptionsProvider) cacheErrorLocked(key lazerSkinCacheKey, errMsg string) {
	if !p.hasCache || p.key != key || p.lastErr != errMsg {
		log.Println("Lazer skins:", errMsg)
	}

	p.key = key
	p.hasCache = true
	p.valid = false
	p.cachedOptions = nil
	p.lastErr = errMsg
}

// options returns nil, false when Lazer skins are disabled or unavailable, so
// the settings factory falls back to the stable Skins directory listing.
func (p *lazerSkinOptionsProvider) options() ([]string, bool) {
	if p == nil || p.getConfig == nil {
		return nil, false
	}

	cfg := p.getConfig()
	if cfg == nil || cfg.Skin == nil || !cfg.Skin.UseLazerSkins {
		return nil, false
	}

	realmPath := getLazerRealmPath(cfg)
	if strings.TrimSpace(realmPath) == "" {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.cacheErrorLocked(lazerSkinCacheKey{realmPath: realmPath}, "osu!lazer database path is not configured")
		return nil, false
	}

	info, err := os.Stat(realmPath)
	if err != nil {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.cacheErrorLocked(lazerSkinCacheKey{realmPath: realmPath}, "cannot stat realm: "+err.Error())
		return nil, false
	}

	key := lazerSkinCacheKey{
		realmPath: realmPath,
		exists:    true,
		modTime:   info.ModTime(),
		size:      info.Size(),
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if p.hasCache && p.key == key {
		if p.valid {
			return p.cachedOptions, true
		}
		return nil, false
	}

	store, err := lazer.Open(realmPath, "")
	if err != nil {
		p.cacheErrorLocked(key, "failed to open realm: "+err.Error())
		return nil, false
	}

	skins, err := store.Skins(false)
	if err != nil {
		p.cacheErrorLocked(key, "failed to read skins: "+err.Error())
		return nil, false
	}

	p.key = key
	p.hasCache = true
	p.cachedOptions = buildLazerSkinOptions(skins)
	p.valid = true
	p.lastErr = ""

	return p.cachedOptions, true
}
