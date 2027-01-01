package ui

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/window"

	"fluidsnip/internal/annotate"
	"fluidsnip/internal/capture"
	"fluidsnip/internal/detect"
)

// overlayUI owns the fullscreen capture window. The window has no editor
// stage: selection, region resizing, annotation and output all happen on one
// transparent canvas that shows the frozen desktop.
type overlayUI struct {
	app        *App
	win        *application.WebviewWindow
	ui         *fluidui.UI
	canvas     *captureCanvas
	recordMode bool   // selection starts a recording instead of annotating
	session    uint64 // bumped by begin/closed; a delayed hide only lands on its own session

	// Record flow: the app that had focus before the overlay appeared; the
	// adjust/recording overlay stays click-through and never steals focus.
	prevForeground uintptr
	pollStop       chan struct{}
	pollMu         sync.Mutex
	pollZone       fluidui.Rect // region in canvas-logical coordinates
}

// overlayCanvas is the canvas widget's ID; begin focuses it so keys reach the
// canvas even before the pointer has touched it (full-screen captures).
const overlayCanvas = "overlay-canvas"

type capturePhase int

const (
	phasePick       capturePhase = iota // crosshair, dragging a new region
	phaseAnnotate                       // region fixed on screen, tools active
	phaseRecord                         // record mode: region resizable, waiting for start
	phaseRecording                      // recording active: click-through dimming mask
)

type handleKind int

const (
	handleNone handleKind = iota
	handleTL
	handleT
	handleTR
	handleR
	handleBR
	handleB
	handleBL
	handleL
)

// defaultPalette is the annotation colour set shown in the toolbar.
var defaultPalette = []color.NRGBA{
	{R: 240, G: 55, B: 55, A: 255},
	{R: 255, G: 205, B: 40, A: 255},
	{R: 45, G: 200, B: 100, A: 255},
	{R: 55, G: 130, B: 245, A: 255},
	{R: 255, G: 255, B: 255, A: 255},
	{R: 30, G: 30, B: 35, A: 255},
}

type captureCanvas struct {
	app    *overlayUI
	bounds capture.Rect // virtual screen, physical pixels
	scale  float64      // physical pixels per logical pixel
	full   *image.RGBA
	bitmap *fluidui.Bitmap
	local  map[string]string // local action id -> binding, for tooltips

	phase    capturePhase
	region   image.Rectangle // canvas-local physical pixels
	dragging bool
	originP  image.Point
	currentP image.Point

	handle  handleKind // active resize handle
	resizeX int        // pointer reference while resizing
	resizeY int

	doc         *annotate.Document
	committed   *fluidui.Bitmap
	preview     *fluidui.Bitmap
	previewRect image.Rectangle // area of the base the preview bitmap covers
	redoStack   []annotate.Shape

	tool   annotate.Tool
	color  color.NRGBA
	width  int
	mosaic int
	textPx int
	font   string
	fonts  []string

	// toolbar layout, computed during paint in logical pixels
	toolbarRect fluidui.Rect
	buttons     []toolbarButton
	hover       int // -1 none

	fontOpen   bool
	fontRect   fluidui.Rect
	fontScroll int
	fontRow    int // hovered row, -1 none

	edit  *textDraft
	dirty atomic.Bool

	// renderer is the overlay window's renderer, captured while painting. The
	// canvas uses it to drop the backend's cached textures and retained frames
	// once a capture is closed, so a hidden overlay holds no capture pixels.
	renderer       atomic.Pointer[fluidui.Renderer]
	invalidateNext atomic.Bool
	invalidated    atomic.Int32 // frames rendered since the backend caches were dropped

	// Eraser mode: click or drag over committed annotations to remove them.
	erasing bool

	// Move mode: each committed annotation can be dragged individually.
	moveMode bool
	moveIdx  int            // grabbed shape, -1 none
	moveGrab image.Point    // pointer offset from the shape origin at grab
	moveOrig annotate.Shape // shape as it was at grab

	// Element suggestion in the pick phase (auto-detect).
	suggest     *detect.Element
	moved       bool
	lastSuggest time.Time
}

