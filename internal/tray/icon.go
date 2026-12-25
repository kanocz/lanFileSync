package tray

import (
	"fmt"
	"image/color"
	"math"
	"strings"
)

// line is a stroke with round ends in a 24x24 square. A dot needs some
// length too: Plasma draws nothing without it.
type line struct{ x1, y1, x2, y2 float64 }

// Each state has its own colour and its own sign, so the icon reads on
// light and dark panels and without telling the colours apart.
var icons = map[summary]struct {
	name string
	fill color.NRGBA
	sign []line
}{
	sumOK:      {"ok", color.NRGBA{0x2e, 0x9e, 0x4f, 0xff}, []line{{7, 12.5, 10.5, 16}, {10.5, 16, 17, 8.5}}},                                                                                     // check mark
	sumSyncing: {"syncing", color.NRGBA{0x2f, 0x7d, 0xd1, 0xff}, []line{{8.5, 7, 8.5, 17}, {8.5, 7, 6, 9.5}, {8.5, 7, 11, 9.5}, {15.5, 7, 15.5, 17}, {15.5, 17, 13, 14.5}, {15.5, 17, 18, 14.5}}}, // arrows up and down
	sumError:   {"error", color.NRGBA{0xd9, 0x7a, 0x00, 0xff}, []line{{12, 6.5, 12, 13}, {12, 17.2, 12, 17.21}}},                                                                                  // exclamation mark
	sumOffline: {"offline", color.NRGBA{0x80, 0x80, 0x80, 0xff}, []line{{7, 12, 17, 12}}},                                                                                                         // bar
	sumStopped: {"stopped", color.NRGBA{0xc9, 0x36, 0x36, 0xff}, []line{{8, 8, 16, 16}, {16, 8, 8, 16}}},                                                                                          // cross
}

// iconARGB draws the icon of a state in the byte order the tray protocol
// has for pixels: a disc with a white sign.
func iconARGB(s summary) (size int, argb []byte) {
	size = 64
	scale := 24 / float64(size)
	ic := icons[s]
	for py := range size {
		for px := range size {
			x, y := (float64(px)+.5)*scale, (float64(py)+.5)*scale
			sign := 0.0
			for _, l := range ic.sign {
				sign = max(sign, cover(l.dist(x, y)-1.2, scale))
			}
			alpha := cover(math.Hypot(x-12, y-12)-11, scale)
			argb = append(argb, uint8(255*alpha), mix(ic.fill.R, sign), mix(ic.fill.G, sign), mix(ic.fill.B, sign))
		}
	}
	return size, argb
}

// iconSVG draws a ring with the sign of a state in a single colour. Plasma
// puts the colours of its panel into the style element with this id if the
// icon theme asks for that, as Breeze does. With other themes the ring has
// the colour of the state.
func iconSVG(s summary) string {
	ic := icons[s]
	d := "M12 2a10 10 0 1 0 0 20a10 10 0 1 0 0-20"
	for _, l := range ic.sign {
		d += fmt.Sprintf("M%g %gL%g %g", l.x1, l.y1, l.x2, l.y2)
	}
	return strings.NewReplacer("COLOR", fmt.Sprintf("#%02x%02x%02x", ic.fill.R, ic.fill.G, ic.fill.B), "PATH", d).Replace(
		`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24">
<style type="text/css" id="current-color-scheme">.ColorScheme-Text { color:COLOR; }</style>
<path class="ColorScheme-Text" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" d="PATH"/>
</svg>
`)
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
