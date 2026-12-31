package clipboard

import (
	"image"
	"image/color"
	"testing"
	"time"
)

// readTextRetry reads with retries: external clipboard managers on the
// machine may briefly lock or rebuild clipboard content right after a write,
// and a single read can transiently fail (this mirrors the finishCopy
// intermittency the writer-side retry already mitigates).
func readTextRetry(t *testing.T, want string) string {
	t.Helper()
	r := newWindowsReader()
	for i := 0; i < 20; i++ {
		if got, ok := r.ReadText(); ok && got == want {
			return got
		}
		time.Sleep(25 * time.Millisecond)
	}
	got, ok := r.ReadText()
	t.Fatalf("ReadText after retries: ok=%v got=%q want=%q", ok, got, want)
	return ""
}

// TestWriteReadRoundTrip exercises the writer and reader against the real
// system clipboard. Purely in-process: no windows are created, nothing is
// frozen, and no overlay appears on screen.
func TestWriteReadRoundTrip(t *testing.T) {
	w := newWindowsWriter()

	// Text round-trip (with non-ASCII to cover UTF-16 sizing).
	const text = "sfjnip 剪贴板回归测试 abc-123"
	if err := w.WriteText(text); err != nil {
		t.Fatalf("WriteText: %v", err)
	}
	readTextRetry(t, text)

	// Image round-trip.
	src := image.NewRGBA(image.Rect(0, 0, 101, 77))
	for y := 0; y < 77; y++ {
		for x := 0; x < 101; x++ {
			src.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 66, A: 255})
		}
	}
	if err := w.WriteImage(src); err != nil {
		t.Fatalf("WriteImage: %v", err)
	}
	var img *image.RGBA
	for i := 0; i < 20; i++ {
		if im, ok := newWindowsReader().ReadImage(); ok {
			img = im
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if img == nil {
		t.Fatal("ReadImage: not ok after retries")
	}
	if b := img.Bounds(); b.Dx() != 101 || b.Dy() != 77 {
		t.Fatalf("ReadImage bounds: %v", b)
	}
	if want := (color.RGBA{R: 50, G: 40, B: 66, A: 255}); img.At(50, 40) != want {
		t.Fatalf("ReadImage pixel mismatch: got %v want %v", img.At(50, 40), want)
	}
}