func (a *App) initOverlay() error {
	o := &overlayUI{app: a}
	c := &captureCanvas{
		app:     o,
		tool:    annotate.ToolRect,
		color:   defaultPalette[0],
		width:   2,
		mosaic:  8,
		hover:   -1,
		fontRow: -1,
	}
	o.canvas = c
	label := "截图画布"
	opts := transparentOptions("overlay", "sfjnip 截图")
	// Keep the overlay (dim veil, region frame, hint bar) out of every screen
	// capture, including the recording frame grabber.
	opts.ContentProtectionEnabled = true
	opts.Content = window.Content(func() fluidui.Element {
		return overlayContent(c, &label)
	}, window.WithView(func(v *window.View) {
		o.ui = v.UI
	}))
	o.win = a.app.Window.NewFluidUIWindow(opts)
	o.win.RegisterHook(events.Common.WindowClosing, func(ev *application.WindowEvent) {
		o.win.Hide()
		ev.Cancel()
	})
	a.overlay = o
	return nil
}

// begin shows the frozen desktop. With fullscreen the whole screen becomes the
// region and the canvas starts in the annotate phase directly. With record
// the confirmed selection starts a recording instead of annotating.
func (o *overlayUI) begin(full *image.RGBA, bounds capture.Rect, scale float64, fullscreen, record bool) {
	if scale <= 0 {
		scale = 1
	}
	o.recordMode = record
	o.session++
	o.stopHandlePoll()
	o.win.SetIgnoreMouseEvents(false)
	if wc := o.app.svc.Window; wc != nil {
		if hwnd := uintptr(o.win.NativeWindow()); hwnd != 0 {
			wc.SetNoActivate(hwnd, false)
		}
		if record {
			o.prevForeground = wc.Foreground()
		} else {
			o.prevForeground = 0
		}
	} else {
		o.prevForeground = 0
	}
	o.canvas.invalidated.Store(0) // a new session owns the renderer again
	bmp, err := fluidui.NewBitmap(full)
	if err != nil {
		o.app.report(err)
		return
	}
	c := o.canvas
	c.full = full
	c.bitmap = bmp
	c.bounds = bounds
	c.scale = scale
	c.local = localBindings(o.app.cfg.LocalHotkeys)
	c.resetEdit()
	c.fontOpen = false
	c.redoStack = nil
	c.preview = nil
	c.previewRect = image.Rectangle{}
	c.committed = nil
	c.doc = nil
	c.phase = phasePick
	c.dragging = false
	c.erasing = false
	c.handle = handleNone
	// Forget any previous selection: a stale region rect would be drawn
	// immediately on reopen, which has no meaning for a fresh capture.
	c.region = image.Rectangle{}
	c.originP = image.Point{}
	c.currentP = image.Point{}
	c.suggest = nil
	c.moved = false
	if c.scale <= 0 {
		c.scale = 1
	}
	c.textPx = int(24 * c.scale)
	if c.mosaic < 2 {
		c.mosaic = int(8 * c.scale)
	}
	c.font = annotate.DefaultFont
	if fullscreen {
		c.region = image.Rect(0, 0, bounds.W, bounds.H)
		c.enterAnnotate()
	}
	o.win.SetBounds(application.Rect{
		X:      int(math.Round(float64(bounds.X) / scale)),
		Y:      int(math.Round(float64(bounds.Y) / scale)),
		Width:  int(math.Round(float64(bounds.W) / scale)),
		Height: int(math.Round(float64(bounds.H) / scale)),
	})
	o.win.Show().Focus()
	if o.ui != nil {
		_ = o.ui.Focus(overlayCanvas)
	}
}

