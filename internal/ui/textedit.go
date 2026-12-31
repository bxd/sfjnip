package ui

import (
	"image"
	"image/color"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/fluidui"

	"fluidsnip/internal/annotate"
)

// textDraft is the text being typed directly on screen. While a draft is
// active the canvas is its IME target through TextInputSource.
type textDraft struct {
	gen         int
	pos         image.Point // region-local physical pixels, text top-left
	text        string
	composition string // IME preedit
	size        int    // font size, physical pixels
	font        string
	col         color.NRGBA
	origShape   annotate.Shape // shape being edited, restored on Escape
	origIdx     int            // -1 when creating new text
}

// textSession is the stable IME bridge object assigned to the canvas widget.
// It binds composition sessions to whatever draft is active.
type textSession struct{ c *captureCanvas }

func (s *textSession) BeginComposition() fluidui.TextCompositionSession {
	c := s.c
	if c.edit == nil || c.phase != phaseAnnotate {
		return nil
	}
	return &draftComposition{c: c, gen: c.edit.gen}
}

// draftComposition is one live IME session for the current draft.
type draftComposition struct {
	c   *captureCanvas
	gen int
}

func (d *draftComposition) valid() bool {
	return d.c.edit != nil && d.c.edit.gen == d.gen
}

func (d *draftComposition) Valid() bool { return d.valid() }

func (d *draftComposition) Context() (fluidui.TextInputContext, bool) {
	if !d.valid() {
		return fluidui.TextInputContext{}, false
	}
	// The caret is always at the end of the draft: an empty selection after
	// the committed text.
	rect := d.c.caretRect()
	return fluidui.TextInputContext{
		Before:      d.c.edit.text,
		After:       "",
		CaretBounds: rect,
	}, true
}

func (d *draftComposition) Update(comp fluidui.TextComposition) bool {
	if !d.valid() {
		return false
	}
	d.c.edit.composition = comp.Text
	d.c.dirty.Store(true)
	return true
}

func (d *draftComposition) Commit(commit fluidui.TextInputCommit) bool {
	if !d.valid() {
		return false
	}
	e := d.c.edit
	// The draft is append-only: the caret always sits at the end of the
	// text, so committed IME text is simply appended. Do NOT rebuild the
	// text from the commit's Before/After — those come from a baseline
	// snapshot taken before our own out-of-session edits (e.g. an
	// Enter-inserted newline), and reconstructing from it would drop the
	// newline or splice the character before it.
	e.text += commit.Text
	e.composition = ""
	d.c.dirty.Store(true)
	return true
}

func (d *draftComposition) Cancel() {
	if !d.valid() {
		return
	}
	d.c.edit.composition = ""
	d.c.dirty.Store(true)
}

// resetEdit closes any open draft and font panel. A draft that was editing an
// existing text annotation puts that annotation back untouched.
func (c *captureCanvas) resetEdit() {
	if c.edit != nil {
		e := c.edit
		e.gen++
		if e.origIdx >= 0 && c.doc != nil && e.origIdx <= len(c.doc.Shapes) {
			c.doc.Shapes = append(c.doc.Shapes, annotate.Shape{})
			copy(c.doc.Shapes[e.origIdx+1:], c.doc.Shapes[e.origIdx:])
			c.doc.Shapes[e.origIdx] = e.origShape
			c.rebuild()
		}
	}
	c.edit = nil
	c.fontRow = -1
	c.dirty.Store(true)
}

// beginText starts typing at a position inside the region. If shapeIndex >= 0
// the existing text annotation is opened for editing with its text intact;
// only the eraser tool removes annotations.
func (c *captureCanvas) beginText(pos image.Point, shapeIndex int) {
	if c.edit != nil {
		c.commitText()
	}
	size := c.textPx
	font := c.font
	col := c.color
	text := ""
	orig := annotate.Shape{}
	origIdx := -1
	if shapeIndex >= 0 {
		s := c.doc.Shapes[shapeIndex]
		if s.Tool != annotate.ToolText {
			return
		}
		pos, size, font, col, text = image.Point(s.Start), s.TextSize, s.Font, s.Color, s.Text
		orig, origIdx = s, shapeIndex
		c.doc.Shapes = append(c.doc.Shapes[:shapeIndex], c.doc.Shapes[shapeIndex+1:]...)
		c.rebuild()
	}
	c.edit = &textDraft{
		gen:      0,
		pos:      pos,
		text:     text,
		size:     size,
		font:     font,
		col:      col,
		origShape: orig,
		origIdx:   origIdx,
	}
	c.dirty.Store(true)
}

// commitText turns the draft into a text shape.
func (c *captureCanvas) commitText() {
	e := c.edit
	if e == nil {
		return
	}
	e.gen++
	c.edit = nil
	if e.text == "" {
		c.dirty.Store(true)
		return
	}
	c.doc.Add(annotate.Shape{
		Tool:     annotate.ToolText,
		Start:    ap(e.pos),
		Text:     e.text,
		Color:    e.col,
		TextSize: e.size,
		Font:     e.font,
	})
	c.redoStack = nil
	c.rebuild()
}

// caretRect is the caret position in window logical coordinates, used by the
// IME bridge to place its candidate window. The caret sits at the end of the
// last line of the draft.
func (c *captureCanvas) caretRect() fluidui.Rect {
	e := c.edit
	if e == nil {
		return fluidui.Rect{}
	}
	text := e.text + e.composition
	last := text
	if i := strings.LastIndex(text, "\n"); i >= 0 {
		last = text[i+1:]
	}
	lineW := float64(annotate.MeasureText(e.font, e.size, last))
	lineH := float64(annotate.LineHeight(e.size))
	row := max(0, strings.Count(text, "\n"))
	localX := float64(c.region.Min.X+e.pos.X) / c.scale
	localY := float64(c.region.Min.Y+e.pos.Y) / c.scale
	return fluidui.Rect{
		X: localX + lineW/c.scale,
		Y: localY + float64(row)*lineH/c.scale,
		W: 2,
		H: float64(e.size) / c.scale,
	}
}

func (c *captureCanvas) paintDraft(r *fluidui.Renderer, region fluidui.Rect) {
	e := c.edit
	if e == nil {
		return
	}
	x := region.X + float64(e.pos.X)/c.scale
	y := region.Y + float64(e.pos.Y)/c.scale
	text := e.text + e.composition
	if text == "" {
		text = " "
	}
	_, textH := annotate.TextSize(e.font, e.size, text)
	box := fluidui.Rect{
		X: x - 2,
		Y: y - 2,
		W: float64(annotate.MeasureText(e.font, e.size, text))/c.scale + 6,
		H: float64(textH)/c.scale*1.3 + 4,
	}
	r.Fill(box, 2, color.NRGBA{R: 255, G: 255, B: 255, A: 60})
	// The preview rasterises with the chosen family so what you see is what
	// the final annotation will look like.
	img := annotate.PreviewText(e.font, e.size, text, e.col)
	if img != nil {
		if bmp, err := fluidui.NewBitmap(img); err == nil {
			target := fluidui.Rect{
				X: x,
				Y: y,
				W: float64(img.Bounds().Dx()) / c.scale,
				H: float64(img.Bounds().Dy()) / c.scale,
			}
			r.DrawBitmap(target, bmp, fluidui.ImageFill, 0)
		}
	}
	// Caret: end of the last line.
	caret := c.caretRect()
	caret.X += 1
	caret.W = 2
	r.Fill(caret, 0, e.col)
}
