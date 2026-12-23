package fontmerge

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"testing"

	woff2 "github.com/pgaskin/go-woff2"
	"golang.org/x/image/font"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

func winFont(t *testing.T, name string) string {
	t.Helper()
	p := filepath.Join(`C:\Windows\Fonts`, name)
	if _, err := os.Stat(p); err != nil {
		t.Skipf("测试字体不存在: %s", p)
	}
	return p
}

func loadFace(t *testing.T, path string, index int) *Face {
	t.Helper()
	f, err := Open(path)
	if err != nil {
		t.Fatalf("Open(%s): %v", path, err)
	}
	face, err := f.Load(index)
	if err != nil {
		t.Fatalf("Load(%s, %d): %v", path, index, err)
	}
	return face
}

func boundsOf(contours []Contour) (xMin, yMin, xMax, yMax float64, pts int) {
	xMin, yMin = math.Inf(1), math.Inf(1)
	xMax, yMax = math.Inf(-1), math.Inf(-1)
	for _, c := range contours {
		for _, p := range c {
			pts++
			xMin = math.Min(xMin, p.X)
			yMin = math.Min(yMin, p.Y)
			xMax = math.Max(xMax, p.X)
			yMax = math.Max(yMax, p.Y)
		}
	}
	return
}

func TestCmapRoundTrip(t *testing.T) {
	m := map[rune]uint16{}
	// A sequential run, a sparse run and a supplementary code point.
	for i, r := range []rune("ABCDEFGHIJ") {
		m[r] = uint16(1 + i)
	}
	m['中'] = 50
	m['文'] = 7
	m['，'] = 99
	m[0x20000] = 42
	m[0x1F600] = 43
	data := buildCmap(m)
	got, err := parseCmap(data)
	if err != nil {
		t.Fatalf("parseCmap: %v", err)
	}
	// Format 4 cannot address the supplementary plane, but our parser prefers
	// format 12, which carries everything.
	if len(got) != len(m) {
		t.Fatalf("cmap 往返数量 %d, 期望 %d (%v)", len(got), len(m), got)
	}
	for r, gid := range m {
		if got[r] != gid {
			t.Errorf("U+%04X: gid %d, 期望 %d", r, got[r], gid)
		}
	}
}

func TestEncodeGlyphRoundTrip(t *testing.T) {
	g := outGlyph{
		advance: 500,
		contours: []Contour{
			{{X: 10, Y: 10, On: true}, {X: 300, Y: 10, On: true}, {X: 300, Y: 400, On: true}, {X: 10, Y: 400, On: true}},
			{{X: 100, Y: 100, On: true}, {X: 200, Y: 100, On: false}, {X: 150, Y: 200, On: true}},
		},
	}
	eg, err := encodeGlyph(g)
	if err != nil {
		t.Fatalf("encodeGlyph: %v", err)
	}
	// Feed the encoded data back through the glyph parser by wrapping it in a
	// minimal glyf/loca.
	base := &Face{Info: FaceInfo{UnitsPerEm: 1000, NumGlyphs: 1}, hasGlyf: true, loca: []uint32{0, uint32(len(eg.data))}, glyf: eg.data}
	got, err := base.GlyphOutline(0)
	if err != nil {
		t.Fatalf("GlyphOutline: %v", err)
	}
	want := flattenPoints(g.contours)
	have := flattenPoints(got)
	if len(want) != len(have) {
		t.Fatalf("点数 %d, 期望 %d", len(have), len(want))
	}
	for i := range want {
		if want[i] != have[i] {
			t.Errorf("点 %d = %+v, 期望 %+v", i, have[i], want[i])
		}
	}
}

