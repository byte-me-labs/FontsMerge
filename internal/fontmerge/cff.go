package fontmerge

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// cffFont holds what is needed to turn CFF Type 2 charstrings into outlines.
type cffFont struct {
	charStrings [][]byte
	gsubrs      [][]byte
	localSubrs  [][][]byte // indexed by font dict (one entry for non-CID fonts)
	fdOfGlyph   []uint16   // nil for non-CID fonts
	scaleX      float64    // FontMatrix * unitsPerEm
	scaleY      float64
}

func (f *Face) cffOutline(gid uint16) ([]Contour, error) {
	if !f.cffParsed {
		f.cffParsed = true
		cffTable, ok := f.tables[tag("CFF ")]
		if !ok {
			f.cffErr = errors.New("缺少 CFF 表")
		} else {
			f.cffData, f.cffErr = parseCFF(cffTable, float64(f.Info.UnitsPerEm))
		}
	}
	if f.cffErr != nil {
		return nil, f.cffErr
	}
	if int(gid) >= len(f.cffData.charStrings) {
		return nil, fmt.Errorf("CFF 字形索引超出范围: %d", gid)
	}
	return f.cffData.glyph(int(gid))
}

func (c *cffFont) glyph(gid int) ([]Contour, error) {
	var local [][]byte
	if c.fdOfGlyph != nil {
		fd := int(c.fdOfGlyph[gid])
		if fd >= 0 && fd < len(c.localSubrs) {
			local = c.localSubrs[fd]
		}
	} else if len(c.localSubrs) > 0 {
		local = c.localSubrs[0]
	}
	tol := 0.3
	m := math.Max(math.Abs(c.scaleX), math.Abs(c.scaleY))
	if m > 1e-9 {
		tol = 0.3 / m
	}
	in := &t2interp{
		gsubrs: c.gsubrs,
		lsubrs: local,
		tol:    tol,
	}
	err := in.exec(c.charStrings[gid], 0)
	if err != nil && !errors.Is(err, errEndChar) {
		return nil, fmt.Errorf("字形 %d 的 CFF 轮廓解析失败: %w", gid, err)
	}
	contours := in.finish()
	return scaleContours(contours, c.scaleX, c.scaleY), nil
}

// ---- CFF container parsing ----

func be16(b []byte) uint16 { return binary.BigEndian.Uint16(b) }
func be32(b []byte) uint32 { return binary.BigEndian.Uint32(b) }

