package fontmerge

import (
	"errors"
	"fmt"
	"math"
	"sort"

	"github.com/byte-me-labs/fontsmerge/internal/presets"
)

// Input pairs one source face with the presets it requests.
type Input struct {
	Face    *Face
	Presets []string // preset IDs; presets.AllID means every mapped code point
}

// Options configures a merge.
type Options struct {
	Inputs []Input
	// BaseIndex selects the input supplying the base when Base is nil.
	BaseIndex int
	// Base, when non-nil, is the base face instead of Inputs[BaseIndex]. The
	// base supplies names and metrics, and fills in every character that no
	// input claims through its selected presets.
	Base       *Face
	FamilyName string // empty keeps the base family name
	StyleName  string // empty keeps the base style name
	// Progress, when set, is called from the merging goroutine with the number
	// of output code points handled so far and the total.
	Progress func(done, total int)
}

// Stats summarizes which characters are output and who supplies them.
type Stats struct {
	Requested        int    // characters requested by the selected presets
	Total            int    // number of output characters, including base-only characters
	Contributions    []int  // per input: how many characters it supplies
	BaseContribution int    // characters filled in by the base font
	Missing          []rune // requested characters that neither inputs nor the base cover, sorted
	Glyphs           int    // glyphs written, including .notdef
}

// Result is a finished merged font.
type Result struct {
	Data  []byte
	Stats Stats
}

// PresetCodepoints expands a preset ID against a face. The special ID
// presets.AllID expands to every code point the face maps to.
func PresetCodepoints(face *Face, presetID string) ([]rune, error) {
	if presetID == presets.AllID {
		return face.Codepoints(), nil
	}
	p, ok := presets.ByID(presetID)
	if !ok {
		return nil, fmt.Errorf("未知的字符集预设: %s", presetID)
	}
	return p.Codepoints(), nil
}

// PresetCoverage counts how many code points of a preset the face covers.
func PresetCoverage(face *Face, presetID string) (covered, total int, err error) {
	cps, err := PresetCodepoints(face, presetID)
	if err != nil {
		return 0, 0, err
	}
	if presetID == presets.AllID {
		return len(cps), len(cps), nil
	}
	for _, r := range cps {
		if face.Covers(r) {
			covered++
		}
	}
	return covered, len(cps), nil
}

// claimedSets expands every input's selected presets into the set of code
// points that input offers to supply. It returns the per-input sets and the
// sorted union of all requested code points.
func claimedSets(inputs []Input) ([]map[rune]struct{}, []rune, error) {
	sets := make([]map[rune]struct{}, len(inputs))
	union := make(map[rune]struct{})
	for i, in := range inputs {
		if in.Face == nil {
			return nil, nil, errors.New("字体未加载")
		}
		set := make(map[rune]struct{})
		for _, id := range in.Presets {
			cps, err := PresetCodepoints(in.Face, id)
			if err != nil {
				return nil, nil, err
			}
			for _, r := range cps {
				if _, ok := set[r]; ok {
					continue
				}
				set[r] = struct{}{}
				union[r] = struct{}{}
			}
		}
		sets[i] = set
	}
	requested := make([]rune, 0, len(union))
	for r := range union {
		requested = append(requested, r)
	}
	sort.Slice(requested, func(i, j int) bool { return requested[i] < requested[j] })
	return sets, requested, nil
}

// faceGlyph identifies a glyph in one source face.
type faceGlyph struct {
	face *Face
	gid  uint16
}

// assignment maps each output code point to the face that supplies it. input
// is the index into Inputs, or len(Inputs) when the base font supplies it.
type assignment struct {
	cp    rune
	input int
	gid   uint16
}

// sortedUnion merges two sorted, duplicate-free code point slices.
func sortedUnion(a, b []rune) []rune {
	out := make([]rune, 0, len(a)+len(b))
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] < b[j]:
			out = append(out, a[i])
			i++
		case b[j] < a[i]:
			out = append(out, b[j])
			j++
		default:
			out = append(out, a[i])
			i++
			j++
		}
	}
	out = append(out, a[i:]...)
	return append(out, b[j:]...)
}

// assign decides who supplies each output code point. A requested code point
// goes to the first input that claims it through a selected preset and
// covers it. Every remaining character — requested ones no claiming input
// covers and all base characters nobody claimed — falls back to the base
// font. Requested characters the base does not cover either are missing.
func assign(inputs []Input, claimed []map[rune]struct{}, requested []rune, base *Face) (assigned []assignment, missing []rune, contrib []int, baseContrib int) {
	contrib = make([]int, len(inputs))
	cps := sortedUnion(requested, base.Codepoints())
	assigned = make([]assignment, 0, len(cps))
	for _, cp := range cps {
		found := false
		for i := range inputs {
			if _, ok := claimed[i][cp]; !ok {
				continue
			}
			gid, ok := inputs[i].Face.GlyphIndex(cp)
			if !ok {
				continue
			}
			assigned = append(assigned, assignment{cp: cp, input: i, gid: gid})
			contrib[i]++
			found = true
			break
		}
		if !found {
			if gid, ok := base.GlyphIndex(cp); ok {
				assigned = append(assigned, assignment{cp: cp, input: len(inputs), gid: gid})
				baseContrib++
				continue
			}
			// Not covered by the base either. Only requested characters can
			// be missing; base-only characters are always covered by the base.
			if isRequested(requested, cp) {
				missing = append(missing, cp)
			}
		}
	}
	return assigned, missing, contrib, baseContrib
}

