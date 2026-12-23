package fontmerge

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
	"unicode/utf16"
)

// outGlyph is one glyph ready to be written into the merged glyf table.
type outGlyph struct {
	contours []Contour // scaled to the base font's units per em
	advance  uint16
}

// encodedGlyph is the binary form of one glyph plus the numbers maxp and the
// global bounding box need.
type encodedGlyph struct {
	data      []byte
	xMin      int16
	yMin      int16
	xMax      int16
	yMax      int16
	lsb       int16
	advance   uint16
	empty     bool
	numPoints int
	numCont   int
}

func encodeGlyph(g outGlyph) (encodedGlyph, error) {
	eg := encodedGlyph{advance: g.advance}
	if len(g.contours) == 0 {
		eg.empty = true
		return eg, nil
	}

	var contours [][]int
	var flags []byte
	var xs, ys []int
	total := 0
	for _, c := range g.contours {
		var pts []int
		startIdx := len(xs)
		for _, p := range c {
			x := int(math.Round(p.X))
			y := int(math.Round(p.Y))
			if x < -32768 || x > 32767 || y < -32768 || y > 32767 {
				return eg, errors.New("字形坐标超出 TrueType 范围（-32768..32767）")
			}
			// Drop an on-curve point that repeats the previous on-curve point.
			if len(xs) > startIdx && p.On && flags[len(flags)-1]&1 != 0 &&
				xs[len(xs)-1] == x && ys[len(ys)-1] == y {
				continue
			}
			xs = append(xs, x)
			ys = append(ys, y)
			if p.On {
				flags = append(flags, 0x01)
			} else {
				flags = append(flags, 0x00)
			}
			pts = append(pts, total)
			total++
		}
		if len(pts) < 2 {
			// Remove the points of a contour that collapsed to nothing.
			xs = xs[:total-len(pts)]
			ys = ys[:total-len(pts)]
			flags = flags[:total-len(pts)]
			total -= len(pts)
			continue
		}
		contours = append(contours, pts)
	}
	if len(contours) == 0 {
		eg.empty = true
		return eg, nil
	}
	if len(contours) > 32767 {
		return eg, errors.New("字形轮廓数量过多")
	}
	if total > 65535 {
		return eg, errors.New("字形点数过多")
	}

	xMin, yMin := xs[0], ys[0]
	xMax, yMax := xs[0], ys[0]
	for i := 1; i < total; i++ {
		if xs[i] < xMin {
			xMin = xs[i]
		}
		if xs[i] > xMax {
			xMax = xs[i]
		}
		if ys[i] < yMin {
			yMin = ys[i]
		}
		if ys[i] > yMax {
			yMax = ys[i]
		}
	}

	var xBytes, yBytes []byte
	px, py := 0, 0
	for i := 0; i < total; i++ {
		dx := xs[i] - px
		dy := ys[i] - py
		px, py = xs[i], ys[i]
		switch {
		case dx == 0:
			flags[i] |= 0x10
		case dx >= -255 && dx <= 255:
			flags[i] |= 0x02
			if dx > 0 {
				flags[i] |= 0x10
				xBytes = append(xBytes, byte(dx))
			} else {
				xBytes = append(xBytes, byte(-dx))
			}
		default:
			xBytes = append(xBytes, byte(dx>>8), byte(dx))
		}
		switch {
		case dy == 0:
			flags[i] |= 0x20
		case dy >= -255 && dy <= 255:
			flags[i] |= 0x04
			if dy > 0 {
				flags[i] |= 0x20
				yBytes = append(yBytes, byte(dy))
			} else {
				yBytes = append(yBytes, byte(-dy))
			}
		default:
			yBytes = append(yBytes, byte(dy>>8), byte(dy))
		}
	}

	// Compress runs of identical flags.
	var flagBytes []byte
	for i := 0; i < len(flags); {
		j := i
		for j+1 < len(flags) && flags[j+1] == flags[i] && j-i < 255 {
			j++
		}
		rep := j - i
		if rep > 0 {
			flagBytes = append(flagBytes, flags[i]|0x08, byte(rep))
		} else {
			flagBytes = append(flagBytes, flags[i])
		}
		i = j + 1
	}

	buf := make([]byte, 0, 10+2*len(contours)+2+len(flagBytes)+len(xBytes)+len(yBytes)+1)
	buf = appendI16(buf, int16(len(contours)))
	buf = appendI16(buf, int16(xMin))
	buf = appendI16(buf, int16(yMin))
	buf = appendI16(buf, int16(xMax))
	buf = appendI16(buf, int16(yMax))
	last := -1
	for _, c := range contours {
		last = c[len(c)-1]
		buf = appendU16(buf, uint16(last))
	}
	buf = appendU16(buf, 0) // instructionLength
	buf = append(buf, flagBytes...)
	buf = append(buf, xBytes...)
	buf = append(buf, yBytes...)
	if len(buf)%2 != 0 {
		buf = append(buf, 0)
	}
	eg.data = buf
	eg.xMin, eg.yMin, eg.xMax, eg.yMax = int16(xMin), int16(yMin), int16(xMax), int16(yMax)
	eg.lsb = int16(xMin)
	eg.numPoints = total
	eg.numCont = len(contours)
	if eg.lsb != eg.xMin {
		return eg, errors.New("内部错误：lsb 与 xMin 不一致")
	}
	return eg, nil
}

