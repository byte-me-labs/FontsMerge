package app

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/byte-me-labs/fontsmerge/internal/presets"
)

// view builds one frame of the window.
func (a *App) view(c *ui.Context) {
	th := c.Theme()
	ui.Column(c).Fill().Background(th.Background).Padding(12).Gap(10).Children(func() {
		a.toolbar(c)
		ui.Row(c).Grow(1).Gap(10).AlignItems(ui.Stretch).Children(func() {
			a.fontsPanel(c)
			a.presetsPanel(c)
		})
		a.refreshStats()
		a.summaryPanel(c)
	})

	a.missingModal(c)
	a.pickerModal(c)
	a.basePickerModal(c)
	a.previewModal(c)
	if a.alertOpen {
		ui.AlertDialog(c, &a.alertOpen, a.alertTitle, a.alertMsg, "知道了")
	}
	if a.toast != "" {
		c.Toast(a.toast)
		a.toast = ""
	}
}

func (a *App) toolbar(c *ui.Context) {
	th := c.Theme()
	ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "FontsMerge").FontSize(18).Bold()
		ui.Text(c, "从多个字体中各取所需字符，合并为一个 TrueType 字体").FontSize(12).TextColor(th.TextMuted)
		ui.Spacer(c)
		ui.PrimaryButton(c, "添加字体…").Disabled(a.busy || a.merging).OnClick(a.chooseFiles)
	})
}

// ---- left panel: font list ----

func (a *App) fontsPanel(c *ui.Context) {
	th := c.Theme()
	ui.Column(c).Width(410).FillHeight().Gap(8).Padding(10).Radius(8).Border(1, th.Border).Background(th.Surface).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, "字体列表").Bold()
			ui.Text(c, "靠前的字体优先提供字符").FontSize(11).TextColor(th.TextMuted)
			ui.Spacer(c)
			ui.Text(c, fmt.Sprintf("共 %d 个", len(a.fonts))).FontSize(11).TextColor(th.TextMuted)
		})

		a.list.Key = func(i int) any { return a.fonts[i].id }
		a.list.Selected = &a.selectedRow
		a.list.Reorder = a.reorder
		ui.List(c, &a.list, len(a.fonts), func(i int) { a.fontRow(c, i) }).Grow(1).Children(func() {
			ui.Column(c).Grow(1).Center().Gap(6).Padding(16).Children(func() {
				ui.Text(c, "还没有字体").Bold()
				ui.Text(c, "点击“添加字体…”，或把 TTF / OTF / TTC / OTC / WOFF / WOFF2 文件拖进窗口。").FontSize(11).TextColor(th.TextMuted).TextAlign(ui.Center).Wrap()
			})
		})
		// The list clears Selected when the chosen font leaves the rows;
		// choose its neighbour instead.
		if a.selectedRow < 0 && len(a.fonts) > 0 {
			row := a.rowFallback
			if row < 0 {
				row = 0
			}
			if row >= len(a.fonts) {
				row = len(a.fonts) - 1
			}
			a.selectedRow = row
			a.rowFallback = -1
		}

		ui.Text(c, "点击某个字体，在右侧为它勾选要提供的字符集；拖动行或使用 ↑ ↓ 调整顺序。").FontSize(11).TextColor(th.TextMuted).Wrap()
	})
}

func (a *App) fontRow(c *ui.Context, i int) {
	th := c.Theme()
	e := a.fonts[i]
	selected := i == a.selectedRow
	// The list paints the chosen row in the accent color, so its text
	// switches to the accent's contrasting color.
	mainColor, mutedColor := th.Text, th.TextMuted
	if selected {
		mainColor, mutedColor = th.AccentText, th.AccentText
	}
	info := e.face.Info
	ui.Column(c).Padding(8, 6).Gap(4).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, fmt.Sprintf("%d", i+1)).FontSize(11).TextColor(mutedColor).Width(18)
			ui.Text(c, info.Family).Bold().TextColor(mainColor).Grow(1).MaxLines(1).Ellipsis("…").Tooltip(info.Family)
		})
		ui.Row(c).Gap(6).AlignItems(ui.Center).PaddingStart(24).Children(func() {
			ui.Text(c, info.Subfamily).FontSize(11).TextColor(mutedColor)
			ui.Text(c, fmt.Sprintf("· %s · %d UPM · %d 字形", e.format, info.UnitsPerEm, info.NumGlyphs)).FontSize(11).TextColor(mutedColor)
		})
		ui.Row(c).Gap(6).AlignItems(ui.Center).PaddingStart(24).Children(func() {
			ui.Text(c, filepath.Base(e.path)).FontSize(11).TextColor(mutedColor).Grow(1).MaxLines(1).Ellipsis("…").Tooltip(e.path)
			ui.Text(c, fmt.Sprintf("已选 %d 个字符集", e.presetCount())).FontSize(11).TextColor(mutedColor)
		})
		ui.Row(c).Gap(4).AlignItems(ui.Center).PaddingStart(24).Children(func() {
			ui.Button(c, "↑").Tooltip("上移").Disabled(i == 0 || a.merging).OnClick(func() { a.moveFont(i, i-1) })
			ui.Button(c, "↓").Tooltip("下移").Disabled(i == len(a.fonts)-1 || a.merging).OnClick(func() { a.moveFont(i, i+1) })
			ui.Button(c, "移除").Disabled(a.merging).OnClick(func() { a.removeFont(i) })
		})
	})
}

