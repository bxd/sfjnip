package ui

import (
	"fmt"
	"image/color"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/lucide"

	"fluidsnip/internal/actions"
	"fluidsnip/internal/annotate"
	"fluidsnip/internal/fonts"
)

// Toolbar look.
var (
	tooltipBack   = color.NRGBA{R: 22, G: 26, B: 34, A: 235}
	tooltipText   = color.NRGBA{R: 235, G: 238, B: 244, A: 255}
	toolbarBack   = color.NRGBA{R: 22, G: 26, B: 34, A: 240}
	toolbarHover  = color.NRGBA{R: 52, G: 60, B: 74, A: 255}
	toolbarActive = color.NRGBA{R: 40, G: 120, B: 220, A: 255}
	toolbarSplit  = color.NRGBA{R: 70, G: 78, B: 92, A: 180}
	fontSelected  = color.NRGBA{R: 40, G: 120, B: 220, A: 90}
)

const (
	btnSize    = 30 // logical button edge
	btnGap     = 4
	groupGap   = 10
	toolbarPad = 6
)

type buttonKind int

const (
	kindTool buttonKind = iota
	kindMove
	kindUndo
	kindRedo
	kindColor
	kindWidth
	kindFont
	kindFinish // copy + close
	kindSave
	kindPin
	kindCancel
)

type toolbarButton struct {
	kind buttonKind
	tool annotate.Tool
	col  color.NRGBA
	line int
	icon lucide.Icon
	name string // tooltip title
	hint string // tooltip description
	rect fluidui.Rect
}

// overlayContent builds the window content: one fullscreen canvas that also
// provides IME composition for in-place text editing.
func overlayContent(c *captureCanvas, label *string) fluidui.Element {
	el := fluidui.NewCustomElement(c, fluidui.CustomElementOptions{
		Focusable:     true,
		Accessibility: &fluidui.AccessibilityOptions{Role: fluidui.AccessibilityImage, Label: label},
	}).ID(overlayCanvas).WithFlex(fluidui.FlexStyle{Width: fluidui.Percent(100), Height: fluidui.Percent(100), NoShrink: true})
	el.Widget.TextInputSource = &textSession{c: c}
	return el
}

// localBindings copies the configured local shortcuts for tooltip display.
func localBindings(m map[actions.LocalID]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[string(k)] = v
	}
	return out
}

// shortcut returns the display form of a local binding, e.g. "Ctrl+Z".
func (c *captureCanvas) shortcut(id string) string {
	raw := c.local[id]
	if raw == "" {
		return "未绑定"
	}
	parts := strings.Split(strings.ToUpper(raw), "+")
	for i, p := range parts {
		switch p {
		case "CTRL":
			parts[i] = "Ctrl"
		case "SHIFT":
			parts[i] = "Shift"
		case "ALT":
			parts[i] = "Alt"
		case "WIN":
			parts[i] = "Win"
		}
	}
	return strings.Join(parts, "+")
}

// buildButtons assembles the toolbar model once per canvas.
func (c *captureCanvas) buildButtons() {
	if c.buttons != nil {
		return
	}
	tool := func(t annotate.Tool, icon lucide.Icon, id, name, hint string) toolbarButton {
		return toolbarButton{kind: kindTool, tool: t, icon: icon, name: name, hint: hint}
	}
	c.buttons = []toolbarButton{
		tool(annotate.ToolRect, lucide.Square, "tool.rect", "矩形", "在选区内拖动绘制矩形"),
		tool(annotate.ToolEllipse, lucide.Circle, "tool.ellipse", "椭圆", "在选区内拖动绘制椭圆"),
		tool(annotate.ToolArrow, lucide.ArrowUpRight, "tool.arrow", "箭头", "拖动绘制带箭头的直线"),
		tool(annotate.ToolText, lucide.Type, "tool.text", "文字", "在选区内点击后直接输入文字"),
		tool(annotate.ToolMosaic, lucide.Grid3x3, "tool.mosaic", "马赛克", "拖动涂抹以打马赛克"),
		tool(annotate.ToolEraser, lucide.Eraser, "", "橡皮擦", "点击或拖动擦除已上屏的标注对象"),
		{kind: kindMove, icon: lucide.Move, name: "移动", hint: "拖动已标注的内容单独移动位置"},
		{kind: kindUndo, icon: lucide.Undo2, name: "撤销", hint: "撤销上一步标注"},
		{kind: kindRedo, icon: lucide.Redo2, name: "重做", hint: "恢复被撤销的标注"},
	}
	for _, col := range defaultPalette {
		c.buttons = append(c.buttons, toolbarButton{kind: kindColor, col: col, name: "颜色", hint: "选择标注颜色"})
	}
	for _, w := range []int{2, 4, 6} {
		c.buttons = append(c.buttons, toolbarButton{kind: kindWidth, line: w, name: "线宽", hint: fmt.Sprintf("线宽 %d", w)})
	}
	c.buttons = append(c.buttons,
		toolbarButton{kind: kindFont, icon: lucide.ALargeSmall, name: "字体", hint: "选择文字标注的字体"},
		toolbarButton{kind: kindFinish, icon: lucide.Check, name: "完成", hint: "应用标注并复制到剪贴板"},
		toolbarButton{kind: kindSave, icon: lucide.Save, name: "保存", hint: "应用标注并保存为 PNG"},
		toolbarButton{kind: kindPin, icon: lucide.Pin, name: "贴图", hint: "应用标注并贴到屏幕上"},
		toolbarButton{kind: kindCancel, icon: lucide.X, name: "取消", hint: "放弃本次截图"},
	)
}

