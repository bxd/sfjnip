package cliphist

import (
	"image"
	"image/color"
	"testing"
	"time"
)

func TestAddTrimAndDedup(t *testing.T) {
	s := NewStore(3)
	for i := 0; i < 5; i++ {
		s.Add(Entry{Kind: Text, Text: string(rune('a' + i)), Time: time.Now()})
	}
	if got := len(s.List()); got != 3 {
		t.Fatalf("容量 3 却存了 %d 条", got)
	}
	list := s.List()
	if list[0].Text != "e" {
		t.Fatalf("最新条目应在最前，got %q", list[0].Text)
	}
	// Same content as newest refreshes instead of duplicating.
	before := len(s.List())
	s.Add(Entry{Kind: Text, Text: "e", Time: time.Now()})
	if len(s.List()) != before {
		t.Fatalf("相同内容不应重复入列")
	}
	if s.List()[0].Text != "e" {
		t.Fatal("重复内容应刷新到最前")
	}
}

func TestRemoveAndClear(t *testing.T) {
	s := NewStore(10)
	s.Add(Entry{Kind: Text, Text: "x"})
	e := s.List()[0]
	s.Remove(e.Seq)
	if len(s.List()) != 0 {
		t.Fatal("删除后应为空")
	}
	s.Add(Entry{Kind: Image, PNG: []byte("fake-png-bytes"), W: 4, H: 4})
	s.Clear()
	if len(s.List()) != 0 {
		t.Fatal("清空后应为空")
	}
}

func TestMakeImageEntryRoundTrip(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 300, 200))
	for y := 0; y < 200; y += 13 {
		for x := 0; x < 300; x += 13 {
			src.SetRGBA(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: 66, A: 255})
		}
	}
	e, ok := MakeImageEntry(time.Now(), src)
	if !ok {
		t.Fatal("MakeImageEntry failed")
	}
	if e.W != 300 || e.H != 200 {
		t.Fatalf("dims = %dx%d, want 300x200", e.W, e.H)
	}
	if len(e.PNG) == 0 || len(e.PNG) >= len(src.Pix) {
		t.Fatalf("PNG should be non-empty and smaller than raw: png=%d raw=%d", len(e.PNG), len(src.Pix))
	}
	if e.Thumb == nil || e.Thumb.Bounds().Dx() > 96 || e.Thumb.Bounds().Dy() > 56 {
		t.Fatalf("thumb out of bounds: %v", e.Thumb.Bounds())
	}
	back := e.DecodeImage()
	if back == nil {
		t.Fatal("DecodeImage returned nil")
	}
	b := back.Bounds()
	if b.Dx() != 300 || b.Dy() != 200 {
		t.Fatalf("decoded dims = %dx%d", b.Dx(), b.Dy())
	}
	c := color.RGBAModel.Convert(back.At(13, 13)).(color.RGBA)
	want := color.RGBA{R: 13, G: 13, B: 66, A: 255}
	if c != want {
		t.Fatalf("pixel mismatch at (13,13): got %v want %v", c, want)
	}
	// Same pixels encode to identical bytes: dedup relies on this.
	e2, _ := MakeImageEntry(time.Now(), src)
	if string(e2.PNG) != string(e.PNG) {
		t.Fatal("identical source must produce identical PNG bytes (dedup)")
	}
}
