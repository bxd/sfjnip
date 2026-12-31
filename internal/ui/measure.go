package ui

import (
	"image"
	"math"

	"github.com/wailsapp/wails/v3/pkg/fluidui"

	"fluidsnip/internal/annotate"
)

// point is a logical-canvas coordinate used by the pin window's drag logic.
type point struct{ X, Y float64 }

// ap converts an image point to the annotation vocabulary's point type.
func ap(p image.Point) annotate.Point { return annotate.Point{X: p.X, Y: p.Y} }

// measureFill sizes a full-window custom canvas from the proposed space,
// falling back to a finite size when parent measurement passes +Inf.
func measureFill(cons fluidui.ElementConstraints, fallbackW, fallbackH float64) fluidui.ElementSize {
	w, h := cons.AvailableWidth, cons.AvailableHeight
	if math.IsNaN(w) || math.IsInf(w, 0) || w <= 0 {
		w = fallbackW
	}
	if math.IsNaN(h) || math.IsInf(h, 0) || h <= 0 {
		h = fallbackH
	}
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	return fluidui.ElementSize{Width: w, Height: h}
}
