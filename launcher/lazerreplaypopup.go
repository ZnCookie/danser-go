package launcher

import (
	stdctx "context"
	"strconv"
	"strings"

	"github.com/AllenDang/cimgui-go/imgui"

	"github.com/wieku/danser-go/app/beatmap"
	"github.com/wieku/danser-go/app/i18n"
	"github.com/wieku/danser-go/framework/goroutines"
)

type lazerReplayPopup struct {
	*popup
	l *launcher

	entries    []lazerReplayEntry
	filtered   []lazerReplayEntry
	rowIDs     []string
	loading    bool
	loadErr    error
	loadSeq    uint64
	loadCancel stdctx.CancelFunc

	searchStr   string
	comboOpened bool

	selecting      bool
	selectErr      error
	selectSeq      uint64
	selectCancel   stdctx.CancelFunc
	closeRequested bool
}

func newLazerReplayPopup(l *launcher) *lazerReplayPopup {
	p := &lazerReplayPopup{
		popup: newPopup("Lazer replay select", popBig),
		l:     l,
	}

	p.internalDraw = p.drawLazerReplayPopup
	p.setCloseListener(func() {
		p.cancelLoads()
		p.loadSeq++
		p.selectSeq++
		p.loading = false
		p.selecting = false
		p.closeRequested = false
	})

	return p
}

func (p *lazerReplayPopup) cancelLoads() {
	if p.loadCancel != nil {
		p.loadCancel()
		p.loadCancel = nil
	}
	if p.selectCancel != nil {
		p.selectCancel()
		p.selectCancel = nil
	}
}

func buildLazerReplayRowIDs(entries []lazerReplayEntry) []string {
	if len(entries) == 0 {
		return nil
	}
	rowIDs := make([]string, len(entries))
	usedIDs := make(map[string]bool, len(entries))
	for idx := range entries {
		base := ""
		if entries[idx].Score.ID != "" {
			base = sanitizeImGuiID(entries[idx].Score.ID)
		}
		if base == "" {
			base = "idx" + strconv.Itoa(idx)
		}
		id := base
		for n := 1; usedIDs[id]; n++ {
			id = base + "_" + strconv.Itoa(n)
		}
		usedIDs[id] = true
		rowIDs[idx] = id
	}
	return rowIDs
}

func (p *lazerReplayPopup) refreshFiltered() {
	p.filtered = filterAndSortLazerReplayEntries(p.entries, p.searchStr, launcherConfig.SortLazerReplaysBy, launcherConfig.SortLazerReplaysAscending)
	p.rowIDs = buildLazerReplayRowIDs(p.filtered)
}

// load starts an asynchronous read of the local Lazer scores and displays the
// popup while loading. It must be called on the main thread.
func (p *lazerReplayPopup) load(realmPath string) {
	p.entries = nil
	p.filtered = nil
	p.rowIDs = nil
	p.loadErr = nil
	p.selectErr = nil
	p.selecting = false
	p.closeRequested = false
	p.loading = true
	p.loadSeq++
	p.selectSeq++
	p.cancelLoads()
	seq := p.loadSeq
	loadCtx, loadCancel := stdctx.WithCancel(p.l.bgContext())
	p.loadCancel = loadCancel
	cacheRoot := p.l.lazerCacheRoot()

	goroutines.Run(func() {
		entries, err := loadLazerReplayEntriesContext(loadCtx, realmPath, cacheRoot)

		goroutines.CallNonBlockMain(func() {
			if seq != p.loadSeq || loadCtx.Err() != nil {
				return
			}

			p.loading = false
			p.entries = entries
			p.loadErr = err
			p.refreshFiltered()
		})
	})
}