// isRequested reports whether cp is in the sorted slice requested.
func isRequested(requested []rune, cp rune) bool {
	i := sort.Search(len(requested), func(i int) bool { return requested[i] >= cp })
	return i < len(requested) && requested[i] == cp
}

func sourceFace(inputs []Input, base *Face, a assignment) *Face {
	if a.input < len(inputs) {
		return inputs[a.input].Face
	}
	return base
}

// Analyze computes the merge statistics without generating outlines. base must
// not be nil.
func Analyze(inputs []Input, base *Face) (Stats, error) {
	if base == nil {
		return Stats{}, errors.New("基准字体未加载")
	}
	claimed, requested, err := claimedSets(inputs)
	if err != nil {
		return Stats{}, err
	}
	assigned, missing, contrib, baseContrib := assign(inputs, claimed, requested, base)
	// Distinct (face, glyph) pairs become glyphs; code points that share a
	// source glyph are mapped to the same output glyph.
	used := make(map[faceGlyph]struct{})
	for _, a := range assigned {
		used[faceGlyph{sourceFace(inputs, base, a), a.gid}] = struct{}{}
	}
	return Stats{
		Requested:        len(requested),
		Total:            len(assigned),
		Contributions:    contrib,
		BaseContribution: baseContrib,
		Missing:          missing,
		Glyphs:           len(used) + 1,
	}, nil
}

// Merge builds the merged TrueType font.
func Merge(opts Options) (*Result, error) {
	inputs := opts.Inputs
	if len(inputs) == 0 {
		return nil, errors.New("请先添加至少一个字体")
	}
	base := opts.Base
	if base == nil {
		if opts.BaseIndex < 0 || opts.BaseIndex >= len(inputs) {
			return nil, errors.New("基准字体索引无效")
		}
		base = inputs[opts.BaseIndex].Face
	}
	if base == nil {
		return nil, errors.New("基准字体未加载")
	}
	claimed, requested, err := claimedSets(inputs)
	if err != nil {
		return nil, err
	}
	assigned, missing, contrib, baseContrib := assign(inputs, claimed, requested, base)
	if len(assigned) == 0 {
		return nil, errors.New("所选字符集没有任何可输出的字符")
	}

	family := opts.FamilyName
	if family == "" {
		family = base.Info.Family
	}
	style := opts.StyleName
	if style == "" {
		style = base.Info.Subfamily
	}
	if len(assigned) > 65534 {
		return nil, fmt.Errorf("字符合计 %d 个，超过单字体 65535 个字形的上限", len(assigned))
	}

	progress := opts.Progress
	total := len(assigned)

	glyphs := make([]outGlyph, 0, len(assigned)+1)
	// Glyph 0 is .notdef, taken from the base font.
	notdefAdv := base.Advance(0)
	notdefContours, err := base.GlyphOutline(0)
	if err != nil {
		notdefContours = nil
	}
	glyphs = append(glyphs, outGlyph{contours: notdefContours, advance: notdefAdv})

	cmapMap := make(map[rune]uint16, len(assigned))
	glyphOf := make(map[faceGlyph]uint16)
	for n, a := range assigned {
		src := sourceFace(inputs, base, a)
		key := faceGlyph{src, a.gid}
		outGID, ok := glyphOf[key]
		if !ok {
			if len(glyphs) >= 65535 {
				return nil, fmt.Errorf("字符合计 %d 个，超过单字体 65535 个字形的上限", len(assigned))
			}
			contours, err := src.GlyphOutline(a.gid)
			if err != nil {
				return nil, fmt.Errorf("提取 %s 中的字符 %q (U+%04X) 失败: %w", src.Info.Family, a.cp, a.cp, err)
			}
			scale := 1.0
			if src != base {
				scale = float64(base.Info.UnitsPerEm) / float64(src.Info.UnitsPerEm)
				contours = scaleContours(contours, scale, scale)
			}
			adv := uint32(math.Round(float64(src.Advance(a.gid)) * scale))
			if adv > 0xFFFF {
				adv = 0xFFFF
			}
			outGID = uint16(len(glyphs))
			glyphs = append(glyphs, outGlyph{contours: contours, advance: uint16(adv)})
			glyphOf[key] = outGID
		}
		cmapMap[a.cp] = outGID
		if progress != nil && (n%128 == 127 || n == total-1) {
			progress(n+1, total)
		}
	}

	data, err := buildTTF(base, glyphs, cmapMap, family, style)
	if err != nil {
		return nil, err
	}
	return &Result{
		Data: data,
		Stats: Stats{
			Requested:        len(requested),
			Total:            len(assigned),
			Contributions:    contrib,
			BaseContribution: baseContrib,
			Missing:          missing,
			Glyphs:           len(glyphs),
		},
	}, nil
}