// buildTTF assembles a complete TrueType font from the base face's metrics,
// the prepared glyphs and the code point → glyph mapping.
func buildTTF(base *Face, glyphs []outGlyph, cmapMap map[rune]uint16, family, style string) ([]byte, error) {
	if len(glyphs) == 0 || len(glyphs) > 65535 {
		return nil, errors.New("字形数量无效")
	}
	if len(cmapMap) == 0 {
		return nil, errors.New("没有可输出的字符")
	}

	encoded := make([]encodedGlyph, len(glyphs))
	var glyfBuf []byte
	loca := make([]uint32, len(glyphs)+1)
	maxPoints, maxContours := 0, 0
	var gXMin, gYMin, gXMax, gYMax int16
	haveBBox := false
	for i, g := range glyphs {
		eg, err := encodeGlyph(g)
		if err != nil {
			return nil, fmt.Errorf("字形 %d: %w", i, err)
		}
		encoded[i] = eg
		loca[i] = uint32(len(glyfBuf))
		glyfBuf = append(glyfBuf, eg.data...)
		if !eg.empty {
			if eg.numPoints > maxPoints {
				maxPoints = eg.numPoints
			}
			if eg.numCont > maxContours {
				maxContours = eg.numCont
			}
			if !haveBBox {
				gXMin, gYMin, gXMax, gYMax = eg.xMin, eg.yMin, eg.xMax, eg.yMax
				haveBBox = true
			} else {
				if eg.xMin < gXMin {
					gXMin = eg.xMin
				}
				if eg.yMin < gYMin {
					gYMin = eg.yMin
				}
				if eg.xMax > gXMax {
					gXMax = eg.xMax
				}
				if eg.yMax > gYMax {
					gYMax = eg.yMax
				}
			}
		}
	}
	loca[len(glyphs)] = uint32(len(glyfBuf))

	locaBuf := make([]byte, 4*len(loca))
	for i, v := range loca {
		binary.BigEndian.PutUint32(locaBuf[4*i:], v)
	}

	// hmtx and hhea statistics.
	hmtxBuf := make([]byte, 0, 4*len(encoded))
	var advMax uint16
	minLSB, minRSB, maxExtent := int32(1<<30), int32(1<<30), int32(-(1 << 30))
	for _, eg := range encoded {
		hmtxBuf = appendU16(hmtxBuf, eg.advance)
		hmtxBuf = appendI16(hmtxBuf, eg.lsb)
		if eg.advance > advMax {
			advMax = eg.advance
		}
		width := int32(eg.xMax) - int32(eg.xMin)
		if eg.empty {
			width = 0
		}
		lsb := int32(eg.lsb)
		rsb := int32(eg.advance) - lsb - width
		extent := lsb + width
		if lsb < minLSB {
			minLSB = lsb
		}
		if rsb < minRSB {
			minRSB = rsb
		}
		if extent > maxExtent {
			maxExtent = extent
		}
	}
	if minLSB == 1<<30 {
		minLSB, minRSB, maxExtent = 0, 0, 0
	}

	// head
	head := base.table(tag("head"))
	if len(head) < 54 {
		return nil, errors.New("head 表不完整")
	}
	binary.BigEndian.PutUint32(head[8:], 0) // checkSumAdjustment, fixed at the end
	binary.BigEndian.PutUint32(head[12:], 0x5F0F3CF5)
	binary.BigEndian.PutUint16(head[18:], uint16(base.Info.UnitsPerEm))
	modified := uint64(time.Now().Unix()) + 2082844800
	binary.BigEndian.PutUint64(head[28:], modified)
	binary.BigEndian.PutUint16(head[36:], uint16(gXMin))
	binary.BigEndian.PutUint16(head[38:], uint16(gYMin))
	binary.BigEndian.PutUint16(head[40:], uint16(gXMax))
	binary.BigEndian.PutUint16(head[42:], uint16(gYMax))
	binary.BigEndian.PutUint16(head[50:], 1) // indexToLocFormat: long
	binary.BigEndian.PutUint16(head[52:], 0) // glyphDataFormat

	// hhea
	hhea := base.table(tag("hhea"))
	if len(hhea) < 36 {
		return nil, errors.New("hhea 表不完整")
	}
	binary.BigEndian.PutUint16(hhea[10:], advMax)
	binary.BigEndian.PutUint16(hhea[12:], uint16(int16(clampInt32(minLSB, -32768, 32767))))
	binary.BigEndian.PutUint16(hhea[14:], uint16(int16(clampInt32(minRSB, -32768, 32767))))
	binary.BigEndian.PutUint16(hhea[16:], uint16(int16(clampInt32(maxExtent, -32768, 32767))))
	binary.BigEndian.PutUint16(hhea[34:], uint16(len(glyphs)))

	// maxp version 1.0
	maxp := make([]byte, 32)
	binary.BigEndian.PutUint32(maxp[0:], 0x00010000)
	binary.BigEndian.PutUint16(maxp[4:], uint16(len(glyphs)))
	binary.BigEndian.PutUint16(maxp[6:], uint16(maxPoints))
	binary.BigEndian.PutUint16(maxp[8:], uint16(maxContours))
	binary.BigEndian.PutUint16(maxp[14:], 1) // maxZones

	// OS/2
	os2 := base.table(tag("OS/2"))
	if len(os2) < 68 {
		os2 = make([]byte, 96)
		binary.BigEndian.PutUint16(os2[0:], 4)
		copy(os2[58:62], []byte{0, 0, 0, 0})
	}
	first, last := uint16(0xFFFF), uint16(0)
	for cp := range cmapMap {
		if cp <= 0xFFFF {
			if uint16(cp) < first {
				first = uint16(cp)
			}
			if uint16(cp) > last {
				last = uint16(cp)
			}
		} else {
			last = 0xFFFF
			if first == 0xFFFF {
				first = 0xFFFF
			}
		}
	}
	if first == 0xFFFF && last == 0 {
		first = 0
	}
	binary.BigEndian.PutUint16(os2[64:], first)
	binary.BigEndian.PutUint16(os2[66:], last)

	// post version 3.0
	post := make([]byte, 32)
	binary.BigEndian.PutUint32(post[0:], 0x00030000)
	if old := base.table(tag("post")); len(old) >= 32 {
		copy(post[4:32], old[4:32])
	} else {
		binary.BigEndian.PutUint16(post[8:], 0xFF9C) // underlinePosition = -100
		binary.BigEndian.PutUint16(post[10:], 50)
	}

	// name
	name := buildNameTable(base, family, style)

	// cmap
	cmap := buildCmap(cmapMap)

	tables := map[Tag][]byte{
		tag("head"): head,
		tag("hhea"): hhea,
		tag("maxp"): maxp,
		tag("OS/2"): os2,
		tag("hmtx"): hmtxBuf,
		tag("cmap"): cmap,
		tag("post"): post,
		tag("name"): name,
		tag("glyf"): glyfBuf,
		tag("loca"): locaBuf,
	}
	return assembleSFNT(tables)
}