// ---- right panel: presets for the selected font ----

func (a *App) presetsPanel(c *ui.Context) {
	th := c.Theme()
	ui.Column(c).Grow(1).FillHeight().Gap(8).Padding(10).Radius(8).Border(1, th.Border).Background(th.Surface).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, "字符集预设").Bold()
			ui.Spacer(c)
			if e := a.selected(); e != nil {
				ui.Text(c, "当前字体："+e.face.Info.Family).FontSize(11).TextColor(th.TextMuted)
			}
		})

		e := a.selected()
		if e == nil {
			ui.Column(c).Grow(1).Center().Gap(6).Padding(16).Children(func() {
				ui.Text(c, "先在左侧添加并选择一个字体").FontSize(12).TextColor(th.TextMuted)
			})
			return
		}
		ui.Scroll(c).Grow(1).Gap(3).Children(func() {
			ui.Text(c, "该字体").FontSize(11).Bold().TextColor(th.TextMuted).Padding(6, 4, 2, 0)
			a.presetRow(c, e, presets.AllID, "全部字符（该字体映射的所有字符）", e.allCount, e.allCount, &e.all)
			for _, g := range presets.Groups() {
				ui.Text(c, g).FontSize(11).Bold().TextColor(th.TextMuted).Padding(12, 4, 2, 0)
				for pi, p := range allPresets {
					if p.Group != g {
						continue
					}
					a.presetRow(c, e, p.ID, p.Name, e.cov[pi].covered, e.cov[pi].total, &e.checked[pi])
				}
			}
		})
	})
}

func (a *App) presetRow(c *ui.Context, e *fontEntry, presetID, name string, covered, total int, checked *bool) {
	th := c.Theme()
	var label string
	color := th.TextMuted
	switch {
	case covered == 0:
		label = fmt.Sprintf("未覆盖（0 / %s）", formatCount(total))
		color = th.Danger
	case covered < total:
		label = fmt.Sprintf("覆盖 %s / %s", formatCount(covered), formatCount(total))
		color = th.Warning
	default:
		label = fmt.Sprintf("覆盖 %s / %s", formatCount(covered), formatCount(total))
	}
	ui.Row(c).AlignItems(ui.Center).Gap(8).Padding(1, 4).Children(func() {
		if ui.Checkbox(c, checked, name).Grow(1).Changed() {
			a.dirty = true
		}
		ui.Text(c, label).FontSize(11).TextColor(color)
		tip := "预览该字体在此字符集中的字形"
		if covered == 0 {
			tip = "该字体未覆盖此字符集，预览将以未覆盖字符打开（基准字体或系统字体显示）"
		}
		// A compact button so each preset row stays one line tall.
		ui.Button(c, "预览").FontSize(11).Padding(2, 8).Radius(4).Disabled(total == 0 || a.merging).Tooltip(tip).OnClick(func() {
			a.openPreview(e.id, presetID, name)
		})
	})
}

// ---- bottom panel: names, summary, merge ----

