package app

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/byte-me-labs/fontsmerge/internal/fontmerge"
)

func winFont(t *testing.T, name string) string {
	t.Helper()
	p := filepath.Join(`C:\Windows\Fonts`, name)
	if _, err := os.Stat(p); err != nil {
		t.Skipf("测试字体不存在: %s", p)
	}
	return p
}

// waitIdle waits for background jobs and runs the callbacks they posted.
func waitIdle(t *testing.T, a *App) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for {
		if a.pendingJobs.Load() == 0 {
			a.mu.Lock()
			n := len(a.queue)
			a.mu.Unlock()
			if n == 0 {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("等待后台任务超时")
		}
		a.drain()
		time.Sleep(2 * time.Millisecond)
	}
}

func newTester(a *App) *ui.Tester {
	return ui.NewTester(a.view, 1200, 1900)
}

func mustClick(t *testing.T, tt *ui.Tester, text string) {
	t.Helper()
	if err := tt.Click(text); err != nil {
		t.Fatalf("点击 %q 失败: %v（界面文本: %v）", text, err, tt.Texts())
	}
}

func TestEmptyState(t *testing.T) {
	a := New()
	tt := newTester(a)
	if !tt.HasText("还没有字体") {
		t.Error("空状态缺少提示")
	}
	if !tt.HasText("先在左侧添加并选择一个字体") {
		t.Error("右侧缺少空状态提示")
	}
	// The base-font setting stays visible before any font is added.
	if !tt.HasText("基准字体") || !tt.HasText("未单独指定，可选择一个字体文件作为基准") || !tt.HasText("选择文件…") {
		t.Errorf("空状态缺少基准字体设置: %v", tt.Texts())
	}
	// The merge button is shown but disabled: clicking it does nothing.
	_ = tt.Click("合并并另存为…")
	tt.Frame()
	if a.merging || a.alertOpen {
		t.Error("没有字体时合并按钮应禁用")
	}
}

func TestAddSelectPresetsAndStats(t *testing.T) {
	a := New()
	tt := newTester(a)
	arialPath := winFont(t, "arial.ttf")
	shsPath := winFont(t, "SourceHanSansCN-Regular.otf")

	a.addPaths([]string{arialPath, shsPath, arialPath})
	waitIdle(t, a)
	tt.Frame()

	if len(a.fonts) != 2 {
		t.Fatalf("字体数量 = %d, 期望 2", len(a.fonts))
	}
	if !tt.HasText("共 2 个") {
		t.Errorf("缺少数量文本: %v", tt.Texts())
	}
	if !tt.HasText("当前字体：Arial") {
		t.Errorf("默认应选中第一个字体: %v", tt.Texts())
	}
	if got := a.family; got != "Arial Merged" {
		t.Errorf("family = %q, 期望 %q", got, "Arial Merged")
	}
	if !tt.HasText("覆盖 95 / 95") {
		t.Errorf("基本拉丁覆盖数不正确: %v", tt.Texts())
	}
	if !tt.HasText("未覆盖（0 / 3,755）") {
		t.Error("Arial 对 GB2312 一级应为未覆盖")
	}

	// Check basic-latin for Arial. Arial is the default base, so its whole
	// character set is output: the 95 checked ASCII characters plus the rest
	// supplied by the base.
	mustClick(t, tt, "基本拉丁（ASCII）")
	tt.Frame()
	arialCps := len(a.fonts[0].face.Codepoints())
	wantBase := arialCps - 95
	if a.stats.Requested != 95 || a.stats.Contributions[0] != 95 || a.stats.BaseContribution != wantBase || a.stats.Total != arialCps {
		t.Fatalf("勾选基本拉丁后统计 = %+v, 期望 Arial 95 + 基准 %d = 总字符 %d", a.stats, wantBase, arialCps)
	}
	if !tt.HasText("输出字符 " + formatCount(arialCps)) {
		t.Errorf("摘要缺少输出字符数: %v", tt.Texts())
	}
	wantSource := fmt.Sprintf("来源：① Arial 95 · ② Source Han Sans CN 0 · 基准字体 Arial %s", formatCount(wantBase))
	if !tt.HasText(wantSource) {
		t.Errorf("来源文本不正确: 期望 %q, 实际 %v", wantSource, tt.Texts())
	}
	if !tt.HasText("无缺字") {
		t.Error("应显示无缺字")
	}

	// Switch to the second font.
	mustClick(t, tt, "Source Han Sans CN")
	tt.Frame()
	if a.selectedRow != 1 {
		t.Fatalf("selectedRow = %d, 期望 1", a.selectedRow)
	}
	if !tt.HasText("当前字体：Source Han Sans CN") {
		t.Errorf("未切换到第二个字体: %v", tt.Texts())
	}
	// Coverage now reflects the selected font: Source Han Sans covers
	// ASCII and all of GB2312 level 1, and SimSun-style hanzi count 3755.
	if !tt.HasText("覆盖 95 / 95") {
		t.Errorf("Source Han Sans 的基本拉丁覆盖应显示在右侧: %v", tt.Texts())
	}
	if !tt.HasText("覆盖 3,755 / 3,755") {
		t.Error("Source Han Sans 应完整覆盖 GB2312 一级")
	}

	mustClick(t, tt, "GB2312 一级汉字（3755 字）")
	tt.Frame()
	// The base (Arial) also supplies every Arial character that neither
	// checked preset claims.
	gbCps, _ := fontmerge.PresetCodepoints(a.fonts[1].face, "gb2312-level1")
	gbSet := make(map[rune]bool, len(gbCps))
	for _, cp := range gbCps {
		gbSet[cp] = true
	}
	wantBase = 0
	for _, cp := range a.fonts[0].face.Codepoints() {
		if cp >= 0x20 && cp <= 0x7E {
			continue // claimed by Arial's basic-latin preset
		}
		if gbSet[cp] {
			if _, ok := a.fonts[1].face.GlyphIndex(cp); ok {
				continue // claimed by Source Han Sans
			}
		}
		wantBase++
	}
	if a.stats.Contributions[0] != 95 || a.stats.Contributions[1] != 3755 || a.stats.BaseContribution != wantBase {
		t.Errorf("贡献 = %v + 基准 %d, 期望 Arial 95, Source Han Sans 3755, 基准 %d", a.stats.Contributions, a.stats.BaseContribution, wantBase)
	}
	if want := 95 + 3755 + wantBase; a.stats.Total != want {
		t.Errorf("输出字符 = %d, 期望 %d", a.stats.Total, want)
	}
	if len(a.stats.Missing) != 0 {
		t.Errorf("缺字 = %d, 期望 0", len(a.stats.Missing))
	}
	if !tt.HasText("已选 1 个字符集") {
		t.Errorf("行内预设计数未更新: %v", tt.Texts())
	}
}

