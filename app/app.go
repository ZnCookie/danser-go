package app

import "C"
import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/ioutil"
	"log"
	"math"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Zyko0/go-sdl3/sdl"
	"github.com/go-gl/gl/v3.3-core/gl"

	"github.com/wieku/rplpa"

	"github.com/wieku/danser-go/app/audio"
	"github.com/wieku/danser-go/app/beatmap"
	difficulty2 "github.com/wieku/danser-go/app/beatmap/difficulty"
	camera2 "github.com/wieku/danser-go/app/bmath/camera"
	"github.com/wieku/danser-go/app/database"
	"github.com/wieku/danser-go/app/discord"
	"github.com/wieku/danser-go/app/ffmpeg"
	"github.com/wieku/danser-go/app/i18n"
	"github.com/wieku/danser-go/app/lazer"
	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/app/skin"
	"github.com/wieku/danser-go/app/states"
	"github.com/wieku/danser-go/app/utils"
	"github.com/wieku/danser-go/build"
	"github.com/wieku/danser-go/framework/assets"
	"github.com/wieku/danser-go/framework/bass"
	"github.com/wieku/danser-go/framework/frame"
	"github.com/wieku/danser-go/framework/goroutines"
	batch2 "github.com/wieku/danser-go/framework/graphics/batch"
	"github.com/wieku/danser-go/framework/graphics/blend"
	"github.com/wieku/danser-go/framework/graphics/buffer"
	"github.com/wieku/danser-go/framework/graphics/font"
	"github.com/wieku/danser-go/framework/graphics/viewport"
	"github.com/wieku/danser-go/framework/math/vector"
	"github.com/wieku/danser-go/framework/platform"
	"github.com/wieku/danser-go/framework/platform/gcontext"
	"github.com/wieku/danser-go/framework/profiler"
	"github.com/wieku/danser-go/framework/qpc"
	"github.com/wieku/danser-go/framework/util"
)

const (
	base           = "Specify the"
	artistDesc     = base + " artist of a song"
	titleDesc      = base + " title of a song"
	creatorDesc    = base + " creator of a map"
	difficultyDesc = base + " difficulty(version) of a map"
	replayDesc     = "Play a map from specific replay file. Overrides -knockout, -mods and all beatmap arguments."
	shorthand      = " (shorthand)"
)

var (
	playerMu          sync.Mutex
	player            states.State
	playerDisposeDone chan struct{}
	playerDisposeOK   atomic.Bool
	appClosing        atomic.Bool
	closeHandlerMu    sync.Mutex
	activeLoopMu      sync.Mutex
	activeLoopDone    chan struct{}
)

func setPlayer(p states.State) {
	playerMu.Lock()
	player = p
	playerMu.Unlock()
}

func getPlayer() states.State {
	playerMu.Lock()
	p := player
	playerMu.Unlock()
	return p
}

func takePlayerForDispose() (states.State, chan struct{}) {
	playerMu.Lock()
	p := player
	player = nil
	var done chan struct{}
	if p != nil {
		done = make(chan struct{})
		playerDisposeDone = done
		playerDisposeOK.Store(false)
	} else {
		done = playerDisposeDone
	}
	playerMu.Unlock()
	return p, done
}

func finishPlayerDispose(done chan struct{}) {
	if done == nil {
		return
	}
	// Keep playerDisposeDone pointing at the closed channel so later callers
	// (including closeHandler after normal-loop disposal) can still read the
	// recorded playerDisposeOK result instead of treating done == nil as success.
	playerMu.Lock()
	select {
	case <-done:
	default:
		close(done)
	}
	playerMu.Unlock()
}

func trackActiveLoop() func() {
	loopDone := make(chan struct{})
	activeLoopMu.Lock()
	activeLoopDone = loopDone
	activeLoopMu.Unlock()
	return func() {
		activeLoopMu.Lock()
		if activeLoopDone == loopDone {
			activeLoopDone = nil
		}
		activeLoopMu.Unlock()
		close(loopDone)
	}
}

// shouldApplyMods2 distinguishes an explicit non-null -mods2 override
// (including "[]", which clears mods) from replay ScoreInfo.Mods that was
// absent/all-nil. "null" is not an override and matches upstream behavior.
func shouldApplyMods2(mods2Provided bool, modsNew []rplpa.ModInfo) bool {
	return mods2Provided || len(modsNew) > 0
}

// parseMods2Override parses the -mods2 flag value. An empty flag or JSON null
// is not an override; "[]" and non-empty lists are provided overrides.
func parseMods2Override(raw string) (mods []rplpa.ModInfo, provided bool, err error) {
	if raw == "" {
		return nil, false, nil
	}

	if err := json.Unmarshal([]byte(raw), &mods); err != nil {
		return nil, false, err
	}

	return mods, mods != nil, nil
}

// modsOverridesConflict reports whether classic -mods and lazer -mods2 were both
// supplied, which is rejected because they are mutually exclusive.
func modsOverridesConflict(mods, mods2 string) bool {
	return mods != "" && mods2 != ""
}

// applyMods2Override resolves the mods a map is played with. An explicit
// non-null -mods2 value (including "[]") replaces the replay's own mods;
// otherwise the mods parsed from -mods or the replay are used.
func applyMods2Override(diff *difficulty2.Difficulty, mods2Provided bool, modsNew []rplpa.ModInfo, fallback difficulty2.Modifier) {
	if shouldApplyMods2(mods2Provided, modsNew) {
		diff.SetMods2(modsNew)
	} else {
		diff.SetMods(fallback)
	}
}

func shouldReleaseRuntimeResources(loopStopped, stateStopped bool) bool {
	return loopStopped && stateStopped
}

// recordLoopAction is the cleanup action taken after the recording loop ends.
type recordLoopAction int

const (
	// recordLoopStop finishes the recording normally and runs the final mux.
	recordLoopStop recordLoopAction = iota
	// recordLoopAbortOnly aborts FFmpeg because closeHandler is shutting the
	// process down; closeHandler handles the remaining cleanup and exit status.
	recordLoopAbortOnly
	// recordLoopFailExit reports a non-user FFmpeg abort as a recording failure
	// so the process exits non-zero instead of skipping the mux and exiting 0.
	recordLoopFailExit
)

