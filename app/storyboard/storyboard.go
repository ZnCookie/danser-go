package storyboard

import (
	"fmt"
	"github.com/wieku/danser-go/app/beatmap"
	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/app/skin"
	"github.com/wieku/danser-go/framework/bass"
	files2 "github.com/wieku/danser-go/framework/files"
	"github.com/wieku/danser-go/framework/frame"
	"github.com/wieku/danser-go/framework/goroutines"
	"github.com/wieku/danser-go/framework/graphics/batch"
	"github.com/wieku/danser-go/framework/graphics/sprite"
	"github.com/wieku/danser-go/framework/graphics/texture"
	video2 "github.com/wieku/danser-go/framework/graphics/video"
	"github.com/wieku/danser-go/framework/math/animation"
	"github.com/wieku/danser-go/framework/math/animation/easing"
	"github.com/wieku/danser-go/framework/math/vector"
	"github.com/wieku/danser-go/framework/profiler"
	"github.com/wieku/danser-go/framework/qpc"
	"log"
	"math"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Storyboard struct {
	beatMap *beatmap.BeatMap

	textures map[string]*texture.TextureRegion
	atlas    *texture.TextureAtlas

	samples map[string]*bass.Sample

	background  *sprite.Manager
	pass        *sprite.Manager
	foreground  *sprite.Manager
	overlay     *sprite.Manager
	zIndex      int64
	bgFileUsed  bool
	widescreen  bool
	threadMu    sync.Mutex
	threadStop  chan struct{}
	threadDone  chan struct{}
	disposed    bool
	running     atomic.Bool
	currentTime atomic.Uint64
	limiter     *frame.Limiter
	counter     *frame.Counter
	numSprites  int
	hasVisuals  bool

	videos     []sprite.ISprite
	videoAlpha float64
}

func getSection(line string) string {
	line = strings.TrimSpace(line)
	if strings.HasPrefix(line, "[") {
		return strings.TrimRight(strings.TrimLeft(line, "["), "]")
	}

	return ""
}

func normalizeStoryboardPath(p string) string {
	n := strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	if n == "" {
		return ""
	}
	n = path.Clean(n)
	if n == "." {
		return ""
	}
	return n
}

func NewStoryboard(beatMap *beatmap.BeatMap) *Storyboard {
	storyboard := &Storyboard{
		beatMap:    beatMap,
		textures:   make(map[string]*texture.TextureRegion),
		samples:    make(map[string]*bass.Sample),
		zIndex:     -1,
		background: sprite.NewManager(),
		pass:       sprite.NewManager(),
		foreground: sprite.NewManager(),
		overlay:    sprite.NewManager(),
		atlas:      nil,
		videos:     make([]sprite.ISprite, 0),
	}

	success := false
	defer func() {
		if !success {
			storyboard.Dispose()
		}
	}()

	files := []string{
		filepath.Join(settings.General.GetSongsDir(), beatMap.Dir, beatMap.File),
	}

	if fPath, err := beatMap.GetRelatedFile(files2.FixName(fmt.Sprintf("%s - %s (%s).osb", beatMap.Artist, beatMap.Name, beatMap.Creator))); err == nil {
		files = append(files, fPath)
	}

	var currentSection string
	var currentSprite string
	var commands []string

	variables := make([][2]string, 0)
	hasVideo := false
	hasAudio := false

	var openFile *os.File
	defer func() {
		if openFile != nil {
			_ = openFile.Close()
		}
	}()

	for _, fS := range files {
		file, err := os.Open(fS)

		log.Println("Trying to load storyboard from: ", fS)

		if err != nil {
			log.Println(err)
			continue
		}
		openFile = file

		scanner := files2.NewScannerBuf(file, 10*1024*1024)

		for scanner.Scan() {
			line := scanner.Text()

			if strings.HasPrefix(line, "//") || strings.TrimSpace(line) == "" {
				continue
			}

			section := getSection(line)
			if section != "" {
				currentSection = section
				continue
			}

			switch currentSection {
			case "General":
				split := strings.Split(line, ":")
				if strings.TrimSpace(split[0]) == "WidescreenStoryboard" && strings.TrimSpace(split[1]) == "1" {
					storyboard.widescreen = true
				}
			case "256", "Variables":
				split := strings.Split(line, "=")

				variables = append(variables, [2]string{split[0], split[1]})
			case "32", "Events":
				if strings.ContainsRune(line, '$') {
					for _, v := range variables {
						line = strings.Replace(line, v[0], v[1], -1)
					}
				}

				if strings.HasPrefix(line, "Sample") || strings.HasPrefix(line, "5") {
					spl := strings.Split(line, ",")

					startTime, _ := strconv.ParseFloat(spl[1], 64)

					volume := 100.0
					if len(spl) > 4 {
						volume, _ = strconv.ParseFloat(spl[4], 64)
					}

					sample := strings.TrimSpace(strings.ReplaceAll(spl[3], `"`, ""))

					if filepath.Ext(sample) == "" {
						sample += ".wav"
					}

					sbSprite := sprite.NewAudioSprite(storyboard.getSample(sample), startTime, volume/100)

					storyboard.addSpriteToLayer(spl[2], sbSprite)

					hasAudio = true
				} else if settings.Playfield.Background.LoadVideos && (strings.HasPrefix(line, "Video") || strings.HasPrefix(line, "1")) {
					spl := strings.Split(line, ",")

					fPath, err2 := beatMap.GetRelatedFile(strings.TrimSpace(strings.ReplaceAll(spl[2], `"`, "")))
					if err2 != nil {
						continue
					}

					video := video2.NewVideo(fPath, -1, vector.NewVec2d(320, 240), vector.Centre)

					if video == nil {
						continue
					}

					video.SetScaleV(vector.NewVec2d(1, 1).Scl(480.0 / float64(video.Texture.Height)))

					offset, _ := strconv.ParseFloat(spl[1], 64)
					video.SetStartTime(offset)
					video.ShowForever(false)

					video.AddTransform(animation.NewSingleTransform(animation.Fade, easing.Linear, video.GetStartTime(), video.GetStartTime()+1000, 0, 1))
					video.AddTransform(animation.NewSingleTransform(animation.Fade, easing.Linear, video.GetEndTime()-1000, video.GetEndTime(), 1, 0))

					video.ResetValuesToTransforms()

					storyboard.background.Add(video)

					storyboard.videos = append(storyboard.videos, video)

					hasVideo = true
				} else if settings.Playfield.Background.LoadStoryboards {
					if strings.HasPrefix(line, "Sprite") || strings.HasPrefix(line, "4") || strings.HasPrefix(line, "Animation") || strings.HasPrefix(line, "6") {
						if currentSprite != "" {
							storyboard.loadSprite(currentSprite, commands)
						}

						currentSprite = line
						commands = make([]string, 0)
					} else if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "_") {
						commands = append(commands, line)
					}
				}
			}
		}

		if currentSprite != "" {
			storyboard.loadSprite(currentSprite, commands)
		}

		file.Close()
		openFile = nil
	}

	storyboard.hasVisuals = storyboard.numSprites > 0 || hasVideo

	if storyboard.numSprites == 0 {
		if storyboard.atlas != nil {
			storyboard.atlas.Dispose()
		}

		if !hasVideo && !hasAudio {
			return nil
		} else if !storyboard.widescreen {
			storyboard.widescreen = true
		}
	}

	if normBg := normalizeStoryboardPath(beatMap.Bg); normBg != "" {
		for k := range storyboard.textures {
			if strings.EqualFold(normalizeStoryboardPath(k), normBg) {
				storyboard.bgFileUsed = true
				break
			}
		}
	}

	log.Println("Storyboard loaded")

	storyboard.currentTime.Store(math.Float64bits(-1000000))
	storyboard.limiter = frame.NewLimiter(1000)
	storyboard.counter = frame.NewCounter()

	success = true
	return storyboard
}

