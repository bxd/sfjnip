package ui

import (
	"fmt"
	"image"
	"math"
	"os"
	"strings"
	"time"

	"github.com/wailsapp/wails/v3/pkg/fluidui"

	"fluidsnip/internal/annotate"
	"fluidsnip/internal/capture"
	"fluidsnip/internal/detect"
	"fluidsnip/internal/hotkey"
)

// minRegionPhysical is the smallest region the user can select or resize to.
const minRegionPhysical = 16

// handleSizeLogical is the grab zone half-width of a resize handle.
const handleSizeLogical = 6.0

var lastClickTime time.Time

func (c *captureCanvas) HandleEvent(ctx fluidui.CustomElementContext, e fluidui.CustomElementEvent) bool {
	switch e.Kind {
	case fluidui.CustomKeyDown:
		return c.handleKey(ctx, e)
	case fluidui.CustomText:
		return c.handleTextInput(e.Text)
	case fluidui.CustomWheel:
		if c.fontOpen {
			c.scrollFont(e.DeltaY)
			ctx.Invalidate()
			return true
		}
		return false
	case fluidui.CustomPointer:
		return c.handlePointer(ctx, e.Pointer)
	}
	return false
}

// toHotkeyMods converts FluidUI modifier state to the hotkey domain bit set.
func toHotkeyMods(m fluidui.Modifiers) hotkey.Modifiers {
	var out hotkey.Modifiers
	if m.Control {
		out |= hotkey.ModCtrl
	}
	if m.Alt {
		out |= hotkey.ModAlt
	}
	if m.Shift {
		out |= hotkey.ModShift
	}
	if m.Meta {
		out |= hotkey.ModWin
	}
	return out
}

func (c *captureCanvas) handleKey(ctx fluidui.CustomElementContext, e fluidui.CustomElementEvent) bool {
	key := string(e.Key)
	mods := toHotkeyMods(e.Modifiers)
	detectDebugLog("handleKey: key=%q mods=%v phase=%v edit=%v", key, mods, c.phase, c.edit != nil)

	// Text editing captures most keys first. Output shortcuts still work: any
	// open draft is committed before the image leaves the editor.
	if c.edit != nil {
		if c.outputShortcut(ctx, key, mods) {
			return true
		}
		switch key {
		case "backspace":
			if r := []rune(c.edit.text); len(r) > 0 {
				c.edit.text = string(r[:len(r)-1])
			}
			c.dirty.Store(true)
			return true
		case "escape":
			c.resetEdit()
			ctx.Invalidate()
			return true
		case "enter":
			if mods&hotkey.ModCtrl != 0 {
				// Ctrl+Enter finishes the annotation; plain Enter is a newline.
				c.commitText()
				ctx.Invalidate()
				return true
			}
			c.edit.text += "\n"
			c.dirty.Store(true)
			return true
		case "delete", "home", "end", "left", "right", "up", "down":
			return true // ignored, but swallowed so the UI does not scroll
		}
		if len(key) == 1 && mods == 0 {
			// Plain characters also arrive as CustomText; swallow the raw
			// key so the widget tree does not act on it.
			return true
		}
		return false
	}

	if c.phase != phaseAnnotate {
		if c.phase == phaseRecording {
			switch {
			case hotkey.MatchesCombo(c.local["record.toggle"], key, mods):
				c.app.app.stopRecording()
				return true
			case hotkey.MatchesCombo(c.local["record.cancel"], key, mods),
				hotkey.MatchesCombo(c.local["flow.cancel"], key, mods), key == "escape":
				c.app.app.cancelRecording()
				return true
			}
			return false
		}
		if c.phase == phaseRecord {
			// Recording region adjust: toggle starts, record cancel aborts.
			switch {
			case hotkey.MatchesCombo(c.local["record.toggle"], key, mods):
				c.app.confirmSelection(c.region)
				return true
			case hotkey.MatchesCombo(c.local["record.cancel"], key, mods),
				hotkey.MatchesCombo(c.local["flow.cancel"], key, mods), key == "escape":
				c.app.cancel()
				return true
			}
			return false
		}
		if key == "escape" {
			c.app.cancel()
			return true
		}
		return false
	}

	// Font panel navigation.
	if c.fontOpen {
		if c.outputShortcut(ctx, key, mods) {
			return true
		}
		switch key {
		case "escape":
			c.fontOpen = false
			ctx.Invalidate()
			return true
		case "enter":
			if c.fontRow >= 0 {
				c.font = c.fontAt(c.fontRow)
				c.fontOpen = false
				ctx.Invalidate()
			}
			return true
		}
		return false
	}

	for _, id := range []string{"tool.rect", "tool.ellipse", "tool.arrow", "tool.text", "tool.mosaic"} {
		if hotkey.MatchesCombo(c.local[id], key, mods) {
			switch id {
			case "tool.rect":
				c.tool = annotate.ToolRect
			case "tool.ellipse":
				c.tool = annotate.ToolEllipse
			case "tool.arrow":
				c.tool = annotate.ToolArrow
			case "tool.text":
				c.tool = annotate.ToolText
			case "tool.mosaic":
				c.tool = annotate.ToolMosaic
			}
			ctx.Invalidate()
			return true
		}
	}
	switch {
	case hotkey.MatchesCombo(c.local["edit.undo"], key, mods):
		c.undo()
		ctx.Invalidate()
		return true
	case hotkey.MatchesCombo(c.local["edit.redo"], key, mods):
		c.redo()
		ctx.Invalidate()
		return true
	case hotkey.MatchesCombo(c.local["flow.confirm"], key, mods):
		c.app.finishCopy()
		return true
	case hotkey.MatchesCombo(c.local["flow.cancel"], key, mods):
		c.app.cancel()
		return true
	case hotkey.MatchesCombo(c.local["out.copy"], key, mods):
		c.app.finishCopy()
		return true
	case hotkey.MatchesCombo(c.local["out.save"], key, mods):
		c.app.finishAutoSave()
		return true
	case hotkey.MatchesCombo(c.local["out.pin"], key, mods):
		c.app.finishPin()
		return true
	}
	return false
}