// shouldContinueRecordLoop reports whether the recording loop should keep
// advancing the player. The cheap shutdown and FFmpeg abort checks run before
// p.Update so an aborted recording does not spin through the rest of the map.
func shouldContinueRecordLoop(appClosing, ffmpegAborted bool) bool {
	return !appClosing && !ffmpegAborted
}

// recordLoopExitAction decides how the recording loop finishes. An active
// closeHandler shutdown (appClosing) always wins so closeHandler remains
// responsible for the exit status.
func recordLoopExitAction(appClosing, ffmpegAborted bool) recordLoopAction {
	if appClosing {
		return recordLoopAbortOnly
	}
	if ffmpegAborted {
		return recordLoopFailExit
	}
	return recordLoopStop
}

// recordingFailure builds the error reported when the recording loop ends
// because FFmpeg aborted outside a user-initiated close.
func recordingFailure(reason string) error {
	if reason != "" {
		return fmt.Errorf("recording failed: %s", reason)
	}
	return errors.New("recording failed: FFmpeg recording was aborted")
}

func waitPlayerDispose(timeout time.Duration) bool {
	playerMu.Lock()
	done := playerDisposeDone
	playerMu.Unlock()
	if done == nil {
		return true
	}
	if timeout <= 0 {
		<-done
		return playerDisposeOK.Load()
	}
	select {
	case <-done:
		return playerDisposeOK.Load()
	case <-time.After(timeout):
		return false
	}
}

var scheduleScreenshot = false

var batch *batch2.QuadBatch

var limiter *frame.Limiter
var screenFBO *buffer.Framebuffer
var lastSamples int
var lastVSync bool

var output string

var recordMode bool
var screenshotMode bool
var screenshotTime float64

var preciseProgress bool

var monitorHz int

var valueTakingFlags = map[string]struct{}{
	"lang": {}, "id": {}, "md5": {},
	"artist": {}, "a": {}, "title": {}, "t": {},
	"difficulty": {}, "d": {}, "creator": {}, "c": {},
	"settings": {}, "cursors": {}, "tag": {}, "knockout2": {},
	"speed": {}, "pitch": {}, "start": {}, "end": {},
	"out": {}, "ss": {}, "mods": {}, "mods2": {},
	"replay": {}, "r": {}, "skin": {},
	"ar": {}, "od": {}, "cs": {}, "hp": {},
	"offset": {}, "sPatch": {}, "lazerRealm": {},
}

// prescanLangFlag scans args for -lang/--lang using the same termination and
// value-consumption rules as Go's flag package so help output uses the
// requested language without misparsing flag values or positional args.
func prescanLangFlag(args []string) (string, bool) {
	var lang string
	var found bool

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" || arg == "-" || !strings.HasPrefix(arg, "-") {
			break
		}

		name := arg[1:]
		if strings.HasPrefix(name, "-") {
			name = name[1:]
		}
		if name == "" || strings.HasPrefix(name, "-") || strings.HasPrefix(name, "=") {
			break
		}

		if eq := strings.IndexByte(name, '='); eq >= 0 {
			if name[:eq] == "lang" {
				lang = name[eq+1:]
				found = true
			}
			continue
		}

		if name == "lang" {
			if i+1 < len(args) {
				lang = args[i+1]
				found = true
				i++
			}
			continue
		}

		if _, takesVal := valueTakingFlags[name]; takesVal && i+1 < len(args) {
			i++
		}
	}

	return lang, found
}

type fullscreenSizeCache struct {
	mu     sync.RWMutex
	width  int64
	height int64
}

func (c *fullscreenSizeCache) Set(w, h int64) {
	c.mu.Lock()
	c.width = w
	c.height = h
	c.mu.Unlock()
}

func (c *fullscreenSizeCache) Apply(cfg *settings.Config, record bool) {
	if cfg == nil || cfg.Graphics == nil || !cfg.Graphics.Fullscreen || record {
		return
	}

	c.mu.RLock()
	w, h := c.width, c.height
	c.mu.RUnlock()

	if w > 0 && h > 0 {
		cfg.Graphics.Width = w
		cfg.Graphics.Height = h
	}
}

type cliFlags struct {
	lang            *string
	id              *int64
	md5             *string
	artist          *string
	title           *string
	difficulty      *string
	creator         *string
	settingsVersion *string
	cursors         *int
	tag             *int
	knockout        *bool
	knockout2       *string
	speed           *float64
	pitch           *float64
	debug           *bool
	gldebug         *bool
	play            *bool
	start           *float64
	end             *float64
	skip            *bool
	quickstart      *bool
	record          *bool
	out             *string
	ss              *float64
	mods            *string
	mods2           *string
	replay          *string
	skin            *string
	noDbCheck       *bool
	noUpdCheck      *bool
	ar              *float64
	od              *float64
	cs              *float64
	hp              *float64
	offset          *int
	sPatch          *string
	lazerRealm      *string
}