func (storyboard *Storyboard) loadSprite(currentSprite string, commands []string) {
	spl := strings.Split(currentSprite, ",")

	origin := parseOrigin(spl[2])

	x, _ := strconv.ParseFloat(spl[4], 64)
	y, _ := strconv.ParseFloat(spl[5], 64)

	pos := vector.NewVec2d(x, y)

	image := strings.TrimSpace(strings.ReplaceAll(spl[3], `"`, ""))

	if filepath.Ext(image) == "" {
		image += ".png"
	}

	textures := make([]*texture.TextureRegion, 0)
	frameDelay := 0.0
	loopForever := true

	if spl[0] == "Animation" || spl[0] == "6" {
		frames, _ := strconv.ParseInt(spl[6], 10, 32)
		frameDelay, _ = strconv.ParseFloat(spl[7], 64)

		if len(spl) > 8 && spl[8] == "LoopOnce" {
			loopForever = false
		}

		extension := filepath.Ext(image)
		baseFile := strings.TrimSuffix(image, extension)

		for i := 0; i < int(frames); i++ {
			if tex := storyboard.getTexture(baseFile + strconv.Itoa(i) + extension); tex != nil {
				textures = append(textures, tex)
			}
		}
	} else {
		if tex := storyboard.getTexture(image); tex != nil {
			textures = append(textures, tex)
		}
	}

	storyboard.zIndex++

	if len(textures) != 0 {
		sbSprite := sprite.NewAnimation(textures, frameDelay, loopForever, float64(storyboard.zIndex), pos, origin)

		transforms := parseCommands(commands)

		sbSprite.ShowForever(false)
		sbSprite.AddTransforms(transforms)
		sbSprite.AdjustTimesToTransformations()
		sbSprite.ResetValuesToTransforms()

		storyboard.addSpriteToLayer(spl[1], sbSprite)

		storyboard.numSprites++
	}
}

