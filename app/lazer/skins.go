package lazer

import (
	"fmt"
	"log"
	"strings"

	"github.com/wieku/danser-go/app/lazer/realm"
)

// SkinKind classifies the skin layout used by lazer.
type SkinKind string

const (
	SkinLegacy        SkinKind = "Legacy"        // plain legacy skin (empty InstantiationInfo or base LegacySkin)
	SkinLegacyPartial SkinKind = "LegacyPartial" // DefaultLegacySkin/RetroSkin rely on lazer built-in resources
	SkinOther         SkinKind = "Other"         // Argon/Triangles/new-layout skins are not supported by this prototype
)

// ClassifySkin distinguishes plain legacy skins (including empty
// InstantiationInfo) from built-in-resource-dependent legacy variants and
// newer skin layouts. Only SkinLegacy is claimed as fully readable.
func ClassifySkin(instantiationInfo string) SkinKind {
	info := strings.TrimSpace(instantiationInfo)
	if info == "" {
		return SkinLegacy
	}
	typeName, _, _ := strings.Cut(info, ",")
	typeName = strings.TrimSpace(typeName)
	// These subclasses inherit LegacySkin but rely on lazer's built-in
	// resources, so they are only partially readable.
	switch typeName {
	case "osu.Game.Skinning.DefaultLegacySkin", "DefaultLegacySkin",
		"osu.Game.Skinning.RetroSkin", "RetroSkin":
		return SkinLegacyPartial
	case "osu.Game.Skinning.LegacySkin", "LegacySkin":
		return SkinLegacy
	}
	if strings.HasSuffix(typeName, ".LegacySkin") {
		return SkinLegacy
	}
	return SkinOther
}

// Skin is a read-only summary of a lazer SkinInfo.
type Skin struct {
	ID                string
	Name              string
	Creator           string
	InstantiationInfo string
	Hash              string
	Kind              SkinKind
	LegacySupported   bool
	Protected         bool
	DeletePending     bool
	FileCount         int
	SkinINI           FileRef
	Files             []FileRef
}

func (s *Store) buildSkin(r realm.Row, deleted, resolveFiles, statFiles bool) (Skin, error) {
	skin := Skin{
		DeletePending: deleted,
		Kind:          SkinLegacy,
	}
	id, _, err := stringField(r, "ID")
	if err != nil {
		return Skin{}, fmt.Errorf("ID: %w", err)
	}
	skin.ID = id
	skin.Name = optString(r, "Skin", "Name")
	skin.Creator = optString(r, "Skin", "Creator")
	skin.InstantiationInfo = optString(r, "Skin", "InstantiationInfo")
	skin.Hash = optString(r, "Skin", "Hash")
	skin.Protected = optBool(r, "Skin", "Protected")
	skin.Kind = ClassifySkin(skin.InstantiationInfo)
	skin.LegacySupported = skin.Kind == SkinLegacy

	if resolveFiles {
		files, err := s.usageListWithStat(r, "Files", statFiles)
		if err != nil {
			return Skin{}, err
		}
		skin.Files = files
		skin.FileCount = len(skin.Files)
		if ini, ok := findByName(skin.Files, "skin.ini"); ok {
			skin.SkinINI = ini
		}
	} else if items, listErr := r.List("Files"); listErr == nil {
		skin.FileCount = len(items)
	} else {
		log.Printf("WARNING: lazer: Skin: optional Files list: %v", listErr)
	}
	return skin, nil
}

// Skins returns all Skin rows, optionally including soft-deleted ones.
// File lists are resolved only for unprotected non-SkinOther skins.
func (s *Store) Skins(includeDeleted bool) ([]Skin, error) {
	return s.SkinsWithOptions(includeDeleted, true, true)
}

// SkinsWithOptions returns all Skin rows, optionally including soft-deleted
// ones. When resolveFiles is false, usageList is skipped entirely for fast
// dropdown listing. When resolveFiles is true, Protected and SkinOther skins
// still skip usageList since they cannot be materialized as legacy skins.
func (s *Store) SkinsWithOptions(includeDeleted, resolveFiles, statFiles bool) ([]Skin, error) {
	t, err := s.table("class_Skin")
	if err != nil {
		return nil, err
	}
	result := make([]Skin, 0, t.RowCount())
	for i := 0; i < t.RowCount(); i++ {
		r, err := t.Row(i)
		if err != nil {
			return nil, fmt.Errorf("Skin[%d]: %w", i, err)
		}
		deleted, err := r.Bool("DeletePending")
		if err != nil {
			return nil, fmt.Errorf("Skin[%d] DeletePending: %w", i, err)
		}
		if deleted && !includeDeleted {
			continue
		}
		shouldResolve := resolveFiles
		if shouldResolve {
			protected := optBool(r, "Skin", "Protected")
			instInfo := optString(r, "Skin", "InstantiationInfo")
			if protected || ClassifySkin(instInfo) == SkinOther {
				shouldResolve = false
			}
		}
		skin, err := s.buildSkin(r, deleted, shouldResolve, statFiles)
		if err != nil {
			return nil, fmt.Errorf("Skin[%d]: %w", i, err)
		}
		result = append(result, skin)
	}
	return result, nil
}

// FindSkin finds the first Skin matching id (case-insensitive, also matching
// hyphenated 36-char UUIDs against Realm's 32-hex UUIDs), resolving its
// file list with os.Lstat only for that single skin. Returns (nil, nil) when
// no matching skin is found.
func (s *Store) FindSkin(id string, includeDeleted bool) (*Skin, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, nil
	}
	compactID := normalizeUUIDQuery(id)
	t, err := s.table("class_Skin")
	if err != nil {
		return nil, err
	}
	for i := 0; i < t.RowCount(); i++ {
		r, err := t.Row(i)
		if err != nil {
			return nil, fmt.Errorf("Skin[%d]: %w", i, err)
		}
		deleted, err := r.Bool("DeletePending")
		if err != nil {
			return nil, fmt.Errorf("Skin[%d] DeletePending: %w", i, err)
		}
		if deleted && !includeDeleted {
			continue
		}
		rowID, _, idErr := stringField(r, "ID")
		if idErr != nil {
			return nil, fmt.Errorf("Skin[%d] ID: %w", i, idErr)
		}
		if !strings.EqualFold(rowID, id) && !strings.EqualFold(rowID, compactID) {
			continue
		}
		skin, err := s.buildSkin(r, deleted, true, true)
		if err != nil {
			return nil, fmt.Errorf("Skin[%d]: %w", i, err)
		}
		return &skin, nil
	}
	return nil, nil
}

func normalizeUUIDQuery(id string) string {
	if len(id) != 36 || id[8] != '-' || id[13] != '-' || id[18] != '-' || id[23] != '-' {
		return id
	}
	compact := id[0:8] + id[9:13] + id[14:18] + id[19:23] + id[24:36]
	for i := 0; i < len(compact); i++ {
		c := compact[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return id
		}
	}
	return compact
}