func registerFlags(fs *flag.FlagSet, defaultLang string, preciseProgressPtr *bool) *cliFlags {
	f := &cliFlags{}

	f.lang = fs.String("lang", defaultLang, i18n.T("Specify display language (auto, en, zh-CN)"))

	f.id = fs.Int64("id", -1, i18n.T("Specify the beatmap id. Overrides other beatmap search flags"))

	f.md5 = fs.String("md5", "", i18n.T("Specify the beatmap md5 hash. Overrides other beatmap search flags"))

	f.artist = fs.String("artist", "", i18n.T(artistDesc))
	fs.StringVar(f.artist, "a", "", i18n.T(artistDesc)+i18n.T(shorthand))

	f.title = fs.String("title", "", i18n.T(titleDesc))
	fs.StringVar(f.title, "t", "", i18n.T(titleDesc)+i18n.T(shorthand))

	f.difficulty = fs.String("difficulty", "", i18n.T(difficultyDesc))
	fs.StringVar(f.difficulty, "d", "", i18n.T(difficultyDesc)+i18n.T(shorthand))

	f.creator = fs.String("creator", "", i18n.T(creatorDesc))
	fs.StringVar(f.creator, "c", "", i18n.T(creatorDesc)+i18n.T(shorthand))

	f.settingsVersion = fs.String("settings", "", i18n.T("Specify settings version, -settings=b/abc means that settings/b/abc.json will be loaded. \"Credentials\""))
	f.cursors = fs.Int("cursors", 1, i18n.T("How many repeated cursors should be visible, recommended 2 for mirror, 8 for mandala"))
	f.tag = fs.Int("tag", 1, i18n.T("How many cursors should be \"playing\" specific map. 2 means that 1st cursor clicks the 1st object, 2nd clicks 2nd object, 1st clicks 3rd and so on"))

	f.knockout = fs.Bool("knockout", false, i18n.T("Use (classic) knockout feature. Replays are sourced from \"replays/{a}\" where {a} is an md5 hash of .osu file. Danser automatically organizes replay files put directly in \"replays\", using maps' md5s provided by the replay files."))
	f.knockout2 = fs.String("knockout2", "", i18n.T("Use (new) knockout feature, JSON list of paths to compatible replay files has to be provided. \"Knockout.ExcludeMods\" and \"Knockout.MaxPlayers\" options are ignored, they have to be filtered beforehand."))

	f.speed = fs.Float64("speed", 1.0, i18n.T("Specify music's speed, set to 1.5 to have DoubleTime mod experience"))
	f.pitch = fs.Float64("pitch", 1.0, i18n.T("Specify music's pitch, set to 1.5 with -speed=1.5 to have Nightcore mod experience"))
	f.debug = fs.Bool("debug", false, i18n.T("Show info about map and rendering engine, overrides Graphics.ShowFPS setting. Ignored in record/screenshot modes."))

	f.gldebug = fs.Bool("gldebug", false, i18n.T("Turns on OpenGL debug logging, may reduce performance heavily"))

	f.play = fs.Bool("play", false, i18n.T("Practice playing osu!standard maps"))
	f.start = fs.Float64("start", 0, i18n.T("Start at the given time in seconds"))
	f.end = fs.Float64("end", math.Inf(1), i18n.T("End at the given time in seconds"))

	f.skip = fs.Bool("skip", false, i18n.T("Skip straight to map's drain time"))

	f.quickstart = fs.Bool("quickstart", false, i18n.T("Sets -skip flag, sets LeadInTime and LeadInHold settings temporarily to 0"))

	f.record = fs.Bool("record", false, i18n.T("Records a video"))
	f.out = fs.String("out", "", i18n.T("If -ss flag is used, sets the name of screenshot, extension is PNG. If not, it overrides -record flag, specifies the name of recorded video file, extension is managed by settings"))
	f.ss = fs.Float64("ss", math.NaN(), i18n.T("Screenshot mode. Snap single frame from danser at given time in seconds. Specify the name of file by -out, resolution is managed by Recording settings"))

	f.mods = fs.String("mods", "", i18n.T("Specify beatmap/play mods"))
	f.mods2 = fs.String("mods2", "", i18n.T("Specify beatmap/play mods, lazer style; [] clears the replay's mods"))

	f.replay = fs.String("replay", "", i18n.T(replayDesc))
	fs.StringVar(f.replay, "r", "", i18n.T(replayDesc)+i18n.T(shorthand))

	f.skin = fs.String("skin", "", i18n.T("Replace Skin.CurrentSkin setting temporarily"))

	f.noDbCheck = fs.Bool("nodbcheck", false, i18n.T("Don't validate the database and only import new beatmap sets if there are any. Useful for slow drives."))
	f.noUpdCheck = fs.Bool("noupdatecheck", true, i18n.T("Skip checking for updates on startup; pass -noupdatecheck=false to enable update checks"))

	f.ar = fs.Float64("ar", math.NaN(), i18n.T("Modify map's AR, only in cursordance/play modes"))
	f.od = fs.Float64("od", math.NaN(), i18n.T("Modify map's OD, only in cursordance/play modes"))
	f.cs = fs.Float64("cs", math.NaN(), i18n.T("Modify map's CS, only in cursordance/play modes"))
	f.hp = fs.Float64("hp", math.NaN(), i18n.T("Modify map's HP, only in cursordance/play modes"))

	f.offset = fs.Int("offset", 0, i18n.T("Specify local audio offset in ms. Applies to recordings, unlike 'Audio.Offset'. Inverted compared to stable's local offset."))

	fs.BoolVar(preciseProgressPtr, "preciseprogress", false, i18n.T("Show rendering progress in 1% increments"))

	f.sPatch = fs.String("sPatch", "", i18n.T("Patches the currently loaded settings"))

	f.lazerRealm = fs.String("lazerRealm", "", i18n.T("Load Lazer beatmaps read-only from osu!lazer's client.realm file"))

	return f
}

// noBeatmapSpecified reports whether the CLI selection flags omit a beatmap
// and no osu!lazer realm was supplied. A lone -lazerRealm must not exit early
// so loadLazerBeatmapWithStore can report its missing -md5/-id error.
func noBeatmapSpecified(md5, artist, title, difficulty, creator string, id int64, lazerRealm string) bool {
	return (md5+artist+title+difficulty+creator) == "" && id < 0 && strings.TrimSpace(lazerRealm) == ""
}

// applyReplayBeatmapOverride applies the beatmap selection from a replay.
// Lazer replays may carry an empty BeatmapMD5; in that case keep the caller's
// -md5/-id fallback (e.g. supplied alongside -lazerRealm).
func applyReplayBeatmapOverride(replayMD5 string, md5 *string, id *int64) {
	if replayMD5 != "" {
		*md5 = replayMD5
		*id = -1
	}
}

