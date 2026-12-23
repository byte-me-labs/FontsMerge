package fontmerge

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
)

// Point is one point of a quadratic contour. Off-curve points are quadratic
// control points, the same convention TrueType uses.
type Point struct {
	X, Y float64
	On   bool
}

// Contour is a closed loop of points in font units.
type Contour []Point

func parseLoca(loca []byte, head []byte, numGlyphs int) ([]uint32, error) {
	if len(head) < 54 {
		return nil, errors.New("head 表不完整")
	}
	long := binary.BigEndian.Uint16(head[50:]) == 1
	out := make([]uint32, numGlyphs+1)
	if long {
		if len(loca) < 4*(numGlyphs+1) {
			return nil, errors.New("loca 表不完整")
		}
		for i := range out {
			out[i] = binary.BigEndian.Uint32(loca[4*i:])
		}
	} else {
		if len(loca) < 2*(numGlyphs+1) {
			return nil, errors.New("loca 表不完整")
		}
		for i := range out {
			out[i] = uint32(binary.BigEndian.Uint16(loca[2*i:])) * 2
		}
	}
	return out, nil
}

// GlyphOutline returns the quadratic contours of gid, in font units.
func (f *Face) GlyphOutline(gid uint16) ([]Contour, error) {
	if int(gid) >= f.Info.NumGlyphs {
		return nil, fmt.Errorf("字形索引超出范围: %d", gid)
	}
	if f.hasGlyf {
		return f.glyfOutline(gid, 0)
	}
	return f.cffOutline(gid)
}

func (f *Face) glyfOutline(gid uint16, depth int) ([]Contour, error) {
	if depth > 8 {
		return nil, errors.New("复合字形嵌套过深")
	}
	if int(gid)+1 >= len(f.loca) {
		return nil, fmt.Errorf("字形索引超出范围: %d", gid)
	}
	start, end := f.loca[gid], f.loca[gid+1]
	if start > end || int(end) > len(f.glyf) {
		return nil, fmt.Errorf("字形 %d 的数据超出 glyf 表", gid)
	}
	if start == end {
		return nil, nil
	}
	data := f.glyf[start:end]
	return f.parseGlyfRecord(data, depth)
}

func (f *Face) parseGlyfRecord(data []byte, depth int) ([]Contour, error) {
	if len(data) < 10 {
		return nil, errors.New("字形数据不完整")
	}
	numContours := int(int16(binary.BigEndian.Uint16(data[0:])))
	if numContours == 0 {
		return nil, nil
	}
	if numContours > 0 {
		return parseSimpleGlyph(data, numContours)
	}
	return f.parseCompositeGlyph(data, depth)
}

