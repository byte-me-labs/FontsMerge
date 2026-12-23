package presets

import "testing"

func TestGeneratedTables(t *testing.T) {
	if got := len(gb2312Level1); got != 3755 {
		t.Errorf("GB2312 一级汉字数量 = %d, 期望 3755", got)
	}
	if got := len(gb2312Level2); got != 3008 {
		t.Errorf("GB2312 二级汉字数量 = %d, 期望 3008", got)
	}
	if got := len(gscLevel1); got != 3500 {
		t.Errorf("通用规范汉字表一级 = %d, 期望 3500", got)
	}
	if got := len(gscLevel2); got != 3000 {
		t.Errorf("通用规范汉字表二级 = %d, 期望 3000", got)
	}
	if got := len(gscLevel3); got != 1605 {
		t.Errorf("通用规范汉字表三级 = %d, 期望 1605", got)
	}
}

func TestPresets(t *testing.T) {
	ids := map[string]bool{}
	for _, p := range All() {
		if ids[p.ID] {
			t.Errorf("预设 ID 重复: %s", p.ID)
		}
		ids[p.ID] = true
		cps := p.Codepoints()
		if len(cps) == 0 {
			t.Errorf("预设 %s 为空", p.ID)
		}
		for i := 1; i < len(cps); i++ {
			if cps[i] <= cps[i-1] {
				t.Errorf("预设 %s 的字符未排序或重复", p.ID)
				break
			}
		}
		if p.Count() != len(cps) {
			t.Errorf("预设 %s Count 不一致", p.ID)
		}
	}
	p, ok := ByID("gb2312-all")
	if !ok {
		t.Fatal("缺少 gb2312-all")
	}
	if p.Count() != 6763 {
		t.Errorf("GB2312 全部汉字 = %d, 期望 6763", p.Count())
	}
	p, _ = ByID("gsc-all")
	if p.Count() != 8105 {
		t.Errorf("通用规范汉字表全部 = %d, 期望 8105", p.Count())
	}
	p, _ = ByID("basic-latin")
	if p.Count() != 95 {
		t.Errorf("基本拉丁 = %d, 期望 95", p.Count())
	}
	// The ASCII sub-presets partition basic Latin.
	want := map[string]int{
		"ascii-digits":      10,
		"ascii-uppercase":   26,
		"ascii-lowercase":   26,
		"ascii-punctuation": 33,
	}
	union := map[rune]bool{}
	for id, n := range want {
		p, ok := ByID(id)
		if !ok {
			t.Errorf("缺少预设 %s", id)
			continue
		}
		if p.Count() != n {
			t.Errorf("%s 字符数 = %d, 期望 %d", id, p.Count(), n)
		}
		for _, c := range p.Codepoints() {
			if union[c] {
				t.Errorf("ASCII 子预设字符重复: U+%04X", c)
			}
			union[c] = true
		}
	}
	basic, _ := ByID("basic-latin")
	for _, c := range basic.Codepoints() {
		if !union[c] {
			t.Errorf("基本拉丁字符 U+%04X 不在任何子预设中", c)
		}
	}
	if len(union) != basic.Count() {
		t.Errorf("ASCII 子预设并集 = %d 个字符, 期望 %d", len(union), basic.Count())
	}
	if digits, _ := ByID("ascii-digits"); string(digits.Codepoints()) != "0123456789" {
		t.Errorf("ASCII 数字 = %q", string(digits.Codepoints()))
	}
	if upper, _ := ByID("ascii-uppercase"); string(upper.Codepoints()) != "ABCDEFGHIJKLMNOPQRSTUVWXYZ" {
		t.Errorf("ASCII 大写字母 = %q", string(upper.Codepoints()))
	}
	if lower, _ := ByID("ascii-lowercase"); string(lower.Codepoints()) != "abcdefghijklmnopqrstuvwxyz" {
		t.Errorf("ASCII 小写字母 = %q", string(lower.Codepoints()))
	}
	if punct, _ := ByID("ascii-punctuation"); string(punct.Codepoints()) != ` !"#$%&'()*+,-./:;<=>?@[\]^_`+"`"+`{|}~` {
		t.Errorf("ASCII 标点与符号 = %q", string(punct.Codepoints()))
	}
	groups := Groups()
	if len(groups) == 0 {
		t.Error("没有分组")
	}
	seen := map[string]bool{}
	for _, g := range groups {
		if seen[g] {
			t.Errorf("分组重复: %s", g)
		}
		seen[g] = true
	}
}