func run() {
	defer func() {
		if err := recover(); err != nil {
			stackTrace := goroutines.GetStackTrace(4)
			closeHandler(err, stackTrace)
		}
	}()

	goroutines.CallMain(func() {
		// Pre-scan -lang flag so -h / --help uses the requested language immediately
		defaultLang := i18n.GetConfiguredLanguage()
		if preLang, ok := prescanLangFlag(os.Args[1:]); ok {
			i18n.SetLanguage(preLang)
		}

		f := registerFlags(flag.CommandLine, defaultLang, &preciseProgress)

		flag.Parse()

		lang, id, md5 := f.lang, f.id, f.md5
		artist, title, difficulty, creator := f.artist, f.title, f.difficulty, f.creator
		settingsVersion, cursors, tag := f.settingsVersion, f.cursors, f.tag
		knockout, knockout2 := f.knockout, f.knockout2
		speed, pitch, debug, gldebug := f.speed, f.pitch, f.debug, f.gldebug
		play, start, end, skip, quickstart := f.play, f.start, f.end, f.skip, f.quickstart
		record, out, ss := f.record, f.out, f.ss
		mods, mods2, replay, skin := f.mods, f.mods2, f.replay, f.skin
		noDbCheck, noUpdCheck := f.noDbCheck, f.noUpdCheck
		ar, od, cs, hp, offset, sPatch := f.ar, f.od, f.cs, f.hp, f.offset, f.sPatch
		lazerRealm := f.lazerRealm

		i18n.SetLanguage(*lang)

		if modsOverridesConflict(*mods, *mods2) {
			panic(i18n.T("You can't specify classic and lazer mods at the same time"))
		}

		var knockoutReplays []string

		if *knockout2 != "" {
			if err := json.Unmarshal([]byte(*knockout2), &knockoutReplays); err != nil {
				panic(i18n.Tf("Failed to parse replay list: %s", err))
			}

			*knockout = true
		}

		if !*noUpdCheck {
			checkForUpdates()
		}

		if *out != "" {
			output = *out
			if math.IsNaN(*ss) {
				*record = true
			}
		}

		recordMode = *record
		screenshotMode = !math.IsNaN(*ss)
		screenshotTime = *ss

		if *record && *play {
			panic(i18n.T("Incompatible flags selected: -record, -play"))
		} else if *replay != "" && *play {
			panic(i18n.T("Incompatible flags selected: -replay, -play"))
		} else if *knockout && *play {
			panic(i18n.T("Incompatible flags selected: -knockout, -play"))
		} else if *replay != "" && *knockout {
			panic(i18n.T("Incompatible flags selected: -replay, -knockout"))
		} else if screenshotMode && *play {
			panic(i18n.T("Incompatible flags selected: -ss, -play"))
		} else if screenshotMode && recordMode {
			panic(i18n.T("Incompatible flags selected: -ss, -record"))
		}

		modsParsed := difficulty2.ParseMods(*mods)
		var modsNew []rplpa.ModInfo = nil
		mods2Provided := false

		if *replay != "" {
			bytes, err := ioutil.ReadFile(*replay)
			if err != nil {
				panic(err)
			}

			rp, err := rplpa.ParseReplay(bytes)
			if err != nil {
				panic(err)
			}

			if rp.PlayMode != 0 {
				panic(i18n.T("Modes other than osu!standard are not supported"))
			}

			if rp.ReplayData == nil || len(rp.ReplayData) < 2 {
				panic(i18n.T("Replay is missing input data"))
			}

			applyReplayBeatmapOverride(rp.BeatmapMD5, md5, id)
			modsParsed = difficulty2.Modifier(rp.Mods)

			if rp.ScoreInfo != nil && rp.ScoreInfo.Mods != nil && len(rp.ScoreInfo.Mods) > 0 {
				modsNew = difficulty2.NonNilModInfos(rp.ScoreInfo.Mods)
			}

			if rp.OsuVersion >= 30000000 { // Lazer is 1000 years in the future
				modsParsed |= difficulty2.Lazer

				if len(modsNew) > 0 {
					modsNew = append(modsNew, rplpa.ModInfo{Acronym: "LZ"})
				}
			}

			*knockout = true
			settings.REPLAY = *replay
		}

		if parsedMods2, provided, err := parseMods2Override(*mods2); err != nil {
			panic(i18n.Tf("Failed to parse mods2 list: %s", err))
		} else if provided {
			mods2Provided = true
			modsNew = parsedMods2
		}

		if shouldApplyMods2(mods2Provided, modsNew) {
			tempDiff := difficulty2.NewDifficulty(1, 1, 1, 1)
			tempDiff.SetMods2(modsNew)
			modsParsed = tempDiff.Mods
		}

		if incompatibleMods := modsParsed.GetIncompatibleCombo(); incompatibleMods != difficulty2.None {
			incompatNames := incompatibleMods.StringFull()
			for i, name := range incompatNames {
				incompatNames[i] = i18n.T(name)
			}
			panic(i18n.Tf("Incompatible mods selected: %s", strings.Join(incompatNames, ", ")))
		}

		closeAfterSettingsLoad := false

		if noBeatmapSpecified(*md5, *artist, *title, *difficulty, *creator, *id, *lazerRealm) {
			log.Println("No beatmap specified, closing...")
			closeAfterSettingsLoad = true
		}

		settings.DEBUG = *debug
		settings.KNOCKOUT = *knockout
		settings.KNOCKOUTREPLAYS = knockoutReplays
		settings.PLAY = *play
		settings.DIVIDES = *cursors
		settings.TAG = *tag
		settings.SPEED = *speed
		settings.PITCH = *pitch
		settings.SKIP = *skip
		settings.START = *start
		settings.END = *end
		settings.RECORD = recordMode || screenshotMode
		settings.LOCALOFFSET = *offset

		if *settingsVersion == "credentials" || *settingsVersion == "launcher" {
			panic(i18n.Tf("flag -settings: name \"%s\" is forbidden", *settingsVersion))
		}

		newSettings := settings.LoadSettingsNoWatch(*settingsVersion)
		fallbackSettings := settings.UsingFallbackConfig()

		if !startupUsesDisplayDefaults(newSettings, fallbackSettings) {
			settings.JsonPatch = *sPatch
			settings.ApplyStartupPatch()
			log.Println("Current config:", settings.GetCompressedString())
		}

		if !newSettings && len(os.Args) == 1 {
			platform.OpenURL("https://youtu.be/dQw4w9WgXcQ")
			closeAfterSettingsLoad = true
		}

		setPlayer(nil)
		var beatMap *beatmap.BeatMap = nil
		var lazerStore *lazer.Store = nil

		if !closeAfterSettingsLoad {
			if strings.TrimSpace(*lazerRealm) != "" {
				initLazerSession()
				var err error
				beatMap, lazerStore, err = loadLazerBeatmapWithStore(*lazerRealm, *md5, *id)
				if err != nil {
					panic(i18n.Tf("Failed to load osu!lazer beatmap: %s", err))
				}
			} else {
				err := database.Init()
				if err != nil {
					log.Println("Failed to initialize database:", err)
				} else {
					beatmaps := database.LoadBeatmaps(*noDbCheck, nil)

					if *id > -1 {
						for _, b := range beatmaps {
							if b.ID == *id {
								beatMap = b

								break
							}
						}
					} else if *md5 != "" {
						for _, b := range beatmaps {
							if strings.EqualFold(b.MD5, *md5) {
								beatMap = b

								break
							}
						}
					} else {
						for _, b := range beatmaps {
							if (*artist == "" || strings.EqualFold(*artist, b.Artist)) &&
								(*title == "" || strings.EqualFold(*title, b.Name)) &&
								(*difficulty == "" || strings.EqualFold(*difficulty, b.Difficulty)) &&
								(*creator == "" || strings.EqualFold(*creator, b.Creator)) {
								beatMap = b

								break
							}
						}

						if beatMap == nil {
							log.Println("Beatmap with exact parameters not found, searching partially...")
							for _, b := range beatmaps {
								if (*artist == "" || strings.Contains(strings.ToLower(b.Artist), strings.ToLower(*artist))) &&
									(*title == "" || strings.Contains(strings.ToLower(b.Name), strings.ToLower(*title))) &&
									(*difficulty == "" || strings.Contains(strings.ToLower(b.Difficulty), strings.ToLower(*difficulty))) &&
									(*creator == "" || strings.Contains(strings.ToLower(b.Creator), strings.ToLower(*creator))) {
									beatMap = b

									break
								}
							}
						}
					}
				}

				if beatMap == nil {
					log.Println("Beatmap not found, closing...")
					closeAfterSettingsLoad = true
				} else {
					beatMap.UpdatePlayStats()
					database.UpdatePlayStats(beatMap)
				}

				database.Close()
			}
		}

		assets.Init(build.Stream == "Dev")

		if !closeAfterSettingsLoad {
			log.Println("Initializing SDL...")
		}

		err := gcontext.Initialize(settings.RECORD)
		if err != nil {
			panic("Failed to initialize SDL: " + err.Error())
		}

		if !closeAfterSettingsLoad {
			log.Println("SDL Initialized!")
		}

		vm := gcontext.GetPrimaryVideoMode()

		monitorHz = int(vm.RefreshRate)

		if startupUsesDisplayDefaults(newSettings, fallbackSettings) {
			logicalW, logicalH := gcontext.GetPrimaryLogicalSize()
			settings.Graphics.SetDefaultsWithLogical(int64(vm.W), int64(vm.H), int64(logicalW), int64(logicalH))
			if newSettings {
				settings.SaveStartup()
			}

			settings.JsonPatch = *sPatch
			settings.ApplyStartupPatch()

			log.Println("Current config:", settings.GetCompressedString())
		}

		if closeAfterSettingsLoad {
			cleanupLazerSession()
			os.Exit(0)
		}

		allowDA := false

		// if map was launched not in knockout or play mode but AT mod is present, use replay mode for danser, allowing custom ar,od,cs,hp
		if !settings.KNOCKOUT && modsParsed.Active(difficulty2.Autoplay) {
			settings.PLAY = false
			settings.KNOCKOUT = true
			settings.Knockout.MaxPlayers = 0
			allowDA = true
		}

		lastSamples = int(settings.Graphics.MSAA)

		if strings.TrimSpace(*skin) != "" {
			settings.Skin.CurrentSkin = *skin
		}

		prepareLazerSkins(*lazerRealm, lazerStore)
		lazerStore = nil

		if *quickstart {
			settings.SKIP = true
			settings.Playfield.LeadInTime = 0
			settings.Playfield.LeadInHold = 0
		}

		if settings.RECORD {
			//HACK: some in-app variables depend on these settings so we force them here
			settings.Graphics.VSync = false
			settings.Graphics.ShowFPS = false
			settings.DEBUG = false
			settings.Graphics.Fullscreen = false
			settings.Graphics.WindowWidth = int64(settings.Recording.FrameWidth)
			settings.Graphics.WindowHeight = int64(settings.Recording.FrameHeight)
			settings.Playfield.LeadInTime = 0
		}

		if screenshotMode {
			settings.Playfield.LeadInHold = 0
			settings.START = screenshotTime - 5
			settings.SKIP = false
		}

		log.Println("Creating window...")

		iconName := "dansercoin*"
		if cTime := time.Now(); cTime.Month() == 12 && cTime.Day() >= 6 {
			iconName += "-s"
		}

		gcontext.SDLCreateWindow(
			int(settings.Graphics.GetWidth()),
			int(settings.Graphics.GetHeight()),
			"danser "+build.VERSION+" - "+beatMap.Artist+" - "+beatMap.Name+" ["+beatMap.Difficulty+"]",
			gcontext.OptionalProps{
				IconName:       iconName,
				BuiltinMSAA:    false,
				Resizable:      false,
				ScaleToMonitor: false,
				Hidden:         settings.RECORD,
				Fullscreen:     settings.Graphics.Fullscreen,
			})

		if settings.Graphics.Fullscreen && !settings.RECORD {
			var fsCache fullscreenSizeCache

			if w, h, ok := gcontext.GetFullscreenModeSize(); ok {
				fsW, fsH := int64(w), int64(h)
				fsCache.Set(fsW, fsH)
				settings.UpdateFullscreenSize(fsW, fsH)
			}

			settings.AddPreReloadListener(func(cfg *settings.Config) {
				fsCache.Apply(cfg, settings.RECORD)
			})

			settings.AddReloadListener(func() {
				goroutines.CallNonBlockMain(func() {
					if settings.RECORD {
						return
					}
					if w, h, ok := gcontext.GetFullscreenModeSize(); ok {
						fsW, fsH := int64(w), int64(h)
						fsCache.Set(fsW, fsH)
						settings.UpdateFullscreenSize(fsW, fsH)
					}
				})
			})
		}

		if !settings.RECORD {
			settings.StartWatcher()
		}

		log.Println("Window created!")

		err = gcontext.GLInit(*gldebug)
		if err != nil {
			panic("Failed to initialize OpenGL: " + err.Error())
		}

		if !settings.RECORD {
			discord.Connect()
		}

		gl.Enable(gl.BLEND)
		gl.ClearColor(0, 0, 0, 1)
		gl.Clear(gl.COLOR_BUFFER_BIT)

		file, _ := assets.Open("assets/fonts/Quicksand-Bold.ttf")
		font.LoadFont(file)
		file.Close()

		batch = batch2.NewQuadBatch()
		batch.Begin()
		batch.SetColor(1, 1, 1, 1)
		camera := camera2.NewCamera()
		camera.SetViewport(int(settings.Graphics.GetWidth()), int(settings.Graphics.GetHeight()), true)
		camera.SetOrigin(vector.NewVec2d(settings.Graphics.GetWidthF()/2, settings.Graphics.GetHeightF()/2))
		camera.Update()
		batch.SetCamera(camera.GetProjectionView())

		font.GetFont("Quicksand Bold").Draw(batch, 0, settings.Graphics.GetHeightF()-10, 32, "Loading...")

		batch.End()
		gcontext.SwapBuffers()

		gcontext.SetSwapInterval(1)
		lastVSync = true

		if screenshotMode {
			// Screenshot mode still uses the offscreen BASS path, but it does not
			// render audio, so a missing mixer must not abort the capture.
			bass.InitAllowMissingMixer(settings.RECORD)
		} else {
			bass.Init(settings.RECORD)
		}
		audio.LoadSamples()

		if settings.PLAY || !settings.KNOCKOUT || allowDA {
			if modsNew == nil {
				modsNew = modsParsed.ConvertToModInfoList()
			}

			daMap := make(map[string]any)

			if !math.IsNaN(*ar) {
				daMap["approach_rate"] = *ar
			}

			if !math.IsNaN(*od) {
				daMap["overall_difficulty"] = *od
			}

			if !math.IsNaN(*cs) {
				daMap["circle_size"] = *cs
			}

			if !math.IsNaN(*hp) {
				daMap["drain_rate"] = *hp
			}

			// Add DA only if DA hasn't been added already
			if len(daMap) > 0 && !slices.ContainsFunc(modsNew, func(info rplpa.ModInfo) bool { return info.Acronym == "DA" }) {
				modsNew = append(modsNew, rplpa.ModInfo{
					Acronym:  "DA",
					Settings: daMap,
				})
			}

			if math.Abs(settings.SPEED-1) > 0.001 {
				skipMods := []string{"HT", "DC", "DT", "NC"}

				found := slices.ContainsFunc(modsNew, func(info rplpa.ModInfo) bool { return slices.Contains(skipMods, info.Acronym) })

				// Don't modify current mods
				//if settings.SPEED >= 1 {
				//	if i := slices.IndexFunc(modsNew, func(info rplpa.ModInfo) bool {
				//		return info.Acronym == "DT" || info.Acronym == "NC"
				//	}); i != -1 {
				//		found = true
				//		modsNew[i].Settings["speed_change"] = settings.SPEED
				//	}
				//} else {
				//	if i := slices.IndexFunc(modsNew, func(info rplpa.ModInfo) bool {
				//		return info.Acronym == "HT" || info.Acronym == "DC"
				//	}); i != -1 {
				//		found = true
				//		modsNew[i].Settings["speed_change"] = settings.SPEED
				//	}
				//}

				if !found {
					modsNew = slices.DeleteFunc(modsNew, func(info rplpa.ModInfo) bool {
						return info.Acronym == "DT" || info.Acronym == "NC" || info.Acronym == "HT" || info.Acronym == "DC"
					})

					acr := "HT"
					if settings.SPEED >= 1 {
						acr = "DT"
					}

					modsNew = append(modsNew, rplpa.ModInfo{
						Acronym: acr,
						Settings: map[string]any{
							"speed_change": settings.SPEED,
						},
					})
				}

				settings.SPEED = 1
			}
		}

		applyMods2Override(beatMap.Diff, mods2Provided, modsNew, modsParsed)

		beatmap.ParseTimingPointsAndPauses(beatMap)
		beatmap.ParseObjects(beatMap, false, true)
		beatMap.LoadCustomSamples()
		setPlayer(states.NewPlayer(beatMap))

		if !settings.RECORD {
			gcontext.Restore()
			gcontext.Focus()
		}

		limiter = frame.NewLimiter(int(settings.Graphics.FPSCap))
	})

	if recordMode {
		mainLoopRecord()
	} else if screenshotMode {
		mainLoopSS()
	} else {
		mainLoopNormal()
	}
}