func parseCFF(data []byte, upem float64) (*cffFont, error) {
	if len(data) < 4 {
		return nil, errors.New("CFF 表不完整")
	}
	major, hdrSize := data[0], int(data[2])
	if major == 2 {
		return nil, errors.New("不支持 CFF2 轮廓的字体")
	}
	if major != 1 || hdrSize < 4 || hdrSize > len(data) {
		return nil, errors.New("CFF 文件头无效")
	}

	_, pos, err := readCFFIndex(data, hdrSize)
	if err != nil {
		return nil, fmt.Errorf("CFF Name INDEX: %w", err)
	}
	topDicts, pos, err := readCFFIndex(data, pos)
	if err != nil {
		return nil, fmt.Errorf("CFF Top DICT: %w", err)
	}
	if len(topDicts) == 0 {
		return nil, errors.New("CFF 缺少 Top DICT")
	}
	_, pos, err = readCFFIndex(data, pos)
	if err != nil {
		return nil, fmt.Errorf("CFF String INDEX: %w", err)
	}
	gsubrs, _, err := readCFFIndex(data, pos)
	if err != nil {
		return nil, fmt.Errorf("CFF Global Subr INDEX: %w", err)
	}

	top, err := parseCFDict(topDicts[0])
	if err != nil {
		return nil, fmt.Errorf("CFF Top DICT: %w", err)
	}
	if ct, ok := top[0x0c06]; ok && len(ct) > 0 && ct[0] != 2 {
		return nil, fmt.Errorf("不支持的 CharstringType %v", ct[0])
	}
	csOff, ok := firstInt(top, 17)
	if !ok {
		return nil, errors.New("CFF Top DICT 缺少 CharStrings 偏移")
	}
	charStrings, _, err := readCFFIndex(data, int(csOff))
	if err != nil {
		return nil, fmt.Errorf("CFF CharStrings: %w", err)
	}
	if len(charStrings) == 0 {
		return nil, errors.New("CFF CharStrings 为空")
	}

	out := &cffFont{charStrings: charStrings, gsubrs: gsubrs, scaleX: 0.001 * upem, scaleY: 0.001 * upem}
	if fm, ok := top[0x0c07]; ok && len(fm) >= 6 {
		out.scaleX = fm[0] * upem
		out.scaleY = fm[3] * upem
	}

	// Local subroutines of a non-CID private dict.
	readPrivate := func(entry []float64) ([][]byte, error) {
		if len(entry) < 2 {
			return nil, nil
		}
		size, off := int(entry[0]), int(entry[1])
		if off < 0 || size < 0 || off+size > len(data) {
			return nil, errors.New("CFF Private DICT 超出数据范围")
		}
		priv, err := parseCFDict(data[off : off+size])
		if err != nil {
			return nil, err
		}
		subrOff, ok := firstInt(priv, 19)
		if !ok {
			return nil, nil
		}
		subrs, _, err := readCFFIndex(data, off+int(subrOff))
		if err != nil {
			return nil, fmt.Errorf("CFF Local Subrs: %w", err)
		}
		return subrs, nil
	}

	_, isCID := top[0x0c1e]
	if !isCID {
		subrs, err := readPrivate(top[18])
		if err != nil {
			return nil, err
		}
		out.localSubrs = [][][]byte{subrs}
		return out, nil
	}

	fdArrayOff, ok := firstInt(top, 0x0c24)
	if !ok {
		return nil, errors.New("CID 字体缺少 FDArray")
	}
	fdDicts, _, err := readCFFIndex(data, int(fdArrayOff))
	if err != nil {
		return nil, fmt.Errorf("CFF FDArray: %w", err)
	}
	for _, raw := range fdDicts {
		fd, err := parseCFDict(raw)
		if err != nil {
			return nil, fmt.Errorf("CFF Font DICT: %w", err)
		}
		subrs, err := readPrivate(fd[18])
		if err != nil {
			return nil, err
		}
		out.localSubrs = append(out.localSubrs, subrs)
	}
	fdSelOff, ok := firstInt(top, 0x0c25)
	if !ok {
		return nil, errors.New("CID 字体缺少 FDSelect")
	}
	fdSel, err := parseFDSelect(data, int(fdSelOff), len(charStrings))
	if err != nil {
		return nil, err
	}
	for _, fd := range fdSel {
		if int(fd) >= len(out.localSubrs) {
			return nil, errors.New("FDSelect 引用了不存在的 Font DICT")
		}
	}
	out.fdOfGlyph = fdSel
	return out, nil
}

func firstInt(d map[int][]float64, key int) (float64, bool) {
	v, ok := d[key]
	if !ok || len(v) == 0 {
		return 0, false
	}
	return v[0], true
}

func parseFDSelect(data []byte, pos, numGlyphs int) ([]uint16, error) {
	if pos < 0 || pos >= len(data) {
		return nil, errors.New("CFF FDSelect 超出数据范围")
	}
	out := make([]uint16, numGlyphs)
	format := data[pos]
	pos++
	switch format {
	case 0:
		if pos+numGlyphs > len(data) {
			return nil, errors.New("CFF FDSelect 数据不完整")
		}
		for i := 0; i < numGlyphs; i++ {
			out[i] = uint16(data[pos+i])
		}
	case 3:
		if pos+2 > len(data) {
			return nil, errors.New("CFF FDSelect 数据不完整")
		}
		nRanges := int(be16(data[pos:]))
		pos += 2
		if pos+3*nRanges+2 > len(data) {
			return nil, errors.New("CFF FDSelect 范围不完整")
		}
		type rng struct {
			first int
			fd    uint16
		}
		ranges := make([]rng, nRanges)
		for i := 0; i < nRanges; i++ {
			ranges[i] = rng{int(be16(data[pos+3*i:])), uint16(data[pos+3*i+2])}
		}
		sentinel := int(be16(data[pos+3*nRanges:]))
		for i, r := range ranges {
			end := sentinel
			if i+1 < len(ranges) {
				end = ranges[i+1].first
			}
			if r.first < 0 || end > numGlyphs || r.first > end {
				return nil, errors.New("CFF FDSelect 范围无效")
			}
			for g := r.first; g < end; g++ {
				out[g] = r.fd
			}
		}
	default:
		return nil, fmt.Errorf("不支持的 CFF FDSelect 格式 %d", format)
	}
	return out, nil
}

