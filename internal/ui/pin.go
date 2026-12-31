package ui

import (
	"image"
	"math"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/window"
)

type pinUI struct {
	app    *App
	win    *application.WebviewWindow
	canvas *pinCanvas
}

type pinCanvas struct {
	win       *application.WebviewWindow
	bitmap    *fluidui.Bitmap
	dragging  bool
	origin    point
	winOrigin point
}

func (a *App) initPin() error {
	canvas := &pinCanvas{}
	p := &pinUI{app: a, canvas: canvas}
	opts := transparentOptions("pin", "sfjnip 贴图")
	opts.HideOnEscape = true
	label := "贴图"
	opts.Content = window.Content(func() fluidui.Element {
		return fluidui.NewCustomElement(canvas, fluidui.CustomElementOptions{
			Focusable:     true,
			Accessibility: &fluidui.AccessibilityOptions{Role: fluidui.AccessibilityImage, Label: &label},
		}).WithFlex(fluidui.FlexStyle{Width: fluidui.Percent(100), Height: fluidui.Percent(100), NoShrink: true})
	})
	p.win = a.app.Window.NewFluidUIWindow(opts)
	a.pin = p
	canvas.win = p.win
	return nil
}

func (p *pinUI) show(img *image.RGBA) {
	bmp, err := fluidui.NewBitmap(img)
	if err != nil {
		p.app.report(err)
		return
	}
	p.canvas.bitmap = bmp
	scale := p.app.svc.Capture.Scale()
	if scale <= 0 {
		scale = 1
	}
	bounds := p.app.svc.Capture.Bounds()
	maxW := int(math.Max(120, float64(bounds.W)/scale-20))
	maxH := int(math.Max(120, float64(bounds.H)/scale-20))
	w := min(int(math.Ceil(float64(img.Bounds().Dx())/scale)), maxW)
	h := min(int(math.Ceil(float64(img.Bounds().Dy())/scale)), maxH)
	p.win.SetSize(w, h)
	p.win.Show().Focus()
}

func (c *pinCanvas) Measure(cons fluidui.ElementConstraints) fluidui.ElementSize {
	w, h := 400.0, 300.0
	if c.bitmap != nil {
		bw, bh := c.bitmap.Size()
		w, h = float64(bw), float64(bh)
	}
	return measureFill(cons, w, h)
}

func (c *pinCanvas) Layout(fluidui.ElementSize) {}

func (c *pinCanvas) Paint(r *fluidui.Renderer, ctx fluidui.CustomPaintContext) {
	if c.bitmap == nil {
		return
	}
	r.DrawBitmap(ctx.Bounds, c.bitmap, fluidui.ImageContain, 0)
}

func (c *pinCanvas) HandleEvent(ctx fluidui.CustomElementContext, e fluidui.CustomElementEvent) bool {
	if e.Kind != fluidui.CustomPointer {
		return false
	}
	switch e.Pointer.Phase {
	case fluidui.PointerPress:
		ctx.Focus()
		c.dragging = true
		c.origin = point{X: e.Pointer.X, Y: e.Pointer.Y}
		wx, wy := c.win.Position()
		c.winOrigin = point{X: float64(wx), Y: float64(wy)}
	case fluidui.PointerMove:
		if c.dragging {
			x := int(math.Round(c.winOrigin.X + e.Pointer.X - c.origin.X))
			y := int(math.Round(c.winOrigin.Y + e.Pointer.Y - c.origin.Y))
			c.win.SetPosition(x, y)
		}
	case fluidui.PointerRelease, fluidui.PointerCancel:
		c.dragging = false
	}
	return true
}