func (a *App) summaryPanel(c *ui.Context) {
	th := c.Theme()
	st := a.stats
	requested := st.Requested
	ui.Column(c).Gap(8).Padding(10).Radius(8).Border(1, th.Border).Background(th.Surface).Children(func() {
		a.baseRow(c)
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "输出名称").FontSize(12).TextColor(th.TextMuted)
			before := a.family
			ui.TextInput(c, &a.family).Label("字体名称").Placeholder("合并后的字体系列名").Width(250).Disabled(a.merging)
			if a.family != before {
				a.nameEdited = true
			}
			ui.Text(c, "样式").FontSize(12).TextColor(th.TextMuted)
			beforeStyle := a.style
			ui.TextInput(c, &a.style).Label("样式名称").Placeholder("Regular").Width(110).Disabled(a.merging)
			if a.style != beforeStyle {
				a.nameEdited = true
			}
			ui.Spacer(c)
			if a.busy || a.merging {
				ui.Spinner(c)
				if a.status != "" {
					ui.Text(c, a.status).FontSize(12).TextColor(th.TextMuted)
				}
				if a.merging && a.status == "正在合并…" {
					ui.Progress(c, a.progress).Width(120)
				}
			}
			ui.PrimaryButton(c, "合并并另存为…").Disabled(a.busy || a.merging || st.Total == 0).OnClick(a.requestMerge)
		})

		ui.Row(c).Gap(14).AlignItems(ui.Center).Wrap().Children(func() {
			if st.Total == 0 && len(st.Missing) == 0 {
				ui.Text(c, "请在右侧为字体勾选要提供的字符集").FontSize(12).TextColor(th.TextMuted)
				return
			}
			ui.Text(c, fmt.Sprintf("输出字符 %s", formatCount(st.Total))).FontSize(12).Bold()
			ui.Text(c, fmt.Sprintf("字形 %s", formatCount(st.Glyphs))).FontSize(12).TextColor(th.TextMuted)
			if len(st.Missing) > 0 {
				ui.Text(c, fmt.Sprintf("缺字 %s", formatCount(len(st.Missing)))).FontSize(12).TextColor(th.Danger).Bold()
			} else {
				ui.Text(c, "无缺字").FontSize(12).TextColor(th.TextMuted)
			}
			if requested > 0 {
				ui.Text(c, "候选字符 "+formatCount(requested)).FontSize(12).TextColor(th.TextMuted)
			} else {
				ui.Text(c, "未勾选字符集，输出基准字体的全部字符").FontSize(12).TextColor(th.TextMuted)
			}
		})

		if st.Total > 0 || len(st.Missing) > 0 {
			ui.Text(c, "来源："+a.contributionsText()).FontSize(12).TextColor(th.TextMuted).Wrap()
		}

		if len(st.Missing) > 0 {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, fmt.Sprintf("列表字体与基准字体都没有的字符（%s）：", formatCount(len(st.Missing)))).FontSize(12).TextColor(th.Danger)
				ui.Text(c, missingPreview(st.Missing, 48)).FontSize(12).Selectable().Grow(1).MaxLines(1).Ellipsis("…")
				ui.Button(c, "查看全部").OnClick(func() { a.missingOpen = true })
			})
		}
	})
}

// baseRow is the "基准字体" setting: a separate font file, independent of the
// font list. Without one, the first font of the list is used.
func (a *App) baseRow(c *ui.Context) {
	th := c.Theme()
	hint := "基准字体提供输出的名称、度量、轮廓比例与 .notdef，并提供列表中未被勾选的字符集；列表勾选的字符以靠前的字体为准，其他字体的字形会按 UPM 缩放对齐"
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "基准字体").FontSize(12).TextColor(th.TextMuted).Tooltip(hint)
		if bf := a.customBase; bf != nil {
			info := bf.face.Info
			ui.Text(c, baseDisplayName(info)).Bold().MaxLines(1).Ellipsis("…").MaxWidth(260).
				Tooltip(fmt.Sprintf("%s\n%s\n%s · %d UPM · %d 字形", info.Family, bf.path, bf.format, info.UnitsPerEm, info.NumGlyphs))
			ui.Text(c, filepath.Base(bf.path)).FontSize(12).TextColor(th.TextMuted).MaxLines(1).Ellipsis("…").MaxWidth(200).Tooltip(bf.path)
			ui.Button(c, "更换…").Disabled(a.busy || a.merging).OnClick(a.chooseBaseFile)
			ui.Button(c, "清除").Disabled(a.merging).OnClick(a.clearBase)
			return
		}
		var text string
		if len(a.fonts) > 0 {
			text = fmt.Sprintf("未单独指定，使用列表第一个字体：%s", baseDisplayName(a.fonts[0].face.Info))
		} else {
			text = "未单独指定，可选择一个字体文件作为基准"
		}
		ui.Text(c, text).FontSize(12).TextColor(th.TextMuted).MaxLines(1).Ellipsis("…").MaxWidth(420).Tooltip(hint)
		ui.Button(c, "选择文件…").Disabled(a.busy || a.merging).OnClick(a.chooseBaseFile)
	})
}

func (a *App) contributionsText() string {
	st := a.stats
	parts := make([]string, 0, len(a.fonts)+1)
	for i, e := range a.fonts {
		n := 0
		if i < len(st.Contributions) {
			n = st.Contributions[i]
		}
		parts = append(parts, fmt.Sprintf("%s %s %s", circledNumber(i+1), e.face.Info.Family, formatCount(n)))
	}
	if st.BaseContribution > 0 {
		if b := a.base(); b != nil {
			parts = append(parts, fmt.Sprintf("基准字体 %s %s", b.face.Info.Family, formatCount(st.BaseContribution)))
		}
	}
	return strings.Join(parts, " · ")
}

func circledNumber(n int) string {
	if n >= 1 && n <= 20 {
		return string(rune('①' + n - 1))
	}
	return fmt.Sprintf("(%d)", n)
}