// readCFFIndex reads a CFF1 INDEX starting at pos and returns its objects and
// the position just after it.
func readCFFIndex(data []byte, pos int) ([][]byte, int, error) {
	if pos < 0 || pos+2 > len(data) {
		return nil, pos, errors.New("INDEX 超出数据范围")
	}
	count := int(be16(data[pos:]))
	pos += 2
	if count == 0 {
		return nil, pos, nil
	}
	if pos >= len(data) {
		return nil, pos, errors.New("INDEX 缺少 offSize")
	}
	offSize := int(data[pos])
	pos++
	if offSize < 1 || offSize > 4 {
		return nil, pos, fmt.Errorf("INDEX offSize 无效: %d", offSize)
	}
	if pos+(count+1)*offSize > len(data) {
		return nil, pos, errors.New("INDEX 偏移表不完整")
	}
	offs := make([]int, count+1)
	for i := range offs {
		v := 0
		for k := 0; k < offSize; k++ {
			v = v<<8 | int(data[pos+i*offSize+k])
		}
		offs[i] = v
	}
	dataStart := pos + (count+1)*offSize
	if offs[0] != 1 {
		return nil, pos, errors.New("INDEX 首个偏移不是 1")
	}
	for i := 1; i <= count; i++ {
		if offs[i] < offs[i-1] {
			return nil, pos, errors.New("INDEX 偏移不是递增的")
		}
	}
	end := dataStart + offs[count] - 1
	if end > len(data) {
		return nil, pos, errors.New("INDEX 数据超出范围")
	}
	objs := make([][]byte, count)
	for i := 0; i < count; i++ {
		a := dataStart + offs[i] - 1
		b := dataStart + offs[i+1] - 1
		if a < dataStart || b > len(data) || a > b {
			return nil, pos, errors.New("INDEX 对象边界无效")
		}
		objs[i] = data[a:b]
	}
	return objs, end, nil
}

// parseCFDict decodes a CFF DICT into operator key → operands. One-byte
// operators keep their number; escaped operators use 0x0c00 | second byte.
func parseCFDict(b []byte) (map[int][]float64, error) {
	d := make(map[int][]float64)
	var ops []float64
	i := 0
	for i < len(b) {
		b0 := b[i]
		switch {
		case b0 <= 21:
			var key int
			if b0 == 12 {
				if i+1 >= len(b) {
					return nil, errors.New("DICT 不完整")
				}
				key = 0x0c00 | int(b[i+1])
				i += 2
			} else {
				key = int(b0)
				i++
			}
			d[key] = ops
			ops = nil
		case b0 == 28:
			if i+3 > len(b) {
				return nil, errors.New("DICT 不完整")
			}
			ops = append(ops, float64(int16(be16(b[i+1:]))))
			i += 3
		case b0 == 29:
			if i+5 > len(b) {
				return nil, errors.New("DICT 不完整")
			}
			ops = append(ops, float64(int32(be32(b[i+1:]))))
			i += 5
		case b0 == 30:
			i++
			var sb strings.Builder
			done := false
			for i < len(b) && !done {
				by := b[i]
				i++
				for _, nib := range [2]byte{by >> 4, by & 0x0F} {
					switch {
					case nib <= 9:
						sb.WriteByte('0' + nib)
					case nib == 0xA:
						sb.WriteByte('.')
					case nib == 0xB:
						sb.WriteByte('e')
					case nib == 0xC:
						sb.WriteString("e-")
					case nib == 0xE:
						sb.WriteByte('-')
					case nib == 0xF:
						done = true
					default:
						// reserved nibble: ignore
					}
					if done {
						break
					}
				}
			}
			v, err := strconv.ParseFloat(sb.String(), 64)
			if err != nil {
				return nil, fmt.Errorf("DICT 实数无效: %q", sb.String())
			}
			ops = append(ops, v)
		case b0 == 255:
			if i+5 > len(b) {
				return nil, errors.New("DICT 不完整")
			}
			ops = append(ops, float64(int32(be32(b[i+1:])))/65536)
			i += 5
		case b0 >= 32 && b0 <= 246:
			ops = append(ops, float64(int(b0)-139))
			i++
		case b0 >= 247 && b0 <= 250:
			if i+2 > len(b) {
				return nil, errors.New("DICT 不完整")
			}
			ops = append(ops, float64((int(b0)-247)*256+int(b[i+1])+108))
			i += 2
		case b0 >= 251 && b0 <= 254:
			if i+2 > len(b) {
				return nil, errors.New("DICT 不完整")
			}
			ops = append(ops, float64(-(int(b0)-251)*256-int(b[i+1])-108))
			i += 2
		default:
			return nil, fmt.Errorf("DICT 操作符无效: %d", b0)
		}
	}
	return d, nil
}

