package fontmerge

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sort"
)

// parseCmap reads the best Unicode subtable of a cmap table: a format 12
// table (full Unicode) is preferred, then format 4 (BMP), then format 6 and 0.
func parseCmap(data []byte) (map[rune]uint16, error) {
	if len(data) < 4 {
		return nil, errors.New("cmap 表不完整")
	}
	numTables := int(binary.BigEndian.Uint16(data[2:]))
	if 4+8*numTables > len(data) {
		return nil, errors.New("cmap 表目录不完整")
	}
	bestScore := -1
	bestOff := -1
	for i := 0; i < numTables; i++ {
		rec := data[4+8*i:]
		plat := binary.BigEndian.Uint16(rec[0:])
		enc := binary.BigEndian.Uint16(rec[2:])
		off := int(binary.BigEndian.Uint32(rec[4:]))
		if off+2 > len(data) {
			continue
		}
		format := binary.BigEndian.Uint16(data[off:])
		score := -1
		switch format {
		case 12:
			if (plat == 3 && enc == 10) || (plat == 0 && (enc == 4 || enc == 6)) {
				score = 60
			} else if plat == 0 || plat == 3 {
				score = 50
			}
		case 4:
			if plat == 3 && enc == 1 {
				score = 40
			} else if plat == 0 && (enc == 3 || enc == 4 || enc == 6) {
				score = 38
			} else if plat == 0 || plat == 3 {
				score = 30
			}
		case 6:
			if plat == 0 || plat == 3 {
				score = 20
			}
		case 0:
			if plat == 0 || plat == 1 {
				score = 10
			}
		}
		if score > bestScore {
			bestScore = score
			bestOff = off
		}
	}
	if bestOff < 0 {
		return nil, errors.New("cmap 中没有可用的 Unicode 子表")
	}
	m := map[rune]uint16{}
	sub := data[bestOff:]
	format := binary.BigEndian.Uint16(sub)
	switch format {
	case 12:
		if len(sub) < 16 {
			return nil, errors.New("cmap format 12 不完整")
		}
		n := int(binary.BigEndian.Uint32(sub[12:]))
		if 16+12*n > len(sub) {
			return nil, errors.New("cmap format 12 分组不完整")
		}
		for i := 0; i < n; i++ {
			g := sub[16+12*i:]
			start := rune(binary.BigEndian.Uint32(g[0:]))
			end := rune(binary.BigEndian.Uint32(g[4:]))
			startGID := binary.BigEndian.Uint32(g[8:])
			if end < start || end > 0x10FFFF {
				continue
			}
			for cp := start; cp <= end; cp++ {
				gid := startGID + uint32(cp-start)
				if gid != 0 && gid <= 0xFFFF && cp != 0 {
					m[cp] = uint16(gid)
				}
			}
		}
	case 4:
		if len(sub) < 14 {
			return nil, errors.New("cmap format 4 不完整")
		}
		segX2 := int(binary.BigEndian.Uint16(sub[6:]))
		segCount := segX2 / 2
		if segCount == 0 || 16+4*segCount*2 > len(sub) {
			return nil, errors.New("cmap format 4 分段不完整")
		}
		endBase := 14
		startBase := endBase + segX2 + 2
		deltaBase := startBase + segX2
		rangeBase := deltaBase + segX2
		for i := 0; i < segCount; i++ {
			end := binary.BigEndian.Uint16(sub[endBase+2*i:])
			start := binary.BigEndian.Uint16(sub[startBase+2*i:])
			delta := binary.BigEndian.Uint16(sub[deltaBase+2*i:])
			rangeOff := int(binary.BigEndian.Uint16(sub[rangeBase+2*i:]))
			if start > end {
				continue
			}
			for c := int(start); c <= int(end); c++ {
				if c == 0xFFFF {
					continue
				}
				var gid uint16
				if rangeOff == 0 {
					gid = uint16(c) + delta
				} else {
					addr := rangeBase + 2*i + rangeOff + 2*(c-int(start))
					if addr+2 > len(sub) {
						continue
					}
					g := binary.BigEndian.Uint16(sub[addr:])
					if g == 0 {
						continue
					}
					gid = g + delta
				}
				if gid != 0 && c != 0 {
					m[rune(c)] = gid
				}
			}
		}
	case 6:
		if len(sub) < 10 {
			return nil, errors.New("cmap format 6 不完整")
		}
		first := int(binary.BigEndian.Uint16(sub[6:]))
		count := int(binary.BigEndian.Uint16(sub[8:]))
		if 10+2*count > len(sub) {
			return nil, errors.New("cmap format 6 数据不完整")
		}
		for i := 0; i < count; i++ {
			gid := binary.BigEndian.Uint16(sub[10+2*i:])
			if gid != 0 {
				m[rune(first+i)] = gid
			}
		}
	case 0:
		if len(sub) < 262 {
			return nil, errors.New("cmap format 0 不完整")
		}
		for c := 1; c < 256; c++ {
			if gid := uint16(sub[6+c]); gid != 0 {
				m[rune(c)] = gid
			}
		}
	default:
		return nil, fmt.Errorf("不支持的 cmap 子表格式 %d", format)
	}
	return m, nil
}