// selectEntry parses the selected replay and loads Lazer beatmaps if needed off
// the main thread, then applies the selection back on the main thread.
func (p *lazerReplayPopup) selectEntry(entry lazerReplayEntry) {
	if p.selecting {
		return
	}

	if !entry.Score.Replay.Exists || entry.Score.Replay.Path == "" {
		p.selectErr = errLazerNoLocalReplay
		return
	}
	if !entry.Available() {
		p.selectErr = errLazerBeatmapUnavailable
		return
	}

	realmPath := p.l.currentLazerRealmPath()
	cacheRoot := p.l.lazerCacheRoot()
	needMaps := p.l.lazerReplaySelectionNeedsMaps(realmPath)
	var (
		mapsSnapshot []*beatmap.BeatMap
		matGen       uint64
	)
	p.l.lazerMatMu.Lock()
	matGen = p.l.lazerMatGen
	p.l.lazerMatMu.Unlock()
	if !needMaps {
		mapsSnapshot = p.l.lazerBeatmaps
	}
	p.selectSeq++
	seq := p.selectSeq
	if p.selectCancel != nil {
		p.selectCancel()
	}
	selectCtx, selectCancel := stdctx.WithCancel(p.l.bgContext())
	p.selectCancel = selectCancel
	loadSeq := p.l.lazerLoadSeq
	p.selecting = true
	p.selectErr = nil

	goroutines.RunOS(func() {
		replay, err := p.l.loadReplayFile(entry.Score.Replay.Path)
		var (
			idx             lazerBeatmapIndex
			materializedDir string
		)
		if err == nil && needMaps {
			idx, err = buildLazerBeatmaps(realmPath, cacheRoot)
		}

		if err == nil {
			md5 := replayLookupMD5(entry, replay)
			candidates := mapsSnapshot
			if needMaps {
				candidates = idx.maps
			}

			var matched *beatmap.BeatMap
			if md5 != "" {
				for _, b := range candidates {
					if strings.EqualFold(b.MD5, md5) {
						matched = b
						break
					}
				}
			}

			if matched != nil && matched.BaseDir != "" {
				var (
					src lazerSetSource
					ok  bool
				)
				if needMaps {
					src, ok = idx.sets[matched.Dir]
				} else {
					p.l.lazerMatMu.Lock()
					if !p.l.lazerMaterializedSets[matched.Dir] {
						src, ok = p.l.lazerSetSources[matched.Dir]
					}
					p.l.lazerMatMu.Unlock()
				}
				if ok {
					err = materializeLazerSet(selectCtx, src, cacheRoot)
					if err == nil {
						materializedDir = matched.Dir
					}
				}
			}
		}

		goroutines.CallNonBlockMain(func() {
			if seq != p.selectSeq || selectCtx.Err() != nil {
				return
			}

			p.selecting = false
			if err != nil {
				p.selectErr = err
				return
			}

			if p.l.currentLazerRealmPath() != realmPath || !p.l.mapsLoaded || loadSeq != p.l.lazerLoadSeq {
				p.selectErr = errLazerBeatmapUnavailable
				return
			}

			if needMaps {
				p.l.setLazerBeatmapIndex(realmPath, idx)
				if materializedDir != "" {
					p.l.markLazerSetMaterialized(materializedDir)
				}
			} else if materializedDir != "" {
				p.l.markLazerSetMaterializedIfGen(materializedDir, matGen)
			}

			if err := p.l.applySelectedLazerReplayMain(entry, replay); err != nil {
				p.selectErr = err
				return
			}
			if materializedDir != "" && p.l.bld.currentMap != nil && p.l.bld.currentMap.Dir == materializedDir {
				p.l.prevMap = nil
			}

			p.closeRequested = true
		})
	})
}