// buttonShortcut fills the tooltip title with the configured local key.
func (c *captureCanvas) buttonShortcut(b toolbarButton) string {
	switch b.kind {
	case kindTool:
		if id := toolActionID(b.tool); id != "" {
			return b.name + " (" + c.shortcut(id) + ")"
		}
		return b.name
	case kindUndo, kindRedo, kindFinish, kindSave, kindPin, kindCancel:
		return b.name + " (" + c.shortcut(actionIDOf(b)) + ")"
	}
	return b.name
}

func toolActionID(t annotate.Tool) string {
	switch t {
	case annotate.ToolRect:
		return "tool.rect"
	case annotate.ToolEllipse:
		return "tool.ellipse"
	case annotate.ToolArrow:
		return "tool.arrow"
	case annotate.ToolText:
		return "tool.text"
	case annotate.ToolMosaic:
		return "tool.mosaic"
	}
	return ""
}

func actionIDOf(b toolbarButton) string {
	switch b.kind {
	case kindUndo:
		return "edit.undo"
	case kindRedo:
		return "edit.redo"
	case kindFinish, kindColor, kindWidth, kindFont:
		return "out.copy"
	case kindSave:
		return "out.save"
	case kindPin:
		return "out.pin"
	case kindCancel:
		return "flow.cancel"
	}
	return ""
}

// layoutToolbar places the toolbar under the region, or above it when there is
// no room below, clamped to the canvas.
func (c *captureCanvas) layoutToolbar(b fluidui.Rect) {
	c.buildButtons()
	n := len(c.buttons)
	width := float64(toolbarPad*2 + btnSize*n + btnGap*(n-1) + groupGap*4)
	height := float64(toolbarPad*2 + btnSize)
	sel := c.regionRect()
	x := sel.X + (sel.W-width)/2
	y := sel.Y + sel.H + 8
	if y+height > b.Y+b.H-4 {
		y = sel.Y - height - 8
	}
	if y < b.Y+4 {
		y = b.Y + 4
	}
	if x+width > b.X+b.W-4 {
		x = b.X + b.W - 4 - width
	}
	if x < b.X+4 {
		x = b.X + 4
	}
	c.toolbarRect = fluidui.Rect{X: x, Y: y, W: width, H: height}
	cursor := c.toolbarRect.X + toolbarPad
	for i := range c.buttons {
		if i > 0 {
			gap := float64(btnGap)
			switch {
			case isGroupEnd(c.buttons[i-1]) || isGroupStart(c.buttons[i]):
				gap = groupGap
			}
			cursor += gap
		}
		c.buttons[i].rect = fluidui.Rect{X: cursor, Y: c.toolbarRect.Y + toolbarPad, W: btnSize, H: btnSize}
		cursor += btnSize
	}
}

func isGroupStart(b toolbarButton) bool {
	return b.kind == kindUndo || b.kind == kindColor || b.kind == kindFont || b.kind == kindFinish
}

func isGroupEnd(b toolbarButton) bool {
	return b.kind == kindTool && b.tool == annotate.ToolEraser ||
		b.kind == kindMove ||
		b.kind == kindRedo || b.kind == kindWidth && b.line == 6 ||
		b.kind == kindFont || b.kind == kindPin
}