// outputShortcut reports whether key is an output binding (copy/save/pin) and
// runs it, committing an open text draft and closing the font panel first so
// the image that leaves the editor holds what is on screen.
func (c *captureCanvas) outputShortcut(ctx fluidui.CustomElementContext, key string, mods hotkey.Modifiers) bool {
	var run func()
	switch {
	case hotkey.MatchesCombo(c.local["out.copy"], key, mods):
		run = c.app.finishCopy
	case hotkey.MatchesCombo(c.local["out.save"], key, mods):
		run = c.app.finishAutoSave
	case hotkey.MatchesCombo(c.local["out.pin"], key, mods):
		run = c.app.finishPin
	default:
		return false
	}
	if c.edit != nil {
		c.commitText()
		ctx.Invalidate()
	}
	if c.fontOpen {
		c.fontOpen = false
		ctx.Invalidate()
	}
	run()
	return true
}

func (c *captureCanvas) handleTextInput(text string) bool {
	if c.edit == nil {
		return false
	}
	c.edit.text += strings.ReplaceAll(text, "\r", "")
	c.dirty.Store(true)
	return true
}

func (c *captureCanvas) handlePointer(ctx fluidui.CustomElementContext, p fluidui.PointerEvent) bool {
	switch p.Phase {
	case fluidui.PointerPress:
		ctx.Focus()
		return c.pointerPress(ctx, p)
	case fluidui.PointerMove:
		return c.pointerMove(ctx, p)
	case fluidui.PointerRelease:
		return c.pointerRelease(ctx, p)
	case fluidui.PointerCancel:
		c.dragging = false
		c.erasing = false
		c.handle = handleNone
		c.hover = -1
		ctx.Invalidate()
		return true
	}
	return false
}