func TestMergeOTFAndTTF(t *testing.T) {
	shs := loadFace(t, winFont(t, "SourceHanSansCN-Regular.otf"), 0)
	arial := loadFace(t, winFont(t, "arial.ttf"), 0)
	cambria := loadFace(t, winFont(t, "cambria.ttc"), 0)

	t.Logf("SourceHanSans: UPM=%d glyphs=%d CFF=%v family=%q", shs.Info.UnitsPerEm, shs.Info.NumGlyphs, shs.Info.CFF, shs.Info.Family)
	t.Logf("Arial: UPM=%d glyphs=%d CFF=%v", arial.Info.UnitsPerEm, arial.Info.NumGlyphs, arial.Info.CFF)
	t.Logf("Cambria(ttc): UPM=%d glyphs=%d CFF=%v family=%q", cambria.Info.UnitsPerEm, cambria.Info.NumGlyphs, cambria.Info.CFF, cambria.Info.Family)

	inputs := []Input{
		{Face: shs, Presets: []string{"basic-latin", "greek", "cjk-symbols", "halfwidth-fullwidth", "cjk-unified"}},
		{Face: arial, Presets: []string{"basic-latin", "greek", "latin-1"}},
		{Face: cambria, Presets: []string{"greek", "cyrillic"}},
	}

	stats, err := Analyze(inputs, shs)
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	t.Logf("stats: %+v", stats)
	if stats.Requested == 0 {
		t.Fatal("没有请求任何字符")
	}
	if stats.Contributions[0] == 0 {
		t.Error("第一个字体的贡献为 0")
	}
	if stats.Total != stats.Contributions[0]+stats.Contributions[1]+stats.Contributions[2]+stats.BaseContribution {
		t.Errorf("总字符 %d 与各来源贡献 %v + 基准 %d 不一致", stats.Total, stats.Contributions, stats.BaseContribution)
	}
	if stats.BaseContribution == 0 {
		t.Error("基准字体应补全未被任何输入勾选的字符")
	}

	res, err := Merge(Options{Inputs: inputs, BaseIndex: 0, FamilyName: "FontsMerge Test", StyleName: "Regular"})
	if err != nil {
		t.Fatalf("Merge: %v", err)
	}
	if res.Stats.Total != stats.Total || len(res.Stats.Missing) != len(stats.Missing) || res.Stats.Glyphs != stats.Glyphs {
		t.Errorf("Merge 统计 %+v 与 Analyze %+v 不一致", res.Stats, stats)
	}
	if cs := checksum(res.Data); cs != 0xB1B0AFBA {
		t.Errorf("整文件校验和 = %#x, 期望 0xB1B0AFBA", cs)
	}

	outPath := filepath.Join(t.TempDir(), "merged.ttf")
	if err := os.WriteFile(outPath, res.Data, 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := Open(outPath)
	if err != nil {
		t.Fatalf("重新打开合并结果: %v", err)
	}
	if f.Format != "TTF" {
		t.Errorf("输出格式 = %s, 期望 TTF", f.Format)
	}
	out := loadFace(t, outPath, 0)
	if out.Info.UnitsPerEm != shs.Info.UnitsPerEm {
		t.Errorf("输出 UPM = %d, 期望 %d", out.Info.UnitsPerEm, shs.Info.UnitsPerEm)
	}
	if out.Info.Family != "FontsMerge Test" {
		t.Errorf("输出 family = %q", out.Info.Family)
	}
	if out.Info.NumGlyphs != res.Stats.Glyphs {
		t.Errorf("输出字形数 = %d, 期望 %d", out.Info.NumGlyphs, res.Stats.Glyphs)
	}
	if got := len(out.Codepoints()); got != res.Stats.Total {
		t.Errorf("输出字符数 = %d, 期望 %d", got, res.Stats.Total)
	}

	// Every requested code point must be either mapped or reported missing.
	req := map[rune]bool{}
	for _, cp := range res.Stats.Missing {
		req[cp] = true
	}
	if len(req) != len(res.Stats.Missing) {
		t.Error("Missing 中有重复项")
	}
	for _, in := range inputs {
		for _, id := range in.Presets {
			cps, _ := PresetCodepoints(in.Face, id)
			for _, cp := range cps {
				if req[cp] {
					continue
				}
				if !out.Covers(cp) {
					t.Fatalf("请求的字符 U+%04X 既不在缺失列表中也不在输出中", cp)
				}
				// It must have been covered by some input.
				ok := false
				for _, in2 := range inputs {
					if in2.Face.Covers(cp) {
						ok = true
						break
					}
				}
				if !ok {
					t.Fatalf("U+%04X 没有任何字体覆盖却被输出", cp)
				}
			}
		}
	}

	// Sample glyph shapes: compare source-scaled bounds with the output.
	claimed, _, err := claimedSets(inputs)
	if err != nil {
		t.Fatalf("claimedSets: %v", err)
	}
	samples := []rune{'A', 'g', '你', 'α', '，', 'é'}
	for _, cp := range samples {
		if !out.Covers(cp) {
			t.Errorf("输出缺少样例字符 %q", cp)
			continue
		}
		var src *Face
		var gid uint16
		for i, in := range inputs {
			if _, ok := claimed[i][cp]; !ok {
				continue
			}
			if g, ok := in.Face.GlyphIndex(cp); ok {
				src, gid = in.Face, g
				break
			}
		}
		if src == nil {
			if g, ok := shs.GlyphIndex(cp); ok {
				src, gid = shs, g
			}
		}
		if src == nil {
			continue
		}
		srcC, err := src.GlyphOutline(gid)
		if err != nil {
			t.Fatalf("源字形 %q: %v", cp, err)
		}
		outGID, _ := out.GlyphIndex(cp)
		outC, err := out.GlyphOutline(outGID)
		if err != nil {
			t.Fatalf("输出字形 %q: %v", cp, err)
		}
		if (len(srcC) == 0) != (len(outC) == 0) {
			t.Errorf("字符 %q 轮廓有无不一致: 源 %d 轮廓, 输出 %d 轮廓", cp, len(srcC), len(outC))
		}
		if len(srcC) == 0 {
			continue
		}
		scale := float64(out.Info.UnitsPerEm) / float64(src.Info.UnitsPerEm)
		sx0, sy0, sx1, sy1, _ := boundsOf(scaleContours(srcC, scale, scale))
		ox0, oy0, ox1, oy1, opts := boundsOf(outC)
		if opts == 0 {
			t.Errorf("字符 %q 输出轮廓为空", cp)
			continue
		}
		const tol = 2.0
		if math.Abs(sx0-ox0) > tol || math.Abs(sy0-oy0) > tol || math.Abs(sx1-ox1) > tol || math.Abs(sy1-oy1) > tol {
			t.Errorf("字符 %q 边界不一致: 源缩放 (%.1f,%.1f,%.1f,%.1f) 输出 (%.1f,%.1f,%.1f,%.1f)",
				cp, sx0, sy0, sx1, sy1, ox0, oy0, ox1, oy1)
		}
		wantAdv := uint16(math.Round(float64(src.Advance(gid)) * scale))
		if got := out.Advance(outGID); got != wantAdv {
			t.Errorf("字符 %q 步进宽度 = %d, 期望 %d", cp, got, wantAdv)
		}
	}
}

func TestMergeBaseNotFirst(t *testing.T) {
	arial := loadFace(t, winFont(t, "arial.ttf"), 0)
	simkai := loadFace(t, winFont(t, "simkai.ttf"), 0)
	inputs := []Input{
		{Face: arial, Presets: []string{"basic-latin"}},
		{Face: simkai, Presets: []string{"gb2312-level1"}},
	}
	res, err := Merge(Options{Inputs: inputs, BaseIndex: 1})
	if err != nil {
		t.Fatalf("Merge: %v", err)
	}
	if res.Stats.Contributions[0] != 95 {
		t.Errorf("Arial 贡献 = %d, 期望 95", res.Stats.Contributions[0])
	}
	if res.Stats.Contributions[1] != 3755 {
		t.Errorf("SimKai 贡献 = %d, 期望 3755", res.Stats.Contributions[1])
	}
	if res.Stats.BaseContribution == 0 {
		t.Error("基准字体应补全列表中未勾选的字符")
	}
	if res.Stats.Total != res.Stats.Contributions[0]+res.Stats.Contributions[1]+res.Stats.BaseContribution {
		t.Errorf("总字符 %d 与各来源贡献不一致: %v + 基准 %d", res.Stats.Total, res.Stats.Contributions, res.Stats.BaseContribution)
	}
	out := loadFace(t, writeTemp(t, res.Data), 0)
	if got := len(out.Codepoints()); got != res.Stats.Total {
		t.Errorf("输出字符数 = %d, 期望 %d", got, res.Stats.Total)
	}
	if out.Info.UnitsPerEm != simkai.Info.UnitsPerEm {
		t.Errorf("基准为 SimKai 时输出 UPM = %d, 期望 %d", out.Info.UnitsPerEm, simkai.Info.UnitsPerEm)
	}
	if out.Info.Family != simkai.Info.Family {
		t.Errorf("输出 family = %q, 期望 %q", out.Info.Family, simkai.Info.Family)
	}
	if !out.Covers('你') || !out.Covers('A') {
		t.Error("合并结果缺少 '你' 或 'A'")
	}
}

func TestMergeWithSeparateBase(t *testing.T) {
	arial := loadFace(t, winFont(t, "arial.ttf"), 0)
	shs := loadFace(t, winFont(t, "SourceHanSansCN-Regular.otf"), 0)
	simkai := loadFace(t, winFont(t, "simkai.ttf"), 0)
	if simkai.Info.UnitsPerEm == arial.Info.UnitsPerEm {
		t.Skip("测试字体 UPM 相同，无法验证缩放")
	}
	inputs := []Input{
		{Face: arial, Presets: []string{"basic-latin"}},
		{Face: shs, Presets: []string{"cjk-symbols"}},
	}
	// The base is a file of its own: it sets the output UPM, names and scale,
	// and fills in every character no input claims through its presets.
	res, err := Merge(Options{
		Inputs:     inputs,
		BaseIndex:  0, // ignored when Base is set
		Base:       simkai,
		FamilyName: "Custom Base",
		StyleName:  "Bold",
	})
	if err != nil {
		t.Fatalf("Merge: %v", err)
	}
	if len(res.Stats.Contributions) != 2 {
		t.Fatalf("贡献数 = %d, 期望 2", len(res.Stats.Contributions))
	}
	if res.Stats.Total != res.Stats.Contributions[0]+res.Stats.Contributions[1]+res.Stats.BaseContribution {
		t.Errorf("总字符 %d 与各来源贡献 %v + 基准 %d 不一致", res.Stats.Total, res.Stats.Contributions, res.Stats.BaseContribution)
	}
	if res.Stats.Contributions[0] != 95 {
		t.Errorf("Arial 贡献 = %d, 期望 95", res.Stats.Contributions[0])
	}
	if res.Stats.BaseContribution == 0 {
		t.Error("基准文件应补全未被勾选的字符")
	}
	out := loadFace(t, writeTemp(t, res.Data), 0)
	if got := len(out.Codepoints()); got != res.Stats.Total {
		t.Errorf("输出字符数 = %d, 期望 %d", got, res.Stats.Total)
	}
	if out.Info.UnitsPerEm != simkai.Info.UnitsPerEm {
		t.Errorf("输出 UPM = %d, 期望基准文件（KaiTi）的 %d", out.Info.UnitsPerEm, simkai.Info.UnitsPerEm)
	}
	if out.Info.Family != "Custom Base" || out.Info.Subfamily != "Bold" {
		t.Errorf("输出名称 = %q %q, 期望 Custom Base Bold", out.Info.Family, out.Info.Subfamily)
	}
	if !out.Covers('A') || !out.Covers('。') {
		t.Error("合并结果缺少 'A' 或 '。'")
	}
	if out.Info.NumGlyphs != res.Stats.Glyphs {
		t.Errorf("输出字形数 %d, 统计 %d", out.Info.NumGlyphs, res.Stats.Glyphs)
	}
	// Arial's advance for 'A' is scaled to the base's UPM.
	srcGID, ok := arial.GlyphIndex('A')
	if !ok {
		t.Fatal("Arial 缺少 'A'")
	}
	outGID, ok := out.GlyphIndex('A')
	if !ok {
		t.Fatal("输出缺少 'A'")
	}
	scale := float64(simkai.Info.UnitsPerEm) / float64(arial.Info.UnitsPerEm)
	want := uint16(math.Round(float64(arial.Advance(srcGID)) * scale))
	if got := out.Advance(outGID); got != want {
		t.Errorf("'A' 的字宽 = %d, 期望 %d（基准 UPM %d）", got, want, simkai.Info.UnitsPerEm)
	}
	// A character only the base has must come from the base at its own scale.
	baseOnly := rune(-1)
	for _, cp := range simkai.Codepoints() {
		if !arial.Covers(cp) && !shs.Covers(cp) {
			baseOnly = cp
			break
		}
	}
	if baseOnly < 0 {
		t.Fatal("找不到仅基准字体覆盖的测试字符")
	}
	baseGID, ok := simkai.GlyphIndex(baseOnly)
	if !ok {
		t.Fatalf("KaiTi 缺少 U+%04X", baseOnly)
	}
	outBaseGID, ok := out.GlyphIndex(baseOnly)
	if !ok {
		t.Fatalf("输出缺少基准字体字符 U+%04X", baseOnly)
	}
	if got, want := out.Advance(outBaseGID), simkai.Advance(baseGID); got != want {
		t.Errorf("基准字符 U+%04X 字宽 = %d, 期望 %d", baseOnly, got, want)
	}
	baseContours, err := simkai.GlyphOutline(baseGID)
	if err != nil {
		t.Fatal(err)
	}
	outContours, err := out.GlyphOutline(outBaseGID)
	if err != nil {
		t.Fatal(err)
	}
	bx0, by0, bx1, by1, _ := boundsOf(baseContours)
	ox0, oy0, ox1, oy1, _ := boundsOf(outContours)
	if math.Abs(bx0-ox0) > 1 || math.Abs(by0-oy0) > 1 || math.Abs(bx1-ox1) > 1 || math.Abs(by1-oy1) > 1 {
		t.Errorf("基准字符 U+%04X 轮廓不一致: 基准 (%.1f,%.1f,%.1f,%.1f) 输出 (%.1f,%.1f,%.1f,%.1f)",
			baseOnly, bx0, by0, bx1, by1, ox0, oy0, ox1, oy1)
	}
}

// TestBaseFillsUncheckedPresets checks that a preset the list does not select
// comes from the base font even when a list font also covers those characters.
func TestBaseFillsUncheckedPresets(t *testing.T) {
	arial := loadFace(t, winFont(t, "arial.ttf"), 0)
	simkai := loadFace(t, winFont(t, "simkai.ttf"), 0)
	inputs := []Input{{Face: arial, Presets: []string{"ascii-uppercase"}}}
	stats, err := Analyze(inputs, simkai)
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if stats.Requested != 26 || stats.Contributions[0] != 26 {
		t.Errorf("Requested=%d Arial 贡献=%d, 期望 26", stats.Requested, stats.Contributions[0])
	}
	if len(stats.Missing) != 0 {
		t.Errorf("缺字 = %d, 期望 0", len(stats.Missing))
	}
	// Every lowercase letter is in the base, even though Arial has it too.
	upper := map[rune]bool{}
	up, _ := PresetCodepoints(arial, "ascii-uppercase")
	for _, r := range up {
		upper[r] = true
	}
	wantBase := 0
	for _, cp := range simkai.Codepoints() {
		if !simkai.Covers(cp) {
			continue
		}
		if upper[cp] && arial.Covers(cp) {
			continue
		}
		wantBase++
	}
	if stats.BaseContribution != wantBase {
		t.Errorf("基准贡献 = %d, 期望 %d", stats.BaseContribution, wantBase)
	}
	if stats.Total != stats.Contributions[0]+stats.BaseContribution {
		t.Errorf("总字符 = %d, 期望 %d", stats.Total, stats.Contributions[0]+stats.BaseContribution)
	}

	res, err := Merge(Options{Inputs: inputs, Base: simkai})
	if err != nil {
		t.Fatalf("Merge: %v", err)
	}
	if res.Stats.Total != stats.Total || res.Stats.BaseContribution != stats.BaseContribution || res.Stats.Requested != stats.Requested {
		t.Errorf("Merge 统计 %+v 与 Analyze %+v 不一致", res.Stats, stats)
	}
	out := loadFace(t, writeTemp(t, res.Data), 0)
	// 'A' comes from Arial, scaled to the base UPM.
	aGID, _ := arial.GlyphIndex('A')
	outAGID, ok := out.GlyphIndex('A')
	if !ok {
		t.Fatal("输出缺少 'A'")
	}
	scale := float64(simkai.Info.UnitsPerEm) / float64(arial.Info.UnitsPerEm)
	if got, want := out.Advance(outAGID), uint16(math.Round(float64(arial.Advance(aGID))*scale)); got != want {
		t.Errorf("'A' 字宽 = %d, 期望 Arial 缩放后的 %d", got, want)
	}
	// 'a' is unchecked, so it must come from the base font, not Arial.
	aGIDLower, _ := arial.GlyphIndex('a')
	baseAGID, _ := simkai.GlyphIndex('a')
	outLowerGID, ok := out.GlyphIndex('a')
	if !ok {
		t.Fatal("输出缺少 'a'")
	}
	if got, want := out.Advance(outLowerGID), simkai.Advance(baseAGID); got != want {
		t.Errorf("'a' 字宽 = %d, 期望基准字体的 %d", got, want)
	}
	if arialAdv := uint16(math.Round(float64(arial.Advance(aGIDLower)) * scale)); out.Advance(outLowerGID) == arialAdv && arialAdv != simkai.Advance(baseAGID) {
		t.Error("未勾选的小写字母不应取自 Arial")
	}
	if !out.Covers('a') || !out.Covers('中') {
		t.Error("未勾选的字符应由基准字体补全")
	}
}

// TestMissingCharactersWithBase verifies missing characters are only those
// requested characters that neither the claiming inputs nor the base cover.
func TestMissingCharactersWithBase(t *testing.T) {
	arial := loadFace(t, winFont(t, "arial.ttf"), 0)
	inputs := []Input{{Face: arial, Presets: []string{"emoji-emoticons"}}}
	stats, err := Analyze(inputs, arial)
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if len(stats.Missing) == 0 {
		t.Fatal("Arial 不应覆盖全部表情符号")
	}
	if stats.Requested != len(stats.Missing) {
		t.Errorf("Requested=%d, 缺字=%d；Arial 不应覆盖任何表情符号", stats.Requested, len(stats.Missing))
	}
	if stats.BaseContribution != len(arial.Codepoints()) {
		t.Errorf("基准贡献 = %d, 期望 %d", stats.BaseContribution, len(arial.Codepoints()))
	}
	if stats.Total != stats.BaseContribution {
		t.Errorf("总字符 = %d, 期望全部来自基准 %d", stats.Total, stats.BaseContribution)
	}

	// A base that covers an emoji removes it from the missing list.
	segui := loadFace(t, winFont(t, "seguiemj.ttf"), 0)
	stats2, err := Analyze(inputs, segui)
	if err != nil {
		t.Fatalf("Analyze(seguiemj): %v", err)
	}
	if len(stats2.Missing) >= len(stats.Missing) {
		t.Errorf("基准字体覆盖表情符号时缺字应减少: %d vs %d", len(stats2.Missing), len(stats.Missing))
	}
	for _, cp := range stats2.Missing {
		if !segui.Covers(cp) && arial.Covers(cp) {
			continue
		}
		if segui.Covers(cp) {
			t.Errorf("基准字体覆盖的 U+%04X 不应出现在缺字中", cp)
			break
		}
	}
}

func TestOutputAcceptedBySfnt(t *testing.T) {
	arial := loadFace(t, winFont(t, "arial.ttf"), 0)
	shs := loadFace(t, winFont(t, "SourceHanSansCN-Regular.otf"), 0)
	inputs := []Input{
		{Face: arial, Presets: []string{"basic-latin"}},
		{Face: shs, Presets: []string{"greek", "gb2312-level1", "cjk-symbols"}},
	}
	res, err := Merge(Options{Inputs: inputs, BaseIndex: 0, FamilyName: "FontsMerge Sfnt", StyleName: "Regular"})
	if err != nil {
		t.Fatalf("Merge: %v", err)
	}
	out, err := sfnt.Parse(res.Data)
	if err != nil {
		t.Fatalf("sfnt.Parse: %v", err)
	}
	if got := out.NumGlyphs(); got != res.Stats.Glyphs {
		t.Errorf("sfnt 字形数 = %d, 期望 %d", got, res.Stats.Glyphs)
	}
	if got := int(out.UnitsPerEm()); got != arial.Info.UnitsPerEm {
		t.Errorf("sfnt UPM = %d", got)
	}
	var buf sfnt.Buffer
	if name, err := out.Name(&buf, sfnt.NameIDFamily); err != nil || name != "FontsMerge Sfnt" {
		t.Errorf("sfnt family = %q, err = %v", name, err)
	}

	arialSFNT, _ := sfnt.Parse(mustRead(t, arial.Path))
	shsSFNT, _ := sfnt.Parse(mustRead(t, shs.Path))
	ppem := fixed.Int26_6(out.UnitsPerEm())
	claimed, _, err := claimedSets(inputs)
	if err != nil {
		t.Fatalf("claimedSets: %v", err)
	}
	for _, r := range []rune{'A', '~', 'α', '你', '中', '。'} {
		// The first input that claims r through a preset and covers it wins;
		// otherwise the base (input 0, Arial) supplies it.
		srcSFNT, srcUPM := arialSFNT, arial.Info.UnitsPerEm
		for i, in := range inputs {
			if _, ok := claimed[i][r]; !ok {
				continue
			}
			if _, ok := in.Face.GlyphIndex(r); !ok {
				continue
			}
			if i == 1 {
				srcSFNT, srcUPM = shsSFNT, shs.Info.UnitsPerEm
			}
			break
		}
		if _, ok := outFaceGID(t, res.Data, r); !ok {
			t.Errorf("输出缺少 %q", r)
			continue
		}
		outIdx, err := out.GlyphIndex(&buf, r)
		if err != nil {
			t.Errorf("输出缺少 %q: %v", r, err)
			continue
		}
		outGID, _ := outFaceGID(t, res.Data, r)
		if uint16(outIdx) != outGID {
			t.Errorf("%q: sfnt gid %d, 期望 %d", r, outIdx, outGID)
		}
		srcIdx, err := srcSFNT.GlyphIndex(&buf, r)
		if err != nil {
			continue
		}
		sb, sa, err := srcSFNT.GlyphBounds(&buf, srcIdx, fixed.Int26_6(srcUPM), font.HintingNone)
		if err != nil {
			t.Fatalf("源 GlyphBounds(%q): %v", r, err)
		}
		ob, oa, err := out.GlyphBounds(&buf, outIdx, ppem, font.HintingNone)
		if err != nil {
			t.Fatalf("输出 GlyphBounds(%q): %v", r, err)
		}
		scale := float64(out.UnitsPerEm()) / float64(srcUPM)
		near := func(got fixed.Int26_6, want float64) bool {
			return math.Abs(float64(got)-want*scale) <= 2.5
		}
		if !near(ob.Min.X, float64(sb.Min.X)) || !near(ob.Min.Y, float64(sb.Min.Y)) ||
			!near(ob.Max.X, float64(sb.Max.X)) || !near(ob.Max.Y, float64(sb.Max.Y)) ||
			!near(oa, float64(sa)) {
			t.Errorf("%q 边界/步进不一致: 源 %v adv %v, 输出 %v adv %v (scale %.3f)", r, sb, sa, ob, oa, scale)
		}
		segs, err := out.LoadGlyph(&buf, outIdx, ppem, nil)
		if err != nil {
			t.Errorf("LoadGlyph(%q): %v", r, err)
		}
		if len(segs) == 0 {
			t.Errorf("%q 没有轮廓段", r)
		}
	}
}

func outFaceGID(t *testing.T, data []byte, r rune) (uint16, bool) {
	t.Helper()
	f, err := Open(writeTemp(t, data))
	if err != nil {
		t.Fatal(err)
	}
	face, err := f.Load(0)
	if err != nil {
		t.Fatal(err)
	}
	return face.GlyphIndex(r)
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestWOFFAndWOFF2Input(t *testing.T) {
	arialData := mustRead(t, winFont(t, "arial.ttf"))
	dir := t.TempDir()

	woff2Data, err := woff2.Encode(arialData, nil)
	if err != nil {
		t.Skipf("woff2.Encode 不可用: %v", err)
	}
	woff2Path := filepath.Join(dir, "arial.woff2")
	if err := os.WriteFile(woff2Path, woff2Data, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{woff2Path, filepath.Join(dir, "arial.woff")} {
		if filepath.Ext(path) == ".woff" {
			if err := os.WriteFile(path, encodeWOFF(arialData), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		f, err := Open(path)
		if err != nil {
			t.Fatalf("Open(%s): %v", path, err)
		}
		if len(f.Faces) != 1 || f.Faces[0].Family != "Arial" {
			t.Fatalf("%s: 解析结果异常: %+v", path, f.Faces)
		}
		face, err := f.Load(0)
		if err != nil {
			t.Fatalf("%s: Load: %v", path, err)
		}
		res, err := Merge(Options{Inputs: []Input{{Face: face, Presets: []string{"basic-latin"}}}})
		if err != nil {
			t.Fatalf("%s: Merge: %v", path, err)
		}
		// The base is the input itself, so every mapped character of Arial is
		// output: 95 requested ASCII characters plus the rest from the base.
		if res.Stats.Total != len(face.Codepoints()) {
			t.Errorf("%s: 输出字符数 = %d, 期望 %d", path, res.Stats.Total, len(face.Codepoints()))
		}
		if res.Stats.Requested != 95 || res.Stats.Contributions[0] != 95 {
			t.Errorf("%s: Requested=%d 贡献=%d, 期望 95", path, res.Stats.Requested, res.Stats.Contributions[0])
		}
		out := loadFace(t, writeTemp(t, res.Data), 0)
		if !out.Covers('A') || !out.Covers('~') {
			t.Errorf("%s: 输出缺少 ASCII 字符", path)
		}
	}
}

// encodeWOFF wraps an sfnt into a WOFF 1.0 container for testing.
func encodeWOFF(sfntData []byte) []byte {
	numTables := int(binary.BigEndian.Uint16(sfntData[4:]))
	type rec struct {
		tag   uint32
		off   uint32
		clen  uint32
		olen  uint32
		sum   uint32
		zdata []byte
	}
	recs := make([]rec, numTables)
	totalLen := 44 + 20*numTables
	flavor := binary.BigEndian.Uint32(sfntData)
	for i := 0; i < numTables; i++ {
		ent := sfntData[12+16*i:]
		tag := binary.BigEndian.Uint32(ent[0:])
		off := binary.BigEndian.Uint32(ent[8:])
		length := binary.BigEndian.Uint32(ent[12:])
		raw := sfntData[off : off+length]
		var zb bytes.Buffer
		zw, _ := zlib.NewWriterLevel(&zb, zlib.BestCompression)
		zw.Write(raw)
		zw.Close()
		z := zb.Bytes()
		if len(z) >= len(raw) {
			z = raw
		}
		recs[i] = rec{tag, uint32(totalLen), uint32(len(z)), length, binary.BigEndian.Uint32(ent[4:]), z}
		totalLen += len(z)
		for totalLen%4 != 0 {
			totalLen++
		}
	}
	out := make([]byte, 0, totalLen)
	out = appendU32(out, 0x774F4646)
	out = appendU32(out, flavor)
	out = appendU32(out, uint32(totalLen))
	out = appendU16(out, uint16(numTables))
	out = appendU16(out, 0)
	out = appendU32(out, uint32(len(sfntData)))
	out = appendU16(out, 1)
	out = appendU16(out, 0)
	for i := 0; i < 5; i++ { // metaOffset/Length/OrigLength, privOffset/Length
		out = appendU32(out, 0)
	}
	for _, r := range recs {
		out = appendU32(out, r.tag)
		out = appendU32(out, r.off)
		out = appendU32(out, r.clen)
		out = appendU32(out, r.olen)
		out = appendU32(out, r.sum)
	}
	for _, r := range recs {
		out = append(out, r.zdata...)
		for len(out)%4 != 0 {
			out = append(out, 0)
		}
	}
	return out
}

func writeTemp(t *testing.T, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "out.ttf")
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}
