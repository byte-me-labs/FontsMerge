// Package fontmerge reads TrueType/OpenType fonts and merges glyphs picked
// from several of them into one TrueType font.
package fontmerge

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"unicode/utf16"

	woff2 "github.com/pgaskin/go-woff2"
	"github.com/pgaskin/go-woff2/woff"
)

// Tag is a four-byte OpenType table tag.
type Tag uint32

// tag builds a Tag from a four-character string.
func tag(s string) Tag {
	if len(s) != 4 {
		panic("fontmerge: tag must be 4 bytes: " + s)
	}
	return Tag(s[0])<<24 | Tag(s[1])<<16 | Tag(s[2])<<8 | Tag(s[3])
}

func (t Tag) String() string {
	return string([]byte{byte(t >> 24), byte(t >> 16), byte(t >> 8), byte(t)})
}

// FaceInfo describes one face of a font file without loading its outlines.
type FaceInfo struct {
	Index      int
	Family     string
	Subfamily  string
	FullName   string
	Version    string
	UnitsPerEm int
	NumGlyphs  int
	Ascender   int
	Descender  int
	LineGap    int
	CFF        bool
}

// File is a font file that has been opened for inspection.
type File struct {
	Path   string
	Format string
	Faces  []FaceInfo

	tables []map[Tag][]byte
}

// Open reads a font file (TTF, OTF, TTC/OTC, WOFF or WOFF2) and lists its faces.
func Open(path string) (*File, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	format, tables, err := decodeContainer(data, 0)
	if err != nil {
		return nil, err
	}
	f := &File{Path: path, Format: format, tables: tables}
	cffAny := false
	for i, t := range tables {
		info, err := summarizeFace(t)
		if err != nil {
			return nil, fmt.Errorf("第 %d 个字体: %w", i+1, err)
		}
		info.Index = i
		if info.CFF {
			cffAny = true
		}
		f.Faces = append(f.Faces, info)
	}
	if format == "TTC" && cffAny {
		f.Format = "OTC"
	}
	return f, nil
}

// decodeContainer unwraps WOFF/WOFF2/TTC containers until sfnt table
// directories are reached.
func decodeContainer(data []byte, depth int) (string, []map[Tag][]byte, error) {
	if depth > 3 {
		return "", nil, errors.New("字体容器嵌套过深")
	}
	if len(data) < 12 {
		return "", nil, errors.New("文件太小，不是有效的字体")
	}
	switch sig := binary.BigEndian.Uint32(data); sig {
	case 0x00010000, 0x74727565: // TrueType
		t, err := parseTableDirectory(data, 0)
		if err != nil {
			return "", nil, err
		}
		return "TTF", []map[Tag][]byte{t}, nil
	case 0x4F54544F: // 'OTTO'
		t, err := parseTableDirectory(data, 0)
		if err != nil {
			return "", nil, err
		}
		return "OTF", []map[Tag][]byte{t}, nil
	case 0x74746366: // 'ttcf'
		if len(data) < 12 {
			return "", nil, errors.New("TTC 文件头不完整")
		}
		n := int(binary.BigEndian.Uint32(data[8:]))
		if n <= 0 || n > 256 {
			return "", nil, fmt.Errorf("TTC 字体数量无效: %d", n)
		}
		if len(data) < 12+4*n {
			return "", nil, errors.New("TTC 字体目录不完整")
		}
		out := make([]map[Tag][]byte, 0, n)
		for i := 0; i < n; i++ {
			off := binary.BigEndian.Uint32(data[12+4*i:])
			t, err := parseTableDirectory(data, off)
			if err != nil {
				return "", nil, fmt.Errorf("第 %d 个字体: %w", i+1, err)
			}
			out = append(out, t)
		}
		return "TTC", out, nil
	case 0x774F4646: // 'wOFF'
		decoded, err := woff.Decode(nil, data)
		if err != nil {
			return "", nil, fmt.Errorf("WOFF 解码失败: %w", err)
		}
		return decodeContainer(decoded, depth+1)
	case 0x774F4632: // 'wOF2'
		decoded, err := woff2.DecodeBytes(data)
		if err != nil {
			return "", nil, fmt.Errorf("WOFF2 解码失败: %w", err)
		}
		return decodeContainer(decoded, depth+1)
	default:
		return "", nil, errors.New("不支持的文件格式（仅支持 TTF、OTF、TTC/OTC、WOFF、WOFF2）")
	}
}