func mainLoopRecord() {
	action, failure := runMainLoopRecord()
	if action == recordLoopFailExit {
		closeHandler(failure, goroutines.GetStackTrace(4))
	}
}

func runMainLoopRecord() (recordLoopAction, error) {
	defer trackActiveLoop()()

	count := int64(0)

	fps := float64(settings.Recording.FPS)
	audioFPS := 1000.0

	if settings.Recording.MotionBlur.Enabled {
		fps *= float64(settings.Recording.MotionBlur.OversampleMultiplier)
	}

	w, h := int(settings.Graphics.GetWidth()), int(settings.Graphics.GetHeight())

	var fbo *buffer.Framebuffer

	goroutines.CallMain(func() {
		// Recording reads frames from this FBO; use a plain target so Unbind
		// does not blit the unused capture surface to the hidden window.
		fbo = buffer.NewFrame(w, h, false, false)
	})

	ffmpeg.StartFFmpeg(int(fps), w, h, audioFPS, output)

	updateFPS := max(fps, 1000)
	updateDelta := 1000 / updateFPS
	fpsDelta := 1000 / fps
	audioDelta := 1000.0 / audioFPS

	deltaSumF := fpsDelta
	deltaSumA := 0.0

	p, _ := getPlayer().(*states.Player)

	lastCount := int64(0)
	lastRealTime := qpc.GetMilliTimeF()

	var lastProgress, progress int

	if preciseProgress {
		lastProgress = -1
	}

	for shouldContinueRecordLoop(appClosing.Load(), ffmpeg.IsAborted()) && !p.Update(updateDelta) {
		deltaSumA += updateDelta
		for deltaSumA >= audioDelta {
			ffmpeg.PushAudio()

			deltaSumA -= audioDelta
		}

		deltaSumF += updateDelta
		if deltaSumF >= fpsDelta {
			goroutines.CallMain(func() {
				fbo.Bind()

				viewport.ClearStack()
				ffmpeg.PreFrame()

				viewport.Push(int(settings.Graphics.GetWidth()), int(settings.Graphics.GetHeight()))
				pushFrame()
				viewport.Pop()

				ffmpeg.MakeFrame()

				fbo.Unbind()

				count++

				timeOffset := p.GetTimeOffset()
				progress = int(math.Round(timeOffset / p.RunningTime * 100))

				if (preciseProgress || progress%5 == 0) && lastProgress != progress {
					speed := float64(count-lastCount) * (1000 / fps) / (qpc.GetMilliTimeF() - lastRealTime)

					eta := int((p.RunningTime - timeOffset) / 1000 / speed)

					etaText := util.FormatSeconds(eta)

					if settings.Recording.ShowFFmpegLogs {
						fmt.Println()
					}

					log.Println(fmt.Sprintf("Progress: %d%%, Speed: %.2fx, ETA: %s", progress, speed, etaText))

					lastProgress = progress

					lastCount = count
					lastRealTime = qpc.GetMilliTimeF()
				}
			})

			deltaSumF -= fpsDelta
		}
	}

	action := recordLoopExitAction(appClosing.Load(), ffmpeg.IsAborted())

	var failure error
	switch action {
	case recordLoopAbortOnly:
		ffmpeg.AbortFFmpeg()
	case recordLoopFailExit:
		// The FFmpeg abort already stopped the writers. mainLoopRecord reports
		// this failure through closeHandler so the process exits non-zero
		// instead of running StopFFmpeg (which skips the mux) and exiting 0.
		failure = recordingFailure(ffmpeg.AbortReason())
	case recordLoopStop:
		goroutines.CallMain(func() {
			ffmpeg.StopFFmpeg()
		})
		// StopFFmpeg itself marks the recording aborted when an encoder exits
		// with an error or flush/process shutdown times out, and then skips
		// the mux. Re-evaluate so a skipped mux never exits with code 0.
		action = recordLoopExitAction(appClosing.Load(), ffmpeg.IsAborted())
		if action == recordLoopFailExit {
			failure = recordingFailure(ffmpeg.AbortReason())
		}
	}

	if p, done := takePlayerForDispose(); p != nil {
		defer finishPlayerDispose(done)
		playerDisposeOK.Store(disposeState(p))
	}

	return action, failure
}

