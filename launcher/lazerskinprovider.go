package launcher

import (
	"fmt"
	"log"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wieku/danser-go/app/lazer"
	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/app/skin"
	"github.com/wieku/danser-go/framework/goroutines"
)

const (
	skinStatThrottle  = time.Second
	skinErrorRetryTTL = 5 * time.Second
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
// Realm file or spam logs on every frame. os.Stat calls are throttled and
// Realm reads execute off the ImGui main thread.
type lazerSkinOptionsProvider struct {
	getConfig func() *settings.Config
	now       func() time.Time
	loadSkins func(realmPath string) ([]lazer.Skin, error)

	mu            sync.Mutex
	key           lazerSkinCacheKey
	hasCache      bool
	cachedOptions []string
	valid         bool
	lastErr       string
	lastErrAt     time.Time
	lastStatLogAt time.Time

	loading    bool
	loadingKey lazerSkinCacheKey
	gen        uint64

	hasStat       bool
	lastRealmPath string
	lastStatCheck time.Time
	lastStatKey   lazerSkinCacheKey
	lastStatErr   error
}

// buildLazerSkinOptions converts lazer Skin rows into combo entries of the form
// "lazer:<ID>|<Name> (Lazer)". Only user legacy skins with files are eligible.
// Names containing "##" or trailing "#" are sanitized for ImGui, and duplicate
// display names (case-insensitive) are disambiguated with a short ID suffix.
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
		if sk.Kind != lazer.SkinLegacy || sk.Protected || sk.FileCount == 0 {
			continue
		}
		if err := skin.ValidateLazerSkinID(sk.ID); err != nil {
			continue
		}

		name := strings.TrimSpace(strings.ReplaceAll(sk.Name, "\x00", ""))
		if name == "" {
			name = sk.ID
		}
		// Break "##" sequences before duplicate counting without adding a
		// trailing space before " (Lazer)".
		for strings.Contains(name, "##") {
			name = strings.ReplaceAll(name, "##", "# #")
		}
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

func defaultLoadLazerSkins(realmPath string) ([]lazer.Skin, error) {
	store, err := lazer.Open(realmPath, "")
	if err != nil {
		return nil, err
	}
	return store.SkinsWithOptions(false, false, false)
}

func (p *lazerSkinOptionsProvider) nowTime() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

func (p *lazerSkinOptionsProvider) fetchSkins(realmPath string) ([]lazer.Skin, error) {
	if p.loadSkins != nil {
		return p.loadSkins(realmPath)
	}
	return defaultLoadLazerSkins(realmPath)
}

func (p *lazerSkinOptionsProvider) statRealmLocked(realmPath string) (lazerSkinCacheKey, error) {
	now := p.nowTime()
	if p.hasStat && p.lastRealmPath == realmPath && now.Sub(p.lastStatCheck) < skinStatThrottle {
		return p.lastStatKey, p.lastStatErr
	}

	p.lastRealmPath = realmPath
	p.lastStatCheck = now
	p.hasStat = true

	info, err := os.Stat(realmPath)
	if err != nil {
		p.lastStatKey = lazerSkinCacheKey{realmPath: realmPath}
		p.lastStatErr = err
		return p.lastStatKey, err
	}
	if !info.Mode().IsRegular() {
		err = fmt.Errorf("realm path %q is not a regular file", realmPath)
		p.lastStatKey = lazerSkinCacheKey{realmPath: realmPath}
		p.lastStatErr = err
		return p.lastStatKey, err
	}

	p.lastStatKey = lazerSkinCacheKey{
		realmPath: realmPath,
		exists:    true,
		modTime:   info.ModTime(),
		size:      info.Size(),
	}
	p.lastStatErr = nil
	return p.lastStatKey, nil
}

func (p *lazerSkinOptionsProvider) cacheErrorLocked(key lazerSkinCacheKey, errMsg string) {
	now := p.nowTime()
	isStatErr := strings.HasPrefix(errMsg, "cannot stat realm:")
	shouldLog := !p.hasCache || p.key != key || p.lastErr != errMsg
	if shouldLog && isStatErr && !p.lastStatLogAt.IsZero() && now.Sub(p.lastStatLogAt) < skinStatThrottle {
		shouldLog = false
	}
	if shouldLog {
		log.Println("Lazer skins:", errMsg)
		if isStatErr {
			p.lastStatLogAt = now
		}
	}

	p.key = key
	p.hasCache = true
	p.valid = false
	p.cachedOptions = nil
	p.lastErr = errMsg
	p.lastErrAt = now
}

func (p *lazerSkinOptionsProvider) cacheHitLocked(key lazerSkinCacheKey) bool {
	if !p.hasCache || p.key != key {
		return false
	}
	if p.valid {
		return true
	}
	// Retry cached errors after skinErrorRetryTTL so transient locks or missing
	// sibling files/ recover without waiting for client.realm mtime/size changes.
	return p.nowTime().Sub(p.lastErrAt) < skinErrorRetryTTL
}

func (p *lazerSkinOptionsProvider) applyRefreshResultLocked(key lazerSkinCacheKey, skins []lazer.Skin, err error) {
	if err != nil {
		p.cacheErrorLocked(key, err.Error())
		return
	}

	p.key = key
	p.hasCache = true
	p.cachedOptions = buildLazerSkinOptions(skins)
	p.valid = true
	p.lastErr = ""
}

// refreshSync synchronously reloads and caches Lazer skin options for realmPath.
// Used directly by deterministic unit tests.
func (p *lazerSkinOptionsProvider) refreshSync(realmPath string) ([]string, bool) {
	p.mu.Lock()
	if strings.TrimSpace(realmPath) == "" {
		p.gen++
		p.loading = false
		p.hasStat = false
		p.cacheErrorLocked(lazerSkinCacheKey{realmPath: realmPath}, "osu!lazer database path is not configured")
		p.mu.Unlock()
		return nil, false
	}

	info, err := os.Stat(realmPath)
	if err != nil {
		p.gen++
		p.loading = false
		p.lastRealmPath = realmPath
		p.lastStatCheck = p.nowTime()
		p.hasStat = true
		p.lastStatKey = lazerSkinCacheKey{realmPath: realmPath}
		p.lastStatErr = err
		p.cacheErrorLocked(p.lastStatKey, "cannot stat realm: "+err.Error())
		p.mu.Unlock()
		return nil, false
	}

	key := lazerSkinCacheKey{
		realmPath: realmPath,
		exists:    true,
		modTime:   info.ModTime(),
		size:      info.Size(),
	}
	p.lastRealmPath = realmPath
	p.lastStatCheck = p.nowTime()
	p.hasStat = true
	p.lastStatKey = key
	p.lastStatErr = nil

	if p.cacheHitLocked(key) {
		opts, ok := p.cachedOptions, p.valid
		p.mu.Unlock()
		if ok {
			return opts, true
		}
		return nil, false
	}

	p.gen++
	gen := p.gen
	p.loading = false
	p.mu.Unlock()

	skins, err := p.fetchSkins(realmPath)

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.gen != gen {
		if p.hasCache && p.key == key && p.valid {
			return p.cachedOptions, true
		}
		return nil, false
	}

	p.applyRefreshResultLocked(key, skins, err)
	if p.valid {
		return p.cachedOptions, true
	}
	return nil, false
}

// options returns nil, false when Lazer skins are disabled or unavailable, so
// the settings factory falls back to the stable Skins directory listing.
// On cache miss or stale realm metadata, it refreshes asynchronously without
// blocking the ImGui frame.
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
		p.gen++
		p.loading = false
		p.hasStat = false
		p.cacheErrorLocked(lazerSkinCacheKey{realmPath: realmPath}, "osu!lazer database path is not configured")
		return nil, false
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	key, err := p.statRealmLocked(realmPath)
	if err != nil {
		p.gen++
		p.loading = false
		p.cacheErrorLocked(key, "cannot stat realm: "+err.Error())
		return nil, false
	}

	if p.cacheHitLocked(key) {
		if p.loading {
			p.gen++
			p.loading = false
		}
		if p.valid {
			return p.cachedOptions, true
		}
		return nil, false
	}

	if !p.loading || p.loadingKey != key {
		p.gen++
		gen := p.gen
		p.loading = true
		p.loadingKey = key

		goroutines.RunOS(func() {
			skins, loadErr := p.fetchSkins(realmPath)

			p.mu.Lock()
			defer p.mu.Unlock()
			if p.gen != gen {
				return
			}
			p.loading = false
			p.applyRefreshResultLocked(key, skins, loadErr)
		})
	}

	if p.valid && p.key.realmPath == realmPath {
		return p.cachedOptions, true
	}
	return []string{"default"}, true
}
