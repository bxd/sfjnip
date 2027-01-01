package ui

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/window"
)

const (
	// pinZoomGain turns one Windows wheel notch (40 logical px) into a 10%
	// zoom change; a smooth time constant eases toward the new target.
	pinZoomGain    = 0.002383
	pinMinZoom     = 0.02
	pinMaxZoom     = 8.0
	pinZoomTau     = 0.07
	pinMinPixels   = 24.0
	pinMaxPixels   = 16384.0
	pinDoubleClick = 400 * time.Millisecond
	pinCascade     = 24

	// pinCanvasID names the pin canvas, which keeps keyboard focus so Ctrl+C
	// can copy the pinned picture.
	pinCanvasID = "pin-canvas"
	// pinGlowPad is the transparent margin a pin window keeps around its
	// picture, leaving room for the focus glow.
	pinGlowPad   = 12
	pinGlowBlur  = 10.0
	pinToastText = "已复制到剪贴板"
	pinToastFor  = time.Second
)

var (
	pinGlowSoft = color.NRGBA{R: 90, G: 155, B: 255, A: 120}
	pinGlowCore = color.NRGBA{R: 120, G: 180, B: 255, A: 165}
	pinToastBg  = color.NRGBA{R: 28, G: 30, B: 36, A: 220}
	pinToastInk = color.NRGBA{R: 255, G: 255, B: 255, A: 255}
)

// pinManager keeps every pinned screenshot on screen at once. Windows are
// created on first use and returned to an idle pool when their pin closes, so
// repeated pins reuse the same windows and font/renderer state.
type pinManager struct {
	app     *App
	pins    []*pinUI // every pin window created, active or idle
	idle    []*pinUI
	created int
	lastX   int
	lastY   int
	havePos bool
}

type pinUI struct {
	app    *App
	win    *application.WebviewWindow
	canvas *pinCanvas
	ui     *fluidui.UI
	inUse  bool
}

// initPin prepares the pin manager. No window is created until the first pin.
func (a *App) initPin() error {
	a.pins = &pinManager{app: a}
	return nil
}

// show pins img in its own window, leaving any existing pin on screen.
func (m *pinManager) show(img *image.RGBA) {
	if img == nil {
		return
	}
	bmp, err := fluidui.NewBitmap(img)
	if err != nil {
		m.app.report(err)
		return
	}
	scale := m.app.svc.Capture.Scale()
	if scale <= 0 {
		scale = 1
	}
	bounds := m.app.svc.Capture.Bounds()
	maxW := int(math.Max(120, float64(bounds.W)/scale-20))
	maxH := int(math.Max(120, float64(bounds.H)/scale-20))
	w := min(int(math.Ceil(float64(img.Bounds().Dx())/scale)), maxW)
	h := min(int(math.Ceil(float64(img.Bounds().Dy())/scale)), maxH)
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	p := m.acquire()
	x, y := m.place(w, h)
	p.show(bmp, img, w, h, x, y)
}

// acquire reuses an idle pin window, or creates a new one.
func (m *pinManager) acquire() *pinUI {
	if n := len(m.idle); n > 0 {
		p := m.idle[n-1]
		m.idle = m.idle[:n-1]
		return p
	}
	return m.create()
}

func (m *pinManager) create() *pinUI {
	m.created++
	c := &pinCanvas{}
	p := &pinUI{app: m.app, canvas: c}
	c.owner = p
	label := "贴图"
	opts := transparentOptions(fmt.Sprintf("pin-%d", m.created), "sfjnip 贴图")
	// No HideOnEscape: Esc must leave a pin alone; double right-click closes it.
	opts.Content = window.Content(func() fluidui.Element {
		return pinContent(c, &label)
	}, window.WithView(func(v *window.View) {
		p.ui = v.UI
		c.ui = v.UI
	}))
	p.win = m.app.app.Window.NewFluidUIWindow(opts)
	c.win = p.win
	m.pins = append(m.pins, p)
	p.win.RegisterHook(events.Common.WindowClosing, func(ev *application.WindowEvent) {
		ev.Cancel()
		p.close()
	})
	return p
}

// place picks a position for a new pin: the screen centre for the first one,
// then offset from the previous pin so several pins do not cover each other.
func (m *pinManager) place(w, h int) (int, int) {
	scale := m.app.svc.Capture.Scale()
	if scale <= 0 {
		scale = 1
	}
	b := m.app.svc.Capture.Bounds()
	left := int(math.Round(float64(b.X) / scale))
	top := int(math.Round(float64(b.Y) / scale))
	right := int(math.Round(float64(b.X+b.W) / scale))
	bottom := int(math.Round(float64(b.Y+b.H) / scale))
	var x, y int
	if m.havePos {
		x, y = m.lastX+pinCascade, m.lastY+pinCascade
		if x+w > right {
			x = left + (right-left-w)/2
		}
		if y+h > bottom {
			y = top + (bottom-top-h)/2
		}
	} else {
		x = left + (right-left-w)/2
		y = top + (bottom-top-h)/2
	}
	if x < left {
		x = left
	}
	if y < top {
		y = top
	}
	m.lastX, m.lastY, m.havePos = x, y, true
	return x, y
}