func disposeState(p states.State) bool {
	if p == nil {
		return true
	}
	if dt, ok := p.(interface{ DisposeWithTimeout(time.Duration) bool }); ok {
		return dt.DisposeWithTimeout(2 * time.Second)
	}
	if dt, ok := p.(interface{ DisposeWithTimeout(time.Duration) }); ok {
		dt.DisposeWithTimeout(2 * time.Second)
		return true
	}
	p.Dispose()
	return true
}

func mainLoopSS() {
	defer trackActiveLoop()()

	w, h := int(settings.Graphics.GetWidth()), int(settings.Graphics.GetHeight())

	var fbo *buffer.Framebuffer

	goroutines.CallMain(func() {
		fbo = buffer.NewFrameMultisampleScreen(w, h, false, 0)
	})

	p, _ := getPlayer().(*states.Player)

	for !appClosing.Load() && !p.Update(1) {
		if p.GetTime() >= screenshotTime*1000 {
			log.Println("Scheduling screenshot")
			goroutines.CallMain(func() {
				fbo.Bind()

				viewport.ClearStack()
				viewport.Push(int(settings.Graphics.GetWidth()), int(settings.Graphics.GetHeight()))
				pushFrame()
				viewport.Pop()

				utils.MakeScreenshot(int(settings.Graphics.GetWidth()), int(settings.Graphics.GetHeight()), output, false)

				fbo.Unbind()
			})

			break
		}
	}

	if p, done := takePlayerForDispose(); p != nil {
		defer finishPlayerDispose(done)
		playerDisposeOK.Store(disposeState(p))
	}
}

