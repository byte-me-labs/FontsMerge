package app

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/byte-me-labs/fontsmerge/internal/fontmerge"
	"github.com/byte-me-labs/fontsmerge/internal/presets"
)

// The preview grid shows at most one page of glyphs of a single font at a
// time. Each cell holds one glyph drawn from its outline, with its code point
// underneath.
const (
	previewCols     = 10
	previewRows     = 5
	previewPageSize = previewCols * previewRows
	previewCellW    = 72
	previewCellH    = 80
	previewPad      = 8
	// previewEm is the em square in pixels used for an upm-sized font.
	previewEm = 48
)

const (
	previewGridW = previewCols*previewCellW + 2*previewPad
	previewGridH = previewRows*previewCellH + 2*previewPad
)

// glyphSource says which font a previewed glyph was taken from.
type glyphSource uint8

const (
	sourceFace   glyphSource = iota // the previewed font itself
	sourceBase                      // the base font (chosen file, or the first list font)
	sourceSystem                    // an installed system font
	sourceNone                      // no font covers the character
)

// previewGlyph is one glyph ready to be drawn, in font units, with the
// vertical metrics of the face it came from.
type previewGlyph struct {
	r        rune
	source   glyphSource
	advance  float64
	contours []fontmerge.Contour
	ok       bool
	upm      float64
	asc      float64
	desc     float64
}

// previewState is the open preview dialog: which font and preset it shows,
// and the glyphs of the current page.
type previewState struct {
	face      *fontmerge.Face
	fontName  string
	title     string
	covered   []rune // characters of the preset the font maps
	missing   []rune // characters of the preset the font does not map
	uncovered bool   // show missing characters instead of covered ones
	page      int
	pages     int
	glyphs    []previewGlyph
}

// chars returns the character list of the current view.
func (st *previewState) chars() []rune {
	if st.uncovered {
		return st.missing
	}
	return st.covered
}

// openPreview opens the preview dialog for one preset of one font.
func (a *App) openPreview(entryID int, presetID, name string) {
	if a.merging {
		return
	}
	e := a.findEntry(entryID)
	if e == nil {
		return
	}
	cps, err := fontmerge.PresetCodepoints(e.face, presetID)
	if err != nil {
		a.showAlert("无法预览", err.Error())
		return
	}
	covered := make([]rune, 0, len(cps))
	var missing []rune
	for _, r := range cps {
		if e.face.Covers(r) {
			covered = append(covered, r)
		} else {
			missing = append(missing, r)
		}
	}
	if len(covered) == 0 && len(missing) == 0 {
		return
	}
	title := name
	if p, ok := presets.ByID(presetID); ok {
		title = p.Name
	} else if presetID == presets.AllID {
		title = "全部字符"
	}
	a.preview = &previewState{
		face:     e.face,
		fontName: baseDisplayName(e.face.Info),
		title:    title,
		covered:  covered,
		missing:  missing,
		// With nothing covered there is nothing to show in the covered view,
		// so start on the uncovered characters.
		uncovered: len(covered) == 0,
	}
	a.previewOpen = true
	a.setPreviewPage(0)
}

func (a *App) setPreviewPage(page int) {
	st := a.preview
	if st == nil {
		return
	}
	chars := st.chars()
	st.pages = (len(chars) + previewPageSize - 1) / previewPageSize
	if st.pages == 0 {
		st.page = 0
		st.glyphs = nil
		return
	}
	if page < 0 {
		page = 0
	}
	if page >= st.pages {
		page = st.pages - 1
	}
	st.page = page
	start := page * previewPageSize
	end := start + previewPageSize
	if end > len(chars) {
		end = len(chars)
	}
	glyphs := make([]previewGlyph, 0, end-start)
	for _, r := range chars[start:end] {
		glyphs = append(glyphs, a.previewGlyph(st, r))
	}
	st.glyphs = glyphs
}

// previewGlyph loads the glyph for r. Covered characters come from the
// previewed font; uncovered ones come from the base font when it has them and
// is not the previewed font itself, and otherwise from an installed system
// font.
func (a *App) previewGlyph(st *previewState, r rune) previewGlyph {
	g := previewGlyph{r: r, source: sourceNone}
	if !st.uncovered {
		if fillPreviewGlyph(&g, st.face, r) {
			g.source = sourceFace
		}
		return g
	}
	if base := a.base(); base != nil && base.face != st.face && fillPreviewGlyph(&g, base.face, r) {
		g.source = sourceBase
		return g
	}
	if face := a.systemFace(r); face != nil && fillPreviewGlyph(&g, face, r) {
		g.source = sourceSystem
		return g
	}
	g = previewGlyph{r: r, source: sourceNone}
	return g
}