func missingPreview(missing []rune, max int) string {
	if len(missing) <= max {
		return string(missing)
	}
	return string(missing[:max]) + "…"
}

// chunkRunes splits runes into pieces of at most size runes.
func chunkRunes(rs []rune, size int) [][]rune {
	if size <= 0 || len(rs) == 0 {
		return nil
	}
	var out [][]rune
	for len(rs) > 0 {
		n := size
		if n > len(rs) {
			n = len(rs)
		}
		out = append(out, rs[:n])
		rs = rs[n:]
	}
	return out
}

// ---- overlays ----

func (a *App) missingModal(c *ui.Context) {
	if !a.missingOpen {
		return
	}
	a.refreshStats()
	th := c.Theme()
	missing := a.stats.Missing
	ui.Modal(c, &a.missingOpen, func() {
		ui.Column(c).Width(580).Gap(10).Children(func() {
			ui.Text(c, fmt.Sprintf("列表字体与基准字体都没有的字符（%s 个）", formatCount(len(missing)))).FontSize(16).Bold()
			ui.Text(c, "这些字符被所选字符集请求，但列表字体与基准字体都没有提供，因此不会写入合并结果。").FontSize(12).TextColor(th.TextMuted).Wrap()
			ui.Scroll(c).Height(300).Border(1, th.Border).Radius(6).Padding(10).Gap(4).Children(func() {
				for _, chunk := range chunkRunes(missing, 64) {
					ui.Text(c, string(chunk)).FontSize(14).Selectable()
				}
			})
			ui.Row(c).Justify(ui.End).Children(func() {
				ui.PrimaryButton(c, "关闭").OnClick(func() { a.missingOpen = false })
			})
		})
	})
}

func (a *App) pickerModal(c *ui.Context) {
	if !a.pickerOpen || a.pickerFile == nil {
		return
	}
	th := c.Theme()
	pf := a.pickerFile
	ui.Modal(c, &a.pickerOpen, func() {
		ui.Column(c).Width(600).Gap(10).Children(func() {
			ui.Text(c, "选择要添加的字体").FontSize(16).Bold()
			ui.Text(c, fmt.Sprintf("%s 是字体集合（%s），包含 %d 个字体，请勾选要加入列表的项：",
				filepath.Base(pf.path), pf.file.Format, len(pf.file.Faces))).FontSize(12).TextColor(th.TextMuted).Wrap()
			ui.Scroll(c).Height(300).Border(1, th.Border).Radius(6).Padding(10).Gap(6).Children(func() {
				for i, fi := range pf.file.Faces {
					label := fmt.Sprintf("%s %s（UPM %d，%d 字形）", fi.Family, fi.Subfamily, fi.UnitsPerEm, fi.NumGlyphs)
					ui.Checkbox(c, &pf.picked[i], label)
				}
			})
			n := 0
			for _, ok := range pf.picked {
				if ok {
					n++
				}
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				ui.Button(c, "取消").OnClick(a.cancelPicker)
				ui.PrimaryButton(c, fmt.Sprintf("添加所选（%d）", n)).Disabled(n == 0).OnClick(a.confirmPicker)
			})
		})
	})
	// Escape or a click outside dismissed the dialog: drop the queued files.
	if !a.pickerOpen && a.pickerFile != nil {
		a.cancelPicker()
	}
}

func (a *App) basePickerModal(c *ui.Context) {
	if !a.basePickerOpen || a.basePicker == nil {
		return
	}
	th := c.Theme()
	bp := a.basePicker
	ui.Modal(c, &a.basePickerOpen, func() {
		ui.Column(c).Width(600).Gap(10).Children(func() {
			ui.Text(c, "选择基准字体").FontSize(16).Bold()
			ui.Text(c, fmt.Sprintf("%s 是字体集合（%s），包含 %d 个字体，请选择要用作基准的字体：",
				filepath.Base(bp.path), bp.file.Format, len(bp.file.Faces))).FontSize(12).TextColor(th.TextMuted).Wrap()
			ui.Scroll(c).Height(300).Border(1, th.Border).Radius(6).Padding(10).Gap(6).Children(func() {
				for i, fi := range bp.file.Faces {
					label := fmt.Sprintf("%s %s（UPM %d，%d 字形）", fi.Family, fi.Subfamily, fi.UnitsPerEm, fi.NumGlyphs)
					ui.Radio(c, &bp.choice, i, label)
				}
			})
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				ui.Button(c, "取消").Disabled(a.merging).OnClick(a.cancelBasePicker)
				ui.PrimaryButton(c, "确定").Disabled(a.merging).OnClick(a.confirmBasePicker)
			})
		})
	})
	// Escape or a click outside dismissed the dialog: drop the pending file.
	if !a.basePickerOpen && a.basePicker != nil {
		a.cancelBasePicker()
	}
}
