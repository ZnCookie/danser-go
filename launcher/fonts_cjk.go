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
	// stbtt_GetGlyphShape recurses through composite glyph components without
	// cycle or depth detection. Real fonts nest only a few levels deep.
	maxCompositeGlyphDepth = 16
	// stbtt_GetGlyphShape has no memoization: every component record triggers
	// an independent recursive call. Bound both the records parsed for one
	// glyph and the number of calls expanded from any single glyph so a
	// shared DAG with high fan-out cannot make rasterization explode.
	maxCompositeGlyphComponents = 4096
	maxCompositeGlyphCost       = 4096
	fontconfigTimeout           = 5 * time.Second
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
		if isValidSFNTSubfont(data, 0) && (!requireCJK || subfontHasCJKGlyphsValidated(data, 0)) {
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

	validator := &subfontValidator{data: data, requireCJK: requireCJK}
	return validator.selectTTCSubfont(numFonts, preferredIndex)
}

type subfontTableSpan struct {
	off     uint32
	length  uint32
	present bool
}

// subfontValidationKey captures every input that isValidSFNTSubfont and the CJK
// coverage check read within a fixed data buffer. Only first-occurrence table
// records matter because both isValidSFNTSubfont and findSFNTTable stop at (or
// ignore later duplicates of) the first record for a tracked tag. Keying by
// resolved table spans instead of fontStart lets TTC subfonts with distinct SFNT
// directories but shared tables reuse one full validation result.
type subfontValidationKey struct {
	version          uint32
	numTables        uint16
	cmap             subfontTableSpan
	head             subfontTableSpan
	hhea             subfontTableSpan
	hmtx             subfontTableSpan
	maxp             subfontTableSpan
	glyf             subfontTableSpan
	loca             subfontTableSpan
	cff              subfontTableSpan
	indexToLocFormat uint16
	numberOfHMetrics uint16
	numGlyphs        uint16
}

// makeSubfontValidationKey returns cacheable=false for headers whose table
// directory itself is out of bounds; those fail isValidSFNTSubfont in O(1) and
// need no cache. Callers must not mix keys from different data buffers.
func makeSubfontValidationKey(data []byte, fontStart uint32) (subfontValidationKey, bool) {
	var key subfontValidationKey
	if uint64(fontStart)+12 > uint64(len(data)) {
		return key, false
	}
	key.version = binary.BigEndian.Uint32(data[fontStart : fontStart+4])
	key.numTables = binary.BigEndian.Uint16(data[fontStart+4 : fontStart+6])
	recBase := uint64(fontStart) + 12
	if key.numTables == 0 || recBase+uint64(key.numTables)*16 > uint64(len(data)) {
		return key, false
	}

	for i := uint64(0); i < uint64(key.numTables); i++ {
		rec := data[recBase+i*16 : recBase+(i+1)*16]
		tOff := binary.BigEndian.Uint32(rec[8:12])
		tLen := binary.BigEndian.Uint32(rec[12:16])
		var span *subfontTableSpan
		switch string(rec[:4]) {
		case "cmap":
			span = &key.cmap
		case "head":
			span = &key.head
		case "hhea":
			span = &key.hhea
		case "hmtx":
			span = &key.hmtx
		case "maxp":
			span = &key.maxp
		case "glyf":
			span = &key.glyf
		case "loca":
			span = &key.loca
		case "CFF ":
			span = &key.cff
		}
		if span != nil && !span.present {
			*span = subfontTableSpan{off: tOff, length: tLen, present: true}
		}
	}

	spanInBounds := func(s subfontTableSpan) bool {
		return s.present && s.off != 0 && uint64(s.off) <= uint64(len(data)) && uint64(s.length) <= uint64(len(data))-uint64(s.off)
	}
	if s := key.maxp; spanInBounds(s) && s.length >= 6 {
		base := uint64(s.off)
		key.numGlyphs = binary.BigEndian.Uint16(data[base+4 : base+6])
	}
	if s := key.hhea; spanInBounds(s) && s.length >= 36 {
		base := uint64(s.off)
		key.numberOfHMetrics = binary.BigEndian.Uint16(data[base+34 : base+36])
	}
	if s := key.head; spanInBounds(s) && s.length >= 54 {
		base := uint64(s.off)
		key.indexToLocFormat = binary.BigEndian.Uint16(data[base+50 : base+52])
	}
	return key, true
}

