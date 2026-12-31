package ui

import (
	"image/color"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
)

// recDotEl is the pulsing red recording indicator.
type recDotEl struct {
	dirty atomic.Bool
	big   bool
	last  time.Time
}

func recDot() fluidui.Element {
	e := &recDotEl{big: true, last: time.Now()}
	e.dirty.Store(true)
	return fluidui.NewCustomElement(e, fluidui.CustomElementOptions{}).
		Width(fluidui.Px(14)).Height(fluidui.Px(14))
}

func (d *recDotEl) Measure(cons fluidui.ElementConstraints) fluidui.ElementSize {
	return measureFill(cons, 14, 14)
}

func (d *recDotEl) Layout(fluidui.ElementSize) {}

func (d *recDotEl) Update(fluidui.CustomElementContext, time.Duration) bool {
	if now := time.Now(); now.Sub(d.last) >= 600*time.Millisecond {
		d.big = !d.big
		d.last = now
		d.dirty.Store(true)
	}
	return d.dirty.Swap(false)
}

func (d *recDotEl) Paint(r *fluidui.Renderer, ctx fluidui.CustomPaintContext) {
	b := ctx.Bounds
	if d.big {
		r.Fill(b, float64(b.W/2), recRed)
	} else {
		r.Fill(b, float64(b.W/2), recDim)
	}
}

var (
	recRed = color.NRGBA{R: 230, G: 60, B: 60, A: 255}
	recDim = color.NRGBA{R: 230, G: 60, B: 60, A: 90}
)