// fillPreviewGlyph loads r's outline and metrics from face into g. It leaves
// g untouched and reports false when face has no usable glyph for r.
func fillPreviewGlyph(g *previewGlyph, face *fontmerge.Face, r rune) bool {
	gid, ok := face.GlyphIndex(r)
	if !ok {
		return false
	}
	contours, err := face.GlyphOutline(gid)
	if err != nil {
		return false
	}
	info := face.Info
	upm := float64(info.UnitsPerEm)
	if upm <= 0 {
		upm = 1000
	}
	asc := float64(info.Ascender)
	if asc <= 0 {
		asc = upm
	}
	g.advance = float64(face.Advance(gid))
	g.contours = contours
	g.upm = upm
	g.asc = asc
	g.desc = float64(info.Descender)
	g.ok = true
	return true
}

// previewSourceSummary describes where the glyphs of the current uncovered
// page come from.
func (a *App) previewSourceSummary(st *previewState) string {
	nBase, nSys, nNone := 0, 0, 0
	for _, g := range st.glyphs {
		switch g.source {
		case sourceBase:
			nBase++
		case sourceSystem:
			nSys++
		case sourceNone:
			nNone++
		}
	}
	var parts []string
	if nBase > 0 {
		name := "基准字体"
		if b := a.base(); b != nil {
			name = "基准字体 " + baseDisplayName(b.face.Info)
		}
		parts = append(parts, fmt.Sprintf("%s %s 个", name, formatCount(nBase)))
	}
	if nSys > 0 {
		parts = append(parts, fmt.Sprintf("系统字体 %s 个", formatCount(nSys)))
	}
	if nNone > 0 {
		parts = append(parts, fmt.Sprintf("无法显示 %s 个", formatCount(nNone)))
	}
	if len(parts) == 0 {
		return ""
	}
	return "本页：" + strings.Join(parts, " · ")
}

func (a *App) previewStep(delta int) {
	if a.preview == nil {
		return
	}
	a.setPreviewPage(a.preview.page + delta)
}

// closePreview drops the preview state; the modal flag is cleared separately
// by the dialog (button, Escape or a click outside).
func (a *App) closePreview() {
	a.previewOpen = false
	a.preview = nil
}

func (a *App) previewModal(c *ui.Context) {
	if !a.previewOpen || a.preview == nil {
		return
	}
	th := c.Theme()
	st := a.preview
	ui.Modal(c, &a.previewOpen, func() {
		ui.Column(c).Width(previewGridW).Gap(10).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Text(c, "预览："+st.title).FontSize(16).Bold().Grow(1).MaxLines(1).Ellipsis("…").Tooltip(st.title)
				// Switching views needs characters on both sides.
				canToggle := len(st.covered) > 0 && len(st.missing) > 0
				label := fmt.Sprintf("查看未覆盖字符（%s）", formatCount(len(st.missing)))
				if ui.Checkbox(c, &st.uncovered, label).Disabled(!canToggle).
					Tooltip("未覆盖的字符优先用基准字体显示；基准字体未设置或不包含时使用系统字体").Changed() && canToggle {
					a.setPreviewPage(0)
				}
			})
			chars := st.chars()
			info := fmt.Sprintf("仅显示该字体覆盖的 %s 个字符", formatCount(len(st.covered)))
			infoTip := info
			if st.uncovered {
				info = fmt.Sprintf("未覆盖 %s 个字符", formatCount(len(st.missing)))
				if sum := a.previewSourceSummary(st); sum != "" {
					info += " · " + sum
				}
				infoTip = info + "\n未覆盖字符优先用基准字体显示，基准字体没有时使用系统字体（强调色码位）；无法显示的字形只列出码位"
			}
			ui.Row(c).AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Text(c, "当前字体："+st.fontName).FontSize(12).TextColor(th.TextMuted).Grow(1).MaxLines(1).Ellipsis("…").Tooltip(st.fontName)
				ui.Text(c, info).FontSize(12).TextColor(th.TextMuted).MaxLines(1).Ellipsis("…").Tooltip(infoTip)
			})
			ui.Box(c).Width(previewGridW).Height(previewGridH).Border(1, th.Border).Radius(6).Draw(func(p *ui.Painter, r ui.Rect) {
				drawPreviewGrid(p, r, th, st)
			})
			ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
				pageInfo := fmt.Sprintf("共 %s 个字符", formatCount(len(chars)))
				if st.pages > 0 {
					start := st.page*previewPageSize + 1
					end := st.page*previewPageSize + len(st.glyphs)
					pageInfo = fmt.Sprintf("第 %s / %s 页（第 %s–%s 个，共 %s 个）",
						formatCount(st.page+1), formatCount(st.pages),
						formatCount(start), formatCount(end), formatCount(len(chars)))
				}
				ui.Text(c, pageInfo).FontSize(12).TextColor(th.TextMuted)
				ui.Spacer(c)
				ui.Button(c, "上一页").Disabled(st.page <= 0).OnClick(func() { a.previewStep(-1) })
				ui.Button(c, "下一页").Disabled(st.page >= st.pages-1).OnClick(func() { a.previewStep(1) })
				ui.PrimaryButton(c, "关闭").OnClick(a.closePreview)
			})
		})
	})
	// Escape or a click outside dismissed the dialog: drop the preview state.
	if !a.previewOpen && a.preview != nil {
		a.preview = nil
	}
}