func clampInt32(v, lo, hi int32) int32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func assembleSFNT(tables map[Tag][]byte) ([]byte, error) {
	if len(tables) == 0 {
		return nil, errors.New("没有可写入的表")
	}
	tags := make([]Tag, 0, len(tables))
	for t := range tables {
		tags = append(tags, t)
	}
	sort.Slice(tags, func(i, j int) bool { return tags[i] < tags[j] })

	n := len(tags)
	searchRange := 1
	entrySelector := 0
	for searchRange*2 <= n {
		searchRange *= 2
		entrySelector++
	}
	searchRange *= 16
	rangeShift := n*16 - searchRange

	headerLen := 12 + 16*n
	out := make([]byte, headerLen)
	binary.BigEndian.PutUint32(out[0:], 0x00010000)
	binary.BigEndian.PutUint16(out[4:], uint16(n))
	binary.BigEndian.PutUint16(out[6:], uint16(searchRange))
	binary.BigEndian.PutUint16(out[8:], uint16(entrySelector))
	binary.BigEndian.PutUint16(out[10:], uint16(rangeShift))

	headOffset := -1
	for i, t := range tags {
		data := tables[t]
		for len(out)%4 != 0 {
			out = append(out, 0)
		}
		off := len(out)
		if t == tag("head") {
			headOffset = off
		}
		rec := out[12+16*i:]
		binary.BigEndian.PutUint32(rec[0:], uint32(t))
		binary.BigEndian.PutUint32(rec[4:], checksum(data))
		binary.BigEndian.PutUint32(rec[8:], uint32(off))
		binary.BigEndian.PutUint32(rec[12:], uint32(len(data)))
		out = append(out, data...)
	}
	for len(out)%4 != 0 {
		out = append(out, 0)
	}
	if headOffset >= 0 {
		adjust := uint32(0xB1B0AFBA) - checksum(out)
		binary.BigEndian.PutUint32(out[headOffset+8:], adjust)
	}
	return out, nil
}