func (c *captureCanvas) pointerPress(ctx fluidui.CustomElementContext, p fluidui.PointerEvent) bool {
	phys := c.toPhysical(p.X, p.Y)

	// Font panel first: it overlays everything.
	if c.fontOpen {
		if row := c.fontRowAt(p.X, p.Y); row >= 0 {
			c.font = c.fontAt(row)
			c.fontOpen = false
			ctx.Invalidate()
			return true
		}
		if !pointIn(c.fontRect, p.X, p.Y) {
			c.fontOpen = false
			ctx.Invalidate()
		}
		return true
	}

	// Toolbar.
	if i := c.buttonAt(p.X, p.Y); i >= 0 {
		c.clickButton(ctx, i)
		return true
	}
	if c.phase == phaseRecording {
		return false // click-through mask; let input reach the recorded app
	}

	if c.phase == phasePick {
		c.originP, c.currentP = phys, phys
		c.dragging = true
		c.moved = false
		ctx.Invalidate()
		return true
	}

	// Record adjust phase: resize handles, or double click inside the region
	// to start recording.
	if c.phase == phaseRecord {
		if h := c.handleAt(p.X, p.Y); h != handleNone {
			c.handle = h
			c.resizeX, c.resizeY = phys.X, phys.Y
			return true
		}
		if pointIn(c.regionRect(), p.X, p.Y) && c.doubleClick() {
			c.app.confirmSelection(c.region)
		}
		return true
	}

	// Annotate phase: handles have priority, then move-mode dragging,
	// then text placement/double-click, then shape drawing.
	if h := c.handleAt(p.X, p.Y); h != handleNone {
		c.handle = h
		c.resizeX, c.resizeY = phys.X, phys.Y
		return true
	}
	if c.moveMode {
		c.moveIdx = -1
		if pointIn(c.regionRect(), p.X, p.Y) {
			local := image.Point{X: phys.X - c.region.Min.X, Y: phys.Y - c.region.Min.Y}
			if idx := c.shapeAt(local); idx >= 0 {
				s := c.doc.Shapes[idx]
				c.moveIdx = idx
				c.moveOrig = s
				c.moveGrab = image.Point{X: local.X - s.Start.X, Y: local.Y - s.Start.Y}
			}
		}
		return true
	}
	if pointIn(c.regionRect(), p.X, p.Y) {
		local := image.Point{X: phys.X - c.region.Min.X, Y: phys.Y - c.region.Min.Y}
		if c.tool == annotate.ToolEraser {
			if c.edit != nil {
				c.commitText()
				ctx.Invalidate()
			}
			c.erasing = true
			c.eraseAt(local)
			ctx.Invalidate()
			return true
		}
		if c.tool == annotate.ToolText {
			if idx := c.textShapeAt(local); idx >= 0 {
				c.beginText(local, idx)
				ctx.Invalidate()
				return true
			}
			if c.doubleClick() {
				// Second click while a draft is open commits and restarts
				// nothing: treat as commit.
				if c.edit != nil {
					c.commitText()
					ctx.Invalidate()
					return true
				}
			}
			if c.edit != nil {
				c.commitText()
			}
			c.beginText(local, -1)
			ctx.Invalidate()
			return true
		}
		if c.edit != nil {
			c.commitText()
			ctx.Invalidate()
		}
		c.originP, c.currentP = local, local
		c.dragging = true
		c.updatePreview(&annotate.Shape{
			Tool: c.tool, Start: ap(local), End: ap(local),
			Color: c.color, Width: c.width * int(c.scale), Mosaic: c.mosaic,
		})
		return true
	}
	return true
}

// eraseAt removes the topmost annotation under the point (including text),
// keeping it on the redo stack so the eraser stays undoable.
func (c *captureCanvas) eraseAt(local image.Point) {
	if c.doc == nil {
		return
	}
	idx := c.shapeAt(local)
	if idx < 0 {
		return
	}
	c.redoStack = append(c.redoStack, c.doc.Shapes[idx])
	c.doc.Shapes = append(c.doc.Shapes[:idx], c.doc.Shapes[idx+1:]...)
	c.rebuild()
}

// doubleClick reports a second press within the system double-click window.
func (c *captureCanvas) doubleClick() bool {
	now := time.Now()
	quick := now.Sub(lastClickTime) < 400*time.Millisecond
	lastClickTime = now
	return quick
}

func (c *captureCanvas) textShapeAt(local image.Point) int {
	if c.doc == nil {
		return -1
	}
	for i := len(c.doc.Shapes) - 1; i >= 0; i-- {
		s := c.doc.Shapes[i]
		if s.Tool != annotate.ToolText {
			continue
		}
		w, h := annotate.TextSize(s.Font, s.TextSize, s.Text)
		if local.X >= s.Start.X-4 && local.X <= s.Start.X+w+4 && local.Y >= s.Start.Y-4 && local.Y <= s.Start.Y+h+4 {
			return i
		}
	}
	return -1
}

