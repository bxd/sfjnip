//go:build windows

package cliphist

import (
	"image"
	"testing"
	"time"

	"fluidsnip/internal/clipboard"
)

// TestListenerCapturesClipboardCopy is an end-to-end check of the Win32
// clipboard-format-listener chain: StartListener must receive
// WM_CLIPBOARDUPDATE when text is written to the system clipboard.
func TestListenerCapturesClipboardCopy(t *testing.T) {
	store := NewStore(10)
	l, err := StartListener(store, clipboard.NewReader())
	if err != nil {
		t.Fatalf("listener setup failed: %v", err)
	}
	defer l.Stop()

	w := clipboard.New()
	text := "sfjnip-cliphist-probe"
	if err := w.WriteText(text); err != nil {
		t.Fatalf("write text: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		for _, e := range store.List() {
			if e.Kind == Text && e.Text == text {
				return // captured
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("listener never captured the written text within 3s")
}

// TestListenerCapturesImage verifies the image path end to end: a bitmap
// written to the clipboard must arrive as a compressed entry (PNG bytes +
// thumbnail), not a raw RGBA frame.
func TestListenerCapturesImage(t *testing.T) {
	store := NewStore(10)
	l, err := StartListener(store, clipboard.NewReader())
	if err != nil {
		t.Fatalf("listener setup failed: %v", err)
	}
	defer l.Stop()

	img := image.NewRGBA(image.Rect(0, 0, 320, 240))
	for i := range img.Pix {
		img.Pix[i] = uint8(i % 251)
	}
	w := clipboard.New()
	if err := w.WriteImage(img); err != nil {
		t.Fatalf("write image: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, e := range store.List() {
			if e.Kind == Image && e.W == 320 && e.H == 240 && len(e.PNG) > 0 {
				if e.Thumb == nil {
					t.Fatal("image entry captured without thumbnail")
				}
				if len(e.PNG) >= len(img.Pix) {
					t.Fatalf("entry holds %d bytes, expected PNG-compressed < raw %d",
						len(e.PNG), len(img.Pix))
				}
				return // captured compressed
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("listener never captured the written image within 5s")
}