func parseSimpleGlyph(data []byte, numContours int) ([]Contour, error) {
	pos := 10
	if pos+2*numContours+2 > len(data) {
		return nil, errors.New("简单字形数据不完整")
	}
	endPts := make([]int, numContours)
	prev := -1
	for i := 0; i < numContours; i++ {
		endPts[i] = int(binary.BigEndian.Uint16(data[pos+2*i:]))
		if endPts[i] < prev || endPts[i] > 65534 {
			return nil, errors.New("字形轮廓端点无效")
		}
		prev = endPts[i]
	}
	numPoints := endPts[numContours-1] + 1
	pos += 2 * numContours
	if pos+2 > len(data) {
		return nil, errors.New("简单字形数据不完整")
	}
	instrLen := int(binary.BigEndian.Uint16(data[pos:]))
	pos += 2 + instrLen
	if pos > len(data) {
		return nil, errors.New("简单字形指令超出数据范围")
	}
	flags := make([]byte, numPoints)
	for i := 0; i < numPoints; {
		if pos >= len(data) {
			return nil, errors.New("字形标志数据不完整")
		}
		fl := data[pos]
		pos++
		flags[i] = fl
		i++
		if fl&0x08 != 0 { // repeat
			if pos >= len(data) {
				return nil, errors.New("字形标志重复数据不完整")
			}
			rep := int(data[pos])
			pos++
			for k := 0; k < rep && i < numPoints; k++ {
				flags[i] = fl
				i++
			}
		}
	}
	xs := make([]int, numPoints)
	x := 0
	for i := 0; i < numPoints; i++ {
		fl := flags[i]
		switch {
		case fl&0x02 != 0: // 1-byte delta
			if pos >= len(data) {
				return nil, errors.New("字形 x 坐标数据不完整")
			}
			d := int(data[pos])
			pos++
			if fl&0x10 == 0 {
				d = -d
			}
			x += d
		case fl&0x10 != 0:
			// same as previous
		default:
			if pos+2 > len(data) {
				return nil, errors.New("字形 x 坐标数据不完整")
			}
			x += int(int16(binary.BigEndian.Uint16(data[pos:])))
			pos += 2
		}
		xs[i] = x
	}
	ys := make([]int, numPoints)
	y := 0
	for i := 0; i < numPoints; i++ {
		fl := flags[i]
		switch {
		case fl&0x04 != 0:
			if pos >= len(data) {
				return nil, errors.New("字形 y 坐标数据不完整")
			}
			d := int(data[pos])
			pos++
			if fl&0x20 == 0 {
				d = -d
			}
			y += d
		case fl&0x20 != 0:
			// same as previous
		default:
			if pos+2 > len(data) {
				return nil, errors.New("字形 y 坐标数据不完整")
			}
			y += int(int16(binary.BigEndian.Uint16(data[pos:])))
			pos += 2
		}
		ys[i] = y
	}
	contours := make([]Contour, 0, numContours)
	first := 0
	for _, last := range endPts {
		if last < first {
			continue
		}
		c := make(Contour, 0, last-first+1)
		for i := first; i <= last; i++ {
			c = append(c, Point{X: float64(xs[i]), Y: float64(ys[i]), On: flags[i]&0x01 != 0})
		}
		contours = append(contours, c)
		first = last + 1
	}
	return contours, nil
}

func (f *Face) parseCompositeGlyph(data []byte, depth int) ([]Contour, error) {
	pos := 10
	var out []Contour
	for {
		if pos+4 > len(data) {
			return nil, errors.New("复合字形数据不完整")
		}
		flags := binary.BigEndian.Uint16(data[pos:])
		compGID := binary.BigEndian.Uint16(data[pos+2:])
		pos += 4
		// Args are signed XY offsets or unsigned point indices depending on
		// ARGS_ARE_XY_VALUES, so keep both readings.
		var arg1, arg2, uarg1, uarg2 int
		if flags&0x0001 != 0 { // words
			if pos+4 > len(data) {
				return nil, errors.New("复合字形参数不完整")
			}
			r1 := binary.BigEndian.Uint16(data[pos:])
			r2 := binary.BigEndian.Uint16(data[pos+2:])
			arg1, arg2 = int(int16(r1)), int(int16(r2))
			uarg1, uarg2 = int(r1), int(r2)
			pos += 4
		} else {
			if pos+2 > len(data) {
				return nil, errors.New("复合字形参数不完整")
			}
			r1, r2 := data[pos], data[pos+1]
			arg1, arg2 = int(int8(r1)), int(int8(r2))
			uarg1, uarg2 = int(r1), int(r2)
			pos += 2
		}
		// Component transform: x' = a*x + c*y + dx, y' = b*x + d*y + dy.
		a, b, c, d := 1.0, 0.0, 0.0, 1.0
		readF2 := func() (float64, error) {
			if pos+2 > len(data) {
				return 0, errors.New("复合字形变换数据不完整")
			}
			v := float64(int16(binary.BigEndian.Uint16(data[pos:]))) / 16384
			pos += 2
			return v, nil
		}
		switch {
		case flags&0x0008 != 0: // scale
			s, err := readF2()
			if err != nil {
				return nil, err
			}
			a, d = s, s
		case flags&0x0040 != 0: // x and y scale
			sx, err := readF2()
			if err != nil {
				return nil, err
			}
			sy, err := readF2()
			if err != nil {
				return nil, err
			}
			a, d = sx, sy
		case flags&0x0080 != 0: // 2x2
			va, err := readF2()
			if err != nil {
				return nil, err
			}
			vb, err := readF2()
			if err != nil {
				return nil, err
			}
			vc, err := readF2()
			if err != nil {
				return nil, err
			}
			vd, err := readF2()
			if err != nil {
				return nil, err
			}
			// File order: xscale, scale01, scale10, yscale.
			a, b, c, d = va, vb, vc, vd
		}
		child, err := f.glyfOutline(compGID, depth+1)
		if err != nil {
			return nil, fmt.Errorf("复合字形的组件 %d: %w", compGID, err)
		}
		dx, dy := 0.0, 0.0
		if flags&0x0002 != 0 { // args are XY offsets
			dx, dy = float64(arg1), float64(arg2)
		} else {
			// Point matching: arg1 indexes a point in the composite so far,
			// arg2 a point in the component. Both matched points must exist.
			parentPts := flattenPoints(out)
			childPts := flattenPoints(child)
			if uarg1 >= len(parentPts) || uarg2 >= len(childPts) {
				return nil, errors.New("复合字形锚点索引无效")
			}
			cp := childPts[uarg2]
			tx := a*cp.X + c*cp.Y
			ty := b*cp.X + d*cp.Y
			pp := parentPts[uarg1]
			dx = pp.X - tx
			dy = pp.Y - ty
		}
		for _, contour := range child {
			nc := make(Contour, len(contour))
			for i, p := range contour {
				nc[i] = Point{
					X:  a*p.X + c*p.Y + dx,
					Y:  b*p.X + d*p.Y + dy,
					On: p.On,
				}
			}
			out = append(out, nc)
		}
		if flags&0x0020 == 0 { // no MORE_COMPONENTS
			break
		}
	}
	return out, nil
}