func parseTableDirectory(data []byte, base uint32) (map[Tag][]byte, error) {
	if uint64(base)+12 > uint64(len(data)) {
		return nil, errors.New("表目录超出文件范围")
	}
	numTables := int(binary.BigEndian.Uint16(data[base+4:]))
	if numTables == 0 || numTables > 512 {
		return nil, fmt.Errorf("表数量无效: %d", numTables)
	}
	if uint64(base)+12+uint64(numTables)*16 > uint64(len(data)) {
		return nil, errors.New("表目录超出文件范围")
	}
	tables := make(map[Tag][]byte, numTables)
	for i := 0; i < numTables; i++ {
		rec := base + 12 + uint32(i)*16
		t := Tag(binary.BigEndian.Uint32(data[rec:]))
		off := binary.BigEndian.Uint32(data[rec+8:])
		length := binary.BigEndian.Uint32(data[rec+12:])
		if uint64(off)+uint64(length) > uint64(len(data)) {
			return nil, fmt.Errorf("表 %s 超出文件范围", t)
		}
		if _, dup := tables[t]; dup {
			continue
		}
		tables[t] = data[off : off+length]
	}
	return tables, nil
}

// summarizeFace reads the basic metrics and names of one face.
func summarizeFace(t map[Tag][]byte) (FaceInfo, error) {
	var info FaceInfo
	head, ok := t[tag("head")]
	if !ok || len(head) < 54 {
		return info, errors.New("缺少 head 表")
	}
	maxp, ok := t[tag("maxp")]
	if !ok || len(maxp) < 6 {
		return info, errors.New("缺少 maxp 表")
	}
	info.UnitsPerEm = int(binary.BigEndian.Uint16(head[18:]))
	info.NumGlyphs = int(binary.BigEndian.Uint16(maxp[4:]))
	if info.UnitsPerEm == 0 {
		return info, errors.New("head 表 unitsPerEm 为 0")
	}
	if hhea, ok := t[tag("hhea")]; ok && len(hhea) >= 36 {
		info.Ascender = int(int16(binary.BigEndian.Uint16(hhea[4:])))
		info.Descender = int(int16(binary.BigEndian.Uint16(hhea[6:])))
		info.LineGap = int(int16(binary.BigEndian.Uint16(hhea[8:])))
	}
	_, hasGlyf := t[tag("glyf")]
	_, hasLoca := t[tag("loca")]
	_, hasCFF := t[tag("CFF ")]
	_, hasCFF2 := t[tag("CFF2")]
	switch {
	case hasCFF2:
		return info, errors.New("不支持 CFF2 轮廓的字体")
	case hasCFF && hasGlyf:
		info.CFF = false
	case hasCFF:
		info.CFF = true
	case hasGlyf && hasLoca:
		info.CFF = false
	default:
		return info, errors.New("没有可用的字形轮廓表（既无 glyf 也无 CFF）")
	}
	if _, hasFvar := t[tag("fvar")]; hasFvar {
		return info, errors.New("不支持可变字体")
	}
	if name, ok := t[tag("name")]; ok {
		names := parseNameTable(name)
		info.Family = names.family()
		info.Subfamily = names.subfamily()
		info.FullName = names.get(4)
		if info.FullName == "" {
			info.FullName = strings.TrimSpace(info.Family + " " + info.Subfamily)
		}
		info.Version = names.get(5)
	}
	if info.Family == "" {
		info.Family = "未命名字体"
	}
	if info.Subfamily == "" {
		info.Subfamily = "Regular"
	}
	for _, r := range info.Family {
		if r < 0x20 {
			return info, errors.New("字体名称包含控制字符")
		}
	}
	return info, nil
}

// Face is one loaded font face ready for glyph extraction.
type Face struct {
	Path  string
	Index int
	Info  FaceInfo

	tables map[Tag][]byte

	cmap map[rune]uint16
	cps  []rune

	numHMetrics int
	hmtx        []byte

	loca    []uint32
	glyf    []byte
	hasGlyf bool

	cffParsed bool
	cffData   *cffFont
	cffErr    error
}

// Load parses the face at index for outline and cmap queries.
func (f *File) Load(index int) (*Face, error) {
	if index < 0 || index >= len(f.tables) {
		return nil, fmt.Errorf("字体索引超出范围: %d", index)
	}
	t := f.tables[index]
	info := f.Faces[index]
	face := &Face{Path: f.Path, Index: index, Info: info, tables: t}

	head := t[tag("head")]
	hhea := t[tag("hhea")]
	if len(hhea) < 36 {
		return nil, errors.New("hhea 表不完整")
	}
	face.numHMetrics = int(binary.BigEndian.Uint16(hhea[34:]))
	if face.numHMetrics == 0 {
		return nil, errors.New("hhea 表的 numberOfHMetrics 为 0")
	}
	face.hmtx = t[tag("hmtx")]
	if len(face.hmtx) < 4*face.numHMetrics {
		return nil, errors.New("hmtx 表不完整")
	}

	cmapTable, ok := t[tag("cmap")]
	if !ok {
		return nil, errors.New("缺少 cmap 表")
	}
	cmap, err := parseCmap(cmapTable)
	if err != nil {
		return nil, err
	}
	face.cmap = cmap
	face.cps = make([]rune, 0, len(cmap))
	for r := range cmap {
		face.cps = append(face.cps, r)
	}
	sort.Slice(face.cps, func(i, j int) bool { return face.cps[i] < face.cps[j] })

	if !info.CFF {
		locaTable, ok1 := t[tag("loca")]
		glyfTable, ok2 := t[tag("glyf")]
		if !ok1 || !ok2 {
			return nil, errors.New("缺少 glyf 或 loca 表")
		}
		loca, err := parseLoca(locaTable, head, info.NumGlyphs)
		if err != nil {
			return nil, err
		}
		face.loca = loca
		face.glyf = glyfTable
		face.hasGlyf = true
	}
	return face, nil
}