func mainLoopNormal() {
	defer trackActiveLoop()()

	goroutines.CallMain(func() {
		gcontext.RegisterListener(func(event gcontext.KeyEvent) {
			if event.Action == gcontext.Press {
				switch event.Name {
				case "F11":
					if (event.Mod & sdl.KMOD_CTRL) > 0 {
						settings.CallGraph = !settings.CallGraph
					} else if (event.Mod & sdl.KMOD_SHIFT) > 0 {
						settings.PerfGraph = !settings.PerfGraph
					} else {
						settings.DEBUG = !settings.DEBUG
					}
				case "ESCAPE":
					gcontext.SetShouldClose(true)
				case "MINUS":
					settings.DIVIDES = max(1, settings.DIVIDES-1)
				case "=":
					settings.DIVIDES += 1
				case "O":
					if event.Mod&sdl.KMOD_CTRL > 0 {
						if token := strings.TrimSpace(os.Getenv("DANSER_OPEN_SETTINGS_TOKEN")); token != "" {
							log.Println("Launcher: Open settings", token)
						} else {
							log.Println("Launcher: Open settings")
						}
					}
				default:
					if event.Name == settings.Input.ScreenshotKey {
						scheduleScreenshot = true
					}
				}
			}
		})
	})

	var disposeStarted atomic.Bool
	var playerDisposed atomic.Bool

	goroutines.RunMainLoop(func() bool {
		return !playerDisposed.Load()
	}, func() {
		if gcontext.ShouldClose() || appClosing.Load() {
			if disposeStarted.CompareAndSwap(false, true) {
				p, done := takePlayerForDispose()
				goroutines.Run(func() {
					if p != nil {
						ok := disposeState(p)
						playerDisposeOK.Store(ok)
						finishPlayerDispose(done)
					} else if done != nil {
						select {
						case <-done:
						case <-time.After(2 * time.Second):
						}
					}
					playerDisposed.Store(true)
				})
			}
			// Keep RunMain draining callQueue while Player's OS thread exits
			// (avoids AB-BA deadlock when PlayerController.setRawStatus calls CallMain).
			time.Sleep(time.Millisecond)
			return
		}

		if lastVSync != settings.Graphics.VSync {
			if settings.Graphics.VSync {
				gcontext.SetSwapInterval(1)
			} else {
				gcontext.SetSwapInterval(0)
			}

			lastVSync = settings.Graphics.VSync
		}

		profiler.StartGroup("gcontext.HandleEvents", profiler.PInput)

		gcontext.HandleEvents()

		profiler.EndGroup()

		viewport.ClearStack()
		pushFrame()

		if scheduleScreenshot {
			w, h := gcontext.GetFramebufferSize()
			utils.MakeScreenshot(w, h, "", true)
			scheduleScreenshot = false
		}

		profiler.StartGroup("App.mainLoopNormal", profiler.PSwapBuffers)

		gcontext.SwapBuffers()

		profiler.EndGroup()

		profiler.StartGroup("App.mainLoopNormal", profiler.PSleep)
		if !settings.Graphics.VSync {
			fCap := int(settings.Graphics.FPSCap)

			if fCap < 0 {
				fCap = -fCap * monitorHz
			}

			limiter.FPS = fCap
			limiter.Sync()
		}
		profiler.EndGroup()
	})

	settings.CloseWatcher()
}

