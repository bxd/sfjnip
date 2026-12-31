// Package clipboard reads and writes system clipboard contents.
package clipboard

import "image"

// Writer is the interface the UI depends on.
type Writer interface {
	WriteImage(img image.Image) error
	WriteText(text string) error
}

// Reader is the interface the clipboard history listener depends on.
type Reader interface {
	ReadText() (string, bool)
	ReadImage() (*image.RGBA, bool)
}

// New returns the platform clipboard writer.
func New() Writer {
	return newWindowsWriter()
}

// NewReader returns the platform clipboard reader.
func NewReader() Reader {
	return newWindowsReader()
}
