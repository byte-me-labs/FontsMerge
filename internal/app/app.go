// Package app implements FontsMerge's single-window interface: an ordered list
// of fonts, the character-set presets each font contributes, and the merge.
package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/byte-me-labs/fontsmerge/internal/fontmerge"
	"github.com/byte-me-labs/fontsmerge/internal/presets"
)

// The window is laid out for three panels side by side with a summary below.
const (
	windowWidth  = 1140
	windowHeight = 780
	minWidth     = 920
	minHeight    = 640
)

// allPresets is presets.All() as a package variable to avoid repeated calls.
var allPresets = presets.All()

// coverage is how many code points of a preset a face maps to.
type coverage struct {
	covered, total int
}

// fontEntry is one font in the list.
type fontEntry struct {
	id     int
	face   *fontmerge.Face
	path   string
	format string

	all      bool // the "all characters of this font" pseudo-preset
	checked  []bool
	cov      []coverage
	allCount int
}

// selectedPresets returns the preset IDs the entry contributes, in preset
// order, with presets.AllID last.
func (e *fontEntry) selectedPresets() []string {
	var ids []string
	for i, p := range allPresets {
		if i < len(e.checked) && e.checked[i] {
			ids = append(ids, p.ID)
		}
	}
	if e.all {
		ids = append(ids, presets.AllID)
	}
	return ids
}

func (e *fontEntry) presetCount() int {
	n := 0
	for _, on := range e.checked {
		if on {
			n++
		}
	}
	if e.all {
		n++
	}
	return n
}

// pendingFile is a collection (TTC/OTC) waiting for the user to pick faces.
type pendingFile struct {
	path   string
	file   *fontmerge.File
	picked []bool
}

// baseFace is the font that supplies the output's names, metrics, scale and
// .notdef. It is either chosen on its own as a separate file (custom) or falls
// back to the first font of the list.
type baseFace struct {
	face   *fontmerge.Face
	path   string
	format string
	custom bool
}

// basePickerState is a collection (TTC/OTC) waiting for the user to choose the
// face that becomes the base font.
type basePickerState struct {
	path   string
	file   *fontmerge.File
	choice int
}

// App holds the window state. The main thread owns every field except the
// background bookkeeping; goroutines hand results back through post.
type App struct {
	win *mygo.Window

	fonts       []*fontEntry
	nextID      int
	selectedRow int
	rowFallback int       // row to select when the chosen font leaves the list
	customBase  *baseFace // separately chosen base font file; nil uses the first list font
	list        ui.ListState

	family     string
	style      string
	nameEdited bool

	dirty      bool
	statsValid bool
	stats      fontmerge.Stats

	busy     bool
	status   string
	merging  bool
	progress float64
	gen      int

	pending    []*pendingFile
	pickerOpen bool
	pickerFile *pendingFile

	basePickerOpen bool
	basePicker     *basePickerState

	previewOpen bool
	preview     *previewState
	sys         *sysFallback // installed fonts for previewing uncovered characters

	missingOpen bool
	alertOpen   bool
	alertTitle  string
	alertMsg    string
	toast       string

	// Dialog hooks; nil uses the native dialogs. Tests replace them.
	openDialog func() ([]string, error)
	saveDialog func(defaultPath string) (string, error)
	baseDialog func() (string, error)

	// Background plumbing. With a window, post runs on its main thread
	// through Window.Update; without one (tests), callbacks queue until
	// drain is called.
	pendingJobs atomic.Int32
	mu          sync.Mutex
	queue       []func()
}

// New returns an empty app.
func New() *App {
	return &App{selectedRow: -1, rowFallback: -1, dirty: true}
}

// Start creates and shows the window. Call it once MyGo is ready.
func (a *App) Start() {
	a.win = mygo.NewWindow(mygo.WindowOptions{
		Title:     "FontsMerge",
		Width:     windowWidth,
		Height:    windowHeight,
		MinWidth:  minWidth,
		MinHeight: minHeight,
		StateKey:  "main",
		Content:   ui.View(a.view),
	})
	a.win.SetIcon(iconPNG)
	a.win.OnFileDrop(func(e *mygo.FileDropEvent) {
		paths := append([]string(nil), e.Paths...)
		a.win.Update(func() { a.addPaths(paths) })
	})
}