func (p *lazerReplayPopup) drawLazerReplayPopup() {
	if p.closeRequested {
		p.closeRequested = false
		p.opened = false
		return
	}

	imgui.PushFont(Font, 20)
	defer imgui.PopFont()

	switch {
	case p.loading:
		imgui.TextUnformatted(i18n.T("Loading Lazer replays..."))
		return
	case p.loadErr != nil:
		imgui.PushStyleColorVec4(imgui.ColText, vec4(1, 0.4, 0.4, 1))
		imgui.PushTextWrapPos()
		imgui.TextUnformatted(i18n.Tf("Failed to load Lazer replays: %s", p.loadErr))
		imgui.PopTextWrapPos()
		imgui.PopStyleColor()
		return
	case len(p.entries) == 0:
		imgui.TextUnformatted(i18n.T("No local Lazer replays found"))
		return
	}

	if p.selectErr != nil {
		imgui.PushStyleColorVec4(imgui.ColText, vec4(1, 0.4, 0.4, 1))
		imgui.PushTextWrapPos()
		imgui.TextUnformatted(i18n.Tf("Failed to select Lazer replay: %s", p.selectErr))
		imgui.PopTextWrapPos()
		imgui.PopStyleColor()
	}

	disabled := p.selecting
	if disabled {
		imgui.TextUnformatted(i18n.T("Selecting Lazer replay..."))
		imgui.BeginDisabled()
		defer imgui.EndDisabled()
	}

	imgui.PushFont(Font, 32)
	imgui.SetNextItemWidth(-1)
	if searchBox("##searchlazerreplay", &p.searchStr) {
		p.refreshFiltered()
	}
	if !p.comboOpened && !disabled && !imgui.IsAnyItemActive() && !imgui.IsMouseClickedBool(0) {
		imgui.SetKeyboardFocusHereV(-1)
	}
	imgui.PopFont()

	imgui.AlignTextToFramePadding()
	imgui.TextUnformatted(i18n.T("Sort by:"))
	imgui.SameLine()

	p.comboOpened = false
	imgui.SetNextItemWidth(150)
	if imgui.BeginCombo("##lazerreplaysort", launcherConfig.SortLazerReplaysBy.String()) {
		p.comboOpened = true

		for _, s := range replaySortMethods {
			if imgui.SelectableBoolV(s.String(), s == launcherConfig.SortLazerReplaysBy, 0, vzero()) && s != launcherConfig.SortLazerReplaysBy {
				launcherConfig.SortLazerReplaysBy = s
				p.refreshFiltered()
				saveLauncherConfig()
			}
		}

		imgui.EndCombo()
	}

	imgui.SameLine()

	imgui.PushFont(FontAw, 20)
	sDir := "\uF882"
	if launcherConfig.SortLazerReplaysAscending {
		sDir = "\uF15D"
	}
	if imgui.Button(sDir + "##lazerreplaysortdir") {
		launcherConfig.SortLazerReplaysAscending = !launcherConfig.SortLazerReplaysAscending
		p.refreshFiltered()
		saveLauncherConfig()
	}
	imgui.PopFont()

	if len(p.filtered) == 0 {
		imgui.TextUnformatted(i18n.T("No matching Lazer replays found"))
		return
	}

	if imgui.BeginTableV("lazer replay table", 6, imgui.TableFlagsBorders|imgui.TableFlagsScrollY, vec2(-1, imgui.ContentRegionAvail().Y), -1) {
		imgui.TableSetupScrollFreeze(0, 1)

		imgui.TableSetupColumnV(i18n.T("Player"), imgui.TableColumnFlagsWidthFixed|imgui.TableColumnFlagsNoSort, 0, imgui.ID(0))
		imgui.TableSetupColumnV(i18n.T("Beatmap"), imgui.TableColumnFlagsWidthStretch|imgui.TableColumnFlagsNoSort, 0, imgui.ID(1))
		imgui.TableSetupColumnV(i18n.T("Score"), imgui.TableColumnFlagsWidthFixed|imgui.TableColumnFlagsNoSort, 0, imgui.ID(2))
		imgui.TableSetupColumnV(i18n.T("Accuracy"), imgui.TableColumnFlagsWidthFixed|imgui.TableColumnFlagsNoSort, 0, imgui.ID(3))
		imgui.TableSetupColumnV(i18n.T("Combo"), imgui.TableColumnFlagsWidthFixed|imgui.TableColumnFlagsNoSort, 0, imgui.ID(4))
		imgui.TableSetupColumnV(i18n.T("Mods"), imgui.TableColumnFlagsWidthFixed|imgui.TableColumnFlagsNoSort, 0, imgui.ID(5))

		imgui.TableHeadersRow()

		clipper := imgui.NewListClipper()
		defer clipper.Destroy()

		if len(p.rowIDs) != len(p.filtered) {
			p.rowIDs = buildLazerReplayRowIDs(p.filtered)
		}

		clipper.Begin(int32(len(p.filtered)))
		for clipper.Step() {
			for i := int(clipper.DisplayStart()); i < int(clipper.DisplayEnd()); i++ {
				e := &p.filtered[i]
				avail := e.Available()

				imgui.TableNextRow()
				imgui.TableNextColumn()

				if !avail {
					imgui.BeginDisabled()
				}

				label := sanitizeImGuiLabel(e.displayPlayer())
				if label == "" {
					label = "-"
				}
				if imgui.SelectableBoolV(label+"##lazerreplay"+p.rowIDs[i], false, imgui.SelectableFlagsSpanAllColumns, vzero()) {
					p.selectEntry(*e)
				}
				hovered := imgui.IsItemHoveredV(imgui.HoveredFlagsAllowWhenDisabled)

				textColumn(e.mapTitle())
				textColumn(e.displayScore())
				textColumn(e.displayAccuracy())
				textColumn(e.displayCombo())
				textColumn(e.displayMods())

				if !avail {
					imgui.EndDisabled()
					if hovered {
						setTooltip(i18n.T("The beatmap for this Lazer replay is not available"))
					}
				}
			}
		}

		imgui.EndTable()
	}
}
