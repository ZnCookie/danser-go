package lazer

import (
	"fmt"
	"strings"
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
	// These subclasses inherit LegacySkin but rely on lazer's built-in
	// resources, so they are only partially readable.
	for _, cls := range []string{"DefaultLegacySkin", "RetroSkin"} {
		if strings.Contains(info, cls) {
			return SkinLegacyPartial
		}
	}
	if strings.Contains(info, "LegacySkin") {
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

// Skins returns all Skin rows, optionally including soft-deleted ones.
func (s *Store) Skins(includeDeleted bool) ([]Skin, error) {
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
		deleted, _ := r.Bool("DeletePending")
		if deleted && !includeDeleted {
			continue
		}
		skin := Skin{
			DeletePending: deleted,
			Kind:          SkinLegacy,
		}
		skin.ID, _ = r.String("ID")
		skin.Name, _ = r.String("Name")
		skin.Creator, _ = r.String("Creator")
		skin.InstantiationInfo, _ = r.String("InstantiationInfo")
		skin.Hash, _ = r.String("Hash")
		skin.Protected, _ = r.Bool("Protected")
		skin.Kind = ClassifySkin(skin.InstantiationInfo)
		skin.LegacySupported = skin.Kind == SkinLegacy

		skin.Files, err = s.usageList(r, "Files")
		if err != nil {
			return nil, fmt.Errorf("Skin[%d] %q: %w", i, skin.Name, err)
		}
		skin.FileCount = len(skin.Files)
		if ini, ok := findByName(skin.Files, "skin.ini"); ok {
			skin.SkinINI = ini
		}
		result = append(result, skin)
	}
	return result, nil
}
