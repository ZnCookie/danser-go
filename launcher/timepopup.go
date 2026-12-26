package launcher

import (
	stdctx "context"
	"sync"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"github.com/go-gl/mathgl/mgl32"

	"github.com/wieku/danser-go/app/beatmap"
	"github.com/wieku/danser-go/app/beatmap/difficulty"
	"github.com/wieku/danser-go/app/i18n"
	"github.com/wieku/danser-go/app/rulesets/osu/performance"
	"github.com/wieku/danser-go/app/rulesets/osu/performance/api"
	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/app/states/components/overlays/play"
	"github.com/wieku/danser-go/framework/goroutines"
	"github.com/wieku/danser-go/framework/graphics/batch"
	"github.com/wieku/danser-go/framework/graphics/buffer"
	"github.com/wieku/danser-go/framework/graphics/viewport"
	"github.com/wieku/danser-go/framework/math/math32"
	"github.com/wieku/danser-go/framework/util"
)

type timePopup struct {
	*popup

	bld *builder

	graphStatus string

	timeCMap *beatmap.BeatMap
	graphMap *beatmap.BeatMap
	graphSeq uint64
	graphBg  stdctx.Context
	peaks    api.StrainPeaks
	sGraph   *play.StrainGraph

	fbo *buffer.Framebuffer

	oldScale float32

	fBatch *batch.QuadBatch

	lastStart int32
	lastEnd   int32

	ensureMaterialized func(stdctx.Context, *beatmap.BeatMap) error
	graphCancel        stdctx.CancelFunc

	loadMu     sync.Mutex
	loadActive int
	loadZero   chan struct{}
}

func (m *timePopup) open() {
	if m.graphStatus == "Failed to load" {
		m.timeCMap = nil
		m.graphMap = nil
		m.sGraph = nil
	}
	m.popup.open()
}

func (m *timePopup) beginLoad() {
	m.loadMu.Lock()
	if m.loadActive == 0 {
		m.loadZero = make(chan struct{})
	}
	m.loadActive++
	m.loadMu.Unlock()
}

func (m *timePopup) endLoad() {
	m.loadMu.Lock()
	if m.loadActive > 0 {
		m.loadActive--
		if m.loadActive == 0 && m.loadZero != nil {
			close(m.loadZero)
			m.loadZero = nil
		}
	}
	m.loadMu.Unlock()
}

func (m *timePopup) waitPendingLoads(timeout time.Duration) {
	if m == nil {
		return
	}
	var deadline time.Time
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
	}
	for {
		m.loadMu.Lock()
		waitCh := m.loadZero
		m.loadMu.Unlock()
		if waitCh == nil {
			return
		}
		if timeout <= 0 {
			<-waitCh
			continue
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			return
		}
		select {
		case <-waitCh:
		case <-time.After(rem):
			return
		}
	}
}

// cloneBeatmapForStrainGraph returns an isolated BeatMap copy for background
// object/strain calculation so concurrent Time/Offset loads never mutate the
// shared launcher BeatMap (HitObjects, Timings, stackCalcCache).
func cloneBeatmapForStrainGraph(src *beatmap.BeatMap) *beatmap.BeatMap {
	cp := beatmap.NewBeatMap()
	cp.BaseDir = src.BaseDir
	cp.Dir = src.Dir
	cp.File = src.File
	cp.Artist = src.Artist
	cp.Name = src.Name
	cp.Difficulty = src.Difficulty
	cp.Creator = src.Creator
	cp.MD5 = src.MD5
	cp.Mode = src.Mode
	cp.SliderMultiplier = src.SliderMultiplier
	cp.StackLeniency = src.StackLeniency
	cp.Version = src.Version
	cp.ARSpecified = src.ARSpecified
	if src.Diff != nil {
		cp.Diff = src.Diff.Clone()
	} else {
		cp.Diff = difficulty.NewDifficulty(5, 5, 5, 5)
	}
	cp.Timings.SliderMult = src.SliderMultiplier
	if src.Timings != nil && src.Timings.TickRate > 0 {
		cp.Timings.TickRate = src.Timings.TickRate
	}
	return cp
}

