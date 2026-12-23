// Package presets lists the character sets a source font can contribute.
package presets

import (
	"sort"
	"sync"
)

// AllID is the special preset meaning "every character the font maps".
const AllID = "all"

// Range is an inclusive code point range.
type Range struct {
	Lo, Hi rune
}

// Preset is one named set of code points.
type Preset struct {
	ID     string
	Name   string
	Group  string
	Ranges []Range

	extra []rune // explicit code points added to the ranges

	once  sync.Once
	chars []rune
}

// Codepoints returns the preset's code points in ascending order, without
// duplicates and without surrogates.
func (p *Preset) Codepoints() []rune {
	p.once.Do(func() {
		seen := make(map[rune]struct{})
		add := func(r rune) {
			if r < 0 || r > 0x10FFFF || (r >= 0xD800 && r <= 0xDFFF) {
				return
			}
			seen[r] = struct{}{}
		}
		for _, rg := range p.Ranges {
			for r := rg.Lo; r <= rg.Hi; r++ {
				add(r)
			}
		}
		for _, r := range p.extra {
			add(r)
		}
		out := make([]rune, 0, len(seen))
		for r := range seen {
			out = append(out, r)
		}
		sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
		p.chars = out
	})
	return p.chars
}

// Count returns the number of code points in the preset.
func (p *Preset) Count() int { return len(p.Codepoints()) }

func r(lo, hi rune) Range { return Range{lo, hi} }

