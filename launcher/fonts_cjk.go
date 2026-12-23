package launcher

import (
	"encoding/binary"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/wieku/danser-go/framework/assets"
	"github.com/wieku/danser-go/framework/env"
)

var customCJKFontNames = []string{
	"CJK.ttf",
	"CJK.otf",
	"CJK.ttc",
	"cjk.ttf",
	"cjk.otf",
	"cjk.ttc",
	"NotoSansSC-Bold.ttf",
	"NotoSansSC-Regular.ttf",
	"NotoSansSC-Bold.otf",
	"NotoSansSC-Regular.otf",
}

// mergeCJKFont merges a CJK font into the primary ImGui font so Chinese characters
// render seamlessly alongside Quicksand-Bold.
// Priority:
//  1. Custom CJK font in assets/fonts/ (packed or local) or <dataDir>/fonts/
//  2. OS system CJK fonts (Windows / macOS / Linux + fontconfig fallback)
func mergeCJKFont() {
	if fontBytes, fontNo, source := loadCJKFontBytes(); len(fontBytes) > 0 {
		log.Printf("Loaded CJK font: %s (index %d)", source, fontNo)
		addFontFromBytesIndex(fontBytes, true, fontNo)
		return
	}

	log.Println("Warning: No CJK font found. Chinese characters may not display properly. You can place a CJK font (e.g. cjk.ttf) in assets/fonts/ or fonts/.")
}

func loadCJKFontBytes() ([]byte, uint32, string) {
	// 1. Check bundled/local assets/fonts/
	for _, name := range customCJKFontNames {
		if data, err := assets.GetBytes("assets/fonts/" + name); err == nil && len(data) > 0 {
			if idx, ok := inspectCJKFont(data, -1); ok {
				return data, idx, "assets/fonts/" + name
			}
			log.Println("Skipping unsupported or corrupted CJK font:", "assets/fonts/"+name)
		}
	}

	// 2. Check external overrides next to executable / data directory
	overrideDirs := []string{
		filepath.Join(env.LibDir(), "assets", "fonts"),
		filepath.Join(env.DataDir(), "fonts"),
	}
	for _, dir := range overrideDirs {
		for _, name := range customCJKFontNames {
			p := filepath.Join(dir, name)
			if data, err := os.ReadFile(p); err == nil && len(data) > 0 {
				if idx, ok := inspectCJKFont(data, -1); ok {
					return data, idx, p
				}
				log.Println("Skipping unsupported or corrupted CJK font:", p)
			}
		}
	}

	// 3. Check OS-specific system CJK fonts
	for _, p := range systemCJKFontPaths() {
		if data, err := os.ReadFile(p); err == nil && len(data) > 0 {
			if idx, ok := inspectCJKFont(data, -1); ok {
				return data, idx, p
			}
		}
	}

	// 4. On Linux/BSD, fall back to fontconfig (fc-match)
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		if p, fcIdx := findFontViaFontconfig(); p != "" {
			if data, err := os.ReadFile(p); err == nil && len(data) > 0 {
				if idx, ok := inspectCJKFont(data, fcIdx); ok {
					return data, idx, p
				}
			}
		}
	}

	return nil, 0, ""
}

