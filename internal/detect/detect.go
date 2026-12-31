// Package detect proposes screenshot regions automatically.
//
// Layers (best effort, first match wins):
//  1. accessible element under the cursor (text / graphic / control) via MSAA
//  2. image-like region under the cursor, heuristically found in the frozen
//     frame (pure pixel analysis)
//  3. the window / child control under the cursor via Win32
//
// Everything is advisory: the user can always drag their own region, which
// overrides any suggestion.
package detect

import (
	"image"

	"fluidsnip/internal/capture"
)

// Kind classifies a suggested element.
type Kind int

const (
	WindowEl Kind = iota
	Control
	Text
	Graphic
	ImageBlock
)

// Element is one suggested region in physical desktop pixels.
type Element struct {
	Rect  capture.Rect
	Kind  Kind
	Label string
}

// Suggest returns the best element suggestion for a cursor position, using
// the frozen frame for image heuristics when needed.
func Suggest(pt image.Point, frame *image.RGBA, frameBounds capture.Rect) (Element, bool) {
	if el, ok := accessibleAt(pt); ok {
		return el, true
	}
	win, ok := windowAt(pt)
	if !ok {
		return Element{}, false
	}
	// Only try image heuristics on reasonably sized windows; the analysis is
	// proportional to the window area.
	if win.Rect.W*win.Rect.H <= 4_000_000 && frame != nil {
		if el, ok := imageBlockAt(pt, win.Rect, frame, frameBounds); ok {
			return el, true
		}
	}
	return win, true
}

// imageBlockAt finds a picture-like rectangle containing pt inside region,
// using the frozen frame. Returns false when pt is not inside such a block.
func imageBlockAt(pt image.Point, region capture.Rect, frame *image.RGBA, frameBounds capture.Rect) (Element, bool) {
	for _, el := range ImageBlocks(frame, frameBounds, region) {
		r := el.Rect
		if pt.X >= r.X && pt.X < r.X+r.W && pt.Y >= r.Y && pt.Y < r.Y+r.H {
			return el, true
		}
	}
	return Element{}, false
}
