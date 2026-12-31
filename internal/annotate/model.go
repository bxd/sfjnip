// Package annotate holds the annotation document model and its pure-Go renderer.
// It has no dependency on Win32, FluidUI or Wails.
package annotate

import (
	"image"
	"image/color"
	"image/draw"
)

// Crop returns a copy of the intersection of img with rect, shifted to (0,0).
func Crop(img *image.RGBA, rect image.Rectangle) *image.RGBA {
	if img == nil {
		return nil
	}
	r := rect.Intersect(img.Bounds())
	if r.Empty() {
		return nil
	}
	out := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(out, out.Bounds(), img, r.Min, draw.Src)
	return out
}

// Tool identifies the kind of annotation a Shape represents.
type Tool string

const (
	ToolNone    Tool = "none"
	ToolRect    Tool = "rect"
	ToolEllipse Tool = "ellipse"
	ToolArrow   Tool = "arrow"
	ToolText    Tool = "text"
	ToolMosaic  Tool = "mosaic"
	ToolEraser  Tool = "eraser" // interactive tool: removes shapes, never drawn
)

// Point is a coordinate in image pixels.
type Point struct {
	X, Y int
}

// Shape is one annotation on top of the base screenshot.
type Shape struct {
	Tool     Tool
	Start    Point
	End      Point
	Color    color.NRGBA
	Width    int
	Text     string
	Mosaic   int    // block size in pixels for ToolMosaic
	TextSize int    // font size in pixels for ToolText
	Font     string // font family name for ToolText; empty uses the default
}

// Document is a screenshot together with its ordered annotations.
type Document struct {
	Base   *image.RGBA
	Shapes []Shape
}

// Add appends a shape and returns the updated document.
func (d *Document) Add(s Shape) {
	d.Shapes = append(d.Shapes, s)
}

// Undo removes the most recent shape, reporting whether one was removed.
func (d *Document) Undo() bool {
	if len(d.Shapes) == 0 {
		return false
	}
	d.Shapes = d.Shapes[:len(d.Shapes)-1]
	return true
}

// Clone returns a copy of the shape list, useful for redo stacks.
func (d *Document) CloneShapes() []Shape {
	out := make([]Shape, len(d.Shapes))
	copy(out, d.Shapes)
	return out
}