func checksum(data []byte) uint32 {
	var sum uint32
	for i := 0; i < len(data); i += 4 {
		var w uint32
		for k := 0; k < 4; k++ {
			w <<= 8
			if i+k < len(data) {
				w |= uint32(data[i+k])
			}
		}
		sum += w
	}
	return sum
}

func buildNameTable(base *Face, family, style string) []byte {
	var baseNames *nameTable
	if raw, ok := base.tables[tag("name")]; ok {
		baseNames = parseNameTable(raw)
	} else {
		baseNames = &nameTable{}
	}
	family = strings.TrimSpace(family)
	style = strings.TrimSpace(style)
	if style == "" {
		style = "Regular"
	}
	full := family + " " + style
	version := baseNames.get(5)
	if strings.TrimSpace(version) == "" {
		version = "Version 1.000"
	}
	psName := sanitizePostScriptName(family + "-" + style)
	unique := full + " " + version + " (FontsMerge)"

	values := map[uint16]string{
		1:  family,
		2:  style,
		3:  unique,
		4:  full,
		5:  version,
		6:  psName,
		16: family,
		17: style,
	}
	if v := baseNames.get(0); v != "" {
		values[0] = v
	}
	if v := baseNames.get(13); v != "" {
		values[13] = v
	}
	if v := baseNames.get(14); v != "" {
		values[14] = v
	}

	type rec struct {
		platform, encoding, language, nameID uint16
		offset, length                       uint16
	}
	var records []rec
	var storage []byte

	add := func(platform, encoding, language, nameID uint16, s string) {
		if s == "" {
			return
		}
		var enc []byte
		switch platform {
		case 3:
			u := utf16.Encode([]rune(s))
			enc = make([]byte, 2*len(u))
			for i, v := range u {
				binary.BigEndian.PutUint16(enc[2*i:], v)
			}
		case 1:
			enc = make([]byte, len([]rune(s)))
			for i, r := range []rune(s) {
				if r >= 0x20 && r <= 0x7E {
					enc[i] = byte(r)
				} else {
					enc[i] = '?'
				}
			}
		}
		if len(enc) > 0xFFFF || len(storage)+len(enc) > 0xFFFF {
			return
		}
		records = append(records, rec{platform, encoding, language, nameID, uint16(len(storage)), uint16(len(enc))})
		storage = append(storage, enc...)
	}

	ids := make([]int, 0, len(values))
	for id := range values {
		ids = append(ids, int(id))
	}
	sort.Ints(ids)
	for _, id := range ids {
		id := uint16(id)
		s := values[id]
		add(3, 1, 0x0409, id, s)
		if id != 0 && id != 13 && id != 14 && id != 16 && id != 17 {
			add(1, 0, 0, id, s)
		}
	}
	sort.SliceStable(records, func(i, j int) bool {
		a, b := records[i], records[j]
		if a.platform != b.platform {
			return a.platform < b.platform
		}
		if a.encoding != b.encoding {
			return a.encoding < b.encoding
		}
		if a.language != b.language {
			return a.language < b.language
		}
		return a.nameID < b.nameID
	})

	strOffset := 6 + 12*len(records)
	out := make([]byte, 0, strOffset+len(storage))
	out = appendU16(out, 0)
	out = appendU16(out, uint16(len(records)))
	out = appendU16(out, uint16(strOffset))
	for _, r := range records {
		out = appendU16(out, r.platform)
		out = appendU16(out, r.encoding)
		out = appendU16(out, r.language)
		out = appendU16(out, r.nameID)
		out = appendU16(out, r.length)
		out = appendU16(out, r.offset)
	}
	out = append(out, storage...)
	return out
}

func sanitizePostScriptName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r > 0x20 && r < 0x7F && !strings.ContainsRune("[](){}<>/%", r) {
			b.WriteRune(r)
		}
	}
	out := b.String()
	if len(out) > 63 {
		out = out[:63]
	}
	if out == "" {
		out = "Font"
	}
	return out
}