func pinContent(c *pinCanvas, label *string) fluidui.Element {
	fill := fluidui.FlexStyle{Width: fluidui.Percent(100), Height: fluidui.Percent(100), NoShrink: true}
	canvas := fluidui.NewCustomElement(c, fluidui.CustomElementOptions{
		Focusable:     true,
		Accessibility: &fluidui.AccessibilityOptions{Role: fluidui.AccessibilityImage, Label: label},
	}).ID(pinCanvasID).WithFlex(fill)
	// The canvas must sit inside a FlexKind parent: a custom element laid out
	// directly as a ContextMenu child has its bounds reset to zero by
	// FluidUI's layoutCustomRoot, and a zero-sized clip skips Paint entirely.
	inner := fluidui.FlexColumn(canvas).WithFlex(fill)
	// A context menu is how a FluidUI window hears the secondary button. It has
	// no options: the open event is dismissed at once and only feeds the
	// double-right-click close gesture.
	return fluidui.NewContextMenu(fluidui.ContextMenuProps{}, inner).
		OnOpenChange(func(open bool) {
			if open {
				c.secondaryClick()
			}
		}).
		WithFlex(fill)
}

func (p *pinUI) show(bmp *fluidui.Bitmap, img *image.RGBA, w, h, x, y int) {
	c := p.canvas
	c.setImage(img, bmp, w, h)
	p.inUse = true
	// Leave a transparent margin around the picture for the focus glow.
	p.win.SetBounds(application.Rect{
		X:      x - pinGlowPad,
		Y:      y - pinGlowPad,
		Width:  w + 2*pinGlowPad,
		Height: h + 2*pinGlowPad,
	})
	p.win.Show().Focus()
	if p.ui != nil {
		p.ui.Post(func() {
			_ = p.ui.Focus(pinCanvasID)
			c.setFocused(true)
			c.setWindowFocused(true)
		})
	}
}

// close frees the capture buffers and returns the window to the idle pool once
// the renderer has released its textures.
func (p *pinUI) close() {
	if !p.inUse {
		return
	}
	p.inUse = false
	c := p.canvas
	c.release()
	session := c.session
	m := p.app.pins
	go func() {
		deadline := time.Now().Add(600 * time.Millisecond)
		for c.invalidated.Load() < 2 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		application.InvokeSync(func() {
			if c.session != session || c.bitmap != nil {
				return
			}
			p.win.Hide()
			m.idle = append(m.idle, p)
		})
	}()
}

type pinCanvas struct {
	owner *pinUI
	win   *application.WebviewWindow
	ui    *fluidui.UI

	bitmap    *fluidui.Bitmap
	img       *image.RGBA
	baseW     float64
	baseH     float64
	zoom      float64
	target    float64
	minZoom   float64
	maxZoom   float64
	animating bool
	lastTick  time.Time
	curW      int
	curH      int

	dragging bool
	origin   point

	// focused is keyboard focus on the canvas; windowFocused is whether the
	// pin's window is the active one. The glow shows only when both hold.
	focused       bool
	windowFocused bool
	toastUntil    time.Time

	lastRight time.Time

	session        uint64
	dirty          atomic.Bool
	renderer       atomic.Pointer[fluidui.Renderer]
	invalidateNext atomic.Bool
	invalidated    atomic.Int32
}

// setImage gives the canvas a new picture and resets the view to 100%.
func (c *pinCanvas) setImage(img *image.RGBA, bmp *fluidui.Bitmap, w, h int) {
	c.session++
	c.img = img
	c.bitmap = bmp
	c.baseW, c.baseH = float64(w), float64(h)
	c.zoom, c.target = 1, 1
	c.minZoom = math.Min(1, math.Max(pinMinZoom, math.Max(pinMinPixels/math.Max(c.baseW, 1), pinMinPixels/math.Max(c.baseH, 1))))
	c.maxZoom = math.Max(1, math.Min(pinMaxZoom, math.Min(pinMaxPixels/math.Max(c.baseW, 1), pinMaxPixels/math.Max(c.baseH, 1))))
	c.animating = false
	c.lastTick = time.Time{}
	c.curW, c.curH = w, h
	c.dragging = false
	c.toastUntil = time.Time{}
	c.lastRight = time.Time{}
	c.invalidated.Store(0)
	c.invalidateNext.Store(false)
	c.dirty.Store(true)
}