type subfontValidationResult struct {
	valid  bool
	hasCJK bool
}

// subfontValidator memoizes per-subfont structural and CJK coverage validation
// within a single font load. cache and fullChecks are per-instance (no globals).
type subfontValidator struct {
	data       []byte
	requireCJK bool
	cache      map[subfontValidationKey]subfontValidationResult
	// fullChecks counts cache misses that ran full isValidSFNTSubfont validation.
	fullChecks int
}

func (v *subfontValidator) check(fontStart uint32) (valid, hasCJK bool) {
	key, cacheable := makeSubfontValidationKey(v.data, fontStart)
	if cacheable {
		if res, ok := v.cache[key]; ok {
			return res.valid, res.hasCJK
		}
	}

	v.fullChecks++
	valid = isValidSFNTSubfont(v.data, fontStart)
	if valid && v.requireCJK {
		// isValidSFNTSubfont already ran validateCmapGlyphMap on this cmap/numGlyphs.
		hasCJK = subfontHasCJKGlyphsValidated(v.data, fontStart)
	}
	if cacheable {
		if v.cache == nil {
			v.cache = make(map[subfontValidationKey]subfontValidationResult)
		}
		v.cache[key] = subfontValidationResult{valid: valid, hasCJK: hasCJK}
	}
	return valid, hasCJK
}