// shapeAt finds the topmost annotation whose bounding box contains the point,
// for move-mode grabbing.
func (c *captureCanvas) shapeAt(local image.Point) int {
	if c.doc == nil {
		return -1
	}
	for i := len(c.doc.Shapes) - 1; i >= 0; i-- {
		s := c.doc.Shapes[i]
		if s.Tool == annotate.ToolText {
			if idx := c.textShapeAt(local); idx == i {
				return idx
			}
			continue
		}
		minX, maxX := min(s.Start.X, s.End.X), max(s.Start.X, s.End.X)
		minY, maxY := min(s.Start.Y, s.End.Y), max(s.Start.Y, s.End.Y)
		const pad = 6
		if local.X >= minX-pad && local.X <= maxX+pad && local.Y >= minY-pad && local.Y <= maxY+pad {
			return i
		}
	}
	return -1
}

// moveShapeTo drags the grabbed shape so its origin follows the pointer,
// keeping its original size and orientation.
func (c *captureCanvas) moveShapeTo(local image.Point) {
	if c.moveIdx < 0 || c.moveIdx >= len(c.doc.Shapes) {
		return
	}
	dx := local.X - c.moveGrab.X - c.moveOrig.Start.X
	dy := local.Y - c.moveGrab.Y - c.moveOrig.Start.Y
	s := &c.doc.Shapes[c.moveIdx]
	s.Start = ap(image.Point{X: c.moveOrig.Start.X + dx, Y: c.moveOrig.Start.Y + dy})
	s.End = ap(image.Point{X: c.moveOrig.End.X + dx, Y: c.moveOrig.End.Y + dy})
	c.rebuild()
}

func (c *captureCanvas) pointerMove(ctx fluidui.CustomElementContext, p fluidui.PointerEvent) bool {
	phys := c.toPhysical(p.X, p.Y)
	if c.dragging && c.phase == phasePick {
		if abs(phys.X-c.originP.X) > 4 || abs(phys.Y-c.originP.Y) > 4 {
			c.moved = true
		}
		c.currentP = phys
		ctx.Invalidate()
		return true
	}
	if c.handle != handleNone {
		c.applyResize(phys)
		ctx.Invalidate()
		return true
	}
	if c.moveMode && c.moveIdx >= 0 {
		local := image.Point{X: phys.X - c.region.Min.X, Y: phys.Y - c.region.Min.Y}
		c.moveShapeTo(local)
		ctx.Invalidate()
		return true
	}
	if c.erasing && c.phase == phaseAnnotate {
		local := image.Point{X: phys.X - c.region.Min.X, Y: phys.Y - c.region.Min.Y}
		c.eraseAt(local)
		return true
	}
	if c.dragging && c.phase == phaseAnnotate {
		local := image.Point{X: phys.X - c.region.Min.X, Y: phys.Y - c.region.Min.Y}
		c.currentP = local
		c.updatePreview(&annotate.Shape{
			Tool: c.tool, Start: ap(c.originP), End: ap(local),
			Color: c.color, Width: c.width * int(c.scale), Mosaic: c.mosaic,
		})
		ctx.Invalidate()
		return true
	}
	// Hover tracking for tooltips.
	hover := c.buttonAt(p.X, p.Y)
	if hover != c.hover {
		c.hover = hover
		ctx.Invalidate()
	}
	if c.fontOpen {
		if row := c.fontRowAt(p.X, p.Y); row != c.fontRow {
			c.fontRow = row
			ctx.Invalidate()
		}
	}
	// Element suggestion while hovering (pick phase only, throttled).
	if c.phase == phasePick && !c.dragging {
		if now := time.Now(); now.Sub(c.lastSuggest) > 40*time.Millisecond {
			c.lastSuggest = now
			pt := image.Point{X: c.bounds.X + phys.X, Y: c.bounds.Y + phys.Y}
			detectDebugLog("suggest: bounds=%+v scale=%.2f ptr=(%.1f,%.1f) phys=%+v pt=%+v",
				c.bounds, c.scale, p.X, p.Y, phys, pt)
			el, ok := detect.Suggest(pt, c.full, c.bounds)
			changed := ok != (c.suggest != nil) ||
				(ok && el.Rect != c.suggest.Rect)
			if changed {
				if ok {
					c.suggest = &el
				} else {
					c.suggest = nil
				}
				ctx.Invalidate()
			}
		}
	}
	return false
}

