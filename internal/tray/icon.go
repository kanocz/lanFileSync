package tray

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
)

// line is a stroke with round ends in a 24x24 square; a line of no
// length is a dot.
type line struct{ x1, y1, x2, y2 float64 }

// Each state has its own colour and its own sign, so the icon reads on
// light and dark panels and without telling the colours apart.
var icons = map[summary]struct {
	fill color.NRGBA
	sign []line
}{
	sumOK:      {color.NRGBA{0x2e, 0x9e, 0x4f, 0xff}, []line{{7, 12.5, 10.5, 16}, {10.5, 16, 17, 8.5}}},                                                                                // check mark
	sumSyncing: {color.NRGBA{0x2f, 0x7d, 0xd1, 0xff}, []line{{8.5, 7, 8.5, 17}, {8.5, 7, 6, 9.5}, {8.5, 7, 11, 9.5}, {15.5, 7, 15.5, 17}, {15.5, 17, 13, 14.5}, {15.5, 17, 18, 14.5}}}, // arrows up and down
	sumError:   {color.NRGBA{0xd9, 0x7a, 0x00, 0xff}, []line{{12, 6.5, 12, 13}, {12, 17.2, 12, 17.2}}},                                                                                 // exclamation mark
	sumOffline: {color.NRGBA{0x80, 0x80, 0x80, 0xff}, []line{{7, 12, 17, 12}}},                                                                                                         // bar
	sumStopped: {color.NRGBA{0xc9, 0x36, 0x36, 0xff}, []line{{8, 8, 16, 16}, {16, 8, 8, 16}}},                                                                                          // cross
}

// iconPNG draws the icon of a state: a disc with a white sign.
func iconPNG(s summary) []byte {
	const size, scale = 64, 24.0 / 64
	ic := icons[s]
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	for py := range size {
		for px := range size {
			x, y := (float64(px)+.5)*scale, (float64(py)+.5)*scale
			sign := 0.0
			for _, l := range ic.sign {
				sign = max(sign, cover(l.dist(x, y)-1.2, scale))
			}
			c := ic.fill
			c.R, c.G, c.B = mix(c.R, sign), mix(c.G, sign), mix(c.B, sign)
			// All or nothing: the tray library garbles the colour of
			// half transparent pixels.
			if math.Hypot(x-12, y-12) > 11 {
				c.A = 0
			}
			img.SetNRGBA(px, py, c)
		}
	}
	var buf bytes.Buffer
	png.Encode(&buf, img)
	return buf.Bytes()
}

// cover turns the distance to an edge into how much of the pixel is inside.
func cover(d, pixel float64) float64 { return min(1, max(0, .5-d/pixel)) }

func mix(c uint8, white float64) uint8 { return uint8(float64(c) + (255-float64(c))*white) }

// dist is the distance from a point to the stroke's centre line.
func (l line) dist(x, y float64) float64 {
	dx, dy := l.x2-l.x1, l.y2-l.y1
	t := 0.0
	if n := dx*dx + dy*dy; n > 0 {
		t = min(1, max(0, ((x-l.x1)*dx+(y-l.y1)*dy)/n))
	}
	return math.Hypot(x-l.x1-t*dx, y-l.y1-t*dy)
}