func TestMissingCharactersAndModal(t *testing.T) {
	a := New()
	tt := newTester(a)
	a.addPaths([]string{winFont(t, "arial.ttf")})
	waitIdle(t, a)
	tt.Frame()

	mustClick(t, tt, "表情符号（Emoji）")
	tt.Frame()
	// The emojis are requested but nobody covers them; the output still holds
	// every Arial character supplied by the default base.
	arialCps := len(a.fonts[0].face.Codepoints())
	if a.stats.Requested != 80 || a.stats.Total != arialCps || a.stats.BaseContribution != arialCps {
		t.Errorf("统计 = %+v, 期望请求 80、基准输出 %d", a.stats, arialCps)
	}
	if len(a.stats.Missing) != 80 {
		t.Fatalf("缺字 = %d, 期望 80", len(a.stats.Missing))
	}
	if !tt.HasText("缺字 80") {
		t.Errorf("摘要缺少缺字数量: %v", tt.Texts())
	}
	if a.merging || a.alertOpen {
		t.Error("勾选字符集后不应自动开始合并")
	}
	mustClick(t, tt, "查看全部")
	tt.Frame()
	if !tt.HasText("列表字体与基准字体都没有的字符（80 个）") {
		t.Errorf("缺字弹窗未打开: %v", tt.Texts())
	}
	if !tt.HasText(string(a.stats.Missing[:64])) {
		t.Error("弹窗中缺少缺字内容")
	}
	mustClick(t, tt, "关闭")
	tt.Frame()
	if a.missingOpen {
		t.Error("缺字弹窗未关闭")
	}
}