func drawPreviewGrid(p *ui.Painter, r ui.Rect, th *ui.Theme, st *previewState) {
	glyphAreaH := float32(previewCellH - 20)
	for i, g := range st.glyphs {
		col, row := i%previewCols, i/previewCols
		x := r.X + previewPad + float32(col*previewCellW)
		y := r.Y + previewPad + float32(row*previewCellH)
		p.Stroke(ui.Rect{X: x, Y: y, W: previewCellW, H: previewCellH}, th.Border, 4, 1)
		scale := float64(previewEm) / g.upm
		if g.upm <= 0 {
			scale = float64(previewEm) / 1000
		}
		// Centre the em box of each cell vertically in the glyph area above
		// the code point label.
		baseline := y + glyphAreaH/2 + float32((g.asc+g.desc)/2*scale)
		if g.ok {
			if path, ok := glyphPath(g.contours, x+previewCellW/2-float32(g.advance*scale)/2, baseline, float32(scale)); ok {
				p.FillPath(path, th.Text)
			}
		}
		label := fmt.Sprintf("%04X", g.r)
		// Small text is roughly 5.4 DIPs per character; centre the label.
		lw := float32(len(label)) * 5.4
		labelColor := th.TextMuted
		switch g.source {
		case sourceSystem:
			labelColor = th.Accent
		case sourceNone:
			labelColor = th.Danger
		}
		p.Text(x+(previewCellW-lw)/2, y+previewCellH-16, label, 9, labelColor)
	}
}

// glyphPath converts a glyph's contours in font units to a fill path in
// window coordinates. (originX, baseline) is the glyph origin on the
// baseline; scale is pixels per font unit. It reports false when the glyph
// has no drawable outline.
func glyphPath(contours []fontmerge.Contour, originX, baseline, scale float32) (*ui.Path, bool) {
	var path ui.Path
	X := func(x float64) float32 { return originX + float32(x)*scale }
	Y := func(y float64) float32 { return baseline - float32(y)*scale }
	drawn := false
	for _, c := range contours {
		n := len(c)
		if n == 0 {
			continue
		}
		start := -1
		for i, pt := range c {
			if pt.On {
				start = i
				break
			}
		}
		if start < 0 {
			// All points are off-curve: start at the midpoint of the last and
			// first points and treat each control point as a quadratic curve
			// through the midpoints of its neighbours.
			sx, sy := (c[n-1].X+c[0].X)/2, (c[n-1].Y+c[0].Y)/2
			path.MoveTo(X(sx), Y(sy))
			for i := 0; i < n; i++ {
				var nx, ny float64
				if i == n-1 {
					nx, ny = sx, sy
				} else {
					nx, ny = (c[i].X+c[i+1].X)/2, (c[i].Y+c[i+1].Y)/2
				}
				path.QuadTo(X(c[i].X), Y(c[i].Y), X(nx), Y(ny))
			}
			path.Close()
			drawn = true
			continue
		}
		path.MoveTo(X(c[start].X), Y(c[start].Y))
		var offX, offY float64
		hasOff := false
		for k := 1; k <= n; k++ {
			pt := c[(start+k)%n]
			if pt.On {
				if hasOff {
					path.QuadTo(X(offX), Y(offY), X(pt.X), Y(pt.Y))
					hasOff = false
				} else {
					path.LineTo(X(pt.X), Y(pt.Y))
				}
				continue
			}
			if hasOff {
				// Two control points in a row imply an on-curve point midway
				// between them.
				path.QuadTo(X(offX), Y(offY), X((offX+pt.X)/2), Y((offY+pt.Y)/2))
			}
			offX, offY = pt.X, pt.Y
			hasOff = true
		}
		path.Close()
		drawn = true
	}
	if !drawn {
		return nil, false
	}
	return &path, true
}
