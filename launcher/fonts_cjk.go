package launcher

import (
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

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
	if fontBytes, source := loadCJKFontBytes(); len(fontBytes) > 0 {
		log.Println("Loaded CJK font:", source)
		addFontFromBytes(fontBytes, true)
		return
	}

	log.Println("Warning: No CJK font found. Chinese characters may not display properly. You can place a CJK font (e.g. cjk.ttf) in assets/fonts/ or fonts/.")
}

func loadCJKFontBytes() ([]byte, string) {
	// 1. Check bundled/local assets/fonts/
	for _, name := range customCJKFontNames {
		if data, err := assets.GetBytes("assets/fonts/" + name); err == nil && len(data) > 0 {
			return data, "assets/fonts/" + name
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
				return data, p
			}
		}
	}

	// 3. Check OS-specific system CJK fonts
	for _, p := range systemCJKFontPaths() {
		if data, err := os.ReadFile(p); err == nil && len(data) > 0 {
			return data, p
		}
	}

	// 4. On Linux/BSD, fall back to fontconfig (fc-match)
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		if p := findFontViaFontconfig(); p != "" {
			if data, err := os.ReadFile(p); err == nil && len(data) > 0 {
				return data, p
			}
		}
	}

	return nil, ""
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

func findFontViaFontconfig() string {
	out, err := exec.Command("fc-match", "-f", "%{file}", ":lang=zh-cn").Output()
	if err != nil {
		return ""
	}

	p := strings.TrimSpace(string(out))
	lower := strings.ToLower(p)
	if strings.HasSuffix(lower, ".ttf") || strings.HasSuffix(lower, ".otf") || strings.HasSuffix(lower, ".ttc") {
		return p
	}

	return ""
}
