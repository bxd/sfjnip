// Package capture reads pixels from the desktop.
//
// Coordinates in Rect are physical pixels of the virtual desktop, matching
// GetSystemMetrics(SM_XVIRTUALSCREEN ...). Scale returns the ratio between
// physical pixels and the logical coordinates used by FluidUI.
package capture

import "image"

// Rect is a rectangle in physical desktop pixels.
type Rect struct {
	X, Y, W, H int
}

// Capturer is the interface the UI depends on.
type Capturer interface {
	Bounds() Rect
	Scale() float64
	Capture(area Rect) (*image.RGBA, error)
}

// New returns the platform capturer.
func New() Capturer {
	return newWindowsCapturer()
}