var all = []*Preset{
	// ---- 拉丁与字母 ----
	{ID: "basic-latin", Name: "基本拉丁（ASCII）", Group: "拉丁与字母", Ranges: []Range{r(0x0020, 0x007E)}},
	// Finer pieces of basic Latin; together they partition 0x0020–0x007E.
	{ID: "ascii-digits", Name: "ASCII 数字（0–9）", Group: "拉丁与字母", Ranges: []Range{r(0x0030, 0x0039)}},
	{ID: "ascii-uppercase", Name: "ASCII 大写字母（A–Z）", Group: "拉丁与字母", Ranges: []Range{r(0x0041, 0x005A)}},
	{ID: "ascii-lowercase", Name: "ASCII 小写字母（a–z）", Group: "拉丁与字母", Ranges: []Range{r(0x0061, 0x007A)}},
	{ID: "ascii-punctuation", Name: "ASCII 标点与符号（含空格）", Group: "拉丁与字母", Ranges: []Range{r(0x0020, 0x002F), r(0x003A, 0x0040), r(0x005B, 0x0060), r(0x007B, 0x007E)}},
	{ID: "latin-1", Name: "拉丁-1 补充", Group: "拉丁与字母", Ranges: []Range{r(0x00A0, 0x00FF)}},
	{ID: "latin-ext-a", Name: "拉丁扩展-A", Group: "拉丁与字母", Ranges: []Range{r(0x0100, 0x017F)}},
	{ID: "latin-ext-b", Name: "拉丁扩展-B", Group: "拉丁与字母", Ranges: []Range{r(0x0180, 0x024F)}},
	{ID: "ipa", Name: "国际音标扩展", Group: "拉丁与字母", Ranges: []Range{r(0x0250, 0x02AF)}},
	{ID: "combining-marks", Name: "组合附加符号", Group: "拉丁与字母", Ranges: []Range{r(0x0300, 0x036F)}},
	{ID: "greek", Name: "希腊文", Group: "拉丁与字母", Ranges: []Range{r(0x0370, 0x03FF)}},
	{ID: "cyrillic", Name: "西里尔文", Group: "拉丁与字母", Ranges: []Range{r(0x0400, 0x04FF)}},
	{ID: "hebrew", Name: "希伯来文", Group: "拉丁与字母", Ranges: []Range{r(0x0590, 0x05FF)}},
	{ID: "arabic", Name: "阿拉伯文", Group: "拉丁与字母", Ranges: []Range{r(0x0600, 0x06FF)}},
	{ID: "thai", Name: "泰文", Group: "拉丁与字母", Ranges: []Range{r(0x0E00, 0x0E7F)}},

	// ---- 标点与符号 ----
	{ID: "general-punctuation", Name: "通用标点", Group: "标点与符号", Ranges: []Range{r(0x2000, 0x206F)}},
	{ID: "super-subscripts", Name: "上标与下标", Group: "标点与符号", Ranges: []Range{r(0x2070, 0x209F)}},
	{ID: "currency", Name: "货币符号", Group: "标点与符号", Ranges: []Range{r(0x20A0, 0x20CF)}},
	{ID: "letterlike", Name: "字母式符号", Group: "标点与符号", Ranges: []Range{r(0x2100, 0x214F)}},
	{ID: "number-forms", Name: "数字形式", Group: "标点与符号", Ranges: []Range{r(0x2150, 0x218F)}},
	{ID: "arrows", Name: "箭头", Group: "标点与符号", Ranges: []Range{r(0x2190, 0x21FF)}},
	{ID: "math-operators", Name: "数学运算符", Group: "标点与符号", Ranges: []Range{r(0x2200, 0x22FF)}},
	{ID: "box-drawing", Name: "制表符（方框绘制）", Group: "标点与符号", Ranges: []Range{r(0x2500, 0x257F)}},
	{ID: "block-elements", Name: "块元素", Group: "标点与符号", Ranges: []Range{r(0x2580, 0x259F)}},
	{ID: "geometric-shapes", Name: "几何图形", Group: "标点与符号", Ranges: []Range{r(0x25A0, 0x25FF)}},
	{ID: "misc-symbols", Name: "杂项符号", Group: "标点与符号", Ranges: []Range{r(0x2600, 0x26FF)}},
	{ID: "dingbats", Name: "装饰符号", Group: "标点与符号", Ranges: []Range{r(0x2700, 0x27BF)}},

	// ---- 中日韩 ----
	{ID: "cjk-symbols", Name: "中日韩符号和标点", Group: "中日韩", Ranges: []Range{r(0x3000, 0x303F)}},
	{ID: "hiragana", Name: "平假名", Group: "中日韩", Ranges: []Range{r(0x3040, 0x309F)}},
	{ID: "katakana", Name: "片假名", Group: "中日韩", Ranges: []Range{r(0x30A0, 0x30FF)}},
	{ID: "bopomofo", Name: "注音符号", Group: "中日韩", Ranges: []Range{r(0x3100, 0x312F)}},
	{ID: "hangul-jamo", Name: "谚文兼容字母", Group: "中日韩", Ranges: []Range{r(0x3130, 0x318F)}},
	{ID: "hangul-syllables", Name: "谚文音节", Group: "中日韩", Ranges: []Range{r(0xAC00, 0xD7A3)}},
	{ID: "halfwidth-fullwidth", Name: "半角及全角形式", Group: "中日韩", Ranges: []Range{r(0xFF00, 0xFFEF)}},
	{ID: "cjk-unified", Name: "中日韩统一表意文字（基本区）", Group: "中日韩", Ranges: []Range{r(0x4E00, 0x9FFF)}},
	{ID: "cjk-ext-a", Name: "中日韩统一表意文字扩展-A", Group: "中日韩", Ranges: []Range{r(0x3400, 0x4DBF)}},
	{ID: "cjk-compat", Name: "中日韩兼容表意文字", Group: "中日韩", Ranges: []Range{r(0xF900, 0xFAFF)}},
	{ID: "cjk-ext-b", Name: "中日韩统一表意文字扩展-B", Group: "中日韩", Ranges: []Range{r(0x20000, 0x2A6DF)}},

	// ---- 汉字分级 ----
	{ID: "gb2312-level1", Name: "GB2312 一级汉字（3755 字）", Group: "汉字分级", extra: gb2312Level1},
	{ID: "gb2312-level2", Name: "GB2312 二级汉字（3008 字）", Group: "汉字分级", extra: gb2312Level2},
	{ID: "gb2312-all", Name: "GB2312 全部汉字（6763 字）", Group: "汉字分级", extra: concat(gb2312Level1, gb2312Level2)},
	{ID: "gsc-level1", Name: "通用规范汉字表 一级（3500 字）", Group: "汉字分级", extra: gscLevel1},
	{ID: "gsc-level2", Name: "通用规范汉字表 二级（3000 字）", Group: "汉字分级", extra: gscLevel2},
	{ID: "gsc-level3", Name: "通用规范汉字表 三级（1605 字）", Group: "汉字分级", extra: gscLevel3},
	{ID: "gsc-all", Name: "通用规范汉字表 全部（8105 字）", Group: "汉字分级", extra: concat(gscLevel1, gscLevel2, gscLevel3)},

	// ---- Emoji ----
	{ID: "emoji-misc", Name: "杂项符号与象形文字（Emoji）", Group: "符号表情", Ranges: []Range{r(0x1F300, 0x1F5FF)}},
	{ID: "emoji-emoticons", Name: "表情符号（Emoji）", Group: "符号表情", Ranges: []Range{r(0x1F600, 0x1F64F)}},
	{ID: "emoji-transport", Name: "交通与地图符号（Emoji）", Group: "符号表情", Ranges: []Range{r(0x1F680, 0x1F6FF)}},
	{ID: "emoji-supplemental", Name: "补充符号与象形文字（Emoji）", Group: "符号表情", Ranges: []Range{r(0x1F900, 0x1F9FF)}},
}

var (
	byID  map[string]*Preset
	group []string
)

func init() {
	byID = make(map[string]*Preset, len(all))
	for _, p := range all {
		byID[p.ID] = p
		seen := false
		for _, g := range group {
			if g == p.Group {
				seen = true
				break
			}
		}
		if !seen {
			group = append(group, p.Group)
		}
	}
}

func concat(lists ...[]rune) []rune {
	n := 0
	for _, l := range lists {
		n += len(l)
	}
	out := make([]rune, 0, n)
	for _, l := range lists {
		out = append(out, l...)
	}
	return out
}

// All returns every preset in display order.
func All() []*Preset { return all }

// Groups returns the display order of preset groups.
func Groups() []string { return group }

// ByID looks a preset up by ID.
func ByID(id string) (*Preset, bool) {
	p, ok := byID[id]
	return p, ok
}