// ---- background plumbing ----

func (a *App) post(fn func()) {
	if a.win != nil {
		a.win.Update(fn)
		return
	}
	a.mu.Lock()
	a.queue = append(a.queue, fn)
	a.mu.Unlock()
}

// drain runs the callbacks queued by post when there is no window.
func (a *App) drain() {
	for {
		a.mu.Lock()
		q := a.queue
		a.queue = nil
		a.mu.Unlock()
		if len(q) == 0 {
			return
		}
		for _, fn := range q {
			fn()
		}
	}
}

func (a *App) startJob(fn func()) {
	a.pendingJobs.Add(1)
	go func() {
		defer a.pendingJobs.Add(-1)
		fn()
	}()
}

// ---- dialogs ----

func (a *App) defaultOpenDialog() ([]string, error) {
	if a.win == nil {
		return nil, fmt.Errorf("窗口尚未创建")
	}
	return mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent: a.win,
		Title:  "添加字体",
		Filters: []mygo.FileFilter{
			{Name: "字体文件", Extensions: []string{"ttf", "otf", "ttc", "otc", "woff", "woff2"}},
			{Name: "所有文件", Extensions: []string{"*.*"}},
		},
		Multiple: true,
	})
}

func (a *App) defaultSaveDialog(defaultPath string) (string, error) {
	if a.win == nil {
		return "", fmt.Errorf("窗口尚未创建")
	}
	return mygo.Dialog.Save(mygo.SaveDialogOptions{
		Parent:      a.win,
		Title:       "另存为",
		DefaultPath: defaultPath,
		Filters: []mygo.FileFilter{
			{Name: "TrueType 字体", Extensions: []string{"ttf"}},
		},
	})
}

func (a *App) defaultBaseDialog() (string, error) {
	if a.win == nil {
		return "", fmt.Errorf("窗口尚未创建")
	}
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent: a.win,
		Title:  "选择基准字体",
		Filters: []mygo.FileFilter{
			{Name: "字体文件", Extensions: []string{"ttf", "otf", "ttc", "otc", "woff", "woff2"}},
			{Name: "所有文件", Extensions: []string{"*.*"}},
		},
	})
	if err != nil {
		return "", err
	}
	if len(paths) == 0 {
		return "", nil
	}
	return paths[0], nil
}

func (a *App) showAlert(title, msg string) {
	a.alertTitle = title
	a.alertMsg = msg
	a.alertOpen = true
}

// chooseFiles opens the system file picker in the background.
func (a *App) chooseFiles() {
	if a.busy || a.merging {
		return
	}
	dlg := a.openDialog
	if dlg == nil {
		dlg = a.defaultOpenDialog
	}
	a.startJob(func() {
		paths, err := dlg()
		a.post(func() {
			if err != nil {
				a.showAlert("无法打开文件对话框", err.Error())
				return
			}
			if len(paths) > 0 {
				a.addPaths(paths)
			}
		})
	})
}

// ---- loading fonts ----

// faceKey identifies a face within the list.
func faceKey(path string, index int) string {
	return strings.ToLower(filepath.Clean(path)) + "#" + strconv.Itoa(index)
}

func (a *App) existingKeys() map[string]bool {
	keys := make(map[string]bool, len(a.fonts))
	for _, e := range a.fonts {
		keys[faceKey(e.path, e.face.Index)] = true
	}
	return keys
}

// loadEntry parses a face and counts its coverage for every preset. It runs
// off the main thread and touches nothing but the file.
func loadEntry(f *fontmerge.File, index int) (*fontEntry, error) {
	face, err := f.Load(index)
	if err != nil {
		return nil, err
	}
	e := &fontEntry{
		face:     face,
		path:     f.Path,
		format:   f.Format,
		checked:  make([]bool, len(allPresets)),
		cov:      make([]coverage, len(allPresets)),
		allCount: len(face.Codepoints()),
	}
	for i, p := range allPresets {
		cps := p.Codepoints()
		n := 0
		for _, r := range cps {
			if face.Covers(r) {
				n++
			}
		}
		e.cov[i] = coverage{covered: n, total: len(cps)}
	}
	return e, nil
}

