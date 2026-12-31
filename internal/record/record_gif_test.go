package record

import (
	"image"
	"image/color"
	"testing"
	"time"
)

func TestEncodeGIFFrames(t *testing.T) {
	frames := make([]Frame, 12)
	for i := range frames {
		img := image.NewRGBA(image.Rect(0, 0, 64, 32))
		shade := uint8(i * 20)
		for x := 0; x < 64; x++ {
			for y := 0; y < 32; y++ {
				img.Set(x, y, color.RGBA{R: shade, G: 100, B: 200, A: 255})
			}
		}
		frames[i] = Frame{Offset: time.Duration(i) * 100 * time.Millisecond, Img: img}
	}
	out := t.TempDir() + "/out.gif"
	if err := EncodeGIFFrames(frames, 10, 0, 1.2, 64, out); err != nil {
		t.Fatal(err)
	}
	if got := ExtractFrameAt(frames, 0.5); got == nil {
		t.Fatal("ExtractFrameAt 返回空")
	}
}