func (c *captureCanvas) paintToolbar(r *fluidui.Renderer, b fluidui.Rect) {
	c.layoutToolbar(b)
	r.Fill(c.toolbarRect, 8, toolbarBack)
	for i := range c.buttons {
		btn := c.buttons[i].rect
		active := c.buttonActive(i)
		hover := c.hover == i
		switch {
		case active:
			r.Fill(btn, 6, toolbarActive)
		case hover:
			r.Fill(btn, 6, toolbarHover)
		}
		bb := c.buttons[i]
		switch bb.kind {
		case kindColor:
			inner := btn.Inset(7)
			r.Fill(inner, 4, bb.col)
			if c.color == bb.col {
				r.Border(btn.Inset(2), 6, 2, tooltipText)
			}
		case kindWidth:
			lineW := float64(bb.line) * c.scale
			cy := btn.Y + btn.H/2
			r.Fill(fluidui.Rect{
				X: btn.X + 6,
				Y: cy - lineW/2,
				W: btn.W - 12,
				H: lineW,
			}, 2, tooltipText)
		default:
			iconRect := btn.Inset(5)
			iconColor := tooltipText
			if active && bb.kind == kindTool {
				iconColor = color.NRGBA{R: 255, G: 255, B: 255, A: 255}
			}
			_ = r.DrawIcon(iconRect, bb.icon, fluidui.IconOptions{Color: iconColor})
		}
	}
	// Group separators.
	for i := 1; i < len(c.buttons); i++ {
		if isGroupStart(c.buttons[i]) {
			x := c.buttons[i].rect.X - groupGap/2
			r.Fill(fluidui.Rect{X: x, Y: c.toolbarRect.Y + 8, W: 1, H: c.toolbarRect.H - 16}, 0, toolbarSplit)
		}
	}
}

func (c *captureCanvas) buttonActive(i int) bool {
	bb := c.buttons[i]
	switch bb.kind {
	case kindTool:
		return !c.moveMode && c.tool == bb.tool
	case kindMove:
		return c.moveMode
	case kindColor:
		return c.color == bb.col
	case kindWidth:
		return c.width == bb.line
	}
	return false
}

func (c *captureCanvas) paintTooltip(r *fluidui.Renderer, b fluidui.Rect) {
	bb := c.buttons[c.hover]
	title := c.buttonShortcut(bb)
	hint := bb.hint
	const lineH = 16
	width := tooltipWidth(title, hint)
	box := fluidui.Rect{
		X: c.buttons[c.hover].rect.X + btnSize/2 - width/2,
		Y: c.toolbarRect.Y - 46,
		W: width,
		H: 40,
	}
	if box.Y < b.Y+2 {
		box.Y = c.toolbarRect.Y + c.toolbarRect.H + 6
	}
	if box.X < b.X+2 {
		box.X = b.X + 2
	}
	if box.X+box.W > b.X+b.W-2 {
		box.X = b.X + b.W - 2 - box.W
	}
	r.Fill(box, 6, tooltipBack)
	r.Text(fluidui.Rect{X: box.X + 8, Y: box.Y + 4, W: box.W - 16, H: lineH}, title, 12, 600, tooltipText, false)
	r.Text(fluidui.Rect{X: box.X + 8, Y: box.Y + 20, W: box.W - 16, H: lineH}, hint, 11, 400, tooltipText, true)
}

func tooltipWidth(title, hint string) float64 {
	w := float64(len([]rune(title))) * 7.2
	hw := float64(len([]rune(hint))) * 6.6
	return max(w, hw) + 24
}

func (c *captureCanvas) buttonAt(x, y float64) int {
	if c.phase != phaseAnnotate {
		return -1
	}
	if c.toolbarRect.W <= 0 || !pointIn(c.toolbarRect, x, y) {
		return -1
	}
	for i := range c.buttons {
		if pointIn(c.buttons[i].rect, x, y) {
			return i
		}
	}
	return -1
}

func pointIn(rc fluidui.Rect, x, y float64) bool {
	return x >= rc.X && x <= rc.X+rc.W && y >= rc.Y && y <= rc.Y+rc.H
}

// clickButton applies the toolbar button under the pointer.
func (c *captureCanvas) clickButton(ctx fluidui.CustomElementContext, i int) {
	bb := c.buttons[i]
	switch bb.kind {
	case kindTool:
		if c.edit != nil {
			c.commitText()
		}
		c.tool = bb.tool
		c.moveMode = false
	case kindMove:
		c.moveMode = !c.moveMode
		if c.moveMode {
			c.resetEdit()
		}
	case kindUndo:
		c.undo()
	case kindRedo:
		c.redo()
	case kindColor:
		c.color = bb.col
	case kindWidth:
		c.width = bb.line
	case kindFont:
		c.fontOpen = !c.fontOpen
		c.fontScroll = 0
	case kindFinish:
		c.app.finishCopy()
	case kindSave:
		c.app.finishSave()
	case kindPin:
		c.app.finishPin()
	case kindCancel:
		c.app.cancel()
	}
	ctx.Invalidate()
}