func newTimePopup(bld *builder) *timePopup {
	mP := &timePopup{
		popup:       newPopup("Time/Offset Menu", popMedium),
		bld:         bld,
		graphStatus: "No map selected",
		fBatch:      batch.NewQuadBatch(),
	}

	mP.internalDraw = mP.drawTimeMenu
	mP.setCloseListener(func() {
		mP.cancelGraphLoad()
	})

	settings.Gameplay.StrainGraph.XPosition = 0
	settings.Gameplay.StrainGraph.YPosition = 0
	settings.Gameplay.StrainGraph.Align = "TopLeft"

	settings.Gameplay.StrainGraph.FgColor = &settings.HSV{Hue: 1, Saturation: 0, Value: 1}
	settings.Gameplay.StrainGraph.BgColor = &settings.HSV{Hue: 1, Saturation: 0, Value: 0.5}

	settings.Gameplay.StrainGraph.Outline.Show = true
	settings.Gameplay.StrainGraph.Outline.Width = 3
	settings.Gameplay.StrainGraph.Outline.InnerDarkness = 0.5
	settings.Gameplay.StrainGraph.Outline.InnerOpacity = 1

	return mP
}

func (m *timePopup) cancelGraphLoad() {
	if m.graphCancel != nil {
		m.graphCancel()
		m.graphCancel = nil
	}
}

func (m *timePopup) drawTimeMenu() {
	locked := settings.Gameplay.AlwaysSkipIntro

	if locked {
		imgui.BeginGroup()
		imgui.PushItemFlag(imgui.ItemFlagsDisabled, true)
		imgui.PushStyleColorVec4(imgui.ColText, vec4(0.6, 0.6, 0.6, 1))
	}

	imgui.Checkbox(i18n.T("Skip map's beginning")+"##skipbegin", &m.bld.skip)

	if locked {
		imgui.PopStyleColor()
		imgui.PopItemFlag()
		imgui.EndGroup()

		if imgui.IsItemHovered() {
			imgui.BeginTooltip()

			imgui.TextUnformatted(i18n.T("Always skipped due to current config"))

			imgui.EndTooltip()
		}
	}

	start := &m.bld.start
	end := &m.bld.end

	imgui.TextUnformatted(i18n.T("Start time:"))
	imgui.PushFont(Font, 16)
	imgui.SetNextItemWidth(-1)
	if sliderIntSlide("##Start time", &start.value, 0, end.ogValue-1, util.FormatSeconds(int(start.value)), imgui.SliderFlagsNoInput) {
		start.changed = start.value != start.ogValue
	}
	imgui.PopFont()

	if start.value >= end.value {
		end.value = start.value + 1
	}

	imgui.TextUnformatted(i18n.T("End time:"))
	imgui.PushFont(Font, 16)
	imgui.SetNextItemWidth(-1)
	if sliderIntSlide("##End time", &end.value, 1, end.ogValue, util.FormatSeconds(int(end.value)), imgui.SliderFlagsNoInput) {
		end.changed = end.value != end.ogValue
	}
	imgui.PopFont()

	if start.value >= end.value {
		start.value = end.value - 1
	}

	m.drawStrainGraph()

	sliderIntReset(i18n.T("Audio offset"), &m.bld.offset, -300, 300, "%dms")
}

