// Command genicon draws FontsMerge's application icon.
//
// Usage: go run ./tools/genicon internal/app/resources/icon.png
package main

import (
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
)

type rgba = color.NRGBA

func main() {
	out := "internal/app/resources/icon.png"
	if len(os.Args) > 1 {
		out = os.Args[1]
	}
	const size = 256
	const ss = 4 // supersampling factor
	img := image.NewNRGBA(image.Rect(0, 0, size*ss, size*ss))

	// Background: rounded square with a diagonal gradient.
	c0 := rgba{R: 0x4F, G: 0x46, B: 0xE5, A: 0xFF}
	c1 := rgba{R: 0x0E, G: 0xA5, B: 0xE9, A: 0xFF}
	for y := 0; y < size*ss; y++ {
		for x := 0; x < size*ss; x++ {
			fx := float64(x) / ss
			fy := float64(y) / ss
			if !inRoundRect(fx, fy, 0, 0, size, size, 56) {
				continue
			}
			t := (fx + fy) / (2 * size)
			img.SetNRGBA(x, y, mix(c0, c1, t))
		}
	}

	white := rgba{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}
	soft := rgba{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xB0}

	// Two overlapping "glyph cards": the back one soft, the front one white.
	fillRoundRect(img, ss, 52, 66, 88, 108, 14, soft)
	fillRoundRect(img, ss, 116, 82, 88, 108, 14, white)
	// Character bars on the front card.
	ink := rgba{R: 0x37, G: 0x39, B: 0xE0, A: 0xFF}
	for row := 0; row < 3; row++ {
		y := 100.0 + float64(row)*26
		fillRoundRect(img, ss, 134, y, 28, 12, 4, ink)
		fillRoundRect(img, ss, 170, y, 18, 12, 4, ink)
	}
	// A plus badge on the back card marking "merge".
	fillRoundRect(img, ss, 80, 96, 32, 10, 3, ink)
	fillRoundRect(img, ss, 91, 85, 10, 32, 3, ink)

	// Downsample.
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			var r, g, b, a uint32
			for dy := 0; dy < ss; dy++ {
				for dx := 0; dx < ss; dx++ {
					p := img.NRGBAAt(x*ss+dx, y*ss+dy)
					r += uint32(p.R)
					g += uint32(p.G)
					b += uint32(p.B)
					a += uint32(p.A)
				}
			}
			n := uint32(ss * ss)
			dst.SetNRGBA(x, y, rgba{R: uint8(r / n), G: uint8(g / n), B: uint8(b / n), A: uint8(a / n)})
		}
	}

	if err := os.MkdirAll(dirOf(out), 0o755); err != nil {
		panic(err)
	}
	f, err := os.Create(out)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	if err := png.Encode(f, dst); err != nil {
		panic(err)
	}
}

func dirOf(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' || p[i] == '\\' {
			return p[:i]
		}
	}
	return "."
}

func mix(a, b rgba, t float64) rgba {
	if t < 0 {
		t = 0
	}
	if t > 1 {
		t = 1
	}
	return rgba{
		R: uint8(float64(a.R) + (float64(b.R)-float64(a.R))*t),
		G: uint8(float64(a.G) + (float64(b.G)-float64(a.G))*t),
		B: uint8(float64(a.B) + (float64(b.B)-float64(a.B))*t),
		A: uint8(float64(a.A) + (float64(b.A)-float64(a.A))*t),
	}
}

// inRoundRect reports whether (px, py) is inside the rounded rectangle.
func inRoundRect(px, py, x, y, w, h, r float64) bool {
	if px < x || py < y || px >= x+w || py >= y+h {
		return false
	}
	cx := math.Min(math.Max(px, x+r), x+w-r)
	cy := math.Min(math.Max(py, y+r), y+h-r)
	dx, dy := px-cx, py-cy
	return dx*dx+dy*dy <= r*r+0.001
}

// fillRoundRect composites a rounded rectangle with source-over alpha.
func fillRoundRect(img *image.NRGBA, ss int, x, y, w, h, r float64, col rgba) {
	minX, maxX := int(x)*ss, int(x+w+1)*ss
	minY, maxY := int(y)*ss, int(y+h+1)*ss
	for py := minY; py < maxY && py < img.Bounds().Max.Y; py++ {
		for px := minX; px < maxX && px < img.Bounds().Max.X; px++ {
			if px < 0 || py < 0 {
				continue
			}
			if !inRoundRect((float64(px)+0.5)/float64(ss), (float64(py)+0.5)/float64(ss), x, y, w, h, r) {
				continue
			}
			d := img.NRGBAAt(px, py)
			sa := float64(col.A) / 255
			da := float64(d.A) / 255
			oa := sa + da*(1-sa)
			if oa == 0 {
				continue
			}
			blend := func(s, dst uint8) uint8 {
				return uint8((float64(s)*sa + float64(dst)*da*(1-sa)) / oa)
			}
			img.SetNRGBA(px, py, rgba{R: blend(col.R, d.R), G: blend(col.G, d.G), B: blend(col.B, d.B), A: uint8(oa * 255)})
		}
	}
}