func TestBaseFontFileReorderAndRemove(t *testing.T) {
	a := New()
	tt := newTester(a)
	arial := winFont(t, "arial.ttf")
	simkai := winFont(t, "simkai.ttf")
	shs := winFont(t, "SourceHanSansCN-Regular.otf")
	a.addPaths([]string{arial, simkai, shs})
	waitIdle(t, a)
	tt.Frame()

	// Without a separate base file, the first font of the list is the base.
	if a.customBase != nil {
		t.Fatal("未选择基准文件时 customBase 应为 nil")
	}
	if a.base().face.Info.Family != "Arial" {
		t.Fatalf("默认基准 = %q, 期望 Arial", a.base().face.Info.Family)
	}
	if a.family != "Arial Merged" {
		t.Errorf("默认 family = %q, 期望 Arial Merged", a.family)
	}
	for _, s := range tt.Texts() {
		if s == "设为基准" || s == "基准" {
			t.Errorf("字体列表中不应再有基准按钮或标记: %q", s)
		}
	}
	if !tt.HasText("基准字体") || !tt.HasText("未单独指定，使用列表第一个字体：Arial Regular") {
		t.Errorf("底部缺少独立的“基准字体”设置: %v", tt.Texts())
	}

	// Choosing a separate base file: the dialog hook returns Source Han Sans.
	a.baseDialog = func() (string, error) { return shs, nil }
	mustClick(t, tt, "选择文件…")
	waitIdle(t, a)
	tt.Frame()
	if a.customBase == nil || a.customBase.face.Info.Family != "Source Han Sans CN" {
		t.Fatalf("选择基准文件后 customBase = %+v", a.customBase)
	}
	if !a.customBase.custom {
		t.Error("单独选择的基准文件应标记为 custom")
	}
	if got, want := a.family, "Source Han Sans CN Merged"; got != want {
		t.Errorf("选择基准文件后 family = %q, 期望 %q", got, want)
	}
	if !tt.HasText("Source Han Sans CN Regular") || !tt.HasText(filepath.Base(shs)) || !tt.HasText("更换…") || !tt.HasText("清除") {
		t.Errorf("基准设置未显示所选文件: %v", tt.Texts())
	}

	// List order changes leave a separately chosen base alone.
	before := append([]int(nil), entryIDs(a)...)
	if err := tt.Click("↓"); err != nil {
		t.Fatalf("点击下移失败: %v", err)
	}
	tt.Frame()
	after := entryIDs(a)
	if before[0] != after[1] || before[1] != after[0] || before[2] != after[2] {
		t.Errorf("下移后顺序 = %v, 之前 = %v", after, before)
	}
	if a.base().face.Info.Family != "Source Han Sans CN" {
		t.Error("调整顺序后单独选择的基准文件不应改变")
	}
	a.reorder([]int{2}, 0)
	if got := entryIDs(a)[0]; got != before[2] {
		t.Errorf("拖拽重排后首行 id = %d, 期望 %d", got, before[2])
	}
	if a.base().face.Info.Family != "Source Han Sans CN" {
		t.Error("拖拽重排后单独选择的基准文件不应改变")
	}

	// Changing the base file to a collection asks which face to use.
	a.baseDialog = func() (string, error) { return winFont(t, "msyh.ttc"), nil }
	mustClick(t, tt, "更换…")
	waitIdle(t, a)
	tt.Frame()
	if !a.basePickerOpen || !tt.HasText("选择基准字体") {
		t.Fatalf("选择字体集合作为基准时应弹出选择框: %v", tt.Texts())
	}
	faces := a.basePicker.file.Faces
	if len(faces) < 2 {
		t.Fatalf("msyh.ttc 期望至少 2 个字体，实际 %d", len(faces))
	}
	second := fmt.Sprintf("%s %s（UPM %d，%d 字形）", faces[1].Family, faces[1].Subfamily, faces[1].UnitsPerEm, faces[1].NumGlyphs)
	mustClick(t, tt, second)
	tt.Frame()
	mustClick(t, tt, "确定")
	waitIdle(t, a)
	tt.Frame()
	if a.basePickerOpen || a.basePicker != nil {
		t.Error("确定后基准选择框应关闭")
	}
	if a.customBase == nil || a.customBase.face.Info.Family != faces[1].Family || a.customBase.face.Index != 1 {
		t.Fatalf("选中的集合字体未成为基准: %+v", a.customBase)
	}
	if got, want := a.family, faces[1].Family+" Merged"; got != want {
		t.Errorf("更换基准后 family = %q, 期望 %q", got, want)
	}

	// Cancelling the file dialog keeps the current base.
	a.baseDialog = func() (string, error) { return "", nil }
	mustClick(t, tt, "更换…")
	waitIdle(t, a)
	tt.Frame()
	if a.customBase == nil || a.customBase.face.Info.Family != faces[1].Family {
		t.Error("取消文件对话框后基准不应改变")
	}

	// Clearing the separate base falls back to the first list font.
	mustClick(t, tt, "清除")
	tt.Frame()
	if a.customBase != nil {
		t.Error("清除后 customBase 应为 nil")
	}
	first := a.fonts[0]
	if a.base().face != first.face {
		t.Error("清除后应以列表第一个字体为基准")
	}
	if got, want := a.family, first.face.Info.Family+" Merged"; got != want {
		t.Errorf("清除后 family = %q, 期望 %q", got, want)
	}
	if !tt.HasText("未单独指定，使用列表第一个字体：" + baseDisplayName(first.face.Info)) {
		t.Errorf("清除后未显示回退提示: %v", tt.Texts())
	}

	// A file that cannot be opened reports an error and sets no base.
	bad := filepath.Join(t.TempDir(), "bad.ttf")
	if err := os.WriteFile(bad, []byte("not a font"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.baseDialog = func() (string, error) { return bad, nil }
	mustClick(t, tt, "选择文件…")
	waitIdle(t, a)
	tt.Frame()
	if a.customBase != nil {
		t.Error("打开失败时不应设置基准")
	}
	if !a.alertOpen || a.alertTitle != "无法使用基准字体" {
		t.Errorf("打开失败应提示无法使用基准字体, alert=%v %q", a.alertOpen, a.alertTitle)
	}
	a.alertOpen = false
	tt.Frame()

	// With the base falling back to the list, removing the first font moves the
	// base to the new first font.
	oldFirst := a.fonts[0]
	a.removeFont(0)
	newBase := a.fonts[0]
	if a.base().face != newBase.face {
		t.Error("移除首个字体后应以新的第一个字体为基准")
	}
	if oldFirst == newBase {
		t.Fatal("移除后首行应变化")
	}
	if got, want := a.family, newBase.face.Info.Family+" Merged"; got != want {
		t.Errorf("移除首个字体后 family = %q, 期望 %q", got, want)
	}

	// The selected font stays valid after removal.
	a.selectedRow = len(a.fonts) - 1
	a.removeFont(len(a.fonts) - 1)
	tt.Frame()
	if a.selectedRow < 0 || a.selectedRow >= len(a.fonts) {
		t.Errorf("移除选中项后 selectedRow = %d, 字体数 %d", a.selectedRow, len(a.fonts))
	}
	// Remove the last remaining font: back to empty state.
	a.removeFont(0)
	tt.Frame()
	if len(a.fonts) != 0 || a.family != "" {
		t.Errorf("清空后 fonts=%d family=%q", len(a.fonts), a.family)
	}
	if !tt.HasText("还没有字体") {
		t.Error("清空后应显示空状态")
	}
	if !tt.HasText("未单独指定，可选择一个字体文件作为基准") {
		t.Errorf("空状态应保留基准字体设置: %v", tt.Texts())
	}
}

func entryIDs(a *App) []int {
	out := make([]int, len(a.fonts))
	for i, e := range a.fonts {
		out[i] = e.id
	}
	return out
}

func TestEditedNameSurvivesBaseChange(t *testing.T) {
	a := New()
	tt := newTester(a)
	a.addPaths([]string{winFont(t, "arial.ttf"), winFont(t, "simkai.ttf")})
	waitIdle(t, a)
	tt.Frame()

	// Edit the family name through the text input.
	mustClick(t, tt, "字体名称")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("My Custom Font")
	tt.Frame()
	if a.family != "My Custom Font" || !a.nameEdited {
		t.Fatalf("输入后 family = %q, nameEdited = %v", a.family, a.nameEdited)
	}
	// Choosing a separate base file must keep the edited name.
	a.baseDialog = func() (string, error) { return winFont(t, "simkai.ttf"), nil }
	mustClick(t, tt, "选择文件…")
	waitIdle(t, a)
	tt.Frame()
	if a.customBase == nil || a.customBase.face.Info.Family != a.fonts[1].face.Info.Family {
		t.Fatalf("未切换基准: %+v", a.customBase)
	}
	if a.family != "My Custom Font" {
		t.Errorf("切换基准后已编辑的名称被覆盖: %q", a.family)
	}
}

func TestCollectionPicker(t *testing.T) {
	a := New()
	tt := newTester(a)
	a.addPaths([]string{winFont(t, "msyh.ttc")})
	waitIdle(t, a)
	tt.Frame()
	if len(a.fonts) != 0 {
		t.Fatalf("TTC 应等待选择字体，实际已添加 %d 个", len(a.fonts))
	}
	if !a.pickerOpen || !tt.HasText("选择要添加的字体") {
		t.Fatalf("未显示集合选择弹窗: %v", tt.Texts())
	}
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), "msyh.ttc") {
		t.Errorf("弹窗未提及文件名: %v", tt.Texts())
	}
	mustClick(t, tt, "添加所选（1）")
	waitIdle(t, a)
	tt.Frame()
	if len(a.fonts) != 1 {
		t.Fatalf("确认后字体数 = %d, 期望 1", len(a.fonts))
	}
	if a.pickerOpen || a.pickerFile != nil {
		t.Error("确认后弹窗应关闭")
	}
	if !strings.Contains(strings.ToLower(a.fonts[0].face.Info.Family), "yahei") {
		t.Errorf("添加的字体 = %q", a.fonts[0].face.Info.Family)
	}
	if a.base().face != a.fonts[0].face {
		t.Error("未单独指定基准时应使用列表第一个字体")
	}
	if a.family != a.fonts[0].face.Info.Family+" Merged" {
		t.Errorf("首个字体加入后 family = %q", a.family)
	}
}

