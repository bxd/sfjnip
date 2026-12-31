package annotate

import (
	"image"
	"image/color"
	"testing"
)

func TestRenderAllTools(t *testing.T) {
	base := image.NewRGBA(image.Rect(0, 0, 40, 40))
	c := color.NRGBA{R: 255, G: 0, B: 0, A: 255}
	doc := &Document{Base: base, Shapes: []Shape{
		{Tool: ToolRect, Start: Point{2, 2}, End: Point{20, 20}, Color: c, Width: 2},
		{Tool: ToolEllipse, Start: Point{4, 4}, End: Point{18, 18}, Color: c, Width: 1},
		{Tool: ToolArrow, Start: Point{2, 30}, End: Point{30, 30}, Color: c, Width: 2},
		{Tool: ToolText, Start: Point{2, 2}, Text: "Hi", Color: c, TextSize: 16},
		{Tool: ToolMosaic, Start: Point{22, 22}, End: Point{38, 38}, Mosaic: 4},
	}}
	out, err := Render(doc)
	if err != nil {
		t.Fatal(err)
	}
	if out.Bounds().Dx() != 40 || out.Bounds().Dy() != 40 {
		t.Fatalf("unexpected bounds %v", out.Bounds())
	}
	if out.RGBAAt(2, 2) == base.RGBAAt(2, 2) {
		t.Fatal("shape did not change pixels")
	}
}

func TestCropAndUndo(t *testing.T) {
	base := image.NewRGBA(image.Rect(0, 0, 20, 20))
	doc := &Document{Base: base}
	doc.Add(Shape{Tool: ToolRect, Start: Point{1, 1}, End: Point{5, 5}, Width: 1})
	if !doc.Undo() || len(doc.Shapes) != 0 {
		t.Fatal("undo failed")
	}
	cropped := Crop(base, image.Rect(5, 5, 10, 10))
	if cropped == nil || cropped.Bounds().Dx() != 5 {
		t.Fatalf("unexpected crop %v", cropped)
	}
}
