// Command lazerinspect is a read-only inspector for osu!lazer's client.realm.
// It never writes to the Realm file or the files/ store.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/wieku/danser-go/app/lazer"
)

func main() {
	realmPath := flag.String("realm", "", "path to osu!lazer client.realm (required)")
	filesDir := flag.String("files", "", "path to osu!lazer files directory (default: <realm dir>/files)")
	samples := flag.Int("samples", 3, "number of sample rows to print per section")
	osrPath := flag.String("osr", "", "optional local .osr file or directory to parse via rplpa")
	includeDeleted := flag.Bool("include-deleted", false, "include soft-deleted objects")
	flag.Parse()

	if err := run(*realmPath, *filesDir, *samples, *osrPath, *includeDeleted); err != nil {
		writeMainError(os.Stderr, err)
		os.Exit(1)
	}
}

func writeMainError(w io.Writer, err error) {
	fmt.Fprintf(w, "lazerinspect: %q\n", err.Error())
}

func writeRealmHeader(w io.Writer, realmPath string, version uint8, filesDir string) {
	fmt.Fprintf(w, "Realm: %q (v%d), files: %q\n", realmPath, version, filesDir)
}

func run(realmPath, filesDir string, samples int, osrPath string, includeDeleted bool) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("unexpected panic while parsing untrusted data: %v", r)
		}
	}()
	if realmPath == "" {
		return fmt.Errorf("-realm is required")
	}
	if samples < 0 {
		samples = 0
	}
	store, err := lazer.Open(realmPath, filesDir)
	if err != nil {
		return err
	}
	writeRealmHeader(os.Stdout, store.RealmPath, store.Realm().Version, store.FilesDir)
	fmt.Printf("Parse time: %v\n", store.ParseDuration())
	fmt.Println()

	fmt.Println("Table row counts:")
	for _, t := range store.Realm().Tables() {
		fmt.Printf("  %-38q %d\n", t.Name, t.RowCount())
	}

	sets, err := store.OsuBeatmapSets(includeDeleted)
	if err != nil {
		return err
	}
	maps, err := store.Beatmaps(true, includeDeleted)
	if err != nil {
		return err
	}
	skins, err := store.Skins(includeDeleted)
	if err != nil {
		return err
	}
	scores, err := store.Scores(includeDeleted)
	if err != nil {
		return err
	}

	if includeDeleted {
		allSets, err := store.BeatmapSets(true)
		if err != nil {
			return err
		}
		countTable := func(name string) int {
			if t := store.Realm().Table(name); t != nil {
				return t.RowCount()
			}
			return 0
		}
		fmt.Printf("\nFiltered counts (including deleted): BeatmapSets(osu!std)=%d/%d Beatmaps(osu!std)=%d Skins=%d Scores=%d Files=%d NamedFiles=%d\n",
			len(sets), len(allSets), len(maps), len(skins), len(scores), countTable("class_File"), countTable("class_RealmNamedFileUsage"))
	} else {
		stats, err := store.Stats()
		if err != nil {
			return err
		}
		fmt.Printf("\nFiltered counts (active only): BeatmapSets(osu!std)=%d/%d Beatmaps(osu!std)=%d Skins=%d Scores=%d Files=%d NamedFiles=%d\n",
			stats.BeatmapSets, stats.BeatmapSetsAll, stats.Beatmaps, stats.Skins, stats.Scores, stats.Files, stats.NamedFiles)
	}

	fmt.Printf("\nBeatmapSet samples with osu!standard beatmaps (%d total, showing %d):\n", len(sets), min(samples, len(sets)))
	for i := 0; i < len(sets) && i < samples; i++ {
		s := sets[i]
		fmt.Printf("  [%d] OnlineID=%d ID=%q Hash=%q Added=%s Beatmaps=%d (osu=%d) Files=%d\n",
			i, s.OnlineID, s.ID, shortHash(s.Hash), s.DateAdded.Format("2006-01-02"), len(s.BeatmapRefs), s.OsuBeatmapCount, len(s.Files))
	}

	fmt.Printf("\nBeatmap samples (osu!standard, %d total, showing %d):\n", len(maps), min(samples, len(maps)))
	var osuOK, osuTotal, audioOK, audioTotal, bgOK, bgTotal int
	for _, bm := range maps {
		if bm.OSU.Filename != "" {
			osuTotal++
			if bm.OSU.Exists {
				osuOK++
			}
		}
		if bm.Audio.Filename != "" {
			audioTotal++
			if bm.Audio.Exists {
				audioOK++
			}
		}
		if bm.Background.Filename != "" {
			bgTotal++
			if bm.Background.Exists {
				bgOK++
			}
		}
	}
	fmt.Printf("  Path existence: .osu %d/%d, audio %d/%d, background %d/%d\n",
		osuOK, osuTotal, audioOK, audioTotal, bgOK, bgTotal)
	for i := 0; i < len(maps) && i < samples; i++ {
		bm := maps[i]
		fmt.Printf("  [%d] %q - %q [%q] | MD5=%q OnlineID=%d Stars=%.2f\n",
			i, bm.Artist, bm.Title, bm.DifficultyName, bm.MD5Hash, bm.OnlineID, bm.StarRating)
		fmt.Printf("       .osu: %q (exists=%v)\n", bm.OSU.Path, bm.OSU.Exists)
		fmt.Printf("       audio: %q (exists=%v)\n", bm.Audio.Path, bm.Audio.Exists)
		fmt.Printf("       background: %q (exists=%v)\n", bm.Background.Path, bm.Background.Exists)
	}

	fmt.Printf("\nSkin samples (%d total, showing %d):\n", len(skins), min(samples, len(skins)))
	for i := 0; i < len(skins) && i < samples; i++ {
		sk := skins[i]
		fmt.Printf("  [%d] %q by %q | kind=%s legacySupport=%v files=%d instantiation=%q\n",
			i, sk.Name, sk.Creator, sk.Kind, sk.LegacySupported, sk.FileCount, sk.InstantiationInfo)
		if sk.SkinINI.Filename != "" {
			fmt.Printf("       skin.ini: %q (exists=%v)\n", sk.SkinINI.Path, sk.SkinINI.Exists)
		}
	}

	fmt.Printf("\nScore samples (%d total, showing %d):\n", len(scores), min(samples, len(scores)))
	var localReplays int
	for _, sc := range scores {
		if sc.Replay.Exists {
			localReplays++
		}
	}
	fmt.Printf("  Local replay attachments: %d\n", localReplays)
	for i := 0; i < len(scores) && i < samples; i++ {
		sc := scores[i]
		acc := sc.Accuracy
		if acc > 0 && acc <= 1 {
			acc *= 100
		}
		fmt.Printf("  [%d] %q score=%d acc=%.2f%% combo=%d beatmapHash=%q mods=%q onlineID=%d\n",
			i, sc.Username, sc.TotalScore, acc, sc.MaxCombo, sc.BeatmapHash, sc.ModsJSON, sc.OnlineID)
		if sc.Replay.Filename == "" {
			fmt.Println("       replay: online-only (no local .osr attachment)")
		} else {
			fmt.Printf("       replay: %q (exists=%v)\n", sc.Replay.Path, sc.Replay.Exists)
			if sc.ReplayInfo != nil {
				fmt.Printf("       rplpa: osuVersion=%d frames=%d lazer=%v playMode=%d\n",
					sc.ReplayInfo.OsuVersion, sc.ReplayInfo.Frames, sc.ReplayInfo.Lazer, sc.ReplayInfo.PlayMode)
			}
			if sc.ReplayParseError != "" {
				fmt.Printf("       rplpa error: %q\n", sc.ReplayParseError)
			}
		}
	}

	if osrPath != "" {
		if err := inspectOSR(osrPath, samples); err != nil {
			return err
		}
	}
	return nil
}

