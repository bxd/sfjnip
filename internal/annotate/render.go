package annotate

import (
	"image"
	"image/color"
	"image/draw"
	"math"
	"strings"

	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"
)

// Render returns a new RGBA image with every shape of doc painted over its base.
func Render(doc *Document) (*image.RGBA, error) {
	if doc == nil || doc.Base == nil {
		return nil, image.ErrFormat
	}
	b := doc.Base.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(out, out.Bounds(), doc.Base, b.Min, draw.Src)
	for _, s := range doc.Shapes {
		drawShape(out, s, b.Min)
	}
	return out, nil
}

// ShapeBounds returns the part of base (in base pixel coordinates) that
// drawing s can touch, clamped to base.Bounds(). It is empty when s draws
// nothing. The margin covers the stroke width and the arrow head.
func ShapeBounds(s Shape, base image.Rectangle) image.Rectangle {
	if base.Empty() {
		return image.Rectangle{}
	}
	w := s.Width
	if w < 1 {
		w = 2
	}
	grow := w/2 + 3
	var r image.Rectangle
	switch s.Tool {
	case ToolRect, ToolEllipse:
		p0, p1 := normalize(s.Start, s.End)
		r = image.Rect(p0.X, p0.Y, p1.X+1, p1.Y+1)
	case ToolArrow:
		head := int(math.Ceil(math.Max(10, float64(w)*4))) + grow
		r = image.Rect(min(s.Start.X, s.End.X)-head, min(s.Start.Y, s.End.Y)-head, max(s.Start.X, s.End.X)+head+1, max(s.Start.Y, s.End.Y)+head+1)
	case ToolText:
		if s.Text == "" {
			return image.Rectangle{}
		}
		size := s.TextSize
		if size < 1 {
			size = 24
		}
		w, h := TextSize(s.Font, size, s.Text)
		r = image.Rect(s.Start.X, s.Start.Y, s.Start.X+w+6, s.Start.Y+h+6)
	case ToolMosaic:
		p0, p1 := normalize(s.Start, s.End)
		// Block edges align to the shape's own corner, so the grid stays the
		// same when only this rectangle is rendered.
		r = image.Rect(p0.X, p0.Y, p1.X+1, p1.Y+1)
	default:
		return image.Rectangle{}
	}
	r = r.Inset(-grow).Intersect(base)
	if r.Empty() {
		return image.Rectangle{}
	}
	return r
}

// RenderShape renders one shape over just the part of base it touches. It
// returns the crop and the rectangle of base it covers; drawing the crop at
// that rectangle looks exactly like Render on that area. This keeps a preview
// of a shape being dragged small instead of re-rendering and re-uploading the
// whole capture on every pointer move.
func RenderShape(base *image.RGBA, s Shape) (*image.RGBA, image.Rectangle) {
	if base == nil {
		return nil, image.Rectangle{}
	}
	r := ShapeBounds(s, base.Bounds())
	if r.Empty() {
		return nil, r
	}
	out := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(out, out.Bounds(), base, r.Min, draw.Src)
	drawShape(out, s, r.Min)
	return out, r
}

// drawShape paints s on img, whose origin is the base coordinate off: every
// coordinate of s is moved by -off.
func drawShape(img *image.RGBA, s Shape, off image.Point) {
	w := s.Width
	if w < 1 {
		w = 2
	}
	switch s.Tool {
	case ToolRect:
		p0, p1 := normalize(s.Start, s.End)
		p0, p1 = sub(p0, off), sub(p1, off)
		drawLine(img, p0, Point{p1.X, p0.Y}, w, s.Color)
		drawLine(img, Point{p1.X, p0.Y}, p1, w, s.Color)
		drawLine(img, p1, Point{p0.X, p1.Y}, w, s.Color)
		drawLine(img, Point{p0.X, p1.Y}, p0, w, s.Color)
	case ToolEllipse:
		p0, p1 := normalize(s.Start, s.End)
		p0, p1 = sub(p0, off), sub(p1, off)
		cx := float64(p0.X+p1.X) / 2
		cy := float64(p0.Y+p1.Y) / 2
		rx := math.Max(1, float64(p1.X-p0.X)/2)
		ry := math.Max(1, float64(p1.Y-p0.Y)/2)
		steps := int(math.Max(48, (rx+ry)*2))
		var prev Point
		for i := 0; i <= steps; i++ {
			angle := 2 * math.Pi * float64(i) / float64(steps)
			pt := Point{
				X: int(math.Round(cx + rx*math.Cos(angle))),
				Y: int(math.Round(cy + ry*math.Sin(angle))),
			}
			if i > 0 {
				drawLine(img, prev, pt, w, s.Color)
			}
			prev = pt
		}
	case ToolArrow:
		a, b := sub(s.Start, off), sub(s.End, off)
		drawLine(img, a, b, w, s.Color)
		dx := float64(b.X - a.X)
		dy := float64(b.Y - a.Y)
		length := math.Hypot(dx, dy)
		if length < 1 {
			return
		}
		head := math.Max(10, float64(w)*4)
		angle := math.Atan2(dy, dx)
		for _, delta := range []float64{2.55, -2.55} {
			hx := int(math.Round(float64(b.X) + head*math.Cos(angle+delta)))
			hy := int(math.Round(float64(b.Y) + head*math.Sin(angle+delta)))
			drawLine(img, b, Point{hx, hy}, w, s.Color)
		}
	case ToolText:
		if s.Text != "" {
			drawText(img, sub(s.Start, off), s.Text, s.Color, s.Font, s.TextSize)
		}
	case ToolMosaic:
		p0, p1 := normalize(s.Start, s.End)
		block := s.Mosaic
		if block < 2 {
			block = 8
		}
		drawMosaic(img, image.Rect(p0.X-off.X, p0.Y-off.Y, p1.X+1-off.X, p1.Y+1-off.Y), block)
	}
}

