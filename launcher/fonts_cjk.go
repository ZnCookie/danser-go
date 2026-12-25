package launcher

import (
	stdctx "context"
	"encoding/binary"
	"errors"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/wieku/danser-go/build"
	"github.com/wieku/danser-go/framework/assets"
	"github.com/wieku/danser-go/framework/env"
)

const (
	// stbtt__new_buf asserts size < 0x40000000 (1 GiB), and ImGui casts len to int32.
	maxImGuiFontBytes  = 0x3FFFFFFF
	maxNameStringBytes = 512
	maxNameDecodeBytes = 64 * 1024
	maxCFFFDArrayCount = 1024
	fontconfigTimeout  = 5 * time.Second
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

func readBoundedFontFile(p string) ([]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 100 || info.Size() > maxImGuiFontBytes {
		return nil, os.ErrInvalid
	}

	data, err := io.ReadAll(io.LimitReader(f, maxImGuiFontBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) <= 100 || len(data) > maxImGuiFontBytes {
		return nil, os.ErrInvalid
	}

	return data, nil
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
	devAssetsFontsDir := filepath.Clean(filepath.Join(env.LibDir(), "assets", "fonts"))
	seenDirs := make(map[string]struct{}, len(overrideDirs))
	for _, dir := range overrideDirs {
		cleanDir := filepath.Clean(dir)
		if build.Stream == "Dev" && cleanDir == devAssetsFontsDir {
			// Already checked via assets.GetBytes in step 1.
			continue
		}
		if _, dup := seenDirs[cleanDir]; dup {
			continue
		}
		seenDirs[cleanDir] = struct{}{}
		for _, name := range customCJKFontNames {
			p := filepath.Join(dir, name)
			data, err := readBoundedFontFile(p)
			if err != nil {
				if errors.Is(err, os.ErrInvalid) {
					log.Println("Skipping unsupported, corrupted, or non-CJK font:", p)
				}
				continue
			}
			if idx, ok := inspectCJKFontWithCoverage(data, -1); ok {
				return data, idx, p
			}
			log.Println("Skipping unsupported, corrupted, or non-CJK font:", p)
		}
	}

	// 3. Check OS-specific system CJK fonts
	for _, p := range systemCJKFontPaths() {
		if data, err := readBoundedFontFile(p); err == nil && len(data) > 0 {
			if idx, ok := inspectCJKFontWithCoverage(data, -1); ok {
				return data, idx, p
			}
		}
	}

	// 4. On Linux/BSD, fall back to fontconfig (fc-match)
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		if p, fcIdx := findFontViaFontconfig(); p != "" {
			if data, err := readBoundedFontFile(p); err == nil && len(data) > 0 {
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

func parseFontconfigOutput(out string) (string, int) {
	lines := strings.Split(strings.TrimSpace(out), "\n")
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
			// FreeType/Fontconfig stores variable-font named instance in upper 16 bits.
			idx = parsed & 0xFFFF
		}
	}

	return p, idx
}

func findFontViaFontconfig() (string, int) {
	ctx, cancel := stdctx.WithTimeout(stdctx.Background(), fontconfigTimeout)
	defer cancel()

	out, err := exec.CommandContext(ctx, "fc-match", "-f", "%{file}\n%{index}", ":lang=zh-cn").Output()
	if err != nil {
		return "", -1
	}

	return parseFontconfigOutput(string(out))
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
	// ImGui's AddFontFromMemoryTTF asserts font_data_size > 100 and stbtt__new_buf asserts size < 0x40000000.
	if len(data) <= 100 || len(data) > maxImGuiFontBytes {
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

	if preferredIndex >= 0 && uint64(preferredIndex) < uint64(numFonts) {
		idx := uint64(preferredIndex)
		off := binary.BigEndian.Uint32(data[12+idx*4 : 16+idx*4])
		if isValidSFNTSubfont(data, off) && (!requireCJK || subfontHasCJKGlyphs(data, off)) {
			return uint32(idx), true
		}
	}

	seenOffsets := make(map[uint32]struct{}, numFonts)
	firstValid := -1
	for i := uint32(0); i < numFonts; i++ {
		off := binary.BigEndian.Uint32(data[12+uint64(i)*4 : 16+uint64(i)*4])
		if _, dup := seenOffsets[off]; dup {
			continue
		}
		seenOffsets[off] = struct{}{}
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

	// Match stbtt__find_table first-occurrence semantics: if the first record for a
	// tracked tag is out-of-bounds, reject immediately instead of skipping to a duplicate.
	var hasCmap, hasHead, hasHhea, hasHmtx, hasMaxp, hasGlyf, hasLoca, hasCFF bool
	var cmapOff, cmapLen, headOff, headLen, hheaLen, hmtxLen, maxpOff, maxpLen, locaLen, cffOff, cffLen uint64
	recBase := uint64(fontStart) + 12
	for i := uint64(0); i < numTables; i++ {
		rec := data[recBase+i*16 : recBase+(i+1)*16]
		tTag := string(rec[:4])
		tOff := uint64(binary.BigEndian.Uint32(rec[8:12]))
		tLen := uint64(binary.BigEndian.Uint32(rec[12:16]))
		switch tTag {
		case "cmap":
			if hasCmap {
				continue
			}
			if tOff == 0 || tOff > uint64(len(data)) || tLen > uint64(len(data))-tOff {
				return false
			}
			hasCmap = true
			cmapOff = tOff
			cmapLen = tLen
		case "head":
			if hasHead {
				continue
			}
			if tOff == 0 || tOff > uint64(len(data)) || tLen > uint64(len(data))-tOff {
				return false
			}
			hasHead = true
			headOff = tOff
			headLen = tLen
		case "hhea":
			if hasHhea {
				continue
			}
			if tOff == 0 || tOff > uint64(len(data)) || tLen > uint64(len(data))-tOff {
				return false
			}
			hasHhea = true
			hheaLen = tLen
		case "hmtx":
			if hasHmtx {
				continue
			}
			if tOff == 0 || tOff > uint64(len(data)) || tLen > uint64(len(data))-tOff {
				return false
			}
			hasHmtx = true
			hmtxLen = tLen
		case "maxp":
			if hasMaxp {
				continue
			}
			if tOff == 0 || tOff > uint64(len(data)) || tLen > uint64(len(data))-tOff {
				return false
			}
			hasMaxp = true
			maxpOff = tOff
			maxpLen = tLen
		case "glyf":
			if hasGlyf {
				continue
			}
			if tOff == 0 || tOff > uint64(len(data)) || tLen > uint64(len(data))-tOff {
				return false
			}
			hasGlyf = true
		case "loca":
			if hasLoca {
				continue
			}
			if tOff == 0 || tOff > uint64(len(data)) || tLen > uint64(len(data))-tOff {
				return false
			}
			hasLoca = true
			locaLen = tLen
		case "CFF ":
			if hasCFF {
				continue
			}
			if tOff == 0 || tOff > uint64(len(data)) || tLen > uint64(len(data))-tOff {
				return false
			}
			hasCFF = true
			cffOff = tOff
			cffLen = tLen
		}
	}

	if !hasCmap || !hasHead || headLen < 54 || !hasHhea || hheaLen < 36 || !hasHmtx || hmtxLen < 4 || !hasMaxp || maxpLen < 6 {
		return false
	}

	numGlyphs := uint64(binary.BigEndian.Uint16(data[maxpOff+4 : maxpOff+6]))
	if numGlyphs < 1 {
		return false
	}

	cmapSub, ok := findCmapSubtable(data[cmapOff : cmapOff+cmapLen])
	if !ok || !isValidCmapSubtable(cmapSub) {
		return false
	}

	if hasGlyf {
		if !hasLoca {
			return false
		}
		indexToLocFormat := binary.BigEndian.Uint16(data[headOff+50 : headOff+52])
		switch indexToLocFormat {
		case 0:
			return locaLen >= (numGlyphs+1)*2
		case 1:
			return locaLen >= (numGlyphs+1)*4
		default:
			return false
		}
	}
	if hasCFF {
		csCount, ok := validateCFFTable(data[cffOff : cffOff+cffLen])
		return ok && csCount >= 1 && numGlyphs <= csCount
	}
	return false
}

type cffDictEntry struct {
	ints    []int32
	hasReal bool
}

func validateCFFPrivateDict(cff []byte, priv cffDictEntry, hasPriv bool) bool {
	if !hasPriv {
		return true
	}
	if priv.hasReal {
		return false
	}
	if len(priv.ints) < 2 || (priv.ints[0] == 0 && priv.ints[1] == 0) {
		return true
	}
	if priv.ints[0] <= 0 || priv.ints[1] <= 0 {
		return false
	}
	privSize, privOff := uint64(priv.ints[0]), uint64(priv.ints[1])
	if privOff > uint64(len(cff)) || privSize > uint64(len(cff))-privOff {
		return false
	}
	privVals, ok := parseCFFDictInts(cff[privOff : privOff+privSize])
	if !ok {
		return false
	}
	if subrs, hasSubrs := privVals[19]; hasSubrs {
		if subrs.hasReal {
			return false
		}
		if len(subrs.ints) > 0 && subrs.ints[0] != 0 {
			if subrs.ints[0] < 0 {
				return false
			}
			subrsOff := privOff + uint64(subrs.ints[0])
			if subrsOff >= uint64(len(cff)) {
				return false
			}
			if _, _, _, ok := parseCFFIndex(cff, subrsOff); !ok {
				return false
			}
		}
	}
	return true
}

func validateCFFFDSelect(fdSel []byte, csCount, fdCount uint64) bool {
	if len(fdSel) < 1 {
		return false
	}
	switch fdSel[0] {
	case 0:
		if 1+csCount > uint64(len(fdSel)) {
			return false
		}
		for g := uint64(0); g < csCount; g++ {
			if uint64(fdSel[1+g]) >= fdCount {
				return false
			}
		}
		return true
	case 3:
		if len(fdSel) < 5 {
			return false
		}
		nRanges := uint64(binary.BigEndian.Uint16(fdSel[1:3]))
		if nRanges == 0 || 3+nRanges*3+2 > uint64(len(fdSel)) {
			return false
		}
		var prevFirst uint16
		for i := uint64(0); i < nRanges; i++ {
			base := 3 + i*3
			first := binary.BigEndian.Uint16(fdSel[base : base+2])
			fd := uint64(fdSel[base+2])
			if i == 0 {
				if first != 0 {
					return false
				}
			} else if first <= prevFirst {
				return false
			}
			if fd >= fdCount {
				return false
			}
			prevFirst = first
		}
		sentinel := binary.BigEndian.Uint16(fdSel[3+nRanges*3 : 5+nRanges*3])
		if sentinel <= prevFirst || uint64(sentinel) != csCount {
			return false
		}
		return true
	default:
		return false
	}
}

func validateCFFTable(cff []byte) (uint64, bool) {
	if len(cff) < 4 || cff[0] != 1 {
		return 0, false
	}
	hdrSize := uint64(cff[2])
	if hdrSize < 4 || hdrSize > uint64(len(cff)) {
		return 0, false
	}

	// Name INDEX
	_, _, pos, ok := parseCFFIndex(cff, hdrSize)
	if !ok {
		return 0, false
	}

	// Top DICT INDEX (stbtt_InitFont_internal calls stbtt__cff_index_get(topdictidx, 0),
	// which asserts count >= 1).
	topCount, topDict, pos, ok := parseCFFIndex(cff, pos)
	if !ok || topCount < 1 {
		return 0, false
	}

	// String INDEX
	_, _, pos, ok = parseCFFIndex(cff, pos)
	if !ok {
		return 0, false
	}

	// Global Subr INDEX
	_, _, _, ok = parseCFFIndex(cff, pos)
	if !ok {
		return 0, false
	}

	vals, ok := parseCFFDictInts(topDict)
	if !ok {
		return 0, false
	}

	// CharstringType (key 12 6) defaults to 2; stb_truetype only supports Type 2.
	if csTypes, hasCSType := vals[0x100|6]; hasCSType {
		if csTypes.hasReal {
			return 0, false
		}
		if len(csTypes.ints) > 0 && csTypes.ints[0] != 2 {
			return 0, false
		}
	}

	// CharStrings offset (key 17) must be non-zero and point to a non-empty valid INDEX inside CFF.
	csEntry, hasCS := vals[17]
	if !hasCS || csEntry.hasReal || len(csEntry.ints) == 0 || csEntry.ints[0] <= 0 || uint64(csEntry.ints[0]) >= uint64(len(cff)) {
		return 0, false
	}
	csCount, _, _, ok := parseCFFIndex(cff, uint64(csEntry.ints[0]))
	if !ok || csCount < 1 {
		return 0, false
	}

	// Private DICT (key 18: [size, offset]) if non-zero must lie within CFF.
	priv, hasPriv := vals[18]
	if !validateCFFPrivateDict(cff, priv, hasPriv) {
		return 0, false
	}

	// CID font checks: FDArray (key 12 36) requires FDSelect (key 12 37), both within CFF.
	if fdArr, hasFDArr := vals[0x100|36]; hasFDArr {
		if fdArr.hasReal {
			return 0, false
		}
		if len(fdArr.ints) > 0 && fdArr.ints[0] != 0 {
			if fdArr.ints[0] < 0 || uint64(fdArr.ints[0]) >= uint64(len(cff)) {
				return 0, false
			}
			fdSel, hasFDSel := vals[0x100|37]
			if !hasFDSel || fdSel.hasReal || len(fdSel.ints) == 0 || fdSel.ints[0] <= 0 || uint64(fdSel.ints[0]) >= uint64(len(cff)) {
				return 0, false
			}
			fdDicts, _, ok := parseCFFIndexElements(cff, uint64(fdArr.ints[0]), maxCFFFDArrayCount)
			if !ok || len(fdDicts) < 1 {
				return 0, false
			}
			for _, fdDict := range fdDicts {
				fdVals, ok := parseCFFDictInts(fdDict)
				if !ok {
					return 0, false
				}
				fdPriv, hasFDPriv := fdVals[18]
				if !validateCFFPrivateDict(cff, fdPriv, hasFDPriv) {
					return 0, false
				}
			}
			if !validateCFFFDSelect(cff[uint64(fdSel.ints[0]):], csCount, uint64(len(fdDicts))) {
				return 0, false
			}
		}
	}

	return csCount, true
}

func isValidCFFTable(cff []byte) bool {
	_, ok := validateCFFTable(cff)
	return ok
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

func parseCFFIndexElements(cff []byte, pos, maxCount uint64) ([][]byte, uint64, bool) {
	if pos+2 > uint64(len(cff)) {
		return nil, 0, false
	}
	count := uint64(binary.BigEndian.Uint16(cff[pos : pos+2]))
	if count == 0 {
		return nil, pos + 2, true
	}
	if count > maxCount || pos+3 > uint64(len(cff)) {
		return nil, 0, false
	}
	offSize := uint64(cff[pos+2])
	if offSize < 1 || offSize > 4 {
		return nil, 0, false
	}
	offsetsStart := pos + 3
	offsetsEnd := offsetsStart + offSize*(count+1)
	if offsetsEnd > uint64(len(cff)) {
		return nil, 0, false
	}

	elems := make([][]byte, 0, count)
	var prevOff uint64
	for k := uint64(0); k <= count; k++ {
		offPos := offsetsStart + offSize*k
		var off uint64
		for i := uint64(0); i < offSize; i++ {
			off = (off << 8) | uint64(cff[offPos+i])
		}
		if k == 0 {
			if off < 1 {
				return nil, 0, false
			}
		} else if off < prevOff {
			return nil, 0, false
		}
		if off-1 > uint64(len(cff))-offsetsEnd {
			return nil, 0, false
		}
		if k > 0 {
			elems = append(elems, cff[offsetsEnd+(prevOff-1):offsetsEnd+(off-1)])
		}
		prevOff = off
	}

	return elems, offsetsEnd + (prevOff - 1), true
}

func parseCFFDictInts(dict []byte) (map[int]cffDictEntry, bool) {
	res := make(map[int]cffDictEntry)
	var operands []int32
	hasReal := false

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
			// Match stbtt__dict_get first-occurrence semantics (including empty operand lists).
			if _, exists := res[op]; !exists {
				var cp []int32
				if len(operands) > 0 {
					cp = make([]int32, len(operands))
					copy(cp, operands)
				}
				res[op] = cffDictEntry{ints: cp, hasReal: hasReal}
			}
			operands = operands[:0]
			hasReal = false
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
			// BCD real operand: record it so integer-only operators reject it.
			hasReal = true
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

func isValidCmapSubtable(sub []byte) bool {
	if len(sub) < 2 {
		return false
	}
	switch binary.BigEndian.Uint16(sub[0:2]) {
	case 0:
		if len(sub) < 262 {
			return false
		}
		length := uint64(binary.BigEndian.Uint16(sub[2:4]))
		return length >= 262 && length <= uint64(len(sub))
	case 4:
		if len(sub) < 16 {
			return false
		}
		length := uint64(binary.BigEndian.Uint16(sub[2:4]))
		if length < 16 || length > uint64(len(sub)) {
			return false
		}
		segCountX2 := uint64(binary.BigEndian.Uint16(sub[6:8]))
		if segCountX2 < 2 || segCountX2%2 != 0 {
			return false
		}
		segCount := segCountX2 / 2
		endCodeBase := uint64(14)
		startCodeBase := endCodeBase + segCount*2 + 2
		idDeltaBase := startCodeBase + segCount*2
		idRangeOffsetBase := idDeltaBase + segCount*2
		if idRangeOffsetBase+segCount*2 > length {
			return false
		}

		// Validate binary search header fields used directly as offsets by stbtt_FindGlyphIndex.
		searchRangeBytes := uint64(binary.BigEndian.Uint16(sub[8:10]))
		entrySelector := uint64(binary.BigEndian.Uint16(sub[10:12]))
		rangeShiftBytes := uint64(binary.BigEndian.Uint16(sub[12:14]))
		if searchRangeBytes < 2 || searchRangeBytes%2 != 0 || entrySelector > 15 || rangeShiftBytes%2 != 0 {
			return false
		}
		sr := searchRangeBytes >> 1
		rs := rangeShiftBytes >> 1
		if sr != (uint64(1)<<entrySelector) || sr > segCount || rs >= segCount || rs+sr > segCount {
			return false
		}
		return true
	case 6:
		if len(sub) < 10 {
			return false
		}
		length := uint64(binary.BigEndian.Uint16(sub[2:4]))
		if length < 10 || length > uint64(len(sub)) {
			return false
		}
		entryCount := uint64(binary.BigEndian.Uint16(sub[8:10]))
		return 10+entryCount*2 <= length
	case 12, 13:
		if len(sub) < 16 {
			return false
		}
		length := uint64(binary.BigEndian.Uint32(sub[4:8]))
		if length < 16 || length > uint64(len(sub)) {
			return false
		}
		numGroups := uint64(binary.BigEndian.Uint32(sub[12:16]))
		return 16+numGroups*12 <= length
	default:
		return false
	}
}

func subfontGlyphCount(data []byte, fontStart uint32) (uint64, bool) {
	// isValidSFNTSubfont already requires maxp with numGlyphs >= 1 and enforces
	// numGlyphs <= csCount for CFF fonts, matching stb_truetype's info->numGlyphs
	// without re-parsing the entire CFF table.
	maxp, ok := findSFNTTable(data, fontStart, "maxp")
	if !ok || len(maxp) < 6 {
		return 0, false
	}
	numGlyphs := uint64(binary.BigEndian.Uint16(maxp[4:6]))
	if numGlyphs < 1 {
		return 0, false
	}
	return numGlyphs, true
}

// subfontHasCJKGlyphs reports whether the subfont's active MS/Unicode cmap subtable
// maps common Simplified Chinese characters ('中' and '文') to valid non-zero glyph IDs.
func subfontHasCJKGlyphs(data []byte, fontStart uint32) bool {
	cmap, ok := findSFNTTable(data, fontStart, "cmap")
	if !ok {
		return false
	}
	sub, ok := findCmapSubtable(cmap)
	if !ok || !isValidCmapSubtable(sub) {
		return false
	}
	glyphCount, ok := subfontGlyphCount(data, fontStart)
	if !ok || glyphCount < 1 {
		return false
	}

	g1, ok1 := cmapSubtableGlyphID(sub, 0x4E2D)
	g2, ok2 := cmapSubtableGlyphID(sub, 0x6587)
	return ok1 && ok2 && g1 > 0 && g2 > 0 && uint64(g1) < glyphCount && uint64(g2) < glyphCount
}

func cmapSubtableMapsRune(sub []byte, cp uint32) bool {
	gid, ok := cmapSubtableGlyphID(sub, cp)
	return ok && gid != 0
}

func cmapSubtableGlyphID(sub []byte, cp uint32) (uint32, bool) {
	if len(sub) < 2 {
		return 0, false
	}
	switch binary.BigEndian.Uint16(sub[0:2]) {
	case 4:
		return cmapFormat4GlyphID(sub, cp)
	case 12:
		return cmapFormat12GlyphID(sub, cp)
	default:
		return 0, false
	}
}

func cmapFormat4GlyphID(sub []byte, cp uint32) (uint32, bool) {
	if cp > 0xFFFF || !isValidCmapSubtable(sub) || binary.BigEndian.Uint16(sub[0:2]) != 4 {
		return 0, false
	}
	length := uint64(binary.BigEndian.Uint16(sub[2:4]))
	sub = sub[:length]

	segCount := uint64(binary.BigEndian.Uint16(sub[6:8])) / 2
	endCodeBase := uint64(14)
	startCodeBase := endCodeBase + segCount*2 + 2
	idDeltaBase := startCodeBase + segCount*2
	idRangeOffsetBase := idDeltaBase + segCount*2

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
			gid := uint16(int32(cp) + idDelta)
			return uint32(gid), gid != 0
		}
		glyphPos := idRangeOffsetPos + idRangeOffset + (uint64(cp)-start)*2
		if glyphPos+2 > uint64(len(sub)) {
			return 0, false
		}
		glyphID := binary.BigEndian.Uint16(sub[glyphPos : glyphPos+2])
		if glyphID == 0 {
			return 0, false
		}
		gid := uint16(int32(glyphID) + idDelta)
		return uint32(gid), gid != 0
	}

	return 0, false
}

func cmapFormat12GlyphID(sub []byte, cp uint32) (uint32, bool) {
	if len(sub) < 16 {
		return 0, false
	}
	length := uint64(binary.BigEndian.Uint32(sub[4:8]))
	if length < 16 || length > uint64(len(sub)) {
		return 0, false
	}
	sub = sub[:length]

	numGroups := uint64(binary.BigEndian.Uint32(sub[12:16]))
	if 16+numGroups*12 > uint64(len(sub)) {
		return 0, false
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
			gid := uint64(startGlyph) + uint64(cp-startChar)
			if gid == 0 || gid > 0xFFFFFFFF {
				return 0, false
			}
			return uint32(gid), true
		}
	}

	return 0, false
}

func subfontMatchesSimplifiedChinese(data []byte, fontStart uint32) bool {
	if uint64(fontStart)+12 > uint64(len(data)) {
		return false
	}
	numTables := uint64(binary.BigEndian.Uint16(data[fontStart+4 : fontStart+6]))
	if numTables == 0 || uint64(fontStart)+12+numTables*16 > uint64(len(data)) {
		return false
	}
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

	if nameOff == 0 || nameLen < 6 || nameOff > uint64(len(data)) || nameLen > uint64(len(data))-nameOff {
		return false
	}

	nameTbl := data[nameOff : nameOff+nameLen]
	count := uint64(binary.BigEndian.Uint16(nameTbl[2:4]))
	strOffset := uint64(binary.BigEndian.Uint16(nameTbl[4:6]))
	if 6+count*12 > uint64(len(nameTbl)) {
		return false
	}

	type nameSpan struct {
		off uint64
		len uint64
	}
	seenSpans := make(map[nameSpan]struct{})
	decodedBytes := uint64(0)

	for i := uint64(0); i < count; i++ {
		nr := nameTbl[6+i*12 : 6+(i+1)*12]
		platformID := binary.BigEndian.Uint16(nr[0:2])
		nameID := binary.BigEndian.Uint16(nr[6:8])
		if nameID != 1 && nameID != 4 && nameID != 6 && nameID != 16 {
			continue
		}
		sLen := uint64(binary.BigEndian.Uint16(nr[8:10]))
		if sLen == 0 || sLen > maxNameStringBytes {
			continue
		}
		sOff := strOffset + uint64(binary.BigEndian.Uint16(nr[10:12]))
		if sOff > uint64(len(nameTbl)) || sLen > uint64(len(nameTbl))-sOff {
			continue
		}
		span := nameSpan{off: sOff, len: sLen}
		if _, dup := seenSpans[span]; dup {
			continue
		}
		if decodedBytes+sLen > maxNameDecodeBytes {
			break
		}
		seenSpans[span] = struct{}{}
		decodedBytes += sLen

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
			strings.Contains(decoded, "Simplified") {
			return true
		}
	}

	return false
}