// selectTTCSubfont preserves inspectCJKFontInternal's TTC selection order while
// sharing one validator cache between the preferredIndex fast path and the loop.
// name tables are intentionally checked per subfont outside the cached result.
func (v *subfontValidator) selectTTCSubfont(numFonts uint32, preferredIndex int) (uint32, bool) {
	if preferredIndex >= 0 && uint64(preferredIndex) < uint64(numFonts) {
		idx := uint64(preferredIndex)
		off := binary.BigEndian.Uint32(v.data[12+idx*4 : 16+idx*4])
		if valid, hasCJK := v.check(off); valid && (!v.requireCJK || hasCJK) {
			return uint32(idx), true
		}
	}

	seenOffsets := make(map[uint32]struct{}, numFonts)
	firstValid := -1
	for i := uint32(0); i < numFonts; i++ {
		off := binary.BigEndian.Uint32(v.data[12+uint64(i)*4 : 16+uint64(i)*4])
		if _, dup := seenOffsets[off]; dup {
			continue
		}
		seenOffsets[off] = struct{}{}
		valid, hasCJK := v.check(off)
		if !valid || (v.requireCJK && !hasCJK) {
			continue
		}
		if firstValid < 0 {
			firstValid = int(i)
		}
		if subfontMatchesSimplifiedChinese(v.data, off) {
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
	var cmapOff, cmapLen, headOff, headLen, hheaOff, hheaLen, hmtxLen, maxpOff, maxpLen, glyfOff, glyfLen, locaOff, locaLen, cffOff, cffLen uint64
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
			hheaOff = tOff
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
			glyfOff = tOff
			glyfLen = tLen
		case "loca":
			if hasLoca {
				continue
			}
			if tOff == 0 || tOff > uint64(len(data)) || tLen > uint64(len(data))-tOff {
				return false
			}
			hasLoca = true
			locaOff = tOff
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

	// stb_truetype reads hmtx with offset = 4*numberOfHMetrics and indexes it
	// for numGlyphs glyphs, where numberOfHMetrics comes from hhea at offset 34.
	// Reject metrics tables that would make stb_truetype read past hmtx.
	numberOfHMetrics := uint64(binary.BigEndian.Uint16(data[hheaOff+34 : hheaOff+36]))
	if numberOfHMetrics < 1 || numberOfHMetrics > numGlyphs {
		return false
	}
	hmtxRequired := 4*numberOfHMetrics + 2*(numGlyphs-numberOfHMetrics)
	if hmtxLen < hmtxRequired {
		return false
	}

	cmapSub, ok := findCmapSubtable(data[cmapOff : cmapOff+cmapLen])
	if !ok || !isValidCmapSubtable(cmapSub) || !validateCmapGlyphMap(cmapSub, numGlyphs) {
		return false
	}

	if hasGlyf {
		if !hasLoca {
			return false
		}
		glyf := data[glyfOff : glyfOff+glyfLen]
		indexToLocFormat := binary.BigEndian.Uint16(data[headOff+50 : headOff+52])
		switch indexToLocFormat {
		case 0:
			if locaLen < (numGlyphs+1)*2 {
				return false
			}
			return validLocaOffsets(data[locaOff:locaOff+locaLen], glyf, numGlyphs, false)
		case 1:
			if locaLen < (numGlyphs+1)*4 {
				return false
			}
			return validLocaOffsets(data[locaOff:locaOff+locaLen], glyf, numGlyphs, true)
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

// validLocaOffsets verifies that a loca table contains numGlyphs+1 offsets
// (uint16*2 when longFormat is false, uint32 otherwise), that they are
// monotonically non-decreasing, that every glyph slice ends within glyf, that
// each non-empty glyph contains the bytes stb_truetype reads from it, and that
// composite glyph references stay in range without cycles or deep recursion.
func validLocaOffsets(loca, glyf []byte, numGlyphs uint64, longFormat bool) bool {
	var prev uint64
	glyphs := make([][]byte, numGlyphs)
	for i := uint64(0); i <= numGlyphs; i++ {
		var off uint64
		if longFormat {
			if (i+1)*4 > uint64(len(loca)) {
				return false
			}
			off = uint64(binary.BigEndian.Uint32(loca[i*4 : i*4+4]))
		} else {
			if (i+1)*2 > uint64(len(loca)) {
				return false
			}
			off = uint64(binary.BigEndian.Uint16(loca[i*2:i*2+2])) * 2
		}
		if i > 0 && off < prev {
			return false
		}
		if off > uint64(len(glyf)) {
			return false
		}
		if i > 0 && off > prev {
			glyph := glyf[prev:off]
			if !validGlyphData(glyph) {
				return false
			}
			glyphs[i-1] = glyph
		}
		prev = off
	}
	return validCompositeGlyphGraph(glyphs, numGlyphs)
}

// validCompositeGlyphGraph rejects composite glyph components whose glyph ID
// is out of range, reference cycles, chains deeper than maxCompositeGlyphDepth,
// and a single glyph whose expansion cost exceeds maxCompositeGlyphCost.
// stbtt_GetGlyphShape recursively re-expands every component occurrence
// without memoization, so shared subgraphs still pay for each occurrence.
func validCompositeGlyphGraph(glyphs [][]byte, numGlyphs uint64) bool {
	// 0 = unvisited, 1 = on the active DFS stack, 2 = validated.
	state := make([]uint8, numGlyphs)
	depth := make([]int, numGlyphs)
	cost := make([]int, numGlyphs)

	var visit func(gid uint64, remainingDepth int) (int, int, bool)
	visit = func(gid uint64, remainingDepth int) (int, int, bool) {
		if gid >= numGlyphs {
			return 0, 0, false
		}
		switch state[gid] {
		case 1:
			return 0, 0, false // cycle
		case 2:
			if depth[gid] > remainingDepth {
				return 0, 0, false
			}
			return depth[gid], cost[gid], true
		}

		glyph := glyphs[gid]
		if len(glyph) == 0 {
			state[gid] = 2
			cost[gid] = 1
			return 0, 1, true
		}
		if int16(binary.BigEndian.Uint16(glyph[0:2])) >= 0 {
			state[gid] = 2
			cost[gid] = 1
			return 0, 1, true
		}
		if remainingDepth <= 0 {
			return 0, 0, false
		}

		components, ok := parseCompositeGlyphComponents(glyph)
		if !ok {
			return 0, 0, false
		}
		state[gid] = 1
		glyphDepth := 0
		glyphCost := 1 // this stbtt_GetGlyphShape(composite) invocation
		for _, comp := range components {
			compDepth, compCost, ok := visit(uint64(comp), remainingDepth-1)
			if !ok {
				return 0, 0, false
			}
			if compDepth+1 > glyphDepth {
				glyphDepth = compDepth + 1
			}
			if compCost > maxCompositeGlyphCost-glyphCost {
				return 0, 0, false
			}
			glyphCost += compCost
		}
		state[gid] = 2
		depth[gid] = glyphDepth
		cost[gid] = glyphCost
		return glyphDepth, glyphCost, true
	}

	for gid := uint64(0); gid < numGlyphs; gid++ {
		if state[gid] == 0 {
			if _, _, ok := visit(gid, maxCompositeGlyphDepth); !ok {
				return false
			}
		}
	}
	return true
}

// validGlyphData checks that a non-empty glyph contains every byte that
// stb_truetype's glyph box and shape readers can access. Empty glyphs
// (zero-length loca entries) are skipped by stb_truetype and stay accepted.
func validGlyphData(glyph []byte) bool {
	if len(glyph) == 0 {
		return true
	}
	// stbtt_GetGlyphBox always reads the 10-byte glyph header.
	if len(glyph) < 10 {
		return false
	}
	numContours := int32(int16(binary.BigEndian.Uint16(glyph[0:2])))
	if numContours == 0 {
		return true
	}
	if numContours < 0 {
		return validCompositeGlyphData(glyph)
	}
	return validSimpleGlyphData(glyph, int(numContours))
}

// validSimpleGlyphData mirrors stbtt__GetGlyphShapeTT for simple glyphs:
// header, endPtsOfContours, instructions, flag runs, then x/y coordinates.
// Flags are decoded per run so the work stays proportional to glyph data.
func validSimpleGlyphData(glyph []byte, numContours int) bool {
	endPtsEnd := 10 + numContours*2
	if endPtsEnd+2 > len(glyph) {
		return false
	}
	lastEndPt := int(binary.BigEndian.Uint16(glyph[endPtsEnd-2 : endPtsEnd]))
	numPoints := lastEndPt + 1
	insLen := int(binary.BigEndian.Uint16(glyph[endPtsEnd : endPtsEnd+2]))
	cursor := endPtsEnd + 2 + insLen
	if cursor > len(glyph) {
		return false
	}
	flagStart := cursor

	remaining := numPoints
	coordBytes := 0
	for remaining > 0 {
		if cursor >= len(glyph) {
			return false
		}
		flag := glyph[cursor]
		cursor++
		run := 1
		if flag&8 != 0 {
			if cursor >= len(glyph) {
				return false
			}
			run += int(glyph[cursor])
			cursor++
		}
		if run > remaining {
			run = remaining
		}
		xBytes, yBytes := 0, 0
		if flag&2 != 0 {
			xBytes = 1
		} else if flag&16 == 0 {
			xBytes = 2
		}
		if flag&4 != 0 {
			yBytes = 1
		} else if flag&32 == 0 {
			yBytes = 2
		}
		coordBytes += run * (xBytes + yBytes)
		remaining -= run
	}
	if coordBytes > len(glyph)-cursor {
		return false
	}
	return simpleGlyphContourStartsInBounds(glyph, glyph[flagStart:cursor], numContours, numPoints)
}

// simpleGlyphFlagReader decodes the run-length encoded flag array the same way
// stbtt__GetGlyphShapeTT does. Queries must use non-decreasing point indices
// (repeating the previous index is allowed).
type simpleGlyphFlagReader struct {
	data      []byte
	pos       int
	runStart  int
	runEnd    int
	runFlag   byte
	lastIndex int
	lastFlag  byte
	haveLast  bool
}

func (r *simpleGlyphFlagReader) at(idx int) (byte, bool) {
	if idx < 0 || (r.haveLast && idx < r.lastIndex) {
		return 0, false
	}
	if r.haveLast && idx == r.lastIndex {
		return r.lastFlag, true
	}
	for idx >= r.runEnd {
		if r.pos >= len(r.data) {
			return 0, false
		}
		flag := r.data[r.pos]
		r.pos++
		run := 1
		if flag&8 != 0 {
			if r.pos >= len(r.data) {
				return 0, false
			}
			run += int(r.data[r.pos])
			r.pos++
		}
		r.runStart = r.runEnd
		r.runFlag = flag
		r.runEnd += run
	}
	if idx < r.runStart {
		return 0, false
	}
	r.lastIndex = idx
	r.lastFlag = r.runFlag
	r.haveLast = true
	return r.runFlag, true
}

// simpleGlyphContourStartsInBounds mirrors the next_move/endPts contour-start
// logic in stbtt__GetGlyphShapeTT. When a contour starts on an off-curve point,
// stbtt reads vertices[off+i+1]; at the last point that index is one past the
// vertices allocation. Only contours actually reached as a next_move start are
// considered, matching stbtt's skipped points and non-monotonic endPts handling.
func simpleGlyphContourStartsInBounds(glyph, flags []byte, numContours, numPoints int) bool {
	if numContours <= 0 || numPoints <= 0 {
		return false
	}
	reader := simpleGlyphFlagReader{data: flags}
	nextMove := 0
	index := 0
	contour := 0
	for {
		// stbtt only enters the contour-start branch when next_move == i.
		if nextMove < index || nextMove >= numPoints {
			return true
		}
		index = nextMove
		flag, ok := reader.at(index)
		if !ok {
			return false
		}
		nextIndex := index + 1
		if flag&1 == 0 {
			// The off-curve start reads the next point, which must exist.
			if index == numPoints-1 {
				return false
			}
			nextFlag, ok := reader.at(index + 1)
			if !ok {
				return false
			}
			if nextFlag&1 != 0 {
				// stbtt consumes the on-curve next point as the contour start
				// (the "++i" in stbtt__GetGlyphShapeTT), skipping it.
				nextIndex = index + 2
			}
		}
		if contour >= numContours {
			return false
		}
		endPt := int(binary.BigEndian.Uint16(glyph[10+contour*2 : 12+contour*2]))
		contour++
		nextMove = 1 + endPt
		index = nextIndex
	}
}

// validCompositeGlyphData mirrors the component-record reader in
// stbtt__GetGlyphShapeTT, including byte/word args and transform fields.
func validCompositeGlyphData(glyph []byte) bool {
	_, ok := parseCompositeGlyphComponents(glyph)
	return ok
}

// parseCompositeGlyphComponents returns the component glyph IDs in record
// order. stbtt asserts when ARGS_ARE_XY_VALUES is clear ("matching point"
// components), so those records are rejected.
func parseCompositeGlyphComponents(glyph []byte) ([]uint16, bool) {
	const (
		argsAreWords       = 1 << 0
		argsAreXYValues    = 1 << 1
		weHaveAScale       = 1 << 3
		moreComponents     = 1 << 5
		weHaveAnXAndYScale = 1 << 6
		weHaveATwoByTwo    = 1 << 7
	)
	var components []uint16
	offset := 10
	more := true
	for more {
		if offset+4 > len(glyph) {
			return nil, false
		}
		flags := binary.BigEndian.Uint16(glyph[offset : offset+2])
		glyphIndex := binary.BigEndian.Uint16(glyph[offset+2 : offset+4])
		offset += 4 // flags and glyph index
		if flags&argsAreXYValues == 0 {
			return nil, false
		}
		if len(components) >= maxCompositeGlyphComponents {
			return nil, false
		}
		components = append(components, glyphIndex)
		if flags&argsAreWords != 0 {
			if offset+4 > len(glyph) {
				return nil, false
			}
			offset += 4
		} else {
			if offset+2 > len(glyph) {
				return nil, false
			}
			offset += 2
		}
		switch {
		case flags&weHaveAScale != 0:
			if offset+2 > len(glyph) {
				return nil, false
			}
			offset += 2
		case flags&weHaveAnXAndYScale != 0:
			if offset+4 > len(glyph) {
				return nil, false
			}
			offset += 4
		case flags&weHaveATwoByTwo != 0:
			if offset+8 > len(glyph) {
				return nil, false
			}
			offset += 8
		}
		more = flags&moreComponents != 0
	}
	return components, true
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

		// Validate each segment so stbtt_FindGlyphIndex cannot match an inverted
		// range or read a glyphIdArray entry outside the subtable.
		for i := uint64(0); i < segCount; i++ {
			startCode := uint64(binary.BigEndian.Uint16(sub[startCodeBase+i*2 : startCodeBase+i*2+2]))
			endCode := uint64(binary.BigEndian.Uint16(sub[endCodeBase+i*2 : endCodeBase+i*2+2]))
			if startCode > endCode {
				return false
			}
			idRangeOffsetPos := idRangeOffsetBase + i*2
			idRangeOffset := uint64(binary.BigEndian.Uint16(sub[idRangeOffsetPos : idRangeOffsetPos+2]))
			if idRangeOffset == 0 {
				continue
			}
			// For code == endCode the lookup address is:
			// idRangeOffsetPos + idRangeOffset + (endCode-startCode)*2,
			// and stb_truetype reads a uint16 there.
			entrySpan := (endCode - startCode) * 2
			if idRangeOffset > length || entrySpan > length || idRangeOffsetPos > length {
				return false
			}
			base := idRangeOffsetPos + idRangeOffset
			if base > length || entrySpan > length-base || length-base-entrySpan < 2 {
				return false
			}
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

// validateCmapGlyphMap verifies that every glyph index reachable through the
// selected cmap subtable is a valid glyph index (< numGlyphs). stb_truetype and
// ImGui trust cmap lookups and index hmtx/glyf with them without a numGlyphs
// check, so a malformed mapping can make them read out of bounds. Formats 0/4/6
// and 12/13 are walked as bounded ranges, not per codepoint.
func validateCmapGlyphMap(sub []byte, numGlyphs uint64) bool {
	if len(sub) < 2 || numGlyphs < 1 {
		return false
	}
	switch binary.BigEndian.Uint16(sub[0:2]) {
	case 0:
		return validCmapFormat0Glyphs(sub, numGlyphs)
	case 4:
		return validCmapFormat4Glyphs(sub, numGlyphs)
	case 6:
		return validCmapFormat6Glyphs(sub, numGlyphs)
	case 12, 13:
		return validCmapFormat12Or13Glyphs(sub, numGlyphs)
	default:
		return false
	}
}

func validCmapFormat0Glyphs(sub []byte, numGlyphs uint64) bool {
	if len(sub) < 262 {
		return false
	}
	length := uint64(binary.BigEndian.Uint16(sub[2:4]))
	if length < 262 || length > uint64(len(sub)) {
		return false
	}
	// stbtt_FindGlyphIndex reads data[index_map+6+codepoint] for every
	// codepoint below length-6, so an oversized length exposes bytes past the
	// nominal 256-entry glyphIdArray.
	for i := uint64(6); i < length; i++ {
		if uint64(sub[i]) >= numGlyphs {
			return false
		}
	}
	return true
}

func validCmapFormat4Glyphs(sub []byte, numGlyphs uint64) bool {
	if len(sub) < 16 {
		return false
	}
	length := uint64(binary.BigEndian.Uint16(sub[2:4]))
	if length < 16 || length > uint64(len(sub)) {
		return false
	}
	sub = sub[:length]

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

	// Segments must be sorted by increasing endCode without overlapping the
	// previous segment. Besides matching the format's binary-search contract,
	// this bounds the total number of mapped codepoints to 65536, so walking
	// glyphIdArray entries below stays linear in the subtable size.
	prevEnd := int64(-1)
	for i := uint64(0); i < segCount; i++ {
		start := uint64(binary.BigEndian.Uint16(sub[startCodeBase+i*2 : startCodeBase+i*2+2]))
		end := uint64(binary.BigEndian.Uint16(sub[endCodeBase+i*2 : endCodeBase+i*2+2]))
		if start > end || int64(start) <= prevEnd {
			return false
		}
		prevEnd = int64(end)

		// idDelta is a signed 16-bit value; stb_truetype applies it modulo
		// 65536 (uint16 cast) and the OpenType specification uses the same
		// modulo arithmetic.
		idDelta := int64(int16(binary.BigEndian.Uint16(sub[idDeltaBase+i*2 : idDeltaBase+i*2+2])))
		idRangeOffsetPos := idRangeOffsetBase + i*2
		idRangeOffset := uint64(binary.BigEndian.Uint16(sub[idRangeOffsetPos : idRangeOffsetPos+2]))
		span := end - start

		if idRangeOffset == 0 {
			// All codepoints in the segment map to a cyclic run of glyph IDs
			// starting at (start + idDelta) & 0xFFFF. The largest one must be
			// below numGlyphs; a wrapped run always includes 65535, which can
			// never be below numGlyphs.
			first := uint64(int64(start)+idDelta) & 0xFFFF
			if first+span >= numGlyphs {
				return false
			}
			continue
		}

		// For glyphIdArray lookups stb_truetype reads a uint16 at
		// idRangeOffset array entry + idRangeOffset + (codepoint-start)*2.
		base := idRangeOffsetPos + idRangeOffset
		if base > length || span*2 > length-base || length-base-span*2 < 2 {
			return false
		}
		entryCount := span + 1
		for j := uint64(0); j < entryCount; j++ {
			addr := base + j*2
			glyphID := uint64(binary.BigEndian.Uint16(sub[addr : addr+2]))
			// stb_truetype returns the glyphIdArray value unchanged, while the
			// OpenType specification adds idDelta when it is non-zero.
			// Validate both results so the font is safe under either reading.
			if glyphID >= numGlyphs {
				return false
			}
			if glyphID != 0 && (uint64(int64(glyphID)+idDelta)&0xFFFF) >= numGlyphs {
				return false
			}
		}
	}
	return true
}

func validCmapFormat6Glyphs(sub []byte, numGlyphs uint64) bool {
	if len(sub) < 10 {
		return false
	}
	length := uint64(binary.BigEndian.Uint16(sub[2:4]))
	if length < 10 || length > uint64(len(sub)) {
		return false
	}
	entryCount := uint64(binary.BigEndian.Uint16(sub[8:10]))
	if 10+entryCount*2 > length {
		return false
	}
	for i := uint64(0); i < entryCount; i++ {
		if uint64(binary.BigEndian.Uint16(sub[10+i*2:12+i*2])) >= numGlyphs {
			return false
		}
	}
	return true
}

func validCmapFormat12Or13Glyphs(sub []byte, numGlyphs uint64) bool {
	if len(sub) < 16 {
		return false
	}
	format := binary.BigEndian.Uint16(sub[0:2])
	length := uint64(binary.BigEndian.Uint32(sub[4:8]))
	if length < 16 || length > uint64(len(sub)) {
		return false
	}
	sub = sub[:length]
	numGroups := uint64(binary.BigEndian.Uint32(sub[12:16]))
	if numGroups > (uint64(len(sub))-16)/12 {
		return false
	}

	for i := uint64(0); i < numGroups; i++ {
		base := 16 + i*12
		startChar := uint64(binary.BigEndian.Uint32(sub[base : base+4]))
		endChar := uint64(binary.BigEndian.Uint32(sub[base+4 : base+8]))
		glyphID := uint64(binary.BigEndian.Uint32(sub[base+8 : base+12]))
		if startChar > endChar {
			return false
		}
		if format == 12 {
			// Format 12 maps a range to consecutive glyph IDs; checking the
			// last one covers the whole group without walking every codepoint.
			if glyphID+(endChar-startChar) >= numGlyphs {
				return false
			}
		} else if glyphID >= numGlyphs {
			// Format 13 maps every codepoint in the group to one glyph ID.
			return false
		}
	}
	return true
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
	return subfontHasCJKGlyphsInternal(data, fontStart, true)
}

// subfontHasCJKGlyphsValidated skips the full validateCmapGlyphMap walk for
// subfonts whose cmap and numGlyphs already passed isValidSFNTSubfont. The
// remaining lookups still bounds-check their own reads, so this helper is also
// safe (never panics) on untrusted data even when called without prior validation.
func subfontHasCJKGlyphsValidated(data []byte, fontStart uint32) bool {
	return subfontHasCJKGlyphsInternal(data, fontStart, false)
}

func subfontHasCJKGlyphsInternal(data []byte, fontStart uint32, validateMap bool) bool {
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
	if validateMap && !validateCmapGlyphMap(sub, glyphCount) {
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