func (c *captureCanvas) pointerRelease(ctx fluidui.CustomElementContext, p fluidui.PointerEvent) bool {
	if c.erasing {
		c.erasing = false
		return true
	}
	phys := c.toPhysical(p.X, p.Y)
	if c.phase == phasePick && c.dragging {
		c.currentP = phys
		c.dragging = false
		c.finishSelection(ctx)
		return true
	}
	if c.handle != handleNone {
		c.handle = handleNone
		if c.doc != nil {
			c.rebuild()
		} else {
			c.dirty.Store(true)
		}
		return true
	}
	if c.moveMode && c.moveIdx >= 0 {
		c.moveIdx = -1
		return true
	}
	if c.dragging && c.phase == phaseAnnotate {
		c.dragging = false
		local := image.Point{X: phys.X - c.region.Min.X, Y: phys.Y - c.region.Min.Y}
		shape := annotate.Shape{
			Tool: c.tool, Start: ap(c.originP), End: ap(local),
			Color: c.color, Width: c.width * int(c.scale), Mosaic: c.mosaic,
		}
		if c.tool == annotate.ToolMosaic {
			p0 := image.Point(shape.Start)
			p1 := image.Point(shape.End)
			shape.Start, shape.End = ap(minPoint(p0, p1)), ap(maxPoint(p0, p1))
		}
		c.commitShape(&shape)
		ctx.Invalidate()
		return true
	}
	return false
}

func minPoint(a, b image.Point) image.Point {
	return image.Point{X: min(a.X, b.X), Y: min(a.Y, b.Y)}
}

func maxPoint(a, b image.Point) image.Point {
	return image.Point{X: max(a.X, b.X), Y: max(a.Y, b.Y)}
}

// detectDebugLog appends to the SFJNIP_DETECT_DEBUG file when set; TEMPORARY
// diagnostics for the auto-detect coordinate chain.
func detectDebugLog(format string, args ...any) {
	path := os.Getenv("SFJNIP_DETECT_DEBUG")
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, format+"\n", args...)
}

// finishSelection turns the dragged rectangle into the annotation region, or
// starts a recording in record mode. A plain click accepts the auto-detected
// suggestion at that point.
func (c *captureCanvas) finishSelection(ctx fluidui.CustomElementContext) {
	var region image.Rectangle
	if !c.moved && c.suggest != nil {
		region = suggestionRect(c.suggest, c.bounds)
	} else {
		sel := c.selectionRect()
		x0 := int(math.Round(sel.X * c.scale))
		y0 := int(math.Round(sel.Y * c.scale))
		x1 := int(math.Round((sel.X + sel.W) * c.scale))
		y1 := int(math.Round((sel.Y + sel.H) * c.scale))
		region = image.Rect(x0, y0, x1, y1)
	}
	if region.Dx() < minRegionPhysical || region.Dy() < minRegionPhysical {
		// A click without a usable suggestion: close the overlay.
		c.app.cancel()
		return
	}
	c.region = region
	if c.app.recordMode {
		// Show the resizable region first; the user starts the recording
		// with the toggle hotkey, Enter or a double click.
		c.enterRecordAdjust()
		ctx.Invalidate()
		return
	}
	c.enterAnnotate()
	ctx.Invalidate()
}