// release drops the pinned picture and asks the renderer to free its textures.
func (c *pinCanvas) release() {
	c.session++
	c.bitmap = nil
	c.img = nil
	c.animating = false
	c.dragging = false
	c.toastUntil = time.Time{}
	c.invalidated.Store(0)
	c.invalidateNext.Store(true)
	c.dirty.Store(true)
}

func (c *pinCanvas) Measure(cons fluidui.ElementConstraints) fluidui.ElementSize {
	w, h := c.baseW, c.baseH
	if w <= 0 || h <= 0 {
		w, h = 400, 300
	}
	return measureFill(cons, w+2*pinGlowPad, h+2*pinGlowPad)
}

func (c *pinCanvas) Layout(fluidui.ElementSize) {
}

func (c *pinCanvas) Update(fluidui.CustomElementContext, time.Duration) bool {
	if c.invalidateNext.Swap(false) {
		if r := c.renderer.Load(); r != nil {
			r.InvalidateGraphicsResources()
		}
		c.invalidated.Store(1)
		c.dirty.Store(true)
	} else if n := c.invalidated.Load(); n > 0 && n < 2 {
		c.invalidated.Add(1)
	}
	changed := c.dirty.Swap(false)
	if c.animating {
		c.stepZoom()
		changed = true
	}
	if !c.toastUntil.IsZero() {
		if !time.Now().Before(c.toastUntil) {
			c.toastUntil = time.Time{}
		}
		changed = true
	}
	return changed
}

func (c *pinCanvas) Paint(r *fluidui.Renderer, ctx fluidui.CustomPaintContext) {
	c.renderer.Store(r)
	if c.bitmap == nil {
		return
	}
	img := ctx.Bounds.Inset(pinGlowPad)
	if c.focused && c.windowFocused {
		r.Shadow(img, 0, pinGlowBlur, pinGlowSoft)
		r.Shadow(img, 0, pinGlowBlur/2, pinGlowCore)
	}
	r.DrawBitmap(img, c.bitmap, fluidui.ImageContain, 0)
	c.paintToast(r, img)
}

// paintToast draws the copy confirmation over the bottom of the picture.
func (c *pinCanvas) paintToast(r *fluidui.Renderer, b fluidui.Rect) {
	if c.toastUntil.IsZero() || !time.Now().Before(c.toastUntil) {
		return
	}
	const size = 13.0
	tw, th := r.Measure(pinToastText, size, 500)
	if tw <= 0 {
		tw = float64(len([]rune(pinToastText))) * size
	}
	if th <= 0 {
		th = size * 1.4
	}
	w, h := tw+28, th+14
	if w > b.W {
		w = b.W
	}
	if h > b.H {
		h = b.H
	}
	box := fluidui.Rect{X: b.X + (b.W-w)/2, Y: b.Y + b.H - h - 16, W: w, H: h}
	if box.Y < b.Y {
		box.Y = b.Y + (b.H-h)/2
	}
	r.Fill(box, h/2, pinToastBg)
	r.Text(box, pinToastText, size, 500, pinToastInk, true)
}

func (c *pinCanvas) setFocused(v bool) {
	if c.focused != v {
		c.focused = v
		c.dirty.Store(true)
	}
}

func (c *pinCanvas) setWindowFocused(v bool) {
	if c.windowFocused != v {
		c.windowFocused = v
		c.dirty.Store(true)
	}
}

// copyImage writes the pinned picture to the clipboard and shows a short toast
// on success.
func (c *pinCanvas) copyImage() {
	img := c.img
	owner := c.owner
	if img == nil || owner == nil {
		return
	}
	app := owner.app
	ui := c.ui
	go func() {
		if err := app.svc.Clipboard.WriteImage(img); err != nil {
			app.report(err)
			return
		}
		if ui == nil {
			return
		}
		ui.Post(func() {
			c.toastUntil = time.Now().Add(pinToastFor)
			c.dirty.Store(true)
		})
	}()
}