func inspectOSR(path string, samples int) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("-osr %q: %w", path, err)
	}
	files := []string{path}
	if info.IsDir() {
		entries, err := os.ReadDir(path)
		if err != nil {
			return err
		}
		files = files[:0]
		for _, e := range entries {
			if !e.IsDir() && strings.EqualFold(filepath.Ext(e.Name()), ".osr") {
				files = append(files, filepath.Join(path, e.Name()))
			}
		}
	}
	fmt.Printf("\nLocal .osr samples (%d found, showing %d):\n", len(files), min(samples, len(files)))
	for i := 0; i < len(files) && i < samples; i++ {
		info, err := lazer.ParseReplayInfo(files[i])
		if err != nil {
			fmt.Printf("  [%d] %q parse error: %q\n", i, filepath.Base(files[i]), err.Error())
			continue
		}
		fmt.Printf("  [%d] %q | osuVersion=%d frames=%d lazer=%v playMode=%d beatmapMD5=%q username=%q score=%d scoreInfo=%v\n",
			i, filepath.Base(files[i]), info.OsuVersion, info.Frames, info.Lazer,
			info.PlayMode, info.BeatmapMD5, info.Username, info.Score, info.HasScoreInfo)
	}
	return nil
}

func shortHash(s string) string {
	r := []rune(s)
	if len(r) > 16 {
		return string(r[:16]) + "..."
	}
	return s
}
