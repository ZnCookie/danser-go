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
	"CJK.otc",
	"cjk.ttf",
	"cjk.otf",
	"cjk.ttc",
	"cjk.otc",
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
			if idx, ok := inspectCJKFontWithCoverage(data, -1); ok {
				return data, idx, "assets/fonts/" + name
			}
			log.Println("Skipping unsupported, corrupted, or non-CJK font:", "assets/fonts/"+name)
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
				if idx, ok := inspectCJKFontWithCoverage(data, -1); ok {
					return data, idx, p
				}
				log.Println("Skipping unsupported, corrupted, or non-CJK font:", p)
			}
		}
	}

	// 3. Check OS-specific system CJK fonts
	for _, p := range systemCJKFontPaths() {
		if data, err := os.ReadFile(p); err == nil && len(data) > 0 {
			if idx, ok := inspectCJKFontWithCoverage(data, -1); ok {
				return data, idx, p
			}
		}
	}

	// 4. On Linux/BSD, fall back to fontconfig (fc-match)
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		if p, fcIdx := findFontViaFontconfig(); p != "" {
			if data, err := os.ReadFile(p); err == nil && len(data) > 0 {
				if idx, ok := inspectCJKFontWithCoverage(data, fcIdx); ok {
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
			"/usr/share/fonts/opentype/noto/NotoSansCJK-Bold.otc",
			"/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.otc",
			"/usr/share/fonts/noto-cjk/NotoSansCJK-Bold.ttc",
			"/usr/share/fonts/noto-cjk/NotoSansCJK-Regular.ttc",
			"/usr/share/fonts/noto-cjk/NotoSansCJK-Bold.otc",
			"/usr/share/fonts/noto-cjk/NotoSansCJK-Regular.otc",
			"/usr/share/fonts/google-noto-cjk/NotoSansCJK-Bold.ttc",
			"/usr/share/fonts/google-noto-cjk/NotoSansCJK-Regular.ttc",
			"/usr/share/fonts/google-noto-cjk/NotoSansCJK-Bold.otc",
			"/usr/share/fonts/google-noto-cjk/NotoSansCJK-Regular.otc",
			"/usr/share/fonts/wenquanyi/wqy-microhei/wqy-microhei.ttc",
			"/usr/share/fonts/truetype/wqy/wqy-microhei.ttc",
			"/usr/share/fonts/wenquanyi/wqy-zenhei/wqy-zenhei.ttc",
			"/usr/share/fonts/truetype/wqy/wqy-zenhei.ttc",
			"/usr/share/fonts/truetype/arphic/uming.ttc",
		}
	}
}