// enterAnnotate crops the region from the frozen desktop and enables tools.
func (c *captureCanvas) enterAnnotate() {
	c.phase = phaseAnnotate
	base := annotate.Crop(c.full, c.region)
	c.doc = &annotate.Document{Base: base}
	c.erasing = false
	c.moveMode = false
	c.moveIdx = -1
	c.rebuild()
}

// enterRecording keeps the overlay on screen as a click-through mask that dims
// everything outside region, while the live desktop inside stays bright.
func (o *overlayUI) enterRecording(region image.Rectangle, rc capture.Rect) {
	c := o.canvas
	c.release() // recording paints no frozen screenshot: drop those buffers now
	c.phase = phaseRecording
	c.region = region
	c.dragging = false
	c.erasing = false
	c.handle = handleNone
	c.dirty.Store(true)
	o.stopHandlePoll()
	o.win.SetIgnoreMouseEvents(true)
	if wc := o.app.svc.Window; wc != nil {
		if hwnd := uintptr(o.win.NativeWindow()); hwnd != 0 {
			wc.SetNoActivate(hwnd, true)
		}
	}
	o.app.beginRecording(rc)
}

// endRecording removes the dimming mask after the recording finishes or is cancelled.
func (o *overlayUI) endRecording() {
	o.closed()
}

// release drops the retained capture buffers so the next GC cycle can
// reclaim them. The overlay window itself stays alive for the next capture;
// begin() re-fills every released field. Without this, each capture session
// pinned ~40 MB (full-screen grab + bitmap copy + annotated crop) forever.
// dirty is set so the window paints its (now empty) canvas once more while
// still visible, which replaces the retained frame that held the bitmaps.
func (c *captureCanvas) release() {
	c.full = nil
	c.bitmap = nil
	c.doc = nil
	c.preview = nil
	c.previewRect = image.Rectangle{}
	c.committed = nil
	c.suggest = nil
	c.dirty.Store(true)
}

// closed hides the overlay and frees its capture buffers. All exit paths
// (copy/save/pin/cancel/record-start) go through this.
func (o *overlayUI) closed() {
	o.session++
	session := o.session
	c := o.canvas
	o.stopHandlePoll()
	if wc := o.app.svc.Window; wc != nil {
		if hwnd := uintptr(o.win.NativeWindow()); hwnd != 0 && o.prevForeground != 0 && wc.Foreground() == hwnd {
			wc.RestoreForeground(o.prevForeground)
		}
	}
	o.prevForeground = 0
	if o.recordMode {
		o.app.clearSessionBinding()
	}
	// Stay click-through while the delayed hide waits for the renderer to
	// drop its caches, so the overlay never blocks the desktop in between.
	o.win.SetIgnoreMouseEvents(true)
	c.release()
	// Have the render thread drop the backend's derived caches (retained
	// frames, uploaded bitmaps, glyph pages) on its next update; it runs on
	// the rendering goroutine, so no other thread touches the renderer.
	c.invalidated.Store(0)
	c.invalidateNext.Store(true)
	c.dirty.Store(true)
	go func() {
		// Wait for the render loop to actually drop the caches and settle the
		// disposal before hiding the window: once hidden it stops ticking.
		// Disposing a texture only queues the graphics command; it is
		// submitted at the end of that frame, and the atlas frees the GPU
		// image in the next frame's BeginFrame. So two rendered frames are
		// needed for the driver memory to actually go away. Polling with a
		// bound handles both the 60 Hz active cadence and a slower idle one.
		deadline := time.Now().Add(600 * time.Millisecond)
		for c.invalidated.Load() < 2 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		application.InvokeSync(func() {
			if o.session == session {
				o.win.Hide()
			}
		})
		// Hand the freed buffers back to the OS promptly: the scavenge would
		// otherwise wait for the next GC cycle. Runs in the background and
		// costs a one-off pause of a few tens of ms while the overlay is
		// already closing — imperceptible. Skip when a new capture has
		// started in the meantime (begin resets the counter): trimming then
		// would page out the live session.
		time.Sleep(1500 * time.Millisecond)
		if c.invalidated.Load() != 2 {
			return
		}
		debug.FreeOSMemory()
		trimWorkingSet()
	}()
}

