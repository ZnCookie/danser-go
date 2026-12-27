package launcher

import (
	"strconv"

	"github.com/AllenDang/cimgui-go/imgui"

	"github.com/wieku/danser-go/app/i18n"
	"github.com/wieku/danser-go/build"
	"github.com/wieku/danser-go/framework/graphics/texture"
	"github.com/wieku/danser-go/framework/math/mutils"
	"github.com/wieku/danser-go/framework/platform"
	"github.com/wieku/danser-go/framework/platform/gcontext"
)

func drawSpeedMenu(bld *builder) {
	sliderFloatResetStep(i18n.T("Speed"), &bld.speed, 0.1, 3, 0.05, "%.2f")
	imgui.Spacing()

	sliderFloatResetStep(i18n.T("Pitch"), &bld.pitch, 0.1, 3, 0.05, "%.2f")
	imgui.Spacing()
}

func drawCDMenu(bld *builder) {
	if imgui.BeginTable("dfa", 2) {
		imgui.TableNextColumn()

		imgui.TextUnformatted(i18n.T("Mirrored cursors:"))

		imgui.TableNextColumn()

		imgui.SetNextItemWidth(imgui.TextLineHeight() * 4.5)

		if imgui.InputIntV("##mirrors", &bld.mirrors, 1, 1, 0) {
			if bld.mirrors < 1 {
				bld.mirrors = 1
			}
		}

		imgui.TableNextColumn()

		imgui.TextUnformatted(i18n.T("Tag cursors:"))

		imgui.TableNextColumn()

		imgui.SetNextItemWidth(imgui.TextLineHeight() * 4.5)

		if imgui.InputIntV("##tags", &bld.tags, 1, 1, 0) {
			if bld.tags < 1 {
				bld.tags = 1
			}
		}

		imgui.EndTable()
	}
}

func drawRecordMenu(bld *builder) {
	if imgui.BeginTable("rfa", 2) {
		imgui.TableSetupColumnV("c1rfa", imgui.TableColumnFlagsWidthFixed, 0, imgui.ID(0))
		imgui.TableSetupColumnV("c2rfa", imgui.TableColumnFlagsWidthFixed, imgui.TextLineHeight()*7, imgui.ID(1))

		imgui.TableNextColumn()

		imgui.AlignTextToFramePadding()
		imgui.TextUnformatted(i18n.T("Output name:"))

		imgui.TableNextColumn()

		imgui.SetNextItemWidth(-1)

		inputTextV("##oname", &bld.outputName, imgui.InputTextFlagsCallbackCharFilter, imguiPathFilter)

		if launcherConfig.CurrentPMode == Screenshot {
			imgui.TableNextColumn()

			imgui.AlignTextToFramePadding()
			imgui.TextUnformatted(i18n.T("Screenshot at:"))

			imgui.TableNextColumn()

			if imgui.BeginTableV("rrfa", 2, 0, vec2(-1, 0), -1) {
				imgui.TableSetupColumnV("c1rrfa", imgui.TableColumnFlagsWidthStretch, 0, imgui.ID(0))
				imgui.TableSetupColumnV("c2rrfa", imgui.TableColumnFlagsWidthFixed, imgui.CalcTextSizeV(i18n.T("s"), false, 0).X+imgui.CurrentStyle().CellPadding().X*2, imgui.ID(1))

				imgui.TableNextColumn()

				imgui.SetNextItemWidth(-1)

				valText := strconv.FormatFloat(float64(bld.ssTime), 'f', 3, 64)
				prevText := valText

				if inputText("##sstime", &valText) {
					parsed, err := strconv.ParseFloat(valText, 64)
					if err != nil {
						valText = prevText
					} else {
						parsed = mutils.Clamp(parsed, 0, float64(bld.end.ogValue))
						bld.ssTime = float32(parsed)
					}
				}

				imgui.TableNextColumn()

				imgui.AlignTextToFramePadding()
				imgui.TextUnformatted(i18n.T("s"))

				imgui.EndTable()
			}
		}

		imgui.EndTable()
	}
}

