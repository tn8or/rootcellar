// SPDX-License-Identifier: MPL-2.0

package status

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"

	"github.com/tn8or/rootcellar/assets/icon"
)

// Icon is the tray icon as PNG.
type Icon struct {
	Light, Dark []byte // for a light and a dark taskbar
	Template    bool   // Light is for the system to colour
}

// IconFor returns the tray icon for a level on a system, by its name in Go. All but OK have a
// mark of their own shape in the corner, and what is not known makes the icon pale.
func IconFor(system string, level Level) Icon {
	mac := system == "darwin"
	draw := func(plain []byte) []byte {
		if level == OK {
			return plain
		}
		marked, err := mark(plain, level, !mac)
		if err != nil { // not with the files in the program, as a test shows
			return plain
		}
		return marked
	}
	return Icon{Light: draw(icon.TrayBlack), Dark: draw(icon.TrayWhite), Template: mac}
}

// The colours of the marks, where the system does not choose them.
var colours = map[Level]color.NRGBA{
	Working:   {0x1a, 0x7f, 0xe8, 0xff},
	Attention: {0xf2, 0x9d, 0x0c, 0xff},
	Stopped:   {0xe0, 0x35, 0x35, 0xff},
}

// signs has the lines in each mark, as x1, y1, x2, y2 from its middle.
var signs = map[Level][][4]float64{
	Working:   {{0, 8, 0, -8}, {-7, -1, 0, -8}, {7, -1, 0, -8}},
	Attention: {{0, -9, 0, 1}, {0, 9, 0, 9}},
	Stopped:   {{-6, -6, 6, 6}, {6, -6, -6, 6}},
}

func mark(plain []byte, level Level, coloured bool) ([]byte, error) {
	from, err := png.Decode(bytes.NewReader(plain))
	if err != nil {
		return nil, err
	}
	const (
		middle = 45.0 // both ways, in the 64 points of the files
		radius = 19.0
		gap    = 4.0 // around the mark
		line   = 3.2 // half the width
	)
	to := image.NewNRGBA(from.Bounds())
	lines, marked := signs[level]
	var ink color.NRGBA // that of the icon
	for y := to.Rect.Min.Y; y < to.Rect.Max.Y; y++ {
		for x := to.Rect.Min.X; x < to.Rect.Max.X; x++ {
			c := color.NRGBAModel.Convert(from.At(x, y)).(color.NRGBA)
			if c.A == 0xff {
				ink = c
			}
			to.SetNRGBA(x, y, c)
		}
	}
	for y := to.Rect.Min.Y; y < to.Rect.Max.Y; y++ {
		for x := to.Rect.Min.X; x < to.Rect.Max.X; x++ {
			c := to.NRGBAAt(x, y)
			if !marked {
				c.A = uint8(float64(c.A) * 0.45)
				to.SetNRGBA(x, y, c)
				continue
			}
			dx, dy := float64(x)+0.5-middle, float64(y)+0.5-middle
			away := math.Hypot(dx, dy)
			if away > radius+gap+1 {
				continue
			}
			inside := edge(radius - away)
			for _, l := range lines {
				inside = min(inside, 1-edge(line-distance(dx, dy, l)))
			}
			if away > radius+0.5 {
				c.A = uint8(float64(c.A) * edge(away-radius-gap))
			} else {
				c = ink
				if coloured {
					c = colours[level]
				}
				c.A = uint8(255 * inside)
			}
			to.SetNRGBA(x, y, c)
		}
	}
	var out bytes.Buffer
	err = png.Encode(&out, to)
	return out.Bytes(), err
}

// edge is how much of a point is inside, when its middle is so far inside the edge.
func edge(inside float64) float64 { return max(0, min(1, inside+0.5)) }

// distance returns how far a point is from a line.
func distance(x, y float64, l [4]float64) float64 {
	dx, dy := l[2]-l[0], l[3]-l[1]
	along := 0.0
	if length := dx*dx + dy*dy; length > 0 {
		along = max(0, min(1, ((x-l[0])*dx+(y-l[1])*dy)/length))
	}
	return math.Hypot(x-l[0]-along*dx, y-l[1]-along*dy)
}