func systemCJKFontPaths() []string {
	switch runtime.GOOS {
	case "windows":
		winDir := os.Getenv("WINDIR")
		if winDir == "" {
			winDir = `C:\Windows`
		}
		fontsDir := filepath.Join(winDir, "Fonts")
		return []string{
			filepath.Join(fontsDir, "msyhbd.ttc"),
			filepath.Join(fontsDir, "msyh.ttc"),
			filepath.Join(fontsDir, "msyhbd.ttf"),
			filepath.Join(fontsDir, "msyh.ttf"),
			filepath.Join(fontsDir, "Dengb.ttf"),
			filepath.Join(fontsDir, "Deng.ttf"),
			filepath.Join(fontsDir, "simhei.ttf"),
			filepath.Join(fontsDir, "simsun.ttc"),
		}
	case "darwin":
		return []string{
			"/System/Library/Fonts/PingFang.ttc",
			"/System/Library/Fonts/STHeiti Medium.ttc",
			"/System/Library/Fonts/STHeiti Light.ttc",
			"/System/Library/Fonts/Hiragino Sans GB.ttc",
			"/Library/Fonts/Arial Unicode.ttf",
		}
	default:
		return []string{
			"/usr/share/fonts/truetype/noto/NotoSansSC-Bold.ttf",
			"/usr/share/fonts/truetype/noto/NotoSansSC-Regular.ttf",
			"/usr/share/fonts/opentype/noto/NotoSansSC-Bold.otf",
			"/usr/share/fonts/opentype/noto/NotoSansSC-Regular.otf",
			"/usr/share/fonts/noto-cjk/NotoSansSC-Bold.otf",
			"/usr/share/fonts/noto-cjk/NotoSansSC-Regular.otf",
			"/usr/share/fonts/opentype/noto/NotoSansCJK-Bold.ttc",
			"/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc",
			"/usr/share/fonts/noto-cjk/NotoSansCJK-Bold.ttc",
			"/usr/share/fonts/noto-cjk/NotoSansCJK-Regular.ttc",
			"/usr/share/fonts/google-noto-cjk/NotoSansCJK-Bold.ttc",
			"/usr/share/fonts/google-noto-cjk/NotoSansCJK-Regular.ttc",
			"/usr/share/fonts/wenquanyi/wqy-microhei/wqy-microhei.ttc",
			"/usr/share/fonts/truetype/wqy/wqy-microhei.ttc",
			"/usr/share/fonts/wenquanyi/wqy-zenhei/wqy-zenhei.ttc",
			"/usr/share/fonts/truetype/wqy/wqy-zenhei.ttc",
			"/usr/share/fonts/truetype/arphic/uming.ttc",
		}
	}
}

func findFontViaFontconfig() (string, int) {
	out, err := exec.Command("fc-match", "-f", "%{file}\n%{index}", ":lang=zh-cn").Output()
	if err != nil {
		return "", -1
	}

	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) == 0 {
		return "", -1
	}

	p := strings.TrimSpace(lines[0])
	lower := strings.ToLower(p)
	if !strings.HasSuffix(lower, ".ttf") && !strings.HasSuffix(lower, ".otf") && !strings.HasSuffix(lower, ".ttc") {
		return "", -1
	}

	idx := -1
	if len(lines) > 1 {
		if parsed, err := strconv.Atoi(strings.TrimSpace(lines[1])); err == nil && parsed >= 0 {
			idx = parsed
		}
	}

	return p, idx
}

// inspectCJKFont verifies that data is a valid TrueType/OpenType font or collection
// supported by ImGui's stb_truetype backend (preventing C++ IM_ASSERT aborts), and
// selects the Simplified Chinese subfont index for TTC/OTC collections.
func inspectCJKFont(data []byte, preferredIndex int) (uint32, bool) {
	if len(data) < 12 {
		return 0, false
	}

	tag := string(data[:4])
	if tag != "ttcf" {
		if isValidSFNTSubfont(data, 0) {
			return 0, true
		}
		return 0, false
	}

	ver := binary.BigEndian.Uint32(data[4:8])
	if ver != 0x00010000 && ver != 0x00020000 {
		return 0, false
	}

	numFonts := binary.BigEndian.Uint32(data[8:12])
	if numFonts == 0 || numFonts > 256 || uint64(len(data)) < 12+uint64(numFonts)*4 {
		return 0, false
	}

	if preferredIndex >= 0 && uint32(preferredIndex) < numFonts {
		off := binary.BigEndian.Uint32(data[12+preferredIndex*4 : 16+preferredIndex*4])
		if isValidSFNTSubfont(data, off) {
			return uint32(preferredIndex), true
		}
	}

	firstValid := -1
	for i := uint32(0); i < numFonts; i++ {
		off := binary.BigEndian.Uint32(data[12+i*4 : 16+i*4])
		if !isValidSFNTSubfont(data, off) {
			continue
		}
		if firstValid < 0 {
			firstValid = int(i)
		}
		if subfontMatchesSimplifiedChinese(data, off) {
			return i, true
		}
	}

	if firstValid >= 0 {
		return uint32(firstValid), true
	}

	return 0, false
}