func isSupportedFontPath(p string) bool {
	lower := strings.ToLower(p)
	return strings.HasSuffix(lower, ".ttf") || strings.HasSuffix(lower, ".otf") ||
		strings.HasSuffix(lower, ".ttc") || strings.HasSuffix(lower, ".otc")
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
	if !isSupportedFontPath(p) {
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
	return inspectCJKFontInternal(data, preferredIndex, false)
}

// inspectCJKFontWithCoverage additionally verifies that the selected subfont maps
// common Simplified Chinese codepoints to non-zero glyph IDs.
func inspectCJKFontWithCoverage(data []byte, preferredIndex int) (uint32, bool) {
	return inspectCJKFontInternal(data, preferredIndex, true)
}

func inspectCJKFontInternal(data []byte, preferredIndex int, requireCJK bool) (uint32, bool) {
	// ImGui's AddFontFromMemoryTTF asserts font_data_size > 100.
	if len(data) <= 100 {
		return 0, false
	}

	tag := string(data[:4])
	if tag != "ttcf" {
		if isValidSFNTSubfont(data, 0) && (!requireCJK || subfontHasCJKGlyphs(data, 0)) {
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
		if isValidSFNTSubfont(data, off) && (!requireCJK || subfontHasCJKGlyphs(data, off)) {
			return uint32(preferredIndex), true
		}
	}

	firstValid := -1
	for i := uint32(0); i < numFonts; i++ {
		off := binary.BigEndian.Uint32(data[12+i*4 : 16+i*4])
		if !isValidSFNTSubfont(data, off) || (requireCJK && !subfontHasCJKGlyphs(data, off)) {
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

	var hasCmap, hasHead, hasHhea, hasHmtx, hasMaxp, hasGlyf, hasLoca, hasCFF bool
	var cmapOff, cmapLen, headLen, hheaLen, hmtxLen, maxpLen, cffOff, cffLen uint64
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
			cmapOff = tOff
			cmapLen = tLen
		case "head":
			hasHead = true
			headLen = tLen
		case "hhea":
			hasHhea = true
			hheaLen = tLen
		case "hmtx":
			hasHmtx = true
			hmtxLen = tLen
		case "maxp":
			hasMaxp = true
			maxpLen = tLen
		case "glyf":
			hasGlyf = true
		case "loca":
			hasLoca = true
		case "CFF ":
			hasCFF = true
			cffOff = tOff
			cffLen = tLen
		}
	}

	if !hasCmap || !hasHead || headLen < 54 || !hasHhea || hheaLen < 36 || !hasHmtx || hmtxLen < 4 {
		return false
	}
	if hasMaxp && maxpLen < 6 {
		return false
	}

	if _, ok := findCmapSubtable(data[cmapOff : cmapOff+cmapLen]); !ok {
		return false
	}

	if hasGlyf {
		return hasLoca
	}
	if hasCFF {
		return isValidCFFTable(data[cffOff : cffOff+cffLen])
	}
	return false
}

func isValidCFFTable(cff []byte) bool {
	if len(cff) < 4 {
		return false
	}
	hdrSize := uint64(cff[2])
	if hdrSize < 4 || hdrSize > uint64(len(cff)) {
		return false
	}

	// Name INDEX
	_, _, pos, ok := parseCFFIndex(cff, hdrSize)
	if !ok {
		return false
	}

	// Top DICT INDEX (stbtt_InitFont_internal calls stbtt__cff_index_get(topdictidx, 0),
	// which asserts count >= 1).
	topCount, topDict, pos, ok := parseCFFIndex(cff, pos)
	if !ok || topCount < 1 {
		return false
	}

	// String INDEX
	_, _, pos, ok = parseCFFIndex(cff, pos)
	if !ok {
		return false
	}

	// Global Subr INDEX
	_, _, _, ok = parseCFFIndex(cff, pos)
	if !ok {
		return false
	}

	vals, ok := parseCFFDictInts(topDict)
	if !ok {
		return false
	}

	// CharstringType (key 12 6) defaults to 2; stb_truetype only supports Type 2.
	if csTypes := vals[0x100|6]; len(csTypes) > 0 && csTypes[0] != 2 {
		return false
	}

	// CharStrings offset (key 17) must be non-zero and point to a non-empty valid INDEX inside CFF.
	csOffs := vals[17]
	if len(csOffs) == 0 || csOffs[0] <= 0 || uint64(csOffs[0]) >= uint64(len(cff)) {
		return false
	}
	csCount, _, _, ok := parseCFFIndex(cff, uint64(csOffs[0]))
	if !ok || csCount < 1 {
		return false
	}

	// Private DICT (key 18: [size, offset]) if non-zero must lie within CFF.
	if priv := vals[18]; len(priv) >= 2 && (priv[0] != 0 || priv[1] != 0) {
		if priv[0] <= 0 || priv[1] <= 0 {
			return false
		}
		privSize, privOff := uint64(priv[0]), uint64(priv[1])
		if privOff > uint64(len(cff)) || privSize > uint64(len(cff))-privOff {
			return false
		}
		privVals, ok := parseCFFDictInts(cff[privOff : privOff+privSize])
		if !ok {
			return false
		}
		if subrs := privVals[19]; len(subrs) > 0 && subrs[0] != 0 {
			if subrs[0] < 0 {
				return false
			}
			subrsOff := privOff + uint64(subrs[0])
			if subrsOff >= uint64(len(cff)) {
				return false
			}
			if _, _, _, ok := parseCFFIndex(cff, subrsOff); !ok {
				return false
			}
		}
	}

	// CID font checks: FDArray (key 12 36) requires FDSelect (key 12 37), both within CFF.
	if fdArr := vals[0x100|36]; len(fdArr) > 0 && fdArr[0] != 0 {
		if fdArr[0] < 0 || uint64(fdArr[0]) >= uint64(len(cff)) {
			return false
		}
		fdSel := vals[0x100|37]
		if len(fdSel) == 0 || fdSel[0] <= 0 || uint64(fdSel[0]) >= uint64(len(cff)) {
			return false
		}
		fdCount, _, _, ok := parseCFFIndex(cff, uint64(fdArr[0]))
		if !ok || fdCount < 1 {
			return false
		}
	}

	return true
}

func parseCFFIndex(cff []byte, pos uint64) (count uint64, firstElem []byte, end uint64, ok bool) {
	if pos+2 > uint64(len(cff)) {
		return 0, nil, 0, false
	}
	count = uint64(binary.BigEndian.Uint16(cff[pos : pos+2]))
	if count == 0 {
		return 0, nil, pos + 2, true
	}
	if pos+3 > uint64(len(cff)) {
		return 0, nil, 0, false
	}
	offSize := uint64(cff[pos+2])
	if offSize < 1 || offSize > 4 {
		return 0, nil, 0, false
	}
	offsetsStart := pos + 3
	offsetsEnd := offsetsStart + offSize*(count+1)
	if offsetsEnd > uint64(len(cff)) {
		return 0, nil, 0, false
	}

	var prevOff, off0, off1 uint64
	for k := uint64(0); k <= count; k++ {
		offPos := offsetsStart + offSize*k
		var off uint64
		for i := uint64(0); i < offSize; i++ {
			off = (off << 8) | uint64(cff[offPos+i])
		}
		if k == 0 {
			if off < 1 {
				return 0, nil, 0, false
			}
			off0 = off
		} else {
			if off < prevOff {
				return 0, nil, 0, false
			}
			if k == 1 {
				off1 = off
			}
		}
		if off-1 > uint64(len(cff))-offsetsEnd {
			return 0, nil, 0, false
		}
		prevOff = off
	}

	firstElem = cff[offsetsEnd+(off0-1) : offsetsEnd+(off1-1)]
	return count, firstElem, offsetsEnd + (prevOff - 1), true
}

func parseCFFDictInts(dict []byte) (map[int][]int32, bool) {
	res := make(map[int][]int32)
	var operands []int32

	for i := 0; i < len(dict); {
		b0 := dict[i]
		if b0 < 28 {
			op := int(b0)
			i++
			if b0 == 12 {
				if i >= len(dict) {
					return nil, false
				}
				op = 0x100 | int(dict[i])
				i++
			}
			if len(operands) > 0 {
				cp := make([]int32, len(operands))
				copy(cp, operands)
				res[op] = cp
				operands = operands[:0]
			}
			continue
		}

		switch {
		case b0 >= 32 && b0 <= 246:
			operands = append(operands, int32(b0)-139)
			i++
		case b0 >= 247 && b0 <= 250:
			if i+1 >= len(dict) {
				return nil, false
			}
			operands = append(operands, (int32(b0)-247)*256+int32(dict[i+1])+108)
			i += 2
		case b0 >= 251 && b0 <= 254:
			if i+1 >= len(dict) {
				return nil, false
			}
			operands = append(operands, -(int32(b0)-251)*256-int32(dict[i+1])-108)
			i += 2
		case b0 == 28:
			if i+2 >= len(dict) {
				return nil, false
			}
			operands = append(operands, int32(int16(binary.BigEndian.Uint16(dict[i+1:i+3]))))
			i += 3
		case b0 == 29:
			if i+4 >= len(dict) {
				return nil, false
			}
			operands = append(operands, int32(binary.BigEndian.Uint32(dict[i+1:i+5])))
			i += 5
		case b0 == 30:
			// BCD real operand: skip until 0xF terminator nibble
			i++
			terminated := false
			for i < len(dict) {
				v := dict[i]
				i++
				if (v&0xF) == 0xF || (v>>4) == 0xF {
					terminated = true
					break
				}
			}
			if !terminated {
				return nil, false
			}
		default:
			return nil, false
		}
	}

	return res, true
}

func findSFNTTable(data []byte, fontStart uint32, target string) ([]byte, bool) {
	if uint64(fontStart)+12 > uint64(len(data)) {
		return nil, false
	}
	numTables := uint64(binary.BigEndian.Uint16(data[fontStart+4 : fontStart+6]))
	if numTables == 0 || uint64(fontStart)+12+numTables*16 > uint64(len(data)) {
		return nil, false
	}
	recBase := uint64(fontStart) + 12
	for i := uint64(0); i < numTables; i++ {
		rec := data[recBase+i*16 : recBase+(i+1)*16]
		if string(rec[:4]) == target {
			tOff := uint64(binary.BigEndian.Uint32(rec[8:12]))
			tLen := uint64(binary.BigEndian.Uint32(rec[12:16]))
			if tOff == 0 || tOff+tLen > uint64(len(data)) {
				return nil, false
			}
			return data[tOff : tOff+tLen], true
		}
	}
	return nil, false
}

// findCmapSubtable selects the MS Unicode (platform 3, encoding 1/10) or Unicode
// (platform 0) subtable matching ImGui's stbtt_InitFont_internal logic.
func findCmapSubtable(cmap []byte) ([]byte, bool) {
	if len(cmap) < 4 {
		return nil, false
	}
	numTables := uint64(binary.BigEndian.Uint16(cmap[2:4]))
	if 4+numTables*8 > uint64(len(cmap)) {
		return nil, false
	}

	var selected []byte
	found := false
	for i := uint64(0); i < numTables; i++ {
		rec := cmap[4+i*8 : 4+(i+1)*8]
		platformID := binary.BigEndian.Uint16(rec[0:2])
		encodingID := binary.BigEndian.Uint16(rec[2:4])
		subOff := uint64(binary.BigEndian.Uint32(rec[4:8]))

		supported := platformID == 0 || (platformID == 3 && (encodingID == 1 || encodingID == 10))
		if !supported {
			continue
		}
		if subOff < 4 || subOff+2 > uint64(len(cmap)) {
			return nil, false
		}
		selected = cmap[subOff:]
		found = true
	}

	return selected, found
}

// subfontHasCJKGlyphs reports whether the subfont's active MS/Unicode cmap subtable
// maps common Simplified Chinese characters ('中' and '文') to non-zero glyph IDs.
func subfontHasCJKGlyphs(data []byte, fontStart uint32) bool {
	cmap, ok := findSFNTTable(data, fontStart, "cmap")
	if !ok {
		return false
	}
	sub, ok := findCmapSubtable(cmap)
	if !ok {
		return false
	}

	return cmapSubtableMapsRune(sub, 0x4E2D) && cmapSubtableMapsRune(sub, 0x6587)
}

func cmapSubtableMapsRune(sub []byte, cp uint32) bool {
	if len(sub) < 2 {
		return false
	}
	switch binary.BigEndian.Uint16(sub[0:2]) {
	case 4:
		return cmapFormat4MapsRune(sub, cp)
	case 12:
		return cmapFormat12MapsRune(sub, cp)
	default:
		return false
	}
}

func cmapFormat4MapsRune(sub []byte, cp uint32) bool {
	if cp > 0xFFFF || len(sub) < 16 {
		return false
	}
	length := uint64(binary.BigEndian.Uint16(sub[2:4]))
	if length < 16 || length > uint64(len(sub)) {
		return false
	}
	sub = sub[:length]

	segCountX2 := uint64(binary.BigEndian.Uint16(sub[6:8]))
	if segCountX2 == 0 || segCountX2%2 != 0 {
		return false
	}
	segCount := segCountX2 / 2
	endCodeBase := uint64(14)
	startCodeBase := endCodeBase + segCount*2 + 2
	idDeltaBase := startCodeBase + segCount*2
	idRangeOffsetBase := idDeltaBase + segCount*2
	if idRangeOffsetBase+segCount*2 > uint64(len(sub)) {
		return false
	}

	for i := uint64(0); i < segCount; i++ {
		end := uint64(binary.BigEndian.Uint16(sub[endCodeBase+i*2 : endCodeBase+i*2+2]))
		start := uint64(binary.BigEndian.Uint16(sub[startCodeBase+i*2 : startCodeBase+i*2+2]))
		if uint64(cp) < start || uint64(cp) > end {
			continue
		}
		idDelta := int32(int16(binary.BigEndian.Uint16(sub[idDeltaBase+i*2 : idDeltaBase+i*2+2])))
		idRangeOffsetPos := idRangeOffsetBase + i*2
		idRangeOffset := uint64(binary.BigEndian.Uint16(sub[idRangeOffsetPos : idRangeOffsetPos+2]))
		if idRangeOffset == 0 {
			return uint16(int32(cp)+idDelta) != 0
		}
		glyphPos := idRangeOffsetPos + idRangeOffset + (uint64(cp)-start)*2
		if glyphPos+2 > uint64(len(sub)) {
			return false
		}
		glyphID := binary.BigEndian.Uint16(sub[glyphPos : glyphPos+2])
		if glyphID == 0 {
			return false
		}
		return uint16(int32(glyphID)+idDelta) != 0
	}

	return false
}

func cmapFormat12MapsRune(sub []byte, cp uint32) bool {
	if len(sub) < 16 {
		return false
	}
	length := uint64(binary.BigEndian.Uint32(sub[4:8]))
	if length < 16 || length > uint64(len(sub)) {
		return false
	}
	sub = sub[:length]

	numGroups := uint64(binary.BigEndian.Uint32(sub[12:16]))
	if 16+numGroups*12 > uint64(len(sub)) {
		return false
	}

	low, high := uint64(0), numGroups
	for low < high {
		mid := low + (high-low)/2
		base := 16 + mid*12
		startChar := binary.BigEndian.Uint32(sub[base : base+4])
		endChar := binary.BigEndian.Uint32(sub[base+4 : base+8])
		if cp < startChar {
			high = mid
		} else if cp > endChar {
			low = mid + 1
		} else {
			startGlyph := binary.BigEndian.Uint32(sub[base+8 : base+12])
			return startGlyph+(cp-startChar) != 0
		}
	}

	return false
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
