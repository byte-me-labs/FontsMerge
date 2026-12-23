package app

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/byte-me-labs/fontsmerge/internal/fontmerge"
)

// preferredSystemFonts lists common Windows fonts to try first when a preview
// needs a system font for an uncovered character. They cover most CJK, Latin
// and symbol characters; every other installed font is tried afterwards.
var preferredSystemFonts = []string{
	"msyh.ttc", "simsun.ttc", "simhei.ttf", "simkai.ttf", "simfang.ttf",
	"Deng.ttf", "simsunb.ttf", "SimsunExtG.ttf",
	"segoeui.ttf", "seguisym.ttf", "seguiemj.ttf", "segmdl2.ttf",
	"arial.ttf", "arialuni.ttf", "times.ttf", "calibri.ttf", "tahoma.ttf",
	"msgothic.ttc", "malgun.ttf", "msjh.ttc",
}

// sysFallback finds an installed system font that covers a character. Font
// faces are loaded lazily in candidate order and kept for later lookups, so
// each file is opened at most once.
type sysFallback struct {
	files []string          // candidate font files, preferred first
	faces []*fontmerge.Face // faces opened so far, in search order
	next  int               // index of the next file to open
}

// systemFontDirs returns the machine-wide and per-user font directories.
func systemFontDirs() []string {
	var dirs []string
	windir := os.Getenv("WINDIR")
	if windir == "" {
		windir = `C:\Windows`
	}
	dirs = append(dirs, filepath.Join(windir, "Fonts"))
	if la := os.Getenv("LOCALAPPDATA"); la != "" {
		dirs = append(dirs, filepath.Join(la, "Microsoft", "Windows", "Fonts"))
	}
	return dirs
}

// newSysFallback lists the installed font files, preferred fonts first and
// the rest alphabetically.
func newSysFallback() *sysFallback {
	s := &sysFallback{}
	dirs := systemFontDirs()
	seen := make(map[string]bool)
	add := func(p string) {
		key := strings.ToLower(p)
		if seen[key] {
			return
		}
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			seen[key] = true
			s.files = append(s.files, p)
		}
	}
	for _, d := range dirs {
		for _, name := range preferredSystemFonts {
			add(filepath.Join(d, name))
		}
	}
	var rest []string
	for _, d := range dirs {
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			if ent.IsDir() {
				continue
			}
			switch strings.ToLower(filepath.Ext(ent.Name())) {
			case ".ttf", ".otf", ".ttc", ".otc":
			default:
				continue
			}
			p := filepath.Join(d, ent.Name())
			key := strings.ToLower(p)
			if seen[key] {
				continue
			}
			seen[key] = true
			rest = append(rest, p)
		}
	}
	sort.Strings(rest)
	s.files = append(s.files, rest...)
	return s
}

// faceFor returns an installed face that covers r, or nil when no installed
// font does. Unreadable or unsupported font files are skipped.
func (s *sysFallback) faceFor(r rune) *fontmerge.Face {
	for _, f := range s.faces {
		if f.Covers(r) {
			return f
		}
	}
	for s.next < len(s.files) {
		path := s.files[s.next]
		s.next++
		file, err := fontmerge.Open(path)
		if err != nil {
			continue
		}
		for i := range file.Faces {
			face, err := file.Load(i)
			if err != nil {
				continue
			}
			s.faces = append(s.faces, face)
			if face.Covers(r) {
				return face
			}
		}
	}
	return nil
}

// systemFace returns an installed system font covering r, for previewing a
// character that neither the previewed font nor the base font includes.
func (a *App) systemFace(r rune) *fontmerge.Face {
	if a.sys == nil {
		a.sys = newSysFallback()
	}
	return a.sys.faceFor(r)
}