func TestCollectionPickerCancel(t *testing.T) {
	a := New()
	tt := newTester(a)
	a.addPaths([]string{winFont(t, "msyh.ttc"), winFont(t, "arial.ttf")})
	waitIdle(t, a)
	tt.Frame()
	if !a.pickerOpen {
		t.Fatal("未显示集合选择弹窗")
	}
	mustClick(t, tt, "取消")
	tt.Frame()
	waitIdle(t, a)
	tt.Frame()
	if a.pickerOpen || a.pickerFile != nil || len(a.pending) != 0 {
		t.Error("取消后应清除待选集合")
	}
	// Arial was loaded in the same batch and stays in the list.
	if len(a.fonts) != 1 || a.fonts[0].face.Info.Family != "Arial" {
		t.Errorf("取消集合后列表 = %d 个字体", len(a.fonts))
	}
}

func TestMergeSavesFile(t *testing.T) {
	a := New()
	tt := newTester(a)
	arial := winFont(t, "arial.ttf")
	shs := winFont(t, "SourceHanSansCN-Regular.otf")
	a.addPaths([]string{arial, shs})
	waitIdle(t, a)
	tt.Frame()

	// Arial: ASCII. Source Han Sans: GB2312 level 1.
	mustClick(t, tt, "基本拉丁（ASCII）")
	tt.Frame()
	mustClick(t, tt, "Source Han Sans CN")
	tt.Frame()
	mustClick(t, tt, "GB2312 一级汉字（3755 字）")
	tt.Frame()

	outPath := filepath.Join(t.TempDir(), "result.ttf")
	var gotDefault string
	a.saveDialog = func(def string) (string, error) {
		gotDefault = def
		return outPath, nil
	}
	mustClick(t, tt, "合并并另存为…")
	waitIdle(t, a)
	tt.Frame()

	wantDefault := filepath.Join(filepath.Dir(arial), "arial-Merged.ttf")
	if gotDefault != wantDefault {
		t.Errorf("默认保存路径 = %q, 期望 %q", gotDefault, wantDefault)
	}
	if a.alertOpen {
		t.Fatalf("合并出现错误弹窗: %s - %s", a.alertTitle, a.alertMsg)
	}
	if a.merging {
		t.Error("合并结束后 merging 应为 false")
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("读取合并结果: %v", err)
	}
	f, err := fontmerge.Open(outPath)
	if err != nil {
		t.Fatalf("打开合并结果: %v", err)
	}
	if f.Format != "TTF" {
		t.Errorf("输出格式 = %s", f.Format)
	}
	face, err := f.Load(0)
	if err != nil {
		t.Fatal(err)
	}
	if face.Info.Family != "Arial Merged" {
		t.Errorf("输出 family = %q", face.Info.Family)
	}
	if !face.Covers('A') || !face.Covers('~') {
		t.Error("输出缺少 ASCII 字符")
	}
	if !face.Covers('你') || !face.Covers('中') {
		t.Error("输出缺少 GB2312 一级汉字")
	}
	// Unchecked Arial characters come from the base font.
	if !face.Covers('é') {
		t.Error("输出缺少基准字体补全的未勾选字符 'é'")
	}
	expected := make(map[rune]bool)
	for _, cp := range a.fonts[0].face.Codepoints() {
		expected[cp] = true
	}
	gbCps, _ := fontmerge.PresetCodepoints(a.fonts[1].face, "gb2312-level1")
	for _, cp := range gbCps {
		if _, ok := a.fonts[1].face.GlyphIndex(cp); ok {
			expected[cp] = true
		}
	}
	if got, want := len(face.Codepoints()), len(expected); got != want {
		t.Errorf("输出字符数 = %d, 期望 %d（勾选字符 + 基准字体字符）", got, want)
	}
	if len(data) < 10000 {
		t.Errorf("文件过小: %d 字节", len(data))
	}
	// Success toast mentions the saved path.
	found := false
	for _, s := range tt.Texts() {
		if strings.Contains(s, outPath) {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("未显示保存成功的提示: %v", tt.Texts())
	}
}

func TestMergeWithSeparateBaseFile(t *testing.T) {
	a := New()
	tt := newTester(a)
	arial := winFont(t, "arial.ttf")
	simkai := winFont(t, "simkai.ttf")
	a.addPaths([]string{arial})
	waitIdle(t, a)
	tt.Frame()
	mustClick(t, tt, "基本拉丁（ASCII）")
	tt.Frame()

	// The base is a separate file that is not in the list.
	a.baseDialog = func() (string, error) { return simkai, nil }
	mustClick(t, tt, "选择文件…")
	waitIdle(t, a)
	tt.Frame()
	if len(a.fonts) != 1 || a.customBase == nil || a.customBase.path != simkai {
		t.Fatalf("基准文件选择异常: fonts=%d customBase=%+v", len(a.fonts), a.customBase)
	}
	if got, want := a.family, "KaiTi Merged"; got != want {
		t.Errorf("family = %q, 期望 %q", got, want)
	}
	// The list-source line no longer marks any list font as the base.
	if texts := strings.Join(tt.Texts(), "\n"); strings.Contains(texts, "（基准）") {
		t.Errorf("单独指定基准文件后来源行不应再标注列表字体为基准: %s", texts)
	}

	outPath := filepath.Join(t.TempDir(), "based.ttf")
	var gotDefault string
	a.saveDialog = func(def string) (string, error) {
		gotDefault = def
		return outPath, nil
	}
	mustClick(t, tt, "合并并另存为…")
	waitIdle(t, a)
	tt.Frame()
	if a.alertOpen {
		t.Fatalf("合并出现错误弹窗: %s - %s", a.alertTitle, a.alertMsg)
	}
	// The default save path follows the base file.
	if want := filepath.Join(filepath.Dir(simkai), "simkai-Merged.ttf"); gotDefault != want {
		t.Errorf("默认保存路径 = %q, 期望 %q", gotDefault, want)
	}
	f, err := fontmerge.Open(outPath)
	if err != nil {
		t.Fatalf("打开合并结果: %v", err)
	}
	face, err := f.Load(0)
	if err != nil {
		t.Fatal(err)
	}
	if face.Info.Family != "KaiTi Merged" {
		t.Errorf("输出 family = %q, 期望 KaiTi Merged", face.Info.Family)
	}
	if face.Info.UnitsPerEm != 256 {
		t.Errorf("输出 UPM = %d, 期望基准文件 KaiTi 的 256", face.Info.UnitsPerEm)
	}
	// The separate base file fills in every character the list did not claim.
	baseFace := a.customBase.face
	expected := make(map[rune]bool)
	for _, cp := range baseFace.Codepoints() {
		expected[cp] = true
	}
	for cp := rune(0x20); cp <= 0x7E; cp++ {
		expected[cp] = true
	}
	if got, want := len(face.Codepoints()), len(expected); got != want {
		t.Errorf("输出字符数 = %d, 期望 %d（95 个 ASCII + 基准文件字符）", got, want)
	}
	if a.stats.BaseContribution == 0 {
		t.Error("基准文件应补全列表未勾选的字符")
	}
	if !face.Covers('A') || !face.Covers('~') {
		t.Error("输出缺少 ASCII 字符")
	}
	if !face.Covers('你') {
		t.Error("输出缺少由基准文件补全的汉字 '你'")
	}
}

func TestMergeDialogCancel(t *testing.T) {
	a := New()
	tt := newTester(a)
	a.addPaths([]string{winFont(t, "arial.ttf")})
	waitIdle(t, a)
	tt.Frame()
	mustClick(t, tt, "基本拉丁（ASCII）")
	tt.Frame()

	a.saveDialog = func(def string) (string, error) { return "", nil }
	mustClick(t, tt, "合并并另存为…")
	waitIdle(t, a)
	tt.Frame()
	if a.merging || a.alertOpen {
		t.Errorf("取消保存后 merging=%v alertOpen=%v", a.merging, a.alertOpen)
	}
}

func TestMergeAddsTTFExtension(t *testing.T) {
	a := New()
	tt := newTester(a)
	a.addPaths([]string{winFont(t, "arial.ttf")})
	waitIdle(t, a)
	tt.Frame()
	mustClick(t, tt, "基本拉丁（ASCII）")
	tt.Frame()

	base := filepath.Join(t.TempDir(), "noext")
	a.saveDialog = func(def string) (string, error) { return base, nil }
	mustClick(t, tt, "合并并另存为…")
	waitIdle(t, a)
	tt.Frame()
	if _, err := os.Stat(base + ".ttf"); err != nil {
		t.Errorf("未自动补全 .ttf 扩展名: %v", err)
	}
}

func TestDragDropAddsFiles(t *testing.T) {
	a := New()
	tt := newTester(a)
	// A non-font and a real font: the real one is added, the other reported.
	bad := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(bad, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.addPaths([]string{bad, winFont(t, "arial.ttf")})
	waitIdle(t, a)
	tt.Frame()
	if len(a.fonts) != 1 {
		t.Fatalf("字体数 = %d, 期望 1", len(a.fonts))
	}
	if !a.alertOpen {
		t.Error("无效文件应弹出错误提示")
	}
	if !strings.Contains(a.alertMsg, "notes.txt") {
		t.Errorf("错误信息未提及文件: %q", a.alertMsg)
	}
}

func TestFormatCount(t *testing.T) {
	cases := map[int]string{0: "0", 95: "95", 999: "999", 1000: "1,000", 3755: "3,755", 20992: "20,992", 1234567: "1,234,567"}
	for n, want := range cases {
		if got := formatCount(n); got != want {
			t.Errorf("formatCount(%d) = %q, 期望 %q", n, got, want)
		}
	}
}

func TestChunkRunes(t *testing.T) {
	rs := []rune("abcdefg")
	got := chunkRunes(rs, 3)
	if len(got) != 3 || string(got[0]) != "abc" || string(got[1]) != "def" || string(got[2]) != "g" {
		t.Errorf("chunkRunes = %q", got)
	}
	if chunkRunes(nil, 3) != nil {
		t.Error("空切片应返回 nil")
	}
}

// TestScreenshot renders the window to a PNG when FONTSMERGE_SCREENSHOT names an
// output file, for checking the layout by eye.
func TestPreviewModal(t *testing.T) {
	a := New()
	tt := newTester(a)
	a.addPaths([]string{winFont(t, "arial.ttf"), winFont(t, "SourceHanSansCN-Regular.otf")})
	waitIdle(t, a)
	tt.Frame()

	// The first "预览" button belongs to the "该字体" row: all characters.
	mustClick(t, tt, "预览")
	tt.Frame()
	if !a.previewOpen || a.preview == nil {
		t.Fatalf("预览弹窗未打开: %v", tt.Texts())
	}
	st := a.preview
	if st.face != a.fonts[0].face {
		t.Fatal("应预览当前选中的字体")
	}
	if st.title != "全部字符" {
		t.Errorf("标题 = %q, 期望 %q", st.title, "全部字符")
	}
	if len(st.covered) != a.fonts[0].allCount {
		t.Errorf("预览字符数 = %d, 期望 %d", len(st.covered), a.fonts[0].allCount)
	}
	wantPages := (len(st.covered) + previewPageSize - 1) / previewPageSize
	if st.page != 0 || st.pages != wantPages {
		t.Errorf("页码 = %d / %d, 期望 0 / %d", st.page, st.pages, wantPages)
	}
	if len(st.glyphs) != previewPageSize {
		t.Errorf("第一页字形数 = %d, 期望 %d", len(st.glyphs), previewPageSize)
	}
	if !tt.HasText("预览：全部字符") {
		t.Errorf("缺少弹窗标题: %v", tt.Texts())
	}
	if !tt.HasText("当前字体：Arial Regular") {
		t.Errorf("缺少当前字体说明: %v", tt.Texts())
	}
	if !tt.HasText(fmt.Sprintf("第 1 / %s 页（第 1–%s 个，共 %s 个）",
		formatCount(wantPages), formatCount(previewPageSize), formatCount(len(st.covered)))) {
		t.Errorf("缺少页码文本: %v", tt.Texts())
	}
	foundA := false
	for _, g := range st.glyphs {
		if g.r == 'A' {
			foundA = true
			if !g.ok || len(g.contours) == 0 || g.advance <= 0 {
				t.Errorf("字形 A 无效: ok=%v 轮廓=%d advance=%v", g.ok, len(g.contours), g.advance)
			}
		}
	}
	if !foundA {
		t.Error("第一页应包含字形 A")
	}

	mustClick(t, tt, "下一页")
	tt.Frame()
	if a.preview.page != 1 {
		t.Fatalf("翻页后 page = %d, 期望 1", a.preview.page)
	}
	if len(a.preview.glyphs) != previewPageSize {
		t.Errorf("第二页字形数 = %d, 期望 %d", len(a.preview.glyphs), previewPageSize)
	}

	// The last page may be shorter; paging past the end stays on the last page.
	a.setPreviewPage(a.preview.pages + 5)
	tt.Frame()
	last := a.preview.pages - 1
	if a.preview.page != last {
		t.Errorf("末页 page = %d, 期望 %d", a.preview.page, last)
	}
	wantLast := len(a.preview.covered) - last*previewPageSize
	if len(a.preview.glyphs) != wantLast {
		t.Errorf("末页字形数 = %d, 期望 %d", len(a.preview.glyphs), wantLast)
	}
	if !tt.HasText(fmt.Sprintf("第 %s / %s 页", formatCount(a.preview.pages), formatCount(a.preview.pages))) {
		t.Errorf("缺少末页页码: %v", tt.Texts())
	}
	// "下一页" is disabled on the last page.
	mustClick(t, tt, "下一页")
	tt.Frame()
	if a.preview.page != last {
		t.Errorf("在末页点击下一页不应翻页: page = %d", a.preview.page)
	}

	mustClick(t, tt, "上一页")
	tt.Frame()
	if a.preview.page != last-1 {
		t.Errorf("上一页后 page = %d, 期望 %d", a.preview.page, last-1)
	}

	mustClick(t, tt, "关闭")
	tt.Frame()
	if a.previewOpen || a.preview != nil {
		t.Error("预览弹窗未关闭")
	}
	if tt.HasText("预览：") {
		t.Errorf("关闭后仍显示预览内容: %v", tt.Texts())
	}
}

func TestPreviewEscapeAndUncovered(t *testing.T) {
	a := New()
	tt := newTester(a)
	a.addPaths([]string{winFont(t, "arial.ttf"), winFont(t, "SourceHanSansCN-Regular.otf")})
	waitIdle(t, a)
	tt.Frame()
	tt.Frame()

	arial, shs := a.fonts[0], a.fonts[1]
	// Unknown preset IDs are reported; unknown entries do nothing.
	a.openPreview(arial.id, "no-such-preset", "x")
	if !a.alertOpen || a.alertTitle != "无法预览" {
		t.Errorf("未知预设应弹出错误提示: alertOpen=%v title=%q", a.alertOpen, a.alertTitle)
	}
	a.alertOpen = false
	a.openPreview(9999, "basic-latin", "基本拉丁（ASCII）")
	tt.Frame()
	if a.previewOpen || a.preview != nil {
		t.Error("无效的预设或字体不应打开预览")
	}

	// A CFF (OTF) font previews with outlines too.
	a.openPreview(shs.id, "basic-latin", "基本拉丁（ASCII）")
	tt.Frame()
	if !a.previewOpen || a.preview == nil {
		t.Fatal("CFF 字体预览未打开")
	}
	if a.preview.title != "基本拉丁（ASCII）" {
		t.Errorf("标题 = %q", a.preview.title)
	}
	if len(a.preview.covered) != 95 {
		t.Errorf("预览字符数 = %d, 期望 95", len(a.preview.covered))
	}
	if a.preview.pages != 2 || len(a.preview.glyphs) != previewPageSize {
		t.Errorf("CFF 分页 = %d 页，首页 %d 个字形", a.preview.pages, len(a.preview.glyphs))
	}
	foundA := false
	for _, g := range a.preview.glyphs {
		if g.r == 'A' {
			foundA = true
			if !g.ok || len(g.contours) == 0 {
				t.Errorf("CFF 字形 A 无效: ok=%v 轮廓=%d", g.ok, len(g.contours))
			}
		}
	}
	if !foundA {
		t.Error("CFF 预览首页应包含字形 A")
	}

	// Escape dismisses the dialog and drops the state.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.previewOpen || a.preview != nil {
		t.Error("按 Esc 后应关闭预览")
	}
}

func TestPreviewUncoveredCharacters(t *testing.T) {
	a := New()
	tt := newTester(a)
	a.addPaths([]string{winFont(t, "arial.ttf"), winFont(t, "SourceHanSansCN-Regular.otf")})
	waitIdle(t, a)
	tt.Frame()
	tt.Frame()

	arial, shs := a.fonts[0], a.fonts[1]

	// Arial covers none of GB2312 level 1: the preview opens straight on the
	// uncovered characters. Without a separate base file the base is Arial
	// itself, which lacks them, so system fonts fill in.
	a.openPreview(arial.id, "gb2312-level1", "GB2312 一级汉字（3755 字）")
	tt.Frame()
	st := a.preview
	if !a.previewOpen || st == nil {
		t.Fatal("未覆盖字符集的预览应打开")
	}
	if !st.uncovered {
		t.Error("没有已覆盖字符时应直接显示未覆盖字符")
	}
	if len(st.covered) != 0 || len(st.missing) != 3755 {
		t.Fatalf("已覆盖/未覆盖 = %d/%d, 期望 0/3755", len(st.covered), len(st.missing))
	}
	if st.pages != 76 || len(st.glyphs) != previewPageSize {
		t.Errorf("分页 = %d 页，首页 %d 个字形", st.pages, len(st.glyphs))
	}
	nSys := 0
	foundYi := false
	for _, g := range st.glyphs {
		switch g.source {
		case sourceSystem:
			nSys++
		}
		if g.r == '一' {
			foundYi = true
			if g.source != sourceSystem || !g.ok || len(g.contours) == 0 {
				t.Errorf("一 应由系统字体绘制: source=%d ok=%v 轮廓=%d", g.source, g.ok, len(g.contours))
			}
		}
	}
	if !foundYi {
		t.Error("GB2312 一级首页应包含 一 (U+4E00)")
	}
	if nSys < 45 {
		t.Errorf("首页系统字体字形 = %d, 期望大多数由系统字体绘制", nSys)
	}
	if !tt.HasText("未覆盖 3,755 个字符 · 本页：系统字体 " + formatCount(nSys) + " 个") {
		t.Errorf("缺少未覆盖来源说明: %v", tt.Texts())
	}
	// Nothing is covered, so the view cannot switch.
	mustClick(t, tt, "查看未覆盖字符（3,755）")
	tt.Frame()
	if a.preview == nil || !a.preview.uncovered {
		t.Error("没有已覆盖字符时不应切换到空的已覆盖视图")
	}
	a.closePreview()
	tt.Frame()

	// With a separate base file, uncovered characters come from it instead.
	a.baseDialog = func() (string, error) { return winFont(t, "simkai.ttf"), nil }
	mustClick(t, tt, "选择文件…")
	waitIdle(t, a)
	tt.Frame()
	if a.customBase == nil {
		t.Fatal("基准字体未设置")
	}
	a.openPreview(arial.id, "gb2312-level1", "GB2312 一级汉字（3755 字）")
	tt.Frame()
	st = a.preview
	if st == nil || !st.uncovered {
		t.Fatal("预览未以未覆盖视图打开")
	}
	nBase := 0
	for _, g := range st.glyphs {
		if g.source == sourceBase {
			nBase++
			if g.upm != 256 {
				t.Errorf("基准字体字形 UPM = %v, 期望 256", g.upm)
			}
		}
		if g.r == '一' && (g.source != sourceBase || !g.ok || len(g.contours) == 0) {
			t.Errorf("一 应由基准字体 KaiTi 绘制: source=%d ok=%v 轮廓=%d", g.source, g.ok, len(g.contours))
		}
	}
	if nBase != previewPageSize {
		t.Errorf("首页基准字体字形 = %d, 期望 %d", nBase, previewPageSize)
	}
	if !tt.HasText("未覆盖 3,755 个字符 · 本页：基准字体 KaiTi Regular 50 个") {
		t.Errorf("未覆盖来源应为基准字体: %v", tt.Texts())
	}
	a.closePreview()
	tt.Frame()

	// Clear the base file again so the base falls back to the first list
	// font (Arial).
	mustClick(t, tt, "清除")
	tt.Frame()
	if a.customBase != nil {
		t.Fatal("清除基准字体失败")
	}

	// Partly covered preset: toggle between covered and uncovered views.
	// SHS covers 48 of the 144 Greek characters; the base (Arial) has most
	// of the rest and system fonts fill any gaps.
	a.openPreview(shs.id, "greek", "希腊文")
	tt.Frame()
	st = a.preview
	if st == nil || st.uncovered {
		t.Fatal("部分覆盖的预设应默认显示已覆盖字符")
	}
	if len(st.covered) != 48 || len(st.missing) != 96 {
		t.Fatalf("已覆盖/未覆盖 = %d/%d, 期望 48/96", len(st.covered), len(st.missing))
	}
	if len(st.glyphs) != 48 || st.pages != 1 {
		t.Errorf("已覆盖视图 = %d 个字形 / %d 页", len(st.glyphs), st.pages)
	}
	if !tt.HasText("仅显示该字体覆盖的 48 个字符") {
		t.Errorf("缺少已覆盖说明: %v", tt.Texts())
	}

	mustClick(t, tt, "查看未覆盖字符（96）")
	tt.Frame()
	st = a.preview
	if st == nil || !st.uncovered {
		t.Fatal("点击复选框后应切换到未覆盖字符")
	}
	if st.pages != 2 || st.page != 0 || len(st.glyphs) != previewPageSize {
		t.Errorf("未覆盖视图 = %d 页 / 第 %d 页 / %d 个字形", st.pages, st.page, len(st.glyphs))
	}
	nBase, nSys, nNone := 0, 0, 0
	for _, g := range st.glyphs {
		switch g.source {
		case sourceBase:
			nBase++
			if g.upm != 2048 {
				t.Errorf("基准字体 Arial 字形 UPM = %v, 期望 2048", g.upm)
			}
		case sourceSystem:
			nSys++
		case sourceNone:
			nNone++
		default:
			t.Errorf("未覆盖视图中出现预览字体自身的字形 %U", g.r)
		}
	}
	if nBase == 0 {
		t.Error("未覆盖的希腊字符应优先由基准字体 Arial 显示")
	}
	wantInfo := "未覆盖 96 个字符 · 本页：基准字体 Arial Regular " + formatCount(nBase) + " 个"
	if nSys > 0 {
		wantInfo += " · 系统字体 " + formatCount(nSys) + " 个"
	}
	if nNone > 0 {
		wantInfo += " · 无法显示 " + formatCount(nNone) + " 个"
	}
	if !tt.HasText(wantInfo) {
		t.Errorf("未覆盖来源说明不正确: 期望 %q，界面文本 %v", wantInfo, tt.Texts())
	}

	mustClick(t, tt, "下一页")
	tt.Frame()
	if a.preview == nil || a.preview.page != 1 || len(a.preview.glyphs) != 96-previewPageSize {
		t.Errorf("未覆盖视图第二页不正确: page=%d glyphs=%d", a.preview.page, len(a.preview.glyphs))
	}

	mustClick(t, tt, "查看未覆盖字符（96）")
	tt.Frame()
	st = a.preview
	if st == nil || st.uncovered {
		t.Fatal("再次点击复选框应切回已覆盖字符")
	}
	if len(st.glyphs) != 48 || st.pages != 1 || st.page != 0 {
		t.Errorf("切回已覆盖视图 = %d 个字形 / %d 页 / 第 %d 页", len(st.glyphs), st.pages, st.page)
	}
	a.closePreview()
	tt.Frame()
}

func TestGlyphPath(t *testing.T) {
	square := fontmerge.Contour{
		{X: 0, Y: 0, On: true},
		{X: 100, Y: 0, On: true},
		{X: 100, Y: 100, On: true},
		{X: 0, Y: 100, On: true},
	}
	path, ok := glyphPath([]fontmerge.Contour{square}, 10, 100, 0.5)
	if !ok || path == nil {
		t.Fatal("方形轮廓应生成路径")
	}
	b := path.Bounds()
	if !near(b.X, 10) || !near(b.Y, 50) || !near(b.W, 50) || !near(b.H, 50) {
		t.Errorf("方形路径边界 = %+v, 期望 {10 50 50 50}", b)
	}

	// A contour made only of off-curve points starts at the midpoint of the
	// last and first points and curves through the implied midpoints.
	offOnly := fontmerge.Contour{
		{X: 0, Y: 0, On: false},
		{X: 100, Y: 0, On: false},
		{X: 100, Y: 100, On: false},
		{X: 0, Y: 100, On: false},
	}
	path, ok = glyphPath([]fontmerge.Contour{offOnly}, 10, 100, 0.5)
	if !ok || path == nil {
		t.Fatal("全控制点轮廓应生成路径")
	}
	b = path.Bounds()
	if b.W <= 0 || b.H <= 0 || b.X < 9.9 || b.Y < 49.9 || b.X+b.W > 60.1 || b.Y+b.H > 100.1 {
		t.Errorf("全控制点路径边界 = %+v, 应位于 [10,60]x[50,100] 内", b)
	}

	// Two consecutive off-curve points imply an on-curve point between them.
	curve := fontmerge.Contour{
		{X: 0, Y: 0, On: true},
		{X: 50, Y: 100, On: false},
		{X: 100, Y: 100, On: false},
		{X: 100, Y: 0, On: true},
	}
	path, ok = glyphPath([]fontmerge.Contour{curve}, 0, 100, 1)
	if !ok || path == nil {
		t.Fatal("含连续控制点的轮廓应生成路径")
	}
	// Bounds cover the control points, so the curve's hull spans y 0..100.
	b = path.Bounds()
	if !near(b.X, 0) || !near(b.Y, 0) || !near(b.W, 100) || !near(b.H, 100) {
		t.Errorf("连续控制点路径边界 = %+v, 期望 {0 0 100 100}", b)
	}

	// Glyphs without outlines (spaces, empty contours) draw nothing.
	if _, ok := glyphPath(nil, 0, 0, 1); ok {
		t.Error("空轮廓不应生成路径")
	}
	if _, ok := glyphPath([]fontmerge.Contour{{}, {}}, 0, 0, 1); ok {
		t.Error("只含空轮廓的字形不应生成路径")
	}
}

func near(a, b float32) bool {
	d := a - b
	return d > -0.01 && d < 0.01
}

func TestScreenshot(t *testing.T) {
	out := os.Getenv("FONTSMERGE_SCREENSHOT")
	if out == "" {
		t.Skip("设置 FONTSMERGE_SCREENSHOT 输出界面截图")
	}
	a := New()
	tt := ui.NewTester(a.view, windowWidth, windowHeight)
	a.addPaths([]string{winFont(t, "arial.ttf"), winFont(t, "SourceHanSansCN-Regular.otf"), winFont(t, "simkai.ttf")})
	waitIdle(t, a)
	tt.Frame()
	// Pick presets directly: some sit below the fold of the preset list.
	setPreset := func(e *fontEntry, id string) {
		for pi, p := range allPresets {
			if p.ID == id {
				e.checked[pi] = true
			}
		}
	}
	switch os.Getenv("FONTSMERGE_SCREENSHOT_SCENE") {
	case "missing":
		setPreset(a.fonts[0], "basic-latin")
		setPreset(a.fonts[0], "emoji-emoticons")
		a.dirty = true
		tt.Frame()
		_ = tt.Click("查看全部")
		tt.Frame()
	case "picker":
		a.addPaths([]string{winFont(t, "msyh.ttc")})
		waitIdle(t, a)
		tt.Frame()
	case "base":
		setPreset(a.fonts[0], "basic-latin")
		a.selectedRow = 0
		a.dirty = true
		tt.Frame()
		a.baseDialog = func() (string, error) { return winFont(t, "simkai.ttf"), nil }
		_ = tt.Click("选择文件…")
		waitIdle(t, a)
		tt.Frame()
	case "base-picker":
		setPreset(a.fonts[0], "basic-latin")
		a.dirty = true
		tt.Frame()
		a.baseDialog = func() (string, error) { return winFont(t, "msyh.ttc"), nil }
		_ = tt.Click("选择文件…")
		waitIdle(t, a)
		tt.Frame()
	case "preview":
		a.selectedRow = 0
		a.dirty = true
		tt.Frame()
		a.openPreview(a.fonts[0].id, "basic-latin", "基本拉丁字母")
		tt.Frame()
	case "preview-cff":
		a.selectedRow = 1
		a.dirty = true
		tt.Frame()
		a.openPreview(a.fonts[1].id, "greek", "希腊文")
		tt.Frame()
	case "preview-uncovered":
		a.selectedRow = 0
		a.dirty = true
		a.baseDialog = func() (string, error) { return winFont(t, "simkai.ttf"), nil }
		tt.Frame()
		_ = tt.Click("选择文件…")
		waitIdle(t, a)
		tt.Frame()
		a.openPreview(a.fonts[0].id, "gb2312-level1", "GB2312 一级汉字（3755 字）")
		tt.Frame()
	case "preview-uncovered-sys":
		a.selectedRow = 0
		a.dirty = true
		tt.Frame()
		a.openPreview(a.fonts[0].id, "gb2312-level1", "GB2312 一级汉字（3755 字）")
		tt.Frame()
	case "preview-cjk":
		a.selectedRow = 2
		a.dirty = true
		tt.Frame()
		a.openPreview(a.fonts[2].id, "gb2312-level1", "GB2312 一级汉字")
		tt.Frame()
	default:
		setPreset(a.fonts[0], "basic-latin")
		setPreset(a.fonts[1], "gb2312-level1")
		setPreset(a.fonts[1], "latin-ext-b")
		a.selectedRow = 1
		a.dirty = true
		tt.Frame()
	}
	f, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}
