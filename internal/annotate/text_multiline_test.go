package annotate

import (
	"image"
	"image/color"
	"strings"
	"testing"
)

// TestMultiLineTextLayout pins newline handling: measurement is the widest
// line, height is lines x LineHeight, and both the preview rasteriser and the
// committed render draw every line.
func TestMultiLineTextLayout(t *testing.T) {
	const text = "first\nsecond line\n"
	w, h := TextSize(DefaultFont, 24, text)
	if w <= 0 {
		t.Fatal("zero width")
	}
	wantLines := strings.Count(text, "\n") + 1
	if h != wantLines*LineHeight(24) {
		t.Fatalf("height %d, want %d (%d lines)", h, wantLines*LineHeight(24), wantLines)
	}
	// The widest line alone must measure the same as the whole text.
	if single := MeasureText(DefaultFont, 24, "second line"); single != w {
		t.Fatalf("widest line %d != multi-line width %d", single, w)
	}

	img := PreviewText(DefaultFont, 24, text, color.NRGBA{A: 255})
	if img == nil {
		t.Fatal("no preview")
	}
	if minH := 3*LineHeight(24); img.Bounds().Dy() < minH {
		t.Fatalf("preview too short for 3 lines: %v", img.Bounds())
	}

	base := image.NewRGBA(image.Rect(0, 0, 160, 120))
	doc := &Document{Base: base, Shapes: []Shape{
		{Tool: ToolText, Start: Point{4, 4}, Text: text, Color: color.NRGBA{R: 255, A: 255}, TextSize: 24},
	}}
	out, err := Render(doc)
	if err != nil {
		t.Fatal(err)
	}
	// Pixels must appear on the second line's band, not just the first.
	rowTop := 4 + LineHeight(24) + 4
	found := false
	for y := rowTop; y < rowTop+LineHeight(24); y++ {
		for x := 4; x < 160; x++ {
			if c := out.RGBAAt(x, y); c.A > 0 && c.R > 0 {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("second line was not drawn")
	}
	_ = image.Point{} // keep image import if test layout changes
}