func (m *timePopup) loadStrainGraphAsync(bMap *beatmap.BeatMap) {
	m.cancelGraphLoad()
	m.sGraph = nil
	m.graphMap = nil
	m.graphSeq++

	if bMap == nil {
		m.graphStatus = "No map selected"
		return
	}

	m.graphStatus = "Loading graph..."
	baseCtx := m.graphBg
	if baseCtx == nil {
		baseCtx = stdctx.Background()
	}
	graphCtx, graphCancel := stdctx.WithCancel(baseCtx)
	m.graphCancel = graphCancel
	graphMap := cloneBeatmapForStrainGraph(bMap)
	diffCalc := performance.GetDifficultyCalculator()
	seq := m.graphSeq
	ensureMat := m.ensureMaterialized

	m.beginLoad()
	goroutines.Run(func() {
		var (
			peaks  api.StrainPeaks
			failed bool
		)
		func() {
			defer m.endLoad()
			defer func() {
				if err := recover(); err != nil { //TODO: Technically should be fixed but unexpected parsing problem won't crash whole process
					failed = true
				}
			}()

			if graphCtx.Err() != nil {
				return
			}
			if ensureMat != nil {
				if err := ensureMat(graphCtx, bMap); err != nil {
					failed = graphCtx.Err() == nil
					return
				}
			}
			if graphCtx.Err() != nil {
				return
			}

			beatmap.ParseTimingPointsAndPauses(graphMap)
			if graphCtx.Err() != nil {
				return
			}
			beatmap.ParseObjects(graphMap, true, false)
			if len(graphMap.HitObjects) == 0 {
				failed = true
				return
			}
			if graphCtx.Err() != nil {
				return
			}

			peaks = diffCalc.CalculateStrainPeaks(graphMap, graphMap.Diff)
		}()

		if graphCtx.Err() != nil {
			return
		}
		goroutines.CallNonBlockMain(func() {
			if graphCtx.Err() != nil || m.graphSeq != seq || m.timeCMap != bMap {
				return
			}
			if failed {
				m.graphStatus = "Failed to load"
				return
			}
			m.graphMap = graphMap
			m.peaks = peaks
			m.graphStatus = ""
		})
	})
}

func (m *timePopup) drawStrainGraph() {
	if m.timeCMap != m.bld.currentMap {
		m.timeCMap = m.bld.currentMap
		m.loadStrainGraphAsync(m.timeCMap)
	}

	sHeight := 70
	sWidth := int(math32.Round(imgui.ContentRegionAvail().X - imgui.CurrentStyle().ItemInnerSpacing().X - 1))

	if m.graphStatus != "" {
		pad := (float32(sHeight) - imgui.TextLineHeightWithSpacing()) / 2

		dummyExactY(pad)

		centerTable("sgraphstatus", -1, func() {
			imgui.TextUnformatted(i18n.T(m.graphStatus))
		})

		dummyExactY(pad)
	} else {
		imgui.SetCursorPos(imgui.CursorPos().Add(vec2(imgui.CurrentStyle().ItemInnerSpacing().X/2, 0)))

		settings.Gameplay.StrainGraph.Width = (float64(sWidth) / settings.Graphics.GetWidthF()) * 768 * settings.Graphics.GetAspectRatio()
		settings.Gameplay.StrainGraph.Height = (float64(sHeight) / settings.Graphics.GetHeightF()) * 768

		redraw := false

		if m.fbo == nil || m.fbo.GetWidth() != sWidth || m.fbo.GetHeight() != sHeight {
			m.fbo = buffer.NewFrame(sWidth, sHeight, false, false)
			redraw = true
		}

		if m.sGraph == nil {
			srcMap := m.graphMap
			if srcMap == nil {
				srcMap = m.timeCMap
			}
			m.sGraph = play.NewStrainGraph(srcMap, m.peaks, true, false)
			redraw = true
		}

		if redraw || m.bld.start.value != m.lastStart || m.bld.end.value != m.lastEnd {
			m.lastStart = m.bld.start.value
			m.lastEnd = m.bld.end.value

			m.sGraph.SetTimes(float64(m.lastStart*1000), float64(m.lastEnd*1000))

			// keep viewport on screen scaling
			viewport.Push(int(settings.Graphics.GetWidth()), int(settings.Graphics.GetHeight()))

			m.fbo.Bind()
			m.fbo.ClearColor(0, 0, 0, 0)

			m.fBatch.SetCamera(mgl32.Ortho2D(0, float32(768*settings.Graphics.GetAspectRatio()), 0, 768))

			m.fBatch.Begin()

			m.sGraph.Draw(m.fBatch, 1)

			m.fBatch.End()

			m.fbo.Unbind()

			viewport.Pop()
		}

		texRef := imgui.NewTextureRefTextureID(imgui.TextureID(m.fbo.Texture().GetID()))
		defer texRef.Destroy()

		imgui.Image(*texRef, vec2(float32(sWidth), float32(sHeight)))
	}
}
