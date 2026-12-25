// Package icon, Geçit simgesini çizer: içinden geçilen bir kemer.
// Tepsi simgesinin rengi bağlantı durumunu gösterdiği için kodla üretilir.
package icon

import (
	"image"
	"image/color"
	"math"
)

var (
	Brand = color.NRGBA{0x0F, 0x76, 0x6E, 0xFF} // uygulama simgesi
	Green = color.NRGBA{0x15, 0x80, 0x3D, 0xFF} // bağlı
	Amber = color.NRGBA{0xB4, 0x53, 0x09, 0xFF} // bağlanıyor
	Gray  = color.NRGBA{0x6B, 0x72, 0x80, 0xFF} // kapalı
)

// Draw, bg renginde yuvarlatılmış kare üzerine beyaz kemer çizer.
func Draw(size int, bg color.NRGBA) *image.NRGBA {
	const ss = 8 // kenar yumuşatma için alt örnekleme
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := range size {
		for x := range size {
			in, white := 0, 0
			for j := range ss {
				for i := range ss {
					u := (float64(x) + (float64(i)+.5)/ss) / float64(size)
					v := (float64(y) + (float64(j)+.5)/ss) / float64(size)
					if !roundRect(u, v) {
						continue
					}
					in++
					if arch(u, v, .31) && !arch(u, v, .155) {
						white++
					}
				}
			}
			if in == 0 {
				continue
			}
			w := float64(white) / float64(in)
			mix := func(c uint8) uint8 { return uint8(math.Round(float64(c)*(1-w) + 255*w)) }
			img.SetNRGBA(x, y, color.NRGBA{mix(bg.R), mix(bg.G), mix(bg.B), uint8(255 * in / (ss * ss))})
		}
	}
	return img
}

func roundRect(u, v float64) bool {
	const r = .2
	dx, dy := math.Max(math.Abs(u-.5)-(.5-r), 0), math.Max(math.Abs(v-.5)-(.5-r), 0)
	return dx*dx+dy*dy <= r*r
}

// arch, tabanı düz, tepesi yarım daire olan r yarıçaplı kapı şeklidir.
func arch(u, v, r float64) bool {
	const cy, base = .48, .81
	if v > base {
		return false
	}
	if v > cy {
		return math.Abs(u-.5) <= r
	}
	return math.Hypot(u-.5, v-cy) <= r
}