// ---- Type 2 charstring interpreter ----

var (
	errEndChar = errors.New("endchar")
	errReturn  = errors.New("return")
)

type t2interp struct {
	gsubrs [][]byte
	lsubrs [][]byte
	tol    float64

	stack    []float64
	storage  [32]float64
	x, y     float64
	cur      Contour
	started  bool
	contours []Contour

	widthSeen bool
	numStems  int
}

func subrBias(n int) int {
	switch {
	case n < 1240:
		return 107
	case n < 33900:
		return 1131
	default:
		return 32768
	}
}

func (in *t2interp) markWidth(extra bool) {
	if !in.widthSeen {
		in.widthSeen = true
		if extra && len(in.stack) > 0 {
			in.stack = in.stack[1:]
		}
	}
}

func (in *t2interp) push(v float64) error {
	if len(in.stack) >= 513 {
		return errors.New("Type2 操作数栈溢出")
	}
	in.stack = append(in.stack, v)
	return nil
}

func (in *t2interp) moveTo(x, y float64) {
	if in.started && len(in.cur) > 0 {
		in.contours = append(in.contours, in.cur)
	}
	in.cur = Contour{{X: x, Y: y, On: true}}
	in.x, in.y = x, y
	in.started = true
}

func (in *t2interp) lineTo(dx, dy float64) {
	in.x += dx
	in.y += dy
	if !in.started {
		in.moveTo(in.x, in.y)
		return
	}
	in.cur = append(in.cur, Point{X: in.x, Y: in.y, On: true})
}

func (in *t2interp) curveTo(dx1, dy1, dx2, dy2, dx3, dy3 float64) {
	if !in.started {
		in.moveTo(in.x, in.y)
	}
	p0 := Point{X: in.x, Y: in.y, On: true}
	p1 := Point{X: p0.X + dx1, Y: p0.Y + dy1}
	p2 := Point{X: p1.X + dx2, Y: p1.Y + dy2}
	p3 := Point{X: p2.X + dx3, Y: p2.Y + dy3}
	in.cur = append(in.cur, cubicToQuads(p0, p1, p2, p3, in.tol)...)
	in.x, in.y = p3.X, p3.Y
}

func (in *t2interp) finish() []Contour {
	if in.started && len(in.cur) > 0 {
		in.contours = append(in.contours, in.cur)
		in.cur = nil
		in.started = false
	}
	// Drop contours that cannot describe an area.
	out := in.contours[:0]
	for _, c := range in.contours {
		if len(c) >= 2 {
			out = append(out, c)
		}
	}
	return out
}

func (in *t2interp) take(n int) {
	if n > len(in.stack) {
		n = len(in.stack)
	}
	in.stack = in.stack[:len(in.stack)-n]
}