func (storyboard *Storyboard) addSpriteToLayer(layer string, sbSprite sprite.ISprite) {
	switch layer {
	case "0", "Background":
		storyboard.background.Add(sbSprite)
	case "2", "Pass":
		storyboard.pass.Add(sbSprite)
	case "3", "Foreground":
		storyboard.foreground.Add(sbSprite)
	case "4", "Overlay":
		storyboard.overlay.Add(sbSprite)
	}
}

func (storyboard *Storyboard) getTexture(image string) *texture.TextureRegion {
	var texture1 *texture.TextureRegion

	if texture1 = storyboard.textures[image]; texture1 == nil {
		if texture1 = skin.GetTexture(strings.TrimSuffix(image, filepath.Ext(image))); texture1 != nil {
			storyboard.textures[image] = texture1
		} else {
			path, err := storyboard.beatMap.GetRelatedFile(image)
			if err != nil {
				log.Println("File:", image, "does not exist!")
				return texture1
			}

			img, err := texture.NewPixmapFileString(path)

			if err == nil {

				if img.Width > 512 || img.Height > 512 {
					tex := texture.NewTextureSingle(img.Width, img.Height, 0)
					tex.Bind(0)
					tex.SetData(0, 0, img.Width, img.Height, img.Data)
					rg := tex.GetRegion()
					texture1 = &rg
				} else {
					if storyboard.atlas == nil {
						storyboard.atlas = texture.NewTextureAtlas(4096, 0)
						storyboard.atlas.Bind(17)
					}

					texture1 = storyboard.atlas.AddTexture(image, img.Width, img.Height, img.Data)
				}

				img.Dispose()

				storyboard.textures[image] = texture1
			} else {
				log.Println(err)
			}
		}
	}

	return texture1
}

func (storyboard *Storyboard) getSample(sample string) (bassSample *bass.Sample) {
	if bassSample = storyboard.samples[sample]; bassSample == nil {
		path, err := storyboard.beatMap.GetRelatedFile(sample)
		if err != nil {
			log.Println("File:", sample, "does not exist!")
			return
		}

		bassSample = bass.NewSample(path)
	}

	return
}

func (storyboard *Storyboard) StartThread() {
	storyboard.threadMu.Lock()
	if storyboard.disposed || storyboard.threadDone != nil {
		storyboard.threadMu.Unlock()
		return
	}

	stopCh := make(chan struct{})
	done := make(chan struct{})
	storyboard.threadStop = stopCh
	storyboard.threadDone = done
	storyboard.running.Store(true)
	storyboard.threadMu.Unlock()

	goroutines.RunOS(func() {
		defer func() {
			storyboard.threadMu.Lock()
			if storyboard.threadDone == done {
				storyboard.threadDone = nil
				storyboard.threadStop = nil
				storyboard.running.Store(false)
			}
			storyboard.threadMu.Unlock()
			close(done)
		}()

		lastTime := qpc.GetMilliTimeF()

		for {
			select {
			case <-stopCh:
				return
			default:
			}

			timeNow := qpc.GetMilliTimeF()
			storyboard.counter.PutSample(timeNow - lastTime)
			lastTime = timeNow

			storyboard.Update(math.Float64frombits(storyboard.currentTime.Load()))

			storyboard.limiter.Sync()
		}
	})
}