func sub(p Point, off image.Point) Point {
	return Point{X: p.X - off.X, Y: p.Y - off.Y}
}

func normalize(a, b Point) (Point, Point) {
	if a.X > b.X {
		a.X, b.X = b.X, a.X
	}
	if a.Y > b.Y {
		a.Y, b.Y = b.Y, a.Y
	}
	return a, b
}

func blend(img *image.RGBA, x, y int, c color.NRGBA) {
	if x < 0 || y < 0 || x >= img.Bounds().Dx() || y >= img.Bounds().Dy() {
		return
	}
	i := img.PixOffset(x, y)
	dst := img.Pix[i : i+4]
	a := float64(c.A) / 255
	if a >= 1 {
		dst[0], dst[1], dst[2], dst[3] = c.R, c.G, c.B, 255
		return
	}
	dst[0] = uint8(float64(c.R)*a + float64(dst[0])*(1-a))
	dst[1] = uint8(float64(c.G)*a + float64(dst[1])*(1-a))
	dst[2] = uint8(float64(c.B)*a + float64(dst[2])*(1-a))
	dst[3] = 255
}

func drawLine(img *image.RGBA, a, b Point, width int, c color.NRGBA) {
	r := float64(width) / 2
	minX := int(math.Floor(math.Min(float64(a.X), float64(b.X)) - r - 1))
	maxX := int(math.Ceil(math.Max(float64(a.X), float64(b.X)) + r + 1))
	minY := int(math.Floor(math.Min(float64(a.Y), float64(b.Y)) - r - 1))
	maxY := int(math.Ceil(math.Max(float64(a.Y), float64(b.Y)) + r + 1))
	dx := float64(b.X - a.X)
	dy := float64(b.Y - a.Y)
	lenSq := dx*dx + dy*dy
	for y := minY; y <= maxY; y++ {
		for x := minX; x <= maxX; x++ {
			px, py := float64(x)+0.5, float64(y)+0.5
			t := 0.0
			if lenSq > 0 {
				t = ((px-float64(a.X))*dx + (py-float64(a.Y))*dy) / lenSq
				if t < 0 {
					t = 0
				} else if t > 1 {
					t = 1
				}
			}
			dist := math.Hypot(px-(float64(a.X)+t*dx), py-(float64(a.Y)+t*dy))
			if dist <= r+0.5 {
				blend(img, x, y, c)
			}
		}
	}
}

func drawText(img *image.RGBA, at Point, text string, c color.NRGBA, family string, size int) {
	if size < 1 {
		size = 24
	}
	// Newlines lay the text out over multiple lines.
	for i, line := range strings.Split(text, "\n") {
		if line == "" {
			continue
		}
		drawSingleLine(img, Point{X: at.X, Y: at.Y + i*LineHeight(size)}, line, c, family, size)
	}
}

func drawSingleLine(img *image.RGBA, at Point, text string, c color.NRGBA, family string, size int) {
	face, err := face(family, size)
	if err != nil {
		return
	}
	width := MeasureText(family, size, text)
	if width <= 0 {
		return
	}
	bounds, _ := font.BoundString(face, text)
	ascent := -bounds.Min.Y.Ceil()
	descent := bounds.Max.Y.Ceil()
	mask := image.NewAlpha(image.Rect(0, 0, width+2, ascent+descent+2))
	d := &font.Drawer{
		Dst:  mask,
		Src:  image.NewUniform(color.Alpha{A: 255}),
		Face: face,
		Dot:  fixed.P(1, ascent+1),
	}
	d.DrawString(text)
	for my := 0; my < mask.Bounds().Dy(); my++ {
		for mx := 0; mx < mask.Bounds().Dx(); mx++ {
			alpha := mask.AlphaAt(mx, my).A
			if alpha == 0 {
				continue
			}
			pixel := color.NRGBA{R: c.R, G: c.G, B: c.B, A: uint8(uint16(c.A) * uint16(alpha) / 255)}
			blend(img, at.X+mx, at.Y+my, pixel)
		}
	}
}

func drawMosaic(img *image.RGBA, rect image.Rectangle, block int) {
	b := img.Bounds()
	rect = rect.Intersect(b)
	for y0 := rect.Min.Y; y0 < rect.Max.Y; y0 += block {
		for x0 := rect.Min.X; x0 < rect.Max.X; x0 += block {
			x1 := min(x0+block, rect.Max.X)
			y1 := min(y0+block, rect.Max.Y)
			var r, g, bl, n uint32
			for y := y0; y < y1; y++ {
				for x := x0; x < x1; x++ {
					px := img.Pix[img.PixOffset(x, y) : img.PixOffset(x, y)+4]
					r += uint32(px[0])
					g += uint32(px[1])
					bl += uint32(px[2])
					n++
				}
			}
			if n == 0 {
				continue
			}
			fill := color.NRGBA{R: uint8(r / n), G: uint8(g / n), B: uint8(bl / n), A: 255}
			for y := y0; y < y1; y++ {
				for x := x0; x < x1; x++ {
					blend(img, x, y, fill)
				}
			}
		}
	}
}