// trimWorkingSet asks Windows to drop this process's unused resident pages
// now instead of waiting for its lazy idle trimming. Called after a capture
// has been released and the Go heap handed back, so the pages being dropped
// are really free; the OS faults them back in on demand if needed again.
func trimWorkingSet() {
	h, _ := syscall.GetCurrentProcess()
	syscall.NewLazyDLL("kernel32.dll").NewProc("SetProcessWorkingSetSize").
		Call(uintptr(h), ^uintptr(0), ^uintptr(0))
}

// stopHandlePoll ends the record-adjust pointer poll.
func (o *overlayUI) stopHandlePoll() {
	if o.pollStop != nil {
		close(o.pollStop)
		o.pollStop = nil
	}
}

// setPollZone records the current region rect (logical canvas coordinates)
// for the handle-hover poll.
func (o *overlayUI) setPollZone(zone fluidui.Rect) {
	o.pollMu.Lock()
	o.pollZone = zone
	o.pollMu.Unlock()
}

// startHandlePoll keeps the record-adjust overlay click-through to the windows
// behind it except while the pointer is near a resize handle, where the
// overlay takes the pointer again so the region can still be dragged.
func (o *overlayUI) startHandlePoll() {
	o.stopHandlePoll()
	o.win.SetIgnoreMouseEvents(true)
	wc := o.app.svc.Window
	if wc == nil {
		return
	}
	stop := make(chan struct{})
	o.pollStop = stop
	bounds := o.canvas.bounds
	scale := o.canvas.scale
	go func() {
		ticker := time.NewTicker(16 * time.Millisecond)
		defer ticker.Stop()
		interactive := false
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
			}
			cx, cy := wc.CursorPos()
			o.pollMu.Lock()
			zone := o.pollZone
			o.pollMu.Unlock()
			x := float64(cx-bounds.X) / scale
			y := float64(cy-bounds.Y) / scale
			hit := regionHandleAt(zone, x, y) != handleNone
			switch {
			case interactive:
				if !hit && !wc.LeftDown() {
					interactive = false
					o.win.SetIgnoreMouseEvents(true)
				}
			case hit && !wc.LeftDown():
				interactive = true
				o.win.SetIgnoreMouseEvents(false)
			}
		}
	}()
}

// enterRecordAdjust shows the chosen region with resize handles and waits
// for the user to start the recording (toggle hotkey, Enter or double click).
func (c *captureCanvas) enterRecordAdjust() {
	c.phase = phaseRecord
	c.doc = nil
	c.committed = nil
	c.preview = nil
	c.redoStack = nil
	c.dragging = false
	c.handle = handleNone
	o := c.app
	o.setPollZone(c.regionRect())
	if wc := o.app.svc.Window; wc != nil {
		if hwnd := uintptr(o.win.NativeWindow()); hwnd != 0 {
			wc.SetNoActivate(hwnd, true)
		}
		if o.prevForeground != 0 {
			wc.RestoreForeground(o.prevForeground)
		}
	}
	o.startHandlePoll()
	o.app.bindRecordAdjustHotkeys()
	c.dirty.Store(true)
}

// reset drops everything and returns to the pick phase.
func (c *captureCanvas) reset() {
	c.phase = phasePick
	c.dragging = false
	c.erasing = false
	c.handle = handleNone
	c.doc = nil
	c.committed = nil
	c.preview = nil
	c.redoStack = nil
	c.resetEdit()
	c.fontOpen = false
	c.suggest = nil
	c.moved = false
	c.dirty.Store(true)
}

// regionRect returns the region in logical canvas coordinates.
func (c *captureCanvas) regionRect() fluidui.Rect {
	return fluidui.Rect{
		X: float64(c.region.Min.X) / c.scale,
		Y: float64(c.region.Min.Y) / c.scale,
		W: float64(c.region.Dx()) / c.scale,
		H: float64(c.region.Dy()) / c.scale,
	}
}