// addPaths reads the files, adding single-face fonts right away and queuing
// collections for the face picker. It is called on the main thread.
func (a *App) addPaths(paths []string) {
	clean := make([]string, 0, len(paths))
	seen := map[string]bool{}
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		info, err := os.Stat(p)
		if err != nil || info.IsDir() {
			continue
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			abs = p
		}
		key := strings.ToLower(filepath.Clean(abs))
		if seen[key] {
			continue
		}
		seen[key] = true
		clean = append(clean, abs)
	}
	if len(clean) == 0 {
		a.showAlert("无法添加", "没有找到可读取的字体文件。请选择 TTF、OTF、TTC、OTC、WOFF 或 WOFF2 文件。")
		return
	}

	a.gen++
	gen := a.gen
	a.busy = true
	a.status = "正在读取字体…"
	existing := a.existingKeys()
	a.startJob(func() {
		var entries []*fontEntry
		var files []*pendingFile
		var problems, dupes []string
		for _, p := range clean {
			name := filepath.Base(p)
			f, err := fontmerge.Open(p)
			if err != nil {
				problems = append(problems, name+"："+err.Error())
				continue
			}
			if len(f.Faces) == 1 {
				if existing[faceKey(p, 0)] {
					dupes = append(dupes, name)
					continue
				}
				e, err := loadEntry(f, 0)
				if err != nil {
					problems = append(problems, name+"："+err.Error())
					continue
				}
				entries = append(entries, e)
				continue
			}
			allThere := true
			for i := range f.Faces {
				if !existing[faceKey(p, i)] {
					allThere = false
					break
				}
			}
			if allThere {
				dupes = append(dupes, name)
				continue
			}
			pf := &pendingFile{path: p, file: f, picked: make([]bool, len(f.Faces))}
			// Preselect the first face that is not in the list yet.
			for i := range f.Faces {
				if !existing[faceKey(p, i)] {
					pf.picked[i] = true
					break
				}
			}
			files = append(files, pf)
		}
		a.post(func() {
			if gen != a.gen {
				return
			}
			a.busy = false
			a.status = ""
			a.appendEntries(entries)
			a.pending = append(a.pending, files...)
			if len(a.pending) > 0 && !a.pickerOpen {
				a.openNextPicker()
			}
			if len(dupes) > 0 {
				a.toast = "已在列表中，已跳过：" + strings.Join(dupes, "、")
			}
			if len(problems) > 0 {
				title := "无法添加字体"
				if len(entries) > 0 || len(files) > 0 {
					title = "部分字体无法添加"
				}
				a.showAlert(title, strings.Join(problems, "\n"))
			}
		})
	})
}

// appendEntries adds loaded entries to the list and updates defaults.
func (a *App) appendEntries(entries []*fontEntry) {
	if len(entries) == 0 {
		return
	}
	hadNone := len(a.fonts) == 0
	for _, e := range entries {
		a.nextID++
		e.id = a.nextID
		a.fonts = append(a.fonts, e)
	}
	if hadNone {
		a.selectedRow = 0
	}
	a.applyDefaultNames()
	a.dirty = true
}

// ---- the font list ----

func (a *App) findEntry(id int) *fontEntry {
	for _, e := range a.fonts {
		if e.id == id {
			return e
		}
	}
	return nil
}

// base returns the effective base font: the separately chosen base file when
// there is one, otherwise the first font of the list.
func (a *App) base() *baseFace {
	if a.customBase != nil {
		return a.customBase
	}
	if len(a.fonts) > 0 {
		e := a.fonts[0]
		return &baseFace{face: e.face, path: e.path, format: e.format}
	}
	return nil
}