func (in *t2interp) exec(code []byte, depth int) error {
	if depth > 10 {
		return errors.New("Type2 子程序递归过深")
	}
	i := 0
	for i < len(code) {
		b0 := code[i]
		switch {
		case b0 >= 32 && b0 <= 246:
			if err := in.push(float64(int(b0) - 139)); err != nil {
				return err
			}
			i++
			continue
		case b0 >= 247 && b0 <= 250:
			if i+1 >= len(code) {
				return errors.New("charstring 数据不完整")
			}
			if err := in.push(float64((int(b0)-247)*256 + int(code[i+1]) + 108)); err != nil {
				return err
			}
			i += 2
			continue
		case b0 >= 251 && b0 <= 254:
			if i+1 >= len(code) {
				return errors.New("charstring 数据不完整")
			}
			if err := in.push(float64(-(int(b0)-251)*256 - int(code[i+1]) - 108)); err != nil {
				return err
			}
			i += 2
			continue
		case b0 == 28:
			if i+2 >= len(code) {
				return errors.New("charstring 数据不完整")
			}
			if err := in.push(float64(int16(be16(code[i+1:])))); err != nil {
				return err
			}
			i += 3
			continue
		case b0 == 255:
			if i+4 >= len(code) {
				return errors.New("charstring 数据不完整")
			}
			if err := in.push(float64(int32(be32(code[i+1:]))) / 65536); err != nil {
				return err
			}
			i += 5
			continue
		}

		op := int(b0)
		i++
		if op == 12 {
			if i >= len(code) {
				return errors.New("charstring 数据不完整")
			}
			op = 0x0c00 | int(code[i])
			i++
		}
		st := in.stack
		switch op {
		case 0x0001, 0x0003, 0x0012, 0x0017: // hstem, vstem, hstemhm, vstemhm
			in.markWidth(len(st)%2 == 1)
			in.numStems += len(in.stack) / 2
			in.stack = in.stack[:0]
		case 0x0013, 0x0014: // hintmask, cntrmask
			in.markWidth(len(in.stack)%2 == 1)
			in.numStems += len(in.stack) / 2
			in.stack = in.stack[:0]
			skip := (in.numStems + 7) / 8
			if skip == 0 {
				skip = 1
			}
			if i+skip > len(code) {
				return errors.New("hintmask 数据不完整")
			}
			i += skip
		case 0x0015: // rmoveto
			in.markWidth(len(in.stack) > 2)
			if len(in.stack) >= 2 {
				in.moveTo(in.x+in.stack[0], in.y+in.stack[1])
			}
			in.stack = in.stack[:0]
		case 0x0016: // hmoveto
			in.markWidth(len(in.stack) > 1)
			if len(in.stack) >= 1 {
				in.moveTo(in.x+in.stack[0], in.y)
			}
			in.stack = in.stack[:0]
		case 0x0004: // vmoveto
			in.markWidth(len(in.stack) > 1)
			if len(in.stack) >= 1 {
				in.moveTo(in.x, in.y+in.stack[0])
			}
			in.stack = in.stack[:0]
		case 0x0005: // rlineto
			for k := 0; k+1 < len(st); k += 2 {
				in.lineTo(st[k], st[k+1])
			}
			in.stack = in.stack[:0]
		case 0x0006, 0x0007: // hlineto, vlineto
			horizontal := op == 0x0006
			for _, v := range st {
				if horizontal {
					in.lineTo(v, 0)
				} else {
					in.lineTo(0, v)
				}
				horizontal = !horizontal
			}
			in.stack = in.stack[:0]
		case 0x0008: // rrcurveto
			for k := 0; k+5 < len(st); k += 6 {
				in.curveTo(st[k], st[k+1], st[k+2], st[k+3], st[k+4], st[k+5])
			}
			in.stack = in.stack[:0]
		case 0x0018: // rcurveline
			tmp := st
			for len(tmp) >= 8 {
				in.curveTo(tmp[0], tmp[1], tmp[2], tmp[3], tmp[4], tmp[5])
				tmp = tmp[6:]
			}
			if len(tmp) >= 2 {
				in.lineTo(tmp[0], tmp[1])
			}
			in.stack = in.stack[:0]
		case 0x0019: // rlinecurve
			tmp := st
			for len(tmp) >= 8 {
				in.lineTo(tmp[0], tmp[1])
				tmp = tmp[2:]
			}
			if len(tmp) >= 6 {
				in.curveTo(tmp[0], tmp[1], tmp[2], tmp[3], tmp[4], tmp[5])
			}
			in.stack = in.stack[:0]
		case 0x001A: // vvcurveto
			tmp := st
			dx1 := 0.0
			if len(tmp)%4 != 0 && len(tmp) > 0 {
				dx1, tmp = tmp[0], tmp[1:]
			}
			for len(tmp) >= 4 {
				in.curveTo(dx1, tmp[0], tmp[1], tmp[2], 0, tmp[3])
				tmp = tmp[4:]
				dx1 = 0
			}
			in.stack = in.stack[:0]
		case 0x001B: // hhcurveto
			tmp := st
			dy1 := 0.0
			if len(tmp)%4 != 0 && len(tmp) > 0 {
				dy1, tmp = tmp[0], tmp[1:]
			}
			for len(tmp) >= 4 {
				in.curveTo(tmp[0], dy1, tmp[1], tmp[2], tmp[3], 0)
				tmp = tmp[4:]
				dy1 = 0
			}
			in.stack = in.stack[:0]
		case 0x001E, 0x001F: // vhcurveto, hvcurveto
			tmp := st
			horizontal := op == 0x001F
			for len(tmp) >= 4 {
				var extra float64
				if len(tmp) == 5 {
					extra = tmp[4]
				}
				if horizontal {
					in.curveTo(tmp[0], 0, tmp[1], tmp[2], extra, tmp[3])
				} else {
					in.curveTo(0, tmp[0], tmp[1], tmp[2], tmp[3], extra)
				}
				tmp = tmp[4:]
				horizontal = !horizontal
			}
			in.stack = in.stack[:0]
		case 0x000A, 0x001D: // callsubr, callgsubr
			if len(in.stack) == 0 {
				return errors.New("callsubr 缺少操作数")
			}
			idx := int(in.stack[len(in.stack)-1])
			in.stack = in.stack[:len(in.stack)-1]
			subrs := in.lsubrs
			if op == 0x001D {
				subrs = in.gsubrs
			}
			idx += subrBias(len(subrs))
			if idx < 0 || idx >= len(subrs) {
				return fmt.Errorf("子程序索引无效: %d", idx)
			}
			if err := in.exec(subrs[idx], depth+1); err != nil {
				if errors.Is(err, errReturn) {
					continue
				}
				return err
			}
		case 0x000B: // return
			return errReturn
		case 0x000E: // endchar
			in.markWidth(len(in.stack) == 1 || len(in.stack) > 4)
			if len(in.stack) >= 4 {
				return errors.New("不支持 seac 形式的 endchar")
			}
			in.stack = in.stack[:0]
			return errEndChar
		case 0x0c00: // dotsection (deprecated), does nothing
			in.stack = in.stack[:0]
		case 0x0c22: // hflex
			if len(st) >= 7 {
				in.curveTo(st[0], 0, st[1], st[2], st[3], 0)
				in.curveTo(st[4], 0, st[5], -st[2], st[6], 0)
			}
			in.stack = in.stack[:0]
		case 0x0c23: // flex
			if len(st) >= 13 {
				in.curveTo(st[0], st[1], st[2], st[3], st[4], st[5])
				in.curveTo(st[6], st[7], st[8], st[9], st[10], st[11])
			}
			in.stack = in.stack[:0]
		case 0x0c24: // hflex1
			if len(st) >= 9 {
				in.curveTo(st[0], st[1], st[2], st[3], st[4], 0)
				dy := st[1] + st[3] + st[7]
				in.curveTo(st[5], 0, st[6], st[7], st[8], -dy)
			}
			in.stack = in.stack[:0]
		case 0x0c25: // flex1
			if len(st) >= 11 {
				in.curveTo(st[0], st[1], st[2], st[3], st[4], st[5])
				dx := st[0] + st[2] + st[4] + st[6] + st[8]
				dy := st[1] + st[3] + st[5] + st[7] + st[9]
				if math.Abs(dx) > math.Abs(dy) {
					in.curveTo(st[6], st[7], st[8], st[9], st[10], 0)
				} else {
					in.curveTo(st[6], st[7], st[8], st[9], 0, st[10])
				}
			}
			in.stack = in.stack[:0]
		case 0x0c09: // abs
			if n := len(in.stack); n >= 1 {
				in.stack[n-1] = math.Abs(in.stack[n-1])
			}
		case 0x0c0a: // add
			if n := len(in.stack); n >= 2 {
				in.stack[n-2] += in.stack[n-1]
				in.stack = in.stack[:n-1]
			}
		case 0x0c0b: // sub
			if n := len(in.stack); n >= 2 {
				in.stack[n-2] -= in.stack[n-1]
				in.stack = in.stack[:n-1]
			}
		case 0x0c0c: // div
			if n := len(in.stack); n >= 2 {
				if in.stack[n-1] != 0 {
					in.stack[n-2] /= in.stack[n-1]
				} else {
					in.stack[n-2] = 0
				}
				in.stack = in.stack[:n-1]
			}
		case 0x0c0e: // neg
			if n := len(in.stack); n >= 1 {
				in.stack[n-1] = -in.stack[n-1]
			}
		case 0x0c0f: // eq
			if n := len(in.stack); n >= 2 {
				v := 0.0
				if in.stack[n-2] == in.stack[n-1] {
					v = 1
				}
				in.stack = append(in.stack[:n-2], v)
			}
		case 0x0c12: // drop
			if len(in.stack) >= 1 {
				in.stack = in.stack[:len(in.stack)-1]
			}
		case 0x0c14: // put
			if n := len(in.stack); n >= 2 {
				idx := int(in.stack[n-1])
				if idx >= 0 && idx < len(in.storage) {
					in.storage[idx] = in.stack[n-2]
				}
				in.stack = in.stack[:n-2]
			}
		case 0x0c15: // get
			if n := len(in.stack); n >= 1 {
				idx := int(in.stack[n-1])
				v := 0.0
				if idx >= 0 && idx < len(in.storage) {
					v = in.storage[idx]
				}
				in.stack[n-1] = v
			}
		case 0x0c16: // ifelse
			if n := len(in.stack); n >= 4 {
				k := n - 4
				v := in.stack[k+1]
				if in.stack[k+2] <= in.stack[k+3] {
					v = in.stack[k]
				}
				in.stack = append(in.stack[:k], v)
			}
		case 0x0c17: // random: a fixed value in (0, 1]
			if err := in.push(40501.0 / 65536); err != nil {
				return err
			}
		case 0x0c18: // mul
			if n := len(in.stack); n >= 2 {
				in.stack[n-2] = float64(int64(in.stack[n-2]) * int64(in.stack[n-1]))
				in.stack[n-2] /= 65536
				in.stack = in.stack[:n-1]
			}
		case 0x0c1a: // sqrt
			if n := len(in.stack); n >= 1 {
				if in.stack[n-1] > 0 {
					in.stack[n-1] = math.Sqrt(in.stack[n-1])
				} else {
					in.stack[n-1] = 0
				}
			}
		case 0x0c1b: // dup
			if n := len(in.stack); n >= 1 {
				if err := in.push(in.stack[n-1]); err != nil {
					return err
				}
			}
		case 0x0c1c: // exch
			if n := len(in.stack); n >= 2 {
				in.stack[n-2], in.stack[n-1] = in.stack[n-1], in.stack[n-2]
			}
		case 0x0c1d: // index
			if n := len(in.stack); n >= 1 {
				idx := int(in.stack[n-1])
				if idx < 0 {
					idx = 0
				}
				if n-2-idx >= 0 {
					in.stack[n-1] = in.stack[n-2-idx]
				}
			}
		case 0x0c1e: // roll
			if n := len(in.stack); n >= 2 {
				cnt := int(in.stack[n-2])
				j := int(in.stack[n-1])
				in.stack = in.stack[:n-2]
				if cnt > 0 && cnt <= len(in.stack) {
					seg := in.stack[len(in.stack)-cnt:]
					rot := ((j % cnt) + cnt) % cnt
					out := make([]float64, cnt)
					for k := range seg {
						out[(k+rot)%cnt] = seg[k]
					}
					copy(seg, out)
				}
			}
		case 0x0c03: // and
			if n := len(in.stack); n >= 2 {
				v := 0.0
				if in.stack[n-2] != 0 && in.stack[n-1] != 0 {
					v = 1
				}
				in.stack = append(in.stack[:n-2], v)
			}
		case 0x0c04: // or
			if n := len(in.stack); n >= 2 {
				v := 0.0
				if in.stack[n-2] != 0 || in.stack[n-1] != 0 {
					v = 1
				}
				in.stack = append(in.stack[:n-2], v)
			}
		case 0x0c05: // not
			if n := len(in.stack); n >= 1 {
				if in.stack[n-1] == 0 {
					in.stack[n-1] = 1
				} else {
					in.stack[n-1] = 0
				}
			}
		default:
			return fmt.Errorf("不支持的 Type2 操作符 0x%x", op)
		}
	}
	return nil
}