// Covers reports whether the face maps r to a real glyph.
func (f *Face) Covers(r rune) bool {
	gid, ok := f.cmap[r]
	return ok && gid != 0
}

// GlyphIndex returns the glyph mapped to r.
func (f *Face) GlyphIndex(r rune) (uint16, bool) {
	gid, ok := f.cmap[r]
	if !ok || gid == 0 {
		return 0, false
	}
	return gid, true
}

// Codepoints returns every mapped code point in ascending order.
func (f *Face) Codepoints() []rune { return f.cps }

// Advance returns the horizontal advance width of gid in font units.
func (f *Face) Advance(gid uint16) uint16 {
	n := int(gid)
	if n < f.numHMetrics {
		return binary.BigEndian.Uint16(f.hmtx[4*n:])
	}
	return binary.BigEndian.Uint16(f.hmtx[4*(f.numHMetrics-1):])
}

// hasTable reports whether the face carries a table.
func (f *Face) hasTable(t Tag) bool {
	_, ok := f.tables[t]
	return ok
}

// table returns a copy of the named table.
func (f *Face) table(t Tag) []byte {
	src := f.tables[t]
	if src == nil {
		return nil
	}
	return append([]byte(nil), src...)
}

// ---- name table ----

type nameEntry struct {
	nameID uint16
	value  string
}

type nameTable struct {
	entries []nameEntry
}

func (n *nameTable) get(id uint16) string {
	for _, e := range n.entries {
		if e.nameID == id {
			return e.value
		}
	}
	return ""
}

// family prefers the typographic family name (ID 16) over the legacy one.
func (n *nameTable) family() string {
	if s := n.get(16); s != "" {
		return s
	}
	return n.get(1)
}

func (n *nameTable) subfamily() string {
	if s := n.get(17); s != "" {
		return s
	}
	return n.get(2)
}

// parseNameTable decodes a name table into one value per nameID, preferring
// Windows English, then any Windows record, then Unicode, then Macintosh.
func parseNameTable(data []byte) *nameTable {
	out := &nameTable{}
	if len(data) < 6 {
		return out
	}
	count := int(binary.BigEndian.Uint16(data[2:]))
	strOff := int(binary.BigEndian.Uint16(data[4:]))
	if strOff > len(data) || 6+12*count > len(data) {
		return out
	}
	type cand struct {
		rank int
		val  string
	}
	best := map[uint16]cand{}
	for i := 0; i < count; i++ {
		rec := data[6+12*i:]
		plat := binary.BigEndian.Uint16(rec[0:])
		enc := binary.BigEndian.Uint16(rec[2:])
		lang := binary.BigEndian.Uint16(rec[4:])
		id := binary.BigEndian.Uint16(rec[6:])
		length := int(binary.BigEndian.Uint16(rec[8:]))
		off := int(binary.BigEndian.Uint16(rec[10:]))
		if strOff+off+length > len(data) || length == 0 {
			continue
		}
		raw := data[strOff+off : strOff+off+length]
		var val string
		rank := 9
		switch plat {
		case 3: // Windows: UTF-16BE
			if length%2 != 0 {
				continue
			}
			u := make([]uint16, length/2)
			for k := range u {
				u[k] = binary.BigEndian.Uint16(raw[2*k:])
			}
			val = string(utf16.Decode(u))
			switch {
			case lang == 0x0409:
				rank = 0
			case lang&0x3FF == 0x09:
				rank = 2
			default:
				rank = 4
			}
		case 0: // Unicode
			u := make([]uint16, length/2)
			for k := range u {
				u[k] = binary.BigEndian.Uint16(raw[2*k:])
			}
			val = string(utf16.Decode(u))
			rank = 1
		case 1: // Macintosh Roman
			if enc != 0 {
				continue
			}
			runes := make([]rune, length)
			for k, b := range raw {
				runes[k] = rune(b)
			}
			val = string(runes)
			rank = 3
		default:
			continue
		}
		val = strings.TrimRight(val, "\x00")
		if strings.TrimSpace(val) == "" {
			continue
		}
		if cur, ok := best[id]; !ok || rank < cur.rank || (rank == cur.rank && len(val) > len(cur.val)) {
			best[id] = cand{rank: rank, val: val}
		}
	}
	ids := make([]int, 0, len(best))
	for id := range best {
		ids = append(ids, int(id))
	}
	sort.Ints(ids)
	for _, id := range ids {
		out.entries = append(out.entries, nameEntry{nameID: uint16(id), value: best[uint16(id)].val})
	}
	return out
}