func (c *captureCanvas) undo() {
	if c.doc == nil || len(c.doc.Shapes) == 0 {
		return
	}
	c.redoStack = append(c.redoStack, c.doc.Shapes[len(c.doc.Shapes)-1])
	c.doc.Undo()
	c.rebuild()
}

func (c *captureCanvas) redo() {
	if len(c.redoStack) == 0 {
		return
	}
	last := c.redoStack[len(c.redoStack)-1]
	c.redoStack = c.redoStack[:len(c.redoStack)-1]
	c.doc.Add(last)
	c.rebuild()
}

// fontPanelSize is the fixed logical size of the font chooser panel.
const (
	fontPanelW   = 260
	fontPanelH   = 320
	fontRowH     = 26
	defaultFonts = 1 // leading entry: the default family
)

func (c *captureCanvas) loadFonts() {
	if c.fonts == nil {
		c.fonts = fonts.List()
	}
}

func (c *captureCanvas) fontCount() int {
	c.loadFonts()
	return defaultFonts + len(c.fonts)
}

func (c *captureCanvas) fontAt(i int) string {
	if i == 0 {
		return annotate.DefaultFont
	}
	return c.fonts[i-defaultFonts]
}

func (c *captureCanvas) layoutFontPanel(b fluidui.Rect) {
	fb := c.buttonRectByKind(kindFont)
	x := fb.X + fb.W/2 - fontPanelW/2
	y := c.toolbarRect.Y - fontPanelH - 8
	if y < b.Y+4 {
		y = c.toolbarRect.Y + c.toolbarRect.H + 8
	}
	if y+fontPanelH > b.Y+b.H-4 {
		y = b.Y + b.H - 4 - fontPanelH
	}
	if x < b.X+4 {
		x = b.X + 4
	}
	if x+fontPanelW > b.X+b.W-4 {
		x = b.X + b.W - 4 - fontPanelW
	}
	c.fontRect = fluidui.Rect{X: x, Y: y, W: fontPanelW, H: fontPanelH}
}

func (c *captureCanvas) buttonRectByKind(kind buttonKind) fluidui.Rect {
	for i := range c.buttons {
		if c.buttons[i].kind == kind {
			return c.buttons[i].rect
		}
	}
	return c.toolbarRect
}

func (c *captureCanvas) paintFontPanel(r *fluidui.Renderer, b fluidui.Rect) {
	c.layoutFontPanel(b)
	r.Fill(c.fontRect, 8, tooltipBack)
	r.Border(c.fontRect, 8, 1, toolbarSplit)
	rows := int(c.fontRect.H-12) / fontRowH
	if c.fontScroll > c.fontCount()-rows {
		c.fontScroll = max(0, c.fontCount()-rows)
	}
	for row := 0; row < rows; row++ {
		idx := c.fontScroll + row
		if idx >= c.fontCount() {
			break
		}
		rc := fluidui.Rect{
			X: c.fontRect.X + 4,
			Y: c.fontRect.Y + 6 + float64(row*fontRowH),
			W: c.fontRect.W - 8,
			H: fontRowH,
		}
		if idx == c.fontRow {
			r.Fill(rc, 4, toolbarHover)
		}
		if c.fontAt(idx) == c.font {
			r.Fill(rc, 4, fontSelected)
		}
		name := c.fontAt(idx)
		if idx == 0 {
			name += "（默认）"
		}
		r.Text(rc.Inset(8), name, 13, 400, tooltipText, false)
	}
}

func (c *captureCanvas) fontRowAt(x, y float64) int {
	if !pointIn(c.fontRect, x, y) {
		return -1
	}
	row := int((y - c.fontRect.Y - 6) / fontRowH)
	idx := c.fontScroll + row
	if idx < 0 || idx >= c.fontCount() {
		return -1
	}
	return idx
}

func (c *captureCanvas) scrollFont(delta float64) {
	rows := int(c.fontRect.H-12) / fontRowH
	step := 3
	if delta > 0 {
		c.fontScroll -= step
	} else {
		c.fontScroll += step
	}
	c.fontScroll = min(max(c.fontScroll, 0), max(0, c.fontCount()-rows))
}