func isValidSFNTSubfont(data []byte, fontStart uint32) bool {
	if uint64(fontStart)+12 > uint64(len(data)) {
		return false
	}

	ver := binary.BigEndian.Uint32(data[fontStart : fontStart+4])
	if ver != 0x00010000 && ver != 0x4F54544F && ver != 0x74727565 { // 1.0, 'OTTO', 'true'
		return false
	}

	numTables := uint64(binary.BigEndian.Uint16(data[fontStart+4 : fontStart+6]))
	if numTables == 0 || uint64(fontStart)+12+numTables*16 > uint64(len(data)) {
		return false
	}

	var hasCmap, hasHead, hasHhea, hasHmtx, hasGlyf, hasLoca, hasCFF bool
	recBase := uint64(fontStart) + 12
	for i := uint64(0); i < numTables; i++ {
		rec := data[recBase+i*16 : recBase+(i+1)*16]
		tTag := string(rec[:4])
		tOff := uint64(binary.BigEndian.Uint32(rec[8:12]))
		tLen := uint64(binary.BigEndian.Uint32(rec[12:16]))
		if tOff == 0 || tOff+tLen > uint64(len(data)) {
			continue
		}
		switch tTag {
		case "cmap":
			hasCmap = true
		case "head":
			hasHead = true
		case "hhea":
			hasHhea = true
		case "hmtx":
			hasHmtx = true
		case "glyf":
			hasGlyf = true
		case "loca":
			hasLoca = true
		case "CFF ":
			hasCFF = true
		}
	}

	if !hasCmap || !hasHead || !hasHhea || !hasHmtx {
		return false
	}

	return (hasGlyf && hasLoca) || hasCFF
}

func subfontMatchesSimplifiedChinese(data []byte, fontStart uint32) bool {
	numTables := uint64(binary.BigEndian.Uint16(data[fontStart+4 : fontStart+6]))
	recBase := uint64(fontStart) + 12

	var nameOff, nameLen uint64
	for i := uint64(0); i < numTables; i++ {
		rec := data[recBase+i*16 : recBase+(i+1)*16]
		if string(rec[:4]) == "name" {
			nameOff = uint64(binary.BigEndian.Uint32(rec[8:12]))
			nameLen = uint64(binary.BigEndian.Uint32(rec[12:16]))
			break
		}
	}

	if nameOff == 0 || nameLen < 6 || nameOff+nameLen > uint64(len(data)) {
		return false
	}

	nameTbl := data[nameOff : nameOff+nameLen]
	count := uint64(binary.BigEndian.Uint16(nameTbl[2:4]))
	strOffset := uint64(binary.BigEndian.Uint16(nameTbl[4:6]))
	if 6+count*12 > uint64(len(nameTbl)) {
		return false
	}

	for i := uint64(0); i < count; i++ {
		nr := nameTbl[6+i*12 : 6+(i+1)*12]
		platformID := binary.BigEndian.Uint16(nr[0:2])
		nameID := binary.BigEndian.Uint16(nr[6:8])
		if nameID != 1 && nameID != 4 && nameID != 6 && nameID != 16 {
			continue
		}
		sLen := uint64(binary.BigEndian.Uint16(nr[8:10]))
		sOff := strOffset + uint64(binary.BigEndian.Uint16(nr[10:12]))
		if sOff+sLen > uint64(len(nameTbl)) {
			continue
		}
		raw := nameTbl[sOff : sOff+sLen]
		var decoded string
		if platformID == 0 || platformID == 3 {
			if len(raw)%2 != 0 {
				continue
			}
			u16 := make([]uint16, len(raw)/2)
			for j := range u16 {
				u16[j] = binary.BigEndian.Uint16(raw[j*2 : j*2+2])
			}
			decoded = string(utf16.Decode(u16))
		} else {
			decoded = string(raw)
		}

		if strings.Contains(decoded, " SC") || strings.HasSuffix(decoded, "SC") && strings.Contains(decoded, "CJK") ||
			strings.Contains(decoded, "PingFang SC") || strings.Contains(decoded, "Simplified") {
			return true
		}
	}

	return false
}