func (c *captureCanvas) toPhysical(x, y float64) image.Point {
	return image.Point{
		X: int(math.Round(x * c.scale)),
		Y: int(math.Round(y * c.scale)),
	}
}

func (c *captureCanvas) rebuild() {
	if c.doc == nil || len(c.doc.Shapes) == 0 {
		// With no shapes the region already shows exactly the base, which the
		// capture bitmap drawn underneath provides: skip the full-region
		// re-render, copy and texture upload.
		c.committed = nil
		c.preview = nil
		c.previewRect = image.Rectangle{}
		c.dirty.Store(true)
		return
	}
	img, err := annotate.Render(c.doc)
	if err != nil {
		return
	}
	c.committed, _ = fluidui.NewBitmap(img)
	c.preview = nil
	c.previewRect = image.Rectangle{}
	c.dirty.Store(true)
}

// updatePreview renders the shape currently being dragged on top of the
// committed image, cropped to the area the shape touches so a pointer move
// uploads only the shape's box rather than the whole capture.
func (c *captureCanvas) updatePreview(shape *annotate.Shape) {
	if shape == nil || c.doc == nil || c.doc.Base == nil {
		c.preview = nil
		c.previewRect = image.Rectangle{}
		c.dirty.Store(true)
		return
	}
	img, rect := annotate.RenderShape(c.doc.Base, *shape)
	if img == nil {
		c.preview = nil
		c.previewRect = image.Rectangle{}
		c.dirty.Store(true)
		return
	}
	c.preview, _ = fluidui.NewBitmap(img)
	c.previewRect = rect
	c.dirty.Store(true)
}

// finished renders the annotated region at physical resolution.
func (c *captureCanvas) finished() (*image.RGBA, error) {
	return annotate.Render(c.doc)
}

func (c *captureCanvas) Measure(cons fluidui.ElementConstraints) fluidui.ElementSize {
	scale := c.scale
	if scale <= 0 {
		scale = 1
	}
	return measureFill(cons, float64(c.bounds.W)/scale, float64(c.bounds.H)/scale)
}

func (c *captureCanvas) Layout(fluidui.ElementSize) {}

func (c *captureCanvas) Update(fluidui.CustomElementContext, time.Duration) bool {
	if c.invalidateNext.Swap(false) {
		if r := c.renderer.Load(); r != nil {
			r.InvalidateGraphicsResources()
		}
		c.invalidated.Store(1)
		c.dirty.Store(true)
	} else if n := c.invalidated.Load(); n > 0 && n < 2 {
		c.invalidated.Add(1)
	}
	return c.dirty.Swap(false)
}

func (c *captureCanvas) Paint(r *fluidui.Renderer, ctx fluidui.CustomPaintContext) {
	c.renderer.Store(r)
	b := ctx.Bounds
	// Record mode shows the LIVE screen: the window is truly transparent, so
	// skip the frozen desktop snapshot and let the real desktop show through
	// (a still frame would mislead about what is being recorded).
	if !c.app.recordMode {
		if c.bitmap == nil {
			return
		}
		r.DrawBitmap(b, c.bitmap, fluidui.ImageFill, 0)
	}
	if c.phase == phasePick {
		c.paintPick(r, b)
		return
	}
	if c.phase == phaseRecord {
		c.paintRecordAdjust(r, b)
		return
	}
	if c.phase == phaseRecording {
		c.paintRecording(r, b)
		return
	}
	c.paintAnnotate(r, b)
}