func drawAbout(dTex texture.Texture) {
	centerTable("about1", -1, func() {
		texRef := imgui.NewTextureRefTextureID(imgui.TextureID(dTex.GetID()))
		defer texRef.Destroy()

		imgui.Image(*texRef, vec2(100, 100))
	})

	centerTable("about2", -1, func() {
		imgui.TextUnformatted("danser-go " + build.VERSION)
	})

	centerTable("about3", -1, func() {
		if imgui.Button(i18n.T("Check for updates") + "##checkupdates") {
			checkForUpdates(true)
		}
	})

	imgui.Dummy(vec2(1, imgui.FrameHeight()))

	centerTable("about4.1", -1, func() {
		imgui.TextUnformatted(i18n.T("Advanced visualisation multi-tool"))
	})

	centerTable("about4.2", -1, func() {
		imgui.TextUnformatted(i18n.T("for osu!"))
	})

	imgui.Dummy(vec2(1, imgui.FrameHeight()))

	if imgui.BeginTableV("about5", 3, imgui.TableFlagsSizingStretchSame, vec2(-1, 0), -1) {
		imgui.TableNextColumn()

		centerTable("aboutgithub", -1, func() {
			if imgui.Button(i18n.T("GitHub") + "##github") {
				platform.OpenURL("https://github.com/ZnCookie/danser-go")
			}
		})

		imgui.TableNextColumn()

		centerTable("aboutdonate", -1, func() {
			if imgui.Button(i18n.T("Donate") + "##donate") {
				platform.OpenURL("https://wieku.me/donate")
			}
			if imgui.IsItemHovered() {
				setTooltip(i18n.T("Upstream author donation (Wieku)"))
			}
		})

		imgui.TableNextColumn()

		centerTable("aboutdiscord", -1, func() {
			if imgui.Button(i18n.T("Discord") + "##discord") {
				platform.OpenURL("https://wieku.me/lair")
			}
			if imgui.IsItemHovered() {
				setTooltip(i18n.T("Upstream community Discord (Wieku)"))
			}
		})

		imgui.EndTable()
	}
}

func drawLauncherConfig() {
	imgui.PushStyleVarVec2(imgui.StyleVarCellPadding, vec2(imgui.CurrentStyle().CellPadding().X, 10))

	if imgui.BeginTableV("languagetable", 2, 0, vec2(-1, 0), -1) {
		imgui.TableSetupColumnV("languagetable1", imgui.TableColumnFlagsWidthStretch, 0, imgui.ID(0))
		imgui.TableSetupColumnV("languagetable2", imgui.TableColumnFlagsWidthFixed, 200, imgui.ID(1))

		imgui.TableNextColumn()
		imgui.AlignTextToFramePadding()
		imgui.TextUnformatted(i18n.T("Language"))

		imgui.TableNextColumn()
		imgui.SetNextItemWidth(-1)

		curCode := i18n.GetConfiguredLanguage()
		if imgui.BeginCombo("##language", i18n.LanguageDisplayName(curCode)) {
			for _, opt := range i18n.AvailableLanguages() {
				if imgui.SelectableBoolV(i18n.LanguageDisplayName(opt.Code)+"##lang_"+opt.Code, curCode == opt.Code, 0, vzero()) {
					launcherConfig.Language = opt.Code
					i18n.SetLanguage(opt.Code)
					saveLauncherConfig()
					gcontext.SetTitle(i18n.Tf("danser-go %s launcher", build.VERSION))
				}
			}
			imgui.EndCombo()
		}

		imgui.EndTable()
	}

	checkboxOption(i18n.T("Check for updates on startup"), &launcherConfig.CheckForUpdates)

	checkboxOption(i18n.T("Load latest replay on startup"), &launcherConfig.LoadLatestReplay)

	checkboxOption(i18n.T("Speed up startup on slow HDDs.\nWon't detect deleted/updated\nmaps!"), &launcherConfig.SkipMapUpdate)

	checkboxOption(i18n.T("Load changes in Songs folder automatically"), &launcherConfig.AutoRefreshDB)

	checkboxOption(i18n.T("Show JSON paths in config editor"), &launcherConfig.ShowJSONPaths)

	checkboxOption(i18n.T("Show exported videos/images\nin explorer"), &launcherConfig.ShowFileAfter)

	checkboxOption(i18n.T("Preview selected maps"), &launcherConfig.PreviewSelected)

	imgui.AlignTextToFramePadding()
	imgui.TextUnformatted(i18n.T("Preview volume"))

	volume := int32(launcherConfig.PreviewVolume * 100)

	imgui.PushFont(Font, 16)

	imgui.SetNextItemWidth(-1)

	if sliderIntSlide("##previewvolume", &volume, 0, 100, "%d%%", 0) {
		launcherConfig.PreviewVolume = float64(volume) / 100
	}

	imgui.PopFont()

	imgui.PopStyleVar()
}