// applyDefaultNames prefills the output names from the base font unless the
// user edited them.
func (a *App) applyDefaultNames() {
	if a.nameEdited {
		return
	}
	b := a.base()
	if b == nil {
		a.family = ""
		a.style = ""
		return
	}
	a.family = b.face.Info.Family + " Merged"
	a.style = b.face.Info.Subfamily
}

func (a *App) selected() *fontEntry {
	if a.selectedRow >= 0 && a.selectedRow < len(a.fonts) {
		return a.fonts[a.selectedRow]
	}
	return nil
}

// baseDisplayName is the face's family and style for the base-font setting.
func baseDisplayName(info fontmerge.FaceInfo) string {
	name := info.Family
	if sub := strings.TrimSpace(info.Subfamily); sub != "" {
		name += " " + sub
	}
	return name
}

// ---- the separate base font file ----

// chooseBaseFile opens the file dialog for the base font. The chosen file is
// independent of the font list; a collection asks which face to use.
func (a *App) chooseBaseFile() {
	if a.busy || a.merging {
		return
	}
	dlg := a.baseDialog
	if dlg == nil {
		dlg = a.defaultBaseDialog
	}
	a.gen++
	gen := a.gen
	a.busy = true
	a.status = "正在读取基准字体…"
	a.startJob(func() {
		path, err := dlg()
		if err != nil {
			a.post(func() {
				if gen != a.gen {
					return
				}
				a.busy = false
				a.status = ""
				a.showAlert("无法打开文件对话框", err.Error())
			})
			return
		}
		path = strings.TrimSpace(path)
		if path == "" {
			a.post(func() {
				if gen == a.gen {
					a.busy = false
					a.status = ""
				}
			})
			return
		}
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
		name := filepath.Base(path)
		f, err := fontmerge.Open(path)
		if err != nil {
			a.post(func() {
				if gen != a.gen {
					return
				}
				a.busy = false
				a.status = ""
				a.showAlert("无法使用基准字体", name+"："+err.Error())
			})
			return
		}
		if len(f.Faces) == 1 {
			bf, err := loadBaseFace(f, 0)
			a.post(func() {
				if gen != a.gen {
					return
				}
				a.busy = false
				a.status = ""
				if err != nil {
					a.showAlert("无法使用基准字体", name+"："+err.Error())
					return
				}
				a.setCustomBase(bf)
			})
			return
		}
		a.post(func() {
			if gen != a.gen {
				return
			}
			a.busy = false
			a.status = ""
			a.basePicker = &basePickerState{path: path, file: f}
			a.basePickerOpen = true
		})
	})
}

// loadBaseFace loads one face of a file as a separately chosen base font. It
// runs off the main thread.
func loadBaseFace(f *fontmerge.File, index int) (*baseFace, error) {
	face, err := f.Load(index)
	if err != nil {
		return nil, err
	}
	return &baseFace{face: face, path: f.Path, format: f.Format, custom: true}, nil
}

// setCustomBase makes a separately chosen file the base font.
func (a *App) setCustomBase(bf *baseFace) {
	if bf == nil {
		return
	}
	a.customBase = bf
	a.applyDefaultNames()
}

// clearBase drops the separately chosen base font; the first font of the list
// becomes the base again.
func (a *App) clearBase() {
	if a.customBase == nil || a.merging {
		return
	}
	a.customBase = nil
	a.applyDefaultNames()
}

func (a *App) cancelBasePicker() {
	if a.merging {
		return
	}
	a.basePicker = nil
	a.basePickerOpen = false
}

func (a *App) confirmBasePicker() {
	bp := a.basePicker
	if bp == nil {
		a.basePickerOpen = false
		return
	}
	if bp.choice < 0 || bp.choice >= len(bp.file.Faces) {
		return
	}
	index := bp.choice
	path, file := bp.path, bp.file
	a.basePicker = nil
	a.basePickerOpen = false

	a.gen++
	gen := a.gen
	a.busy = true
	a.status = "正在读取基准字体…"
	a.startJob(func() {
		bf, err := loadBaseFace(file, index)
		a.post(func() {
			if gen != a.gen {
				return
			}
			a.busy = false
			a.status = ""
			if err != nil {
				a.showAlert("无法使用基准字体", fmt.Sprintf("%s 第 %d 个字体：%v", filepath.Base(path), index+1, err))
				return
			}
			a.setCustomBase(bf)
		})
	})
}