func (c *captureCanvas) paintPick(r *fluidui.Renderer, b fluidui.Rect) {
	r.Fill(b, 0, color.NRGBA{R: 0, G: 0, B: 0, A: 110})
	// Element suggestion highlight while hovering. In record mode the live
	// screen shows through, so only the border is drawn — the clipped
	// snapshot piece would flash a frozen image over the moving desktop.
	if c.suggest != nil && !c.dragging {
		sr := c.physRectToLogical(c.suggest.Rect)
		if sr.W > 2 && sr.H > 2 {
			if !c.app.recordMode {
				r.DrawBitmapClipped(b, sr, c.bitmap, fluidui.ImageFill, 0)
			}
			r.Border(sr, 0, 2, suggestColor)
			c.paintSuggestLabel(r, b, sr)
		}
	}
	sel := c.selectionRect()
	if sel.W < 2 || sel.H < 2 {
		return
	}
	// Inside the selection nothing is drawn: screenshot mode cuts the frozen
	// snapshot out of the dim veil, record mode simply lets the live screen
	// show at full brightness through the transparent window.
	if !c.app.recordMode {
		r.DrawBitmapClipped(b, sel, c.bitmap, fluidui.ImageFill, 0)
	}
	r.Border(sel, 0, 2, regionColor)
	w, h := int(math.Round(sel.W*c.scale)), int(math.Round(sel.H*c.scale))
	labelRect := fluidui.Rect{X: sel.X, Y: sel.Y - 26, W: 96, H: 22}
	if labelRect.Y < b.Y+2 {
		labelRect.Y = sel.Y + 4
	}
	r.Fill(labelRect, 4, tooltipBack)
	r.Text(labelRect.Inset(4), fmt.Sprintf("%d x %d", w, h), 12, 500, tooltipText, false)
}

var suggestColor = color.NRGBA{R: 70, G: 230, B: 120, A: 255}

func (c *captureCanvas) paintSuggestLabel(r *fluidui.Renderer, b fluidui.Rect, sr fluidui.Rect) {
	kind := "窗口"
	if c.suggest != nil {
		switch c.suggest.Kind {
		case detect.Text:
			kind = "文字"
		case detect.Graphic:
			kind = "图片"
		case detect.ImageBlock:
			kind = "图片区域"
		case detect.Control:
			kind = "控件"
		}
	}
	labelRect := fluidui.Rect{X: sr.X, Y: sr.Y - 24, W: 110, H: 22}
	if labelRect.Y < b.Y+2 {
		labelRect.Y = sr.Y + 3
	}
	r.Fill(labelRect, 4, tooltipBack)
	r.Text(labelRect.Inset(4), "点击截取"+kind, 12, 500, tooltipText, false)
}

// physRectToLogical converts a physical desktop rect to canvas-logical coords.
func (c *captureCanvas) physRectToLogical(r capture.Rect) fluidui.Rect {
	return fluidui.Rect{
		X: float64(r.X-c.bounds.X) / c.scale,
		Y: float64(r.Y-c.bounds.Y) / c.scale,
		W: float64(r.W) / c.scale,
		H: float64(r.H) / c.scale,
	}
}

var regionColor = color.NRGBA{R: 40, G: 200, B: 255, A: 255}

// paintRecordAdjust draws the resizable recording region with a hint bar.
func (c *captureCanvas) paintRecordAdjust(r *fluidui.Renderer, b fluidui.Rect) {
	r.Fill(b, 0, color.NRGBA{R: 0, G: 0, B: 0, A: 110})
	rect := c.regionRect()
	if rect.W < 2 || rect.H < 2 {
		return
	}
	// The region interior stays undrawn: the live desktop shows through the
	// transparent window at full brightness, exactly what will be recorded.
	r.Border(rect, 0, 2, regionColor)
	c.paintHandles(r, rect)

	w, h := int(math.Round(rect.W*c.scale)), int(math.Round(rect.H*c.scale))
	labelRect := fluidui.Rect{X: rect.X, Y: rect.Y - 26, W: 96, H: 22}
	if labelRect.Y < b.Y+2 {
		labelRect.Y = rect.Y + 4
	}
	r.Fill(labelRect, 4, tooltipBack)
	r.Text(labelRect.Inset(4), fmt.Sprintf("%d x %d", w, h), 12, 500, tooltipText, false)

	hint := fmt.Sprintf("拖动边框调整区域 · %s 开始录制 · %s 取消",
		c.shortcut("record.toggle"), c.shortcut("record.cancel"))
	hintRect := fluidui.Rect{X: rect.X, Y: rect.Y + rect.H + 8, W: 420, H: 24}
	if hintRect.Y+hintRect.H > b.Y+b.H-4 {
		hintRect.Y = rect.Y - 32
	}
	if hintRect.X+hintRect.W > b.X+b.W-4 {
		hintRect.X = b.X + b.W - 4 - hintRect.W
	}
	if hintRect.X < b.X+4 {
		hintRect.X = b.X + 4
	}
	r.Fill(hintRect, 4, tooltipBack)
	r.Text(hintRect.Inset(4), hint, 12, 500, tooltipText, false)
}

