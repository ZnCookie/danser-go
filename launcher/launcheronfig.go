package launcher

import (
	"encoding/json"
	"github.com/wieku/danser-go/app/i18n"
	"github.com/wieku/danser-go/framework/env"
	"github.com/wieku/danser-go/framework/files"
	"github.com/wieku/danser-go/framework/math/mutils"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var launcherConfig = &launcherConf{
	Profile:                   nil,
	Language:                  i18n.LangAuto,
	CheckForUpdates:           false,
	ShowFileAfter:             true,
	PreviewSelected:           true,
	PreviewVolume:             0.25,
	SortMapsBy:                Title,
	SortAscending:             true,
	SortLazerReplaysBy:        ReplaySortTitle,
	SortLazerReplaysAscending: true,
	LoadLatestReplay:          false,
	ShowLazerMaps:             false,
	SkipMapUpdate:             false,
	AutoRefreshDB:             false,
	ShowJSONPaths:             false,
	CurrentMode:               CursorDance,
	CurrentPMode:              Watch,
}

type launcherConf struct {
	Profile                   *string
	Language                  string
	CheckForUpdates           bool
	ShowFileAfter             bool
	PreviewSelected           bool
	PreviewVolume             float64
	SortMapsBy                SortBy
	SortAscending             bool
	SortLazerReplaysBy        ReplaySortBy
	SortLazerReplaysAscending bool
	LoadLatestReplay          bool
	ShowLazerMaps             bool
	SkipMapUpdate             bool
	AutoRefreshDB             bool
	ShowJSONPaths             bool
	LastKnockoutPath          string
	CurrentMode               Mode
	CurrentPMode              PMode
}

func loadLauncherConfig() {
	cPath := filepath.Join(env.ConfigDir(), "launcher.json")

	if file, err := os.Open(cPath); err == nil {
		data, err := io.ReadAll(files.NewUnicodeReader(file))
		if err != nil {
			panic(err)
		}

		if err = json.Unmarshal(data, launcherConfig); err != nil {
			panic(err)
		}
	}

	if launcherConfig.Profile == nil {
		lastModified := time.UnixMilli(0)

		filepath.Walk(env.ConfigDir(), func(path string, info fs.FileInfo, err error) error {
			if !info.IsDir() && strings.HasSuffix(path, ".json") {
				stPath := strings.ReplaceAll(strings.TrimPrefix(strings.TrimSuffix(path, ".json"), env.ConfigDir()+string(os.PathSeparator)), "\\", "/")

				if stPath != "credentials" && stPath != "default" && stPath != "launcher" {
					if info.ModTime().After(lastModified) {
						lastModified = info.ModTime()
						launcherConfig.Profile = &stPath
					}
					info.ModTime()
				}
			}

			return nil
		})
	}

	if launcherConfig.Profile == nil {
		def := "default"
		launcherConfig.Profile = &def
	}

	launcherConfig.Language = i18n.NormalizeLanguage(launcherConfig.Language)
	i18n.SetLanguage(launcherConfig.Language)

	launcherConfig.CurrentMode = mutils.Clamp(launcherConfig.CurrentMode, CursorDance, Play)
	launcherConfig.CurrentPMode = mutils.Clamp(launcherConfig.CurrentPMode, Watch, Screenshot)
	launcherConfig.SortLazerReplaysBy = mutils.Clamp(launcherConfig.SortLazerReplaysBy, ReplaySortTitle, ReplaySortPlayer)

	saveLauncherConfig()
}

func saveLauncherConfig() {
	data, err := json.MarshalIndent(launcherConfig, "", "\t")
	if err != nil {
		panic(err)
	}

	if err = os.MkdirAll(env.ConfigDir(), 0755); err != nil {
		panic(err)
	}

	if err = os.WriteFile(filepath.Join(env.ConfigDir(), "launcher.json"), data, 0644); err != nil {
		panic(err)
	}
}