func (a *App) removeFont(i int) {
	if i < 0 || i >= len(a.fonts) || a.merging {
		return
	}
	a.fonts = append(a.fonts[:i], a.fonts[i+1:]...)
	if len(a.fonts) == 0 {
		a.selectedRow = -1
		a.rowFallback = -1
		a.applyDefaultNames()
		a.dirty = true
		return
	}
	if i < a.selectedRow {
		a.selectedRow--
	} else if i == a.selectedRow {
		if a.selectedRow >= len(a.fonts) {
			a.selectedRow = len(a.fonts) - 1
		}
	}
	a.rowFallback = a.selectedRow
	a.applyDefaultNames()
	a.dirty = true
}

func (a *App) moveFont(from, to int) {
	if from < 0 || from >= len(a.fonts) || to < 0 || to >= len(a.fonts) || from == to {
		return
	}
	e := a.fonts[from]
	a.fonts = append(a.fonts[:from], a.fonts[from+1:]...)
	a.fonts = append(a.fonts[:to], append([]*fontEntry{e}, a.fonts[to:]...)...)
	a.applyDefaultNames()
	a.dirty = true
}

// reorder moves the rows chosen by drag to before row to (len for the end).
func (a *App) reorder(rows []int, to int) {
	n := len(a.fonts)
	moved := make(map[int]bool, len(rows))
	for _, r := range rows {
		if r >= 0 && r < n {
			moved[r] = true
		}
	}
	if len(moved) == 0 {
		return
	}
	toAdj := 0
	for i := 0; i < to && i < n; i++ {
		if !moved[i] {
			toAdj++
		}
	}
	var picked, rest []*fontEntry
	for i, e := range a.fonts {
		if moved[i] {
			picked = append(picked, e)
		} else {
			rest = append(rest, e)
		}
	}
	out := make([]*fontEntry, 0, n)
	out = append(out, rest[:toAdj]...)
	out = append(out, picked...)
	out = append(out, rest[toAdj:]...)
	a.fonts = out
	a.applyDefaultNames()
	a.dirty = true
}

// ---- face picker for collections ----

func (a *App) openNextPicker() {
	if len(a.pending) == 0 {
		a.pickerOpen = false
		a.pickerFile = nil
		return
	}
	a.pickerFile = a.pending[0]
	a.pickerOpen = true
}

func (a *App) cancelPicker() {
	a.pending = nil
	a.pickerOpen = false
	a.pickerFile = nil
}

func (a *App) confirmPicker() {
	pf := a.pickerFile
	if pf == nil {
		a.pickerOpen = false
		return
	}
	var idxs []int
	for i, ok := range pf.picked {
		if ok {
			idxs = append(idxs, i)
		}
	}
	a.pending = a.pending[1:]
	a.pickerOpen = false
	a.pickerFile = nil
	if len(idxs) == 0 {
		if len(a.pending) > 0 {
			a.openNextPicker()
		}
		return
	}

	a.gen++
	gen := a.gen
	a.busy = true
	a.status = "正在读取字体…"
	existing := a.existingKeys()
	path, file := pf.path, pf.file
	a.startJob(func() {
		var entries []*fontEntry
		var problems []string
		for _, idx := range idxs {
			if existing[faceKey(path, idx)] {
				continue
			}
			e, err := loadEntry(file, idx)
			if err != nil {
				problems = append(problems, fmt.Sprintf("%s 第 %d 个字体：%v", filepath.Base(path), idx+1, err))
				continue
			}
			entries = append(entries, e)
		}
		a.post(func() {
			if gen != a.gen {
				return
			}
			a.busy = false
			a.status = ""
			a.appendEntries(entries)
			if len(problems) > 0 {
				a.showAlert("部分字体无法添加", strings.Join(problems, "\n"))
			}
			if len(a.pending) > 0 && !a.pickerOpen {
				a.openNextPicker()
			}
		})
	})
}

