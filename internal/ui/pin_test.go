package ui

import (
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/wailsapp/wails/v3/pkg/fluidui"

	"fluidsnip/internal/config"
)

func TestPinWheelZoomEasesProportionally(t *testing.T) {
	bmp, err := fluidui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 400, 200)))
	if err != nil {
		t.Fatal(err)
	}
	c := &pinCanvas{}
	c.setImage(nil, bmp, 400, 200)

	c.zoomBy(-40) // one wheel notch up: zoom in
	if !c.animating {
		t.Fatal("wheel did not start a smooth zoom")
	}
	if math.Abs(c.target-1.1) > 0.002 {
		t.Fatalf("target zoom after one notch = %.4f, want ~1.1", c.target)
	}
	if c.zoom != 1 {
		t.Fatalf("zoom jumped to %.3f instead of easing", c.zoom)
	}

	c.lastTick = time.Now().Add(-16 * time.Millisecond)
	c.stepZoom()
	if c.zoom <= 1 || c.zoom >= c.target {
		t.Fatalf("zoom after one frame = %.4f, want between 1 and %.4f", c.zoom, c.target)
	}
	if math.Abs(float64(c.curW)/400-float64(c.curH)/200) > 0.01 {
		t.Fatalf("zoom not proportional: %dx%d", c.curW, c.curH)
	}
	for i := 0; i < 200 && c.animating; i++ {
		c.lastTick = time.Now().Add(-16 * time.Millisecond)
		c.stepZoom()
	}
	if c.animating || math.Abs(c.zoom-c.target) > 0.0001 {
		t.Fatalf("zoom did not settle: zoom=%.4f target=%.4f", c.zoom, c.target)
	}

	for i := 0; i < 100; i++ {
		c.zoomBy(-40)
	}
	if c.target > pinMaxZoom {
		t.Fatalf("zoom exceeded max: %.2f", c.target)
	}
	for i := 0; i < 500; i++ {
		c.zoomBy(40)
	}
	if c.target < c.minZoom-1e-9 {
		t.Fatalf("zoom below min: %.4f < %.4f", c.target, c.minZoom)
	}
}

func TestPinClosesOnDoubleRightClick(t *testing.T) {
	c := &pinCanvas{}
	now := time.Now()
	if c.noteRightClick(now) {
		t.Fatal("single right click must not close the pin")
	}
	if !c.noteRightClick(now.Add(200 * time.Millisecond)) {
		t.Fatal("two quick right clicks did not close the pin")
	}
	if c.noteRightClick(now.Add(700 * time.Millisecond)) {
		t.Fatal("a later right click must be treated as a new first click")
	}
	if c.noteRightClick(now.Add(1250 * time.Millisecond)) {
		t.Fatal("slow right clicks must not close the pin")
	}
	if !c.noteRightClick(now.Add(1400 * time.Millisecond)) {
		t.Fatal("second quick right click after a slow pair did not close")
	}
}

func TestSaveAutoPNGWorksWhenAutoSaveDisabled(t *testing.T) {
	dir := t.TempDir()
	a := &App{cfg: config.Config{AutoSave: config.AutoSaveConfig{Enabled: false, Dir: dir}}}
	img := image.NewRGBA(image.Rect(0, 0, 8, 4))

	a.autoSave(img)
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("autoSave wrote files while disabled: %v", entries)
	}

	first, err := a.saveAutoPNG(img)
	if err != nil {
		t.Fatal(err)
	}
	second, err := a.saveAutoPNG(img)
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatalf("repeated saves collided on %s", first)
	}
	for _, path := range []string{first, second} {
		if filepath.Dir(path) != dir {
			t.Fatalf("saved outside auto-save dir: %s", path)
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := png.DecodeConfig(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Width != 8 || cfg.Height != 4 {
			t.Fatalf("decoded size = %dx%d, want 8x4", cfg.Width, cfg.Height)
		}
	}
}

func TestPinFocusRaisesDirtyAndToastExpires(t *testing.T) {
	bmp, err := fluidui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 120, 80)))
	if err != nil {
		t.Fatal(err)
	}
	c := &pinCanvas{}
	c.setImage(image.NewRGBA(image.Rect(0, 0, 120, 80)), bmp, 120, 80)
	if c.focused || c.windowFocused {
		t.Fatal("a fresh pin must start unfocused")
	}
	c.Update(fluidui.CustomElementContext{}, 0)
	c.setFocused(true)
	if !c.dirty.Load() {
		t.Fatal("focus change must request a repaint")
	}
	c.Update(fluidui.CustomElementContext{}, 0)
	c.setWindowFocused(true)
	if !c.dirty.Load() {
		t.Fatal("window focus change must request a repaint")
	}
	c.Update(fluidui.CustomElementContext{}, 0)
	if c.Update(fluidui.CustomElementContext{}, 0) {
		t.Fatal("an idle focused pin must not keep repainting")
	}

	c.toastUntil = time.Now().Add(40 * time.Millisecond)
	if !c.Update(fluidui.CustomElementContext{}, 0) {
		t.Fatal("an active toast must keep repainting")
	}
	time.Sleep(50 * time.Millisecond)
	if !c.Update(fluidui.CustomElementContext{}, 0) {
		t.Fatal("the frame that removes the toast must repaint")
	}
	if !c.toastUntil.IsZero() {
		t.Fatal("toast did not expire after one second")
	}
	if c.Update(fluidui.CustomElementContext{}, 0) {
		t.Fatal("an expired toast must stop repainting")
	}
}