// buildCmap writes a cmap table with a format 4 subtable for the BMP and a
// format 12 subtable covering every code point.
func buildCmap(m map[rune]uint16) []byte {
	cps := make([]rune, 0, len(m))
	for cp, gid := range m {
		if cp <= 0 || cp > 0x10FFFF || (cp >= 0xD800 && cp <= 0xDFFF) || gid == 0 {
			continue
		}
		cps = append(cps, cp)
	}
	sort.Slice(cps, func(i, j int) bool { return cps[i] < cps[j] })

	format4 := buildCmap4(m, cps)
	format12 := buildCmap12(m, cps)

	type record struct {
		plat, enc uint16
		data      []byte
	}
	var recs []record
	if format4 != nil {
		recs = append(recs, record{0, 3, format4}, record{3, 1, format4})
	}
	recs = append(recs, record{0, 4, format12}, record{3, 10, format12})

	// Lay out the subtable records, then the subtable data.
	headerLen := 4 + 8*len(recs)
	// Deduplicate identical data blobs (format 4 and format 12 are shared by
	// two encoding records each).
	offsetOf := map[*byte]int{}
	var blobOrder [][]byte
	cur := headerLen
	for _, r := range recs {
		key := &r.data[0]
		if _, ok := offsetOf[key]; ok {
			continue
		}
		// Format 12 should start on a 4-byte boundary.
		if len(r.data) >= 2 && binary.BigEndian.Uint16(r.data) == 12 && cur%4 != 0 {
			cur += 2
		}
		offsetOf[key] = cur
		blobOrder = append(blobOrder, r.data)
		cur += len(r.data)
	}

	out := make([]byte, 0, cur)
	out = appendU16(out, 0) // version
	out = appendU16(out, uint16(len(recs)))
	for _, r := range recs {
		off := offsetOf[&r.data[0]]
		out = appendU16(out, r.plat)
		out = appendU16(out, r.enc)
		out = appendU32(out, uint32(off))
	}
	for _, blob := range blobOrder {
		for len(out) < offsetOf[&blob[0]] {
			out = append(out, 0)
		}
		out = append(out, blob...)
	}
	return out
}

func buildCmap4(m map[rune]uint16, cps []rune) []byte {
	type segment struct {
		start, end uint16
		delta      uint16
		useArray   bool
		arrayIdx   int
		gids       []uint16
	}
	var segs []segment
	var glyphArray []uint16

	// Group BMP code points into contiguous runs.
	var bmp []rune
	for _, cp := range cps {
		if cp < 0xFFFF {
			bmp = append(bmp, cp)
		}
	}
	for i := 0; i < len(bmp); {
		start := bmp[i]
		j := i
		for j+1 < len(bmp) && bmp[j+1] == bmp[j]+1 {
			j++
		}
		run := bmp[i : j+1]
		gid0 := m[run[0]]
		sequential := true
		for k, cp := range run {
			if m[cp] != gid0+uint16(k) {
				sequential = false
				break
			}
		}
		if sequential {
			segs = append(segs, segment{
				start: uint16(start), end: uint16(run[len(run)-1]),
				delta: uint16(int(gid0) - int(uint16(start))),
			})
		} else {
			idx := len(glyphArray)
			for _, cp := range run {
				glyphArray = append(glyphArray, m[cp])
			}
			segs = append(segs, segment{
				start: uint16(start), end: uint16(run[len(run)-1]),
				useArray: true, arrayIdx: idx,
			})
		}
		i = j + 1
	}
	// Final 0xFFFF segment.
	segs = append(segs, segment{start: 0xFFFF, end: 0xFFFF, delta: 1})

	segCount := len(segs)
	segX2 := segCount * 2
	length := 16 + 8*segCount + 2*len(glyphArray)
	if length > 0xFFFF {
		return nil
	}
	searchRange := 2
	entrySelector := 0
	for searchRange*2 <= segX2 {
		searchRange *= 2
		entrySelector++
	}
	rangeShift := segX2 - searchRange

	out := make([]byte, 0, length)
	out = appendU16(out, 4)
	out = appendU16(out, uint16(length))
	out = appendU16(out, 0) // language
	out = appendU16(out, uint16(segX2))
	out = appendU16(out, uint16(searchRange))
	out = appendU16(out, uint16(entrySelector))
	out = appendU16(out, uint16(rangeShift))
	for _, s := range segs {
		out = appendU16(out, s.end)
	}
	out = appendU16(out, 0) // reservedPad
	for _, s := range segs {
		out = appendU16(out, s.start)
	}
	for _, s := range segs {
		out = appendU16(out, s.delta)
	}
	for i, s := range segs {
		if !s.useArray {
			out = appendU16(out, 0)
			continue
		}
		off := 2 * (segCount - i + s.arrayIdx)
		out = appendU16(out, uint16(off))
	}
	for _, g := range glyphArray {
		out = appendU16(out, g)
	}
	return out
}

func buildCmap12(m map[rune]uint16, cps []rune) []byte {
	type group struct{ start, end, startGID uint32 }
	var groups []group
	for i := 0; i < len(cps); {
		start := cps[i]
		gid0 := uint32(m[start])
		j := i
		for j+1 < len(cps) && cps[j+1] == cps[j]+1 && uint32(m[cps[j+1]]) == gid0+uint32(cps[j+1]-start) {
			j++
		}
		groups = append(groups, group{uint32(start), uint32(cps[j]), gid0})
		i = j + 1
	}
	out := make([]byte, 0, 16+12*len(groups))
	out = appendU16(out, 12)
	out = appendU16(out, 0)
	out = appendU32(out, uint32(16+12*len(groups)))
	out = appendU32(out, 0) // language
	out = appendU32(out, uint32(len(groups)))
	for _, g := range groups {
		out = appendU32(out, g.start)
		out = appendU32(out, g.end)
		out = appendU32(out, g.startGID)
	}
	return out
}

func appendU16(b []byte, v uint16) []byte {
	return append(b, byte(v>>8), byte(v))
}

func appendU32(b []byte, v uint32) []byte {
	return append(b, byte(v>>24), byte(v>>16), byte(v>>8), byte(v))
}

func appendI16(b []byte, v int16) []byte {
	return appendU16(b, uint16(v))
}