// paintRecording dims everything outside the recorded region so the selected
// area stays bright. The overlay window is excluded from capture (content
// protection), so neither this veil nor the recording bar enters the video.
func (c *captureCanvas) paintRecording(r *fluidui.Renderer, b fluidui.Rect) {
	rect := c.regionRect()
	veil := color.NRGBA{R: 0, G: 0, B: 0, A: 120}
	for _, band := range recordingVeilRects(b, rect) {
		if band.W > 0 && band.H > 0 {
			r.Fill(band, 0, veil)
		}
	}
	r.Border(rect, 0, 2, regionColor)
}

// recordingVeilRects returns the four dark bands outside the recorded region.
// The region itself is left undrawn so the live desktop shows at full brightness.
func recordingVeilRects(b, rect fluidui.Rect) [4]fluidui.Rect {
	return [4]fluidui.Rect{
		{X: b.X, Y: b.Y, W: rect.X - b.X, H: b.H},                                      // left
		{X: rect.X + rect.W, Y: b.Y, W: (b.X + b.W) - (rect.X + rect.W), H: b.H},         // right
		{X: rect.X, Y: b.Y, W: rect.W, H: rect.Y - b.Y},                                  // top
		{X: rect.X, Y: rect.Y + rect.H, W: rect.W, H: (b.Y + b.H) - (rect.Y + rect.H)},   // bottom
	}
}

func (c *captureCanvas) paintAnnotate(r *fluidui.Renderer, b fluidui.Rect) {
	rect := c.regionRect()
	if c.committed != nil {
		r.DrawBitmap(rect, c.committed, fluidui.ImageFill, 0)
	}
	if c.preview != nil {
		pr := fluidui.Rect{
			X: rect.X + float64(c.previewRect.Min.X)/c.scale,
			Y: rect.Y + float64(c.previewRect.Min.Y)/c.scale,
			W: float64(c.previewRect.Dx()) / c.scale,
			H: float64(c.previewRect.Dy()) / c.scale,
		}
		r.DrawBitmap(pr, c.preview, fluidui.ImageFill, 0)
	}
	if c.edit != nil {
		c.paintDraft(r, rect)
	}
	r.Border(rect, 0, 2, regionColor)
	c.paintHandles(r, rect)
	c.paintToolbar(r, b)
	if c.fontOpen {
		c.paintFontPanel(r, b)
	}
	if c.hover >= 0 && c.hover < len(c.buttons) {
		c.paintTooltip(r, b)
	}
}

// selectionRect is the region being dragged in the pick phase.
func (c *captureCanvas) selectionRect() fluidui.Rect {
	x0, y0 := math.Min(float64(c.originP.X), float64(c.currentP.X)), math.Min(float64(c.originP.Y), float64(c.currentP.Y))
	x1, y1 := math.Max(float64(c.originP.X), float64(c.currentP.X)), math.Max(float64(c.originP.Y), float64(c.currentP.Y))
	return fluidui.Rect{
		X: x0 / c.scale,
		Y: y0 / c.scale,
		W: (x1 - x0) / c.scale,
		H: (y1 - y0) / c.scale,
	}
}