func pushFrame() {
	profiler.StartGroup("App.pushFrame", profiler.PDraw)
	profiler.ResetStats()

	gl.Enable(gl.SCISSOR_TEST)
	gl.Disable(gl.DITHER)

	blend.Enable()
	blend.SetFunction(blend.One, blend.OneMinusSrcAlpha)

	viewport.Push(int(settings.Graphics.GetWidth()), int(settings.Graphics.GetHeight()))

	if screenFBO == nil ||
		lastSamples != int(settings.Graphics.MSAA) ||
		screenFBO.GetWidth() != int(settings.Graphics.GetWidth()) ||
		screenFBO.GetHeight() != int(settings.Graphics.GetHeight()) {
		if screenFBO != nil {
			screenFBO.Dispose()
		}

		screenFBO = buffer.NewFrameMultisampleScreen(int(settings.Graphics.GetWidth()), int(settings.Graphics.GetHeight()), false, int(settings.Graphics.MSAA))

		lastSamples = int(settings.Graphics.MSAA)
	}

	if lastSamples > 0 {
		screenFBO.Bind()
	}

	gl.ClearColor(0, 0, 0, 1)
	gl.Clear(gl.COLOR_BUFFER_BIT)

	if p := getPlayer(); p != nil {
		p.Draw(0)
	}

	if lastSamples > 0 {
		screenFBO.Unbind()
	}

	blend.ClearStack()
	viewport.Pop()

	profiler.EndGroup()
}

func checkForUpdates() {
	status, url, err := utils.CheckForUpdate()

	switch status {
	case utils.Failed:
		log.Println(i18n.Tf("Can't get version from GitHub: %v", err))
	case utils.UpToDate:
		log.Println(i18n.T("You're using the newest version of danser."))
	case utils.Snapshot:
		log.Println(i18n.T("You're using a snapshot version of danser."))
		log.Println(i18n.Tf("For newer versions please visit: %s", url))
	case utils.UpdateAvailable:
		log.Println(i18n.T("You're using an older version of danser."))
		log.Println(i18n.Tf("You can download a newer version here: %s", url))
		time.Sleep(2 * time.Second)
	}
}

func Run() {
	defer func() {
		var err any
		var stackTrace []string

		if err = recover(); err != nil {
			stackTrace = goroutines.GetStackTrace(4)
		}

		closeHandler(err, stackTrace)
	}()

	runtime.GOMAXPROCS(runtime.NumCPU())

	goroutines.SetCrashHandler(closeHandler)

	platform.StartLogging("danser")

	platform.DisableQuickEdit()

	goroutines.RunMain(run)
}

func closeHandler(err any, stackTrace []string) {
	appClosing.Store(true)
	gcontext.SetShouldClose(true)
	closeHandlerMu.Lock()
	defer closeHandlerMu.Unlock()

	activeLoopMu.Lock()
	loopDone := activeLoopDone
	activeLoopMu.Unlock()
	loopStopped := loopDone == nil || gcontext.IsMainThread()
	if !loopStopped {
		select {
		case <-loopDone:
			loopStopped = true
		case <-time.After(2 * time.Second):
			loopStopped = false
		}
	}
	if err != nil {
		ffmpeg.AbortFFmpeg()
	}

	var stateStopped bool
	if p, done := takePlayerForDispose(); p != nil {
		func() {
			defer finishPlayerDispose(done)
			stateStopped = disposeState(p)
			playerDisposeOK.Store(stateStopped)
		}()
	} else {
		stateStopped = waitPlayerDispose(2 * time.Second)
	}
	if !loopStopped || !stateStopped {
		log.Printf("WARNING: shutdown timed out waiting for background threads (loopStopped=%v, stateStopped=%v); skipping BASS shutdown and leaving resources for process exit", loopStopped, stateStopped)
	}
	if shouldReleaseRuntimeResources(loopStopped, stateStopped) {
		bass.Close()
	}
	if shouldCleanupLazerSession(loopStopped, stateStopped) {
		cleanupLazerSession()
	} else {
		skin.SetLazerSkinsDir("")
		log.Printf("WARNING: skipping osu!lazer session cache cleanup (loopStopped=%v, stateStopped=%v); cache left for orphan cleanup", loopStopped, stateStopped)
	}
	settings.CloseWatcher()
	discord.Disconnect()
	platform.EnableQuickEdit()

	if err != nil {
		log.Println(formatPanicLogLine(err))

		for _, s := range stackTrace {
			log.Println(s)
		}

		os.Exit(1)
	}

	log.Println("Exiting normally.")
}

// startupUsesDisplayDefaults reports whether startup must replace the default
// 1920x1080 graphics values with the primary display mode. Fresh settings and
// invalid-file fallbacks both need monitor-derived defaults; the fallback path
// applies them in memory only and never saves over the invalid file.
func startupUsesDisplayDefaults(newSettings, fallbackSettings bool) bool {
	return newSettings || fallbackSettings
}

func shouldCleanupLazerSession(loopStopped, stateStopped bool) bool {
	return loopStopped && stateStopped
}