// ---- statistics and merging ----

func (a *App) inputs() []fontmerge.Input {
	out := make([]fontmerge.Input, len(a.fonts))
	for i, e := range a.fonts {
		out[i] = fontmerge.Input{Face: e.face, Presets: e.selectedPresets()}
	}
	return out
}

// refreshStats recomputes the summary when something it depends on changed.
func (a *App) refreshStats() {
	if !a.dirty && a.statsValid {
		return
	}
	a.dirty = false
	a.statsValid = true
	if len(a.fonts) == 0 {
		a.stats = fontmerge.Stats{}
		return
	}
	var base *fontmerge.Face
	if b := a.base(); b != nil {
		base = b.face
	}
	st, err := fontmerge.Analyze(a.inputs(), base)
	if err != nil {
		a.stats = fontmerge.Stats{}
		return
	}
	a.stats = st
}

// requestMerge asks where to save and then merges in the background.
func (a *App) requestMerge() {
	if a.busy || a.merging || len(a.fonts) == 0 {
		return
	}
	a.refreshStats()
	if a.stats.Total == 0 && len(a.stats.Missing) == 0 {
		return
	}
	base := a.base()
	if base == nil {
		return
	}
	stem := strings.TrimSuffix(filepath.Base(base.path), filepath.Ext(base.path))
	def := filepath.Join(filepath.Dir(base.path), stem+"-Merged.ttf")
	dlg := a.saveDialog
	if dlg == nil {
		dlg = a.defaultSaveDialog
	}
	a.gen++
	gen := a.gen
	a.merging = true
	a.status = "请选择保存位置…"
	a.progress = 0
	a.startJob(func() {
		path, err := dlg(def)
		a.post(func() {
			if gen != a.gen {
				return
			}
			if err != nil {
				a.merging = false
				a.status = ""
				a.showAlert("无法打开保存对话框", err.Error())
				return
			}
			if strings.TrimSpace(path) == "" {
				a.merging = false
				a.status = ""
				return
			}
			if !strings.EqualFold(filepath.Ext(path), ".ttf") {
				path += ".ttf"
			}
			a.startMerge(path)
		})
	})
}

// startMerge runs the merge into path on a background goroutine. It must be
// called on the main thread.
func (a *App) startMerge(path string) {
	a.gen++
	gen := a.gen
	a.merging = true
	a.status = "正在合并…"
	a.progress = 0
	opts := fontmerge.Options{
		Inputs:     a.inputs(),
		FamilyName: strings.TrimSpace(a.family),
		StyleName:  strings.TrimSpace(a.style),
	}
	if a.customBase != nil {
		opts.Base = a.customBase.face
	}
	opts.Progress = func(done, total int) {
		if total <= 0 {
			return
		}
		p := float64(done) / float64(total)
		a.post(func() {
			if gen == a.gen {
				a.progress = p
			}
		})
	}
	a.startJob(func() {
		res, err := fontmerge.Merge(opts)
		if err == nil {
			err = os.WriteFile(path, res.Data, 0o644)
		}
		a.post(func() {
			if gen != a.gen {
				return
			}
			a.merging = false
			a.status = ""
			a.progress = 0
			if err != nil {
				a.showAlert("合并失败", err.Error())
				return
			}
			a.toast = fmt.Sprintf("已保存：%s（%d 个字符，%d 个字形）", path, res.Stats.Total, res.Stats.Glyphs)
		})
	})
}

// formatCount formats an integer with thousands separators.
func formatCount(n int) string {
	s := strconv.Itoa(n)
	if n < 0 {
		return s
	}
	if len(s) <= 3 {
		return s
	}
	var b strings.Builder
	lead := len(s) % 3
	if lead > 0 {
		b.WriteString(s[:lead])
	}
	for i := lead; i < len(s); i += 3 {
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}
