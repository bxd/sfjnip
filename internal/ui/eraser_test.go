package ui

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/fluidui"

	"fluidsnip/internal/annotate"
)

func newCanvasFixture() *captureCanvas {
	c := &captureCanvas{
		scale:  1,
		region: image.Rect(0, 0, 400, 300),
		tool:   annotate.ToolRect,
		color:  defaultPalette[0],
		width:  2,
		textPx: 24,
		hover:  -1,
	}
	c.doc = &annotate.Document{Base: image.NewRGBA(image.Rect(0, 0, 400, 300))}
	return c
}

func TestEraserToolRemovesShapes(t *testing.T) {
	c := newCanvasFixture()
	c.buildButtons()
	found := false
	for _, b := range c.buttons {
		if b.kind == kindTool && b.tool == annotate.ToolEraser {
			found = true
		}
	}
	if !found {
		t.Fatal("eraser button missing from annotation toolbar")
	}

	rect := annotate.Shape{Tool: annotate.ToolRect, Start: ap(image.Pt(10, 10)), End: ap(image.Pt(60, 60))}
	text := annotate.Shape{Tool: annotate.ToolText, Start: ap(image.Pt(20, 100)), Text: "hello", TextSize: 24}
	c.doc.Add(rect)
	c.doc.Add(text)

	c.tool = annotate.ToolEraser
	c.eraseAt(image.Pt(30, 100)) // over the text annotation
	if len(c.doc.Shapes) != 1 || c.doc.Shapes[0].Tool != annotate.ToolRect {
		t.Fatalf("eraser did not remove the text annotation: %+v", c.doc.Shapes)
	}
	c.eraseAt(image.Pt(30, 30)) // over the rectangle
	if len(c.doc.Shapes) != 0 {
		t.Fatalf("eraser did not remove the rectangle: %+v", c.doc.Shapes)
	}
	if len(c.redoStack) != 2 {
		t.Fatalf("redo stack = %d, want 2", len(c.redoStack))
	}
	c.redo()
	if len(c.doc.Shapes) != 1 || c.doc.Shapes[0].Tool != annotate.ToolRect {
		t.Fatalf("redo after erase = %+v", c.doc.Shapes)
	}
}

func TestTextToolEditsExistingAnnotation(t *testing.T) {
	c := newCanvasFixture()
	orig := annotate.Shape{Tool: annotate.ToolText, Start: ap(image.Pt(20, 40)), Text: "原文字", TextSize: 24}
	c.doc.Add(orig)

	idx := c.textShapeAt(image.Pt(30, 50))
	if idx != 0 {
		t.Fatalf("textShapeAt = %d, want 0", idx)
	}
	c.beginText(image.Pt(30, 50), idx)
	if c.edit == nil || c.edit.text != "原文字" {
		t.Fatalf("editing existing text did not load its content: %+v", c.edit)
	}
	if len(c.doc.Shapes) != 0 {
		t.Fatal("text shape was erased while entering edit mode")
	}

	// Escape restores the original annotation untouched.
	c.resetEdit()
	if len(c.doc.Shapes) != 1 || c.doc.Shapes[0] != orig {
		t.Fatalf("Escape did not restore original text: %+v", c.doc.Shapes)
	}

	// Editing and committing replaces the text with the new content.
	c.beginText(image.Pt(30, 50), 0)
	c.edit.text += "追加"
	c.commitText()
	if len(c.doc.Shapes) != 1 || c.doc.Shapes[0].Text != "原文字追加" {
		t.Fatalf("committed edit = %+v", c.doc.Shapes)
	}
}

func TestRecordingVeilOutsideRegion(t *testing.T) {
	b := fluidui.Rect{X: 0, Y: 0, W: 800, H: 600}
	rect := fluidui.Rect{X: 100, Y: 80, W: 300, H: 200}
	bands := recordingVeilRects(b, rect)
	want := [4]fluidui.Rect{
		{X: 0, Y: 0, W: 100, H: 600},
		{X: 400, Y: 0, W: 400, H: 600},
		{X: 100, Y: 0, W: 300, H: 80},
		{X: 100, Y: 280, W: 300, H: 320},
	}
	if bands != want {
		t.Fatalf("veil bands = %+v, want %+v", bands, want)
	}
	for _, band := range bands {
		r := fluidui.Rect{X: band.X, Y: band.Y, W: band.W, H: band.H}
		if r.X < rect.X+rect.W && r.X+r.W > rect.X &&
			r.Y < rect.Y+rect.H && r.Y+r.H > rect.Y {
			t.Fatalf("veil band %+v overlaps the recorded region %+v", band, rect)
		}
	}
}

// Optional visual check: SFJNIP_UI_PREVIEW=path.png renders the annotation
// toolbar (with eraser active) and a companion -recording.png shows the dim
// mask around a bright recorded region.
func TestCanvasVisualPreview(t *testing.T) {
	out := os.Getenv("SFJNIP_UI_PREVIEW")
	if out == "" {
		return
	}
	c := newCanvasFixture()
	c.region = image.Rect(60, 40, 540, 340)
	c.doc.Add(annotate.Shape{Tool: annotate.ToolRect, Start: ap(image.Pt(100, 80)), End: ap(image.Pt(240, 160)), Color: defaultPalette[0], Width: 4})
	c.doc.Add(annotate.Shape{Tool: annotate.ToolText, Start: ap(image.Pt(120, 200)), Text: "示例文字", TextSize: 24, Color: defaultPalette[3]})
	c.buildButtons()
	c.tool = annotate.ToolEraser
	c.rebuild()

	save := func(path string, paint func(*fluidui.Renderer, fluidui.Rect)) {
		r, err := fluidui.NewRenderer(720, 480, 1, fluidui.NeutralLight())
		if err != nil {
			t.Fatalf("renderer: %v", err)
		}
		defer r.Close()
		b := fluidui.Rect{W: 720, H: 480}
		r.Clear()
		r.Fill(b, 0, color.NRGBA{R: 235, G: 238, B: 243, A: 255})
		paint(r, b)
		f, err := os.Create(path)
		if err != nil {
			t.Fatalf("create %s: %v", path, err)
		}
		defer f.Close()
		if err := png.Encode(f, r.Image()); err != nil {
			t.Fatalf("encode %s: %v", path, err)
		}
	}
	save(out, c.paintAnnotate)
	save(out[:len(out)-4]+"-recording.png", c.paintRecording)
}