func (c *pinCanvas) HandleEvent(ctx fluidui.CustomElementContext, e fluidui.CustomElementEvent) bool {
	switch e.Kind {
	case fluidui.CustomFocus:
		c.setFocused(true)
		return true
	case fluidui.CustomBlur:
		c.setFocused(false)
		return true
	case fluidui.CustomWindowFocus:
		c.setWindowFocused(e.WindowFocused)
		return true
	case fluidui.CustomKeyDown:
		if e.Key == fluidui.KeyC && e.Modifiers.Control && !e.Modifiers.Alt && !e.Modifiers.Meta {
			c.copyImage()
			return true
		}
	case fluidui.CustomWheel:
		c.zoomBy(e.DeltaY)
		return true
	case fluidui.CustomPointer:
		switch e.Pointer.Phase {
		case fluidui.PointerPress:
			ctx.Focus()
			c.dragging = true
			c.origin = point{X: e.Pointer.X, Y: e.Pointer.Y}
		case fluidui.PointerMove:
			if c.dragging {
				// Pointer coordinates are relative to the window, so they shift as
				// soon as the window moves. Measuring the offset from the current
				// position each move keeps the grabbed point under the cursor:
				// adding the delta to a fixed origin would feed the window's own
				// movement back into the next position and make the drag jitter.
				wx, wy := c.win.Position()
				x := wx + int(math.Round(e.Pointer.X-c.origin.X))
				y := wy + int(math.Round(e.Pointer.Y-c.origin.Y))
				c.win.SetPosition(x, y)
			}
		case fluidui.PointerRelease, fluidui.PointerCancel:
			c.dragging = false
		}
		return true
	}
	return false
}

// closeAll closes every pinned picture currently on screen.
func (m *pinManager) closeAll() {
	for _, p := range m.pins {
		if p.inUse {
			p.close()
		}
	}
}

// secondaryClick dismisses the empty context menu and closes the pin when the
// right button is double-clicked. With Ctrl+Alt held it closes every pin.
func (c *pinCanvas) secondaryClick() {
	if c.ui != nil {
		c.ui.CloseSelect()
	}
	if !c.noteRightClick(time.Now()) {
		return
	}
	p := c.owner
	if p == nil {
		return
	}
	if ctrlAltHeld(p.app) && p.app.pins != nil {
		p.app.pins.closeAll()
		return
	}
	p.close()
}

// ctrlAltHeld reports whether Ctrl and Alt are held right now. A nil service
// keeps the gesture off rather than guessing.
func ctrlAltHeld(a *App) bool {
	return a != nil && a.svc.KeyState != nil && a.svc.KeyState.CtrlAlt()
}

// noteRightClick reports whether this right click completes a double-click.
func (c *pinCanvas) noteRightClick(now time.Time) bool {
	if !c.lastRight.IsZero() && now.Sub(c.lastRight) <= pinDoubleClick {
		c.lastRight = time.Time{}
		return true
	}
	c.lastRight = now
	return false
}

// zoomBy turns a wheel delta into a new target zoom; the window then eases
// toward it in Update, keeping its centre fixed and its aspect ratio intact.
func (c *pinCanvas) zoomBy(delta float64) {
	if delta == 0 || c.bitmap == nil {
		return
	}
	c.setTargetZoom(c.target * math.Exp(-delta*pinZoomGain))
}

func (c *pinCanvas) setTargetZoom(next float64) {
	next = math.Min(math.Max(next, c.minZoom), c.maxZoom)
	if next == c.target {
		return
	}
	c.target = next
	if !c.animating {
		c.animating = true
		c.lastTick = time.Now()
	}
}

func (c *pinCanvas) stepZoom() {
	now := time.Now()
	dt := now.Sub(c.lastTick).Seconds()
	c.lastTick = now
	if dt <= 0 || dt > 0.1 {
		dt = 1.0 / 60.0
	}
	k := 1 - math.Exp(-dt/pinZoomTau)
	c.zoom += (c.target - c.zoom) * k
	if math.Abs(c.target-c.zoom) < 0.001 {
		c.zoom = c.target
		c.animating = false
	}
	c.applyZoom()
	c.dirty.Store(true)
}

// applyZoom resizes the window proportionally about its centre.
func (c *pinCanvas) applyZoom() {
	if c.baseW <= 0 || c.baseH <= 0 {
		return
	}
	w := int(math.Round(c.baseW * c.zoom))
	h := int(math.Round(c.baseH * c.zoom))
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	if w == c.curW && h == c.curH {
		return
	}
	if c.win == nil {
		c.curW, c.curH = w, h
		return
	}
	x, y := c.win.Position()
	cx := float64(x) + float64(c.curW+2*pinGlowPad)/2
	cy := float64(y) + float64(c.curH+2*pinGlowPad)/2
	ww, wh := w+2*pinGlowPad, h+2*pinGlowPad
	nx := int(math.Round(cx - float64(ww)/2))
	ny := int(math.Round(cy - float64(wh)/2))
	c.win.SetBounds(application.Rect{X: nx, Y: ny, Width: ww, Height: wh})
	c.curW, c.curH = w, h
}