func (storyboard *Storyboard) stopThread(timeout time.Duration) bool {
	storyboard.threadMu.Lock()
	if storyboard.threadStop != nil {
		close(storyboard.threadStop)
		storyboard.threadStop = nil
	}
	done := storyboard.threadDone
	storyboard.threadMu.Unlock()

	if done == nil {
		return true
	}

	if timeout <= 0 {
		<-done
		return true
	}

	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

func (storyboard *Storyboard) StopThread() {
	storyboard.stopThread(0)
}

func (storyboard *Storyboard) IsThreadRunning() bool {
	return storyboard.running.Load()
}

func (storyboard *Storyboard) UpdateTime(time float64) {
	storyboard.currentTime.Store(math.Float64bits(time))
}

func (storyboard *Storyboard) Dispose() {
	_ = storyboard.DisposeWithTimeout(0)
}

// DisposeWithTimeout stops videos and the storyboard thread, returning false
// if any of them did not finish within timeout (0 waits indefinitely).
func (storyboard *Storyboard) DisposeWithTimeout(timeout time.Duration) bool {
	if storyboard == nil {
		return true
	}

	allStopped := true
	var deadline time.Time
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
	}
	remaining := func() time.Duration {
		if timeout <= 0 {
			return 0
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			return time.Millisecond
		}
		return rem
	}

	storyboard.threadMu.Lock()
	storyboard.disposed = true
	if storyboard.threadStop != nil {
		close(storyboard.threadStop)
		storyboard.threadStop = nil
	}
	storyboard.threadMu.Unlock()

	// Stop videos first so any Update call blocked in VideoDecoder.GetFrame
	// unblocks immediately and cannot respawn ffmpeg.
	for _, s := range storyboard.videos {
		if vid, ok := s.(*video2.Video); ok {
			if !vid.DisposeWithTimeout(remaining()) {
				allStopped = false
			}
		}
	}

	if !storyboard.stopThread(remaining()) {
		allStopped = false
	}
	return allStopped
}

func (storyboard *Storyboard) GetFPS() float64 {
	return storyboard.counter.GetFPS()
}

func (storyboard *Storyboard) SetFPS(i int) {
	storyboard.limiter.FPS = i
}

func (storyboard *Storyboard) Update(time float64) {
	storyboard.background.Update(time)
	storyboard.pass.Update(time)
	storyboard.foreground.Update(time)
	storyboard.overlay.Update(time)

	alpha := 0.0

	for _, v := range storyboard.videos {
		if time >= v.GetStartTime() && time <= v.GetEndTime() {
			alpha = v.GetAlpha()
		}
	}

	storyboard.videoAlpha = alpha
}

func (storyboard *Storyboard) Draw(time float64, batch *batch.QuadBatch) {
	profiler.StartGroup("Storyboard.Draw", profiler.PDraw)
	batch.SetTranslation(vector.NewVec2d(-64, -48))
	storyboard.background.Draw(time, batch)
	storyboard.pass.Draw(time, batch)
	storyboard.foreground.Draw(time, batch)
	batch.SetTranslation(vector.NewVec2d(0, 0))
	profiler.EndGroup()
}

func (storyboard *Storyboard) DrawOverlay(time float64, batch *batch.QuadBatch) {
	profiler.StartGroup("Storyboard.Draw", profiler.PDraw)
	batch.SetTranslation(vector.NewVec2d(-64, -48))
	storyboard.overlay.Draw(time, batch)
	batch.SetTranslation(vector.NewVec2d(0, 0))
	profiler.EndGroup()
}

func (storyboard *Storyboard) GetRenderedSprites() int {
	return storyboard.background.GetNumRendered() + storyboard.pass.GetNumRendered() + storyboard.foreground.GetNumRendered() + storyboard.overlay.GetNumRendered()
}

func (storyboard *Storyboard) GetProcessedSprites() int {
	return storyboard.background.GetNumProcessed() + storyboard.pass.GetNumProcessed() + storyboard.foreground.GetNumProcessed() + storyboard.overlay.GetNumProcessed()
}

func (storyboard *Storyboard) GetQueueSprites() int {
	return storyboard.background.GetNumInQueue() + storyboard.pass.GetNumInQueue() + storyboard.foreground.GetNumInQueue() + storyboard.overlay.GetNumInQueue()
}

func (storyboard *Storyboard) GetTotalSprites() int {
	return storyboard.numSprites
}

func (storyboard *Storyboard) BGFileUsed() bool {
	return storyboard.bgFileUsed
}

func (storyboard *Storyboard) HasVisuals() bool {
	return storyboard.hasVisuals
}

func (storyboard *Storyboard) IsWideScreen() bool {
	return storyboard.widescreen
}

func (storyboard *Storyboard) GetVideoAlpha() float64 {
	return storyboard.videoAlpha
}