// flattenPoints lists the points of all contours in order, which is how
// composite glyph point indices count them.
func flattenPoints(contours []Contour) []Point {
	n := 0
	for _, c := range contours {
		n += len(c)
	}
	out := make([]Point, 0, n)
	for _, c := range contours {
		out = append(out, c...)
	}
	return out
}

// scaleContours returns contours scaled by sx, sy.
func scaleContours(contours []Contour, sx, sy float64) []Contour {
	if sx == 1 && sy == 1 {
		return contours
	}
	out := make([]Contour, len(contours))
	for i, c := range contours {
		nc := make(Contour, len(c))
		for j, p := range c {
			nc[j] = Point{X: p.X * sx, Y: p.Y * sy, On: p.On}
		}
		out[i] = nc
	}
	return out
}

// cubicToQuads appends quadratic segments approximating the cubic curve from
// p0 to p3, as off-curve/on-curve point pairs. It returns points excluding p0.
func cubicToQuads(p0, p1, p2, p3 Point, tol float64) []Point {
	var out []Point
	splitCubic(p0, p1, p2, p3, tol, 0, &out)
	return out
}

func splitCubic(p0, p1, p2, p3 Point, tol float64, depth int, out *[]Point) {
	// The maximum distance between the cubic and its best quadratic
	// approximation is bounded by sqrt(3)/36 * |P3 - 3*P2 + 3*P1 - P0|.
	cx := p3.X - 3*p2.X + 3*p1.X - p0.X
	cy := p3.Y - 3*p2.Y + 3*p1.Y - p0.Y
	if depth >= 16 || math.Hypot(cx, cy)*math.Sqrt(3)/36 <= tol {
		qx := (3*(p1.X+p2.X) - p0.X - p3.X) / 4
		qy := (3*(p1.Y+p2.Y) - p0.Y - p3.Y) / 4
		*out = append(*out, Point{X: qx, Y: qy, On: false}, Point{X: p3.X, Y: p3.Y, On: true})
		return
	}
	// de Casteljau split at t = 0.5.
	m01 := mid(p0, p1)
	m12 := mid(p1, p2)
	m23 := mid(p2, p3)
	m012 := mid(m01, m12)
	m123 := mid(m12, m23)
	m := mid(m012, m123)
	splitCubic(p0, m01, m012, m, tol, depth+1, out)
	splitCubic(m, m123, m23, p3, tol, depth+1, out)
}

func mid(a, b Point) Point {
	return Point{X: (a.X + b.X) / 2, Y: (a.Y + b.Y) / 2, On: true}
}