// suggestionRect clamps a detected element to the captured desktop.
func suggestionRect(el *detect.Element, bounds capture.Rect) image.Rectangle {
	r := el.Rect
	x0 := clamp(r.X-bounds.X, 0, bounds.W)
	y0 := clamp(r.Y-bounds.Y, 0, bounds.H)
	x1 := clamp(r.X-bounds.X+r.W, 0, bounds.W)
	y1 := clamp(r.Y-bounds.Y+r.H, 0, bounds.H)
	return image.Rect(x0, y0, x1, y1)
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// handleAt finds the resize handle under the pointer, if any.
// Active in both annotate and record-adjust phases (both show resize handles).
func (c *captureCanvas) handleAt(x, y float64) handleKind {
	if c.phase != phaseAnnotate && c.phase != phaseRecord {
		return handleNone
	}
	return regionHandleAt(c.regionRect(), x, y)
}

// regionHandleAt maps a logical canvas point to the nearest resize handle zone
// of rect. Shared by pointer handling and the record-adjust click-through poll.
func regionHandleAt(r fluidui.Rect, x, y float64) handleKind {
	const m = handleSizeLogical
	type zone struct {
		h    handleKind
		x, y float64
	}
	cx, cy := r.X+r.W/2, r.Y+r.H/2
	zones := []zone{
		{handleTL, r.X, r.Y}, {handleT, cx, r.Y}, {handleTR, r.X + r.W, r.Y},
		{handleL, r.X, cy}, {handleR, r.X + r.W, cy},
		{handleBL, r.X, r.Y + r.H}, {handleB, cx, r.Y + r.H}, {handleBR, r.X + r.W, r.Y + r.H},
	}
	for _, z := range zones {
		if math.Abs(x-z.x) <= m && math.Abs(y-z.y) <= m {
			return z.h
		}
	}
	// Also accept presses exactly along the border lines.
	onV := math.Abs(x-r.X) <= 2 || math.Abs(x-(r.X+r.W)) <= 2
	onH := math.Abs(y-r.Y) <= 2 || math.Abs(y-(r.Y+r.H)) <= 2
	switch {
	case onV && onH:
		if x < cx && y < cy {
			return handleTL
		}
		if x >= cx && y < cy {
			return handleTR
		}
		if x < cx && y >= cy {
			return handleBL
		}
		return handleBR
	case onV:
		if x < cx {
			return handleL
		}
		return handleR
	case onH:
		if y < cy {
			return handleT
		}
		return handleB
	}
	return handleNone
}

// applyResize moves the active handle, keeping the region inside the canvas
// and above the minimum size.
func (c *captureCanvas) applyResize(phys image.Point) {
	r := c.region
	const minS = minRegionPhysical
	switch c.handle {
	case handleTL:
		r.Min.X = min(phys.X, r.Max.X-minS)
		r.Min.Y = min(phys.Y, r.Max.Y-minS)
	case handleT:
		r.Min.Y = min(phys.Y, r.Max.Y-minS)
	case handleTR:
		r.Max.X = max(phys.X, r.Min.X+minS)
		r.Min.Y = min(phys.Y, r.Max.Y-minS)
	case handleR:
		r.Max.X = max(phys.X, r.Min.X+minS)
	case handleBR:
		r.Max.X = max(phys.X, r.Min.X+minS)
		r.Max.Y = max(phys.Y, r.Min.Y+minS)
	case handleB:
		r.Max.Y = max(phys.Y, r.Min.Y+minS)
	case handleBL:
		r.Min.X = min(phys.X, r.Max.X-minS)
		r.Max.Y = max(phys.Y, r.Min.Y+minS)
	case handleL:
		r.Min.X = min(phys.X, r.Max.X-minS)
	}
	// Clamp to the captured desktop.
	if r.Min.X < 0 {
		r.Min.X = 0
	}
	if r.Min.Y < 0 {
		r.Min.Y = 0
	}
	if r.Max.X > c.bounds.W {
		r.Max.X = c.bounds.W
	}
	if r.Max.Y > c.bounds.H {
		r.Max.Y = c.bounds.H
	}
	if r != c.region {
		c.region = r
		if c.phase == phaseRecord {
			c.app.setPollZone(c.regionRect())
		}
		if c.doc != nil {
			// The revealed screenshot area changes: re-crop and re-render.
			base := annotate.Crop(c.full, c.region)
			c.doc = &annotate.Document{Base: base, Shapes: c.doc.Shapes}
			c.rebuild()
		} else {
			c.dirty.Store(true)
		}
	}
}

// commitShape adds a shape to the document and refreshes the preview.
func (c *captureCanvas) commitShape(shape *annotate.Shape) {
	if shape == nil {
		return
	}
	if shape.Tool == annotate.ToolText {
		if shape.Text == "" {
			return
		}
	} else if abs(shape.End.X-shape.Start.X) < 2 && abs(shape.End.Y-shape.Start.Y) < 2 {
		return
	}
	c.doc.Add(*shape)
	c.redoStack = nil
	c.rebuild()
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func (c *captureCanvas) paintHandles(r *fluidui.Renderer, rect fluidui.Rect) {
	const s = 4.0
	cx, cy := rect.X+rect.W/2, rect.Y+rect.H/2
	pts := [][2]float64{
		{rect.X, rect.Y}, {cx, rect.Y}, {rect.X + rect.W, rect.Y},
		{rect.X, cy}, {rect.X + rect.W, cy},
		{rect.X, rect.Y + rect.H}, {cx, rect.Y + rect.H}, {rect.X + rect.W, rect.Y + rect.H},
	}
	for _, p := range pts {
		r.Fill(fluidui.Rect{X: p[0] - s, Y: p[1] - s, W: s * 2, H: s * 2}, 2, tooltipBack)
		r.Border(fluidui.Rect{X: p[0] - s, Y: p[1] - s, W: s * 2, H: s * 2}, 2, 1, regionColor)
	}
}
