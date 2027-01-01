package ui

import (
	"fmt"
	"image"
	"image/color"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/window"

	"fluidsnip/internal/record"
)

// videoPostUI is the frame-by-frame editor shown after a recording finishes.
type videoPostUI struct {
	app  *App
	win  *application.WebviewWindow
	res  *record.Result
	busy atomic.Bool

	outFormat     string
	formatProp    *fluidui.Property[string]
	formatGroupID string
	encoder    string // libx264 / libx265
	modeProp   *fluidui.Property[string]
	lossless   bool

	// trim / frame-editor state
	startProp  *fluidui.Property[string]
	endProp    *fluidui.Property[string]
	curT       float64
	playing    bool
	decoder    *seqDecoder
	decT       float64 // timestamp of the frame the decoder last delivered
	deletes    []seg
	selA, selB float64
	hasSel     bool
	selAnchor  float64 // pending 设为开始 mark awaiting 设为结束
	hasAnchor  bool
	thumbs     []*postThumb
	thumbGen   atomic.Uint64 // bumped to cancel in-flight thumbnail generation
	stripDirty atomic.Bool
	playProp   *fluidui.Property[string]
	timeProp   *fluidui.Property[string]
	durProp    *fluidui.Property[string]
	selProp    *fluidui.Property[string]

	fpsProp    *fluidui.Property[string]
	widthProp  *fluidui.Property[string]
	qualityCRF int
	crfProp    *fluidui.Property[string]
	statusProp *fluidui.Property[string]

	preview *postPreview
	strip   *postStrip
	ctxT    float64 // frame time of the strip's right-click
}

// stripHint is the idle text shown beside the delete buttons.
const stripHint = "拖动时间轴选择区间，点击跳转"

// strip menu action values.
const (
	menuSetStart = "set-start"
	menuSetEnd   = "set-end"
	menuSelHead  = "sel-head"
	menuSelTail  = "sel-tail"
)

// seg is a half-open time interval [a, b) in seconds.
type seg struct{ a, b float64 }

// postThumb is one filmstrip cell.
type postThumb struct {
	bmp *fluidui.Bitmap
	t   float64
}

// postPreview draws the current frame and drives playback ticking.
type postPreview struct {
	ui          *videoPostUI
	bmp         *fluidui.Bitmap
	dirty       atomic.Bool
	lastElapsed time.Duration
}

func (p *postPreview) setFrame(img *image.RGBA) {
	if img == nil {
		return
	}
	bmp, err := fluidui.NewBitmap(img)
	if err != nil {
		return
	}
	p.bmp = bmp
	p.dirty.Store(true)
}

func (p *postPreview) Measure(fluidui.ElementConstraints) fluidui.ElementSize {
	// Constant intrinsic size: the preview stretches to its flex parent's real
	// width at layout time, and echoing the offered width here would inflate
	// the window's intrinsic sizing and squeeze the parameter panel.
	return fluidui.ElementSize{Width: 320, Height: 300}
}

func (p *postPreview) Layout(fluidui.ElementSize) {}

func (p *postPreview) Update(_ fluidui.CustomElementContext, elapsed time.Duration) bool {
	s := p.ui
	// elapsed is the host's monotonic total time, not a delta; convert it.
	dt := elapsed - p.lastElapsed
	p.lastElapsed = elapsed
	if dt < 0 || dt > 250*time.Millisecond {
		dt = 0 // first tick or a long stall: advance nothing
	}
	if !s.playing {
		return p.dirty.Swap(false)
	}
	s.curT += dt.Seconds()
	end := s.trimEnd()
	if s.curT >= end {
		s.curT = end
		s.stopPlay()
	}
	// Show the newest decoded frame whose timestamp has come up.
	if s.decoder != nil {
		if f, ok := s.decoder.popBefore(s.curT); ok {
			p.setFrame(f.img)
			s.decT = f.t
		}
	} else if s.inMemoryFrames() {
		if img := s.frameFromMemory(s.curT); img != nil {
			p.setFrame(img)
		}
	}
	s.refreshTime()
	s.stripDirty.Store(true)
	return true
}

func (p *postPreview) Paint(r *fluidui.Renderer, ctx fluidui.CustomPaintContext) {
	b := ctx.Bounds
	if p.bmp == nil {
		r.Fill(b, 4, tooltipBack)
		r.Text(b, "预览生成中…", 13, 400, tooltipText, true)
		return
	}
	r.DrawBitmap(b, p.bmp, fluidui.ImageContain, 0)
}

// postStrip is the filmstrip timeline: thumbnails, deleted-range markers,
// drag-to-select, click-to-seek, wheel scrolling and a context menu.
type postStrip struct {
	ui       *videoPostUI
	w        float64
	rect     fluidui.Rect
	scrollX  float64
	dragging bool
	scrub    bool // dragging the playhead cursor
	moved    bool
	dragA    float64
	hoverT   float64
	lastT    float64
}

// thumbCount is how many filmstrip cells cover the recording. They render
// at the source aspect ratio, so the strip is wider than its viewport and
// scrolls horizontally.
const thumbCount = 24

// thumbH is the filmstrip height in logical pixels.
const thumbH = 64

func (t *postStrip) Measure(fluidui.ElementConstraints) fluidui.ElementSize {
	// Constant intrinsic size: the strip stretches to its flex parent at
	// layout time; echoing the offered width would inflate ancestors during
	// intrinsic sizing (the context-menu wrapper offers a finite width there).
	return fluidui.ElementSize{Width: 320, Height: thumbH}
}

func (t *postStrip) Layout(sz fluidui.ElementSize) { t.w = sz.Width }

func (t *postStrip) Update(_ fluidui.CustomElementContext, _ time.Duration) bool {
	changed := t.ui.stripDirty.Swap(false)
	if t.ui.curT != t.lastT {
		changed = true
		t.lastT = t.ui.curT
	}
	// During playback keep the playhead inside the viewport, like a
	// standard editor timeline.
	if t.ui.playing && t.cursorOffscreen() {
		t.followCursor()
		changed = true
	}
	return changed
}

// cellW is one thumb cell's width: strip height at the source aspect.
func (s *videoPostUI) cellW() float64 {
	aspect := 16.0 / 9.0
	if s.res != nil && s.res.Height > 0 && s.res.Width > 0 {
		aspect = float64(s.res.Width) / float64(s.res.Height)
	}
	return thumbH * aspect
}

// contentW is the full scrolled width of the filmstrip.
func (s *videoPostUI) contentW() float64 { return s.cellW() * thumbCount }

var (
	stripDeleteColor = color.NRGBA{R: 220, G: 70, B: 70, A: 120}
	stripSelectColor = color.NRGBA{R: 60, G: 130, B: 235, A: 120}
	stripSelectDark  = color.NRGBA{R: 0, G: 0, B: 0, A: 160}
	stripPlayColor   = color.NRGBA{R: 255, G: 255, B: 255, A: 235}
	stripAnchorColor = color.NRGBA{R: 255, G: 165, B: 40, A: 235}
)

func (t *postStrip) Paint(r *fluidui.Renderer, ctx fluidui.CustomPaintContext) {
	s := t.ui
	b := ctx.Bounds
	t.rect = b
	r.Clip(b, 4, func() {
		r.Fill(b, 4, tooltipBack)
		total := s.trimEnd()
		if total <= 0 {
			return
		}
		cellW := s.cellW()
		for i, th := range s.thumbs {
			x := b.X + float64(i)*cellW - t.scrollX
			if x > b.X+b.W || x+cellW < b.X {
				continue
			}
			r.DrawBitmap(fluidui.Rect{X: x, Y: b.Y, W: cellW, H: b.H}, th.bmp, fluidui.ImageFill, 0)
		}
		if len(s.thumbs) == 0 {
			r.Text(b, "缩略图生成中…", 12, 400, tooltipText, true)
		}
		// Deleted ranges in red, drag selection in blue, playhead in white.
		for _, d := range s.deletes {
			r.Fill(t.rectFor(b, d.a, d.b, total), 0, stripDeleteColor)
		}
		a, bb := s.selA, s.selB
		if t.dragging && t.moved {
			a, bb = t.dragA, t.hoverT
			if a > bb {
				a, bb = bb, a
			}
		}
		if bb > a {
			// A dark veil keeps the selection readable over bright
			// thumbnails; blue edges mark its boundaries.
			rect := t.rectFor(b, a, bb, total)
			r.Fill(rect, 0, stripSelectDark)
			if rect.W > 4 {
				r.Fill(fluidui.Rect{X: rect.X, Y: rect.Y, W: 2, H: rect.H}, 0, stripSelectColor)
				r.Fill(fluidui.Rect{X: rect.X + rect.W - 2, Y: rect.Y, W: 2, H: rect.H}, 0, stripSelectColor)
			}
		}
		x := b.X + s.curT/total*s.contentW() - t.scrollX
		if x >= b.X-8 && x <= b.X+b.W+8 {
			// Playhead cursor: a grip at the top marks the draggable zone.
			r.Fill(fluidui.Rect{X: x - 1, Y: b.Y, W: 2, H: b.H}, 0, stripPlayColor)
			grip := stripPlayColor
			if t.scrub {
				grip = color.NRGBA{R: 255, G: 255, B: 255, A: 255}
			}
			r.Fill(fluidui.Rect{X: x - 7, Y: b.Y, W: 14, H: 14}, 3, grip)
		}
		if s.hasAnchor {
			// Pending 设为开始 mark: orange line awaiting the 设为结束 click.
			ax := b.X + clamp01(s.selAnchor/total)*s.contentW() - t.scrollX
			if ax >= b.X-8 && ax <= b.X+b.W+8 {
				r.Fill(fluidui.Rect{X: ax - 1, Y: b.Y, W: 2, H: b.H}, 0, stripAnchorColor)
				r.Fill(fluidui.Rect{X: ax - 7, Y: b.Y, W: 14, H: 14}, 3, stripAnchorColor)
			}
		}
	})
}

// rectFor maps a time interval onto the scrolled filmstrip.
func (t *postStrip) rectFor(b fluidui.Rect, a, e, total float64) fluidui.Rect {
	x1 := b.X + clamp01(a/total)*t.ui.contentW() - t.scrollX
	x2 := b.X + clamp01(e/total)*t.ui.contentW() - t.scrollX
	return fluidui.Rect{X: x1, Y: b.Y, W: x2 - x1, H: b.H}
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// timeAt converts a viewport-local x to a source timestamp.
func (t *postStrip) timeAt(x float64) float64 {
	s := t.ui
	total := s.trimEnd()
	if total <= 0 || s.contentW() <= 0 {
		return 0
	}
	return clamp01((x+t.scrollX)/s.contentW()) * total
}

func (t *postStrip) HandleEvent(ctx fluidui.CustomElementContext, e fluidui.CustomElementEvent) bool {
	s := t.ui
	switch e.Kind {
	case fluidui.CustomPointer:
		// Pointer input arrives through HandleEvent, not a separate method:
		// e.Pointer carries the phase and element-local position.
		return t.handlePointer(ctx, e.Pointer)
	case fluidui.CustomWheel:
		// Pick whichever axis the gesture actually used: maxF would swallow
		// negative deltas (maxF(-120, 0) == 0), leaving only forward scroll.
		d := e.DeltaX
		if absF(e.DeltaY) > absF(d) {
			d = e.DeltaY
		}
		stripDebugLog("wheel dx=%.1f dy=%.1f d=%.1f scrollX=%.1f -> %.1f", e.DeltaX, e.DeltaY, d, t.scrollX, t.scrollX+d)
		t.scrollX += d
		t.clampScroll()
		s.stripDirty.Store(true)
		return true
	case fluidui.CustomKeyDown:
		switch e.Key {
		case fluidui.KeySpace:
			s.togglePlay()
			return true
		case fluidui.KeyLeft:
			s.stepFrame(-s.frameStep())
			return true
		case fluidui.KeyRight:
			s.stepFrame(s.frameStep())
			return true
		case fluidui.KeyHome:
			s.seekTo(0)
			return true
		case fluidui.KeyEnd:
			s.seekTo(s.trimEnd())
			return true
		}
		return false
	}
	return false
}

func (t *postStrip) clampScroll() {
	s := t.ui
	max := s.contentW() - t.w
	if max < 0 {
		max = 0
	}
	if t.scrollX < 0 {
		t.scrollX = 0
	}
	if t.scrollX > max {
		t.scrollX = max
	}
}

// stripDebugLog appends a line to a temp-side log when SFJNIP_STRIP_DEBUG
// names a file. TEMPORARY diagnostics for pointer delivery; remove once the
// filmstrip interaction is confirmed.
func stripDebugLog(format string, args ...any) {
	path := os.Getenv("SFJNIP_STRIP_DEBUG")
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, format+"\n", args...)
}

func (t *postStrip) handlePointer(ctx fluidui.CustomElementContext, p fluidui.PointerEvent) bool {
	s := t.ui
	stripDebugLog("pointer phase=%s x=%.1f y=%.1f w=%.1f scrub=%v drag=%v", p.Phase, p.X, p.Y, t.w, t.scrub, t.dragging)
	total := s.trimEnd()
	if total <= 0 || t.w <= 0 {
		return false
	}
	switch p.Phase {
	case fluidui.PointerPress:
		if t.nearCursor(p.X, total) {
			// Grab the playhead cursor: scrubbing repositions playback.
			t.scrub = true
			s.seekTo(t.timeAt(p.X))
			return true
		}
		t.dragging = true
		t.moved = false
		t.dragA = t.timeAt(p.X)
		if s.hasAnchor {
			// A fresh drag supersedes a pending 设为开始 mark.
			s.hasAnchor = false
			s.selProp.Set(stripHint)
		}
		return true
	case fluidui.PointerMove:
		if t.scrub {
			t.scrubTo(t.timeAt(p.X))
			return true
		}
		if !t.dragging {
			return false
		}
		t.hoverT = t.timeAt(p.X)
		cur := t.hoverT
		if absF(cur-t.dragA) > total*0.008 {
			t.moved = true
		}
		a, bb := t.dragA, cur
		if a > bb {
			a, bb = bb, a
		}
		s.selA, s.selB = a, bb
		s.selProp.Set(fmt.Sprintf("已选 %.2f – %.2f 秒（%.2f 秒）", a, bb, bb-a))
		s.stripDirty.Store(true)
		return true
	case fluidui.PointerRelease:
		if t.scrub {
			t.scrub = false
			return true
		}
		if !t.dragging {
			return false
		}
		t.dragging = false
		if t.moved {
			s.hasSel = true
		} else {
			s.hasSel = false
			s.selProp.Set(stripHint)
			s.seekTo(t.dragA)
		}
		s.stripDirty.Store(true)
		return true
	case fluidui.PointerCancel:
		t.scrub = false
		t.dragging = false
		s.stripDirty.Store(true)
		return true
	}
	return false
}

// nearCursor reports a press inside the playhead's grab zone.
func (t *postStrip) nearCursor(x, total float64) bool {
	if t.ui.contentW() <= 0 {
		return false
	}
	cx := t.ui.curT/total*t.ui.contentW() - t.scrollX
	return absF(x-cx) <= 9
}

// scrubTo moves the cursor while it is being dragged; seeks are throttled to
// frame granularity so each move does not spawn a fresh decoder.
func (t *postStrip) scrubTo(tt float64) {
	s := t.ui
	if absF(tt-s.curT) < 0.8*s.frameStep() {
		return
	}
	s.seekTo(tt)
}

func absF(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

func (a *App) initVideoPost() error {
	s := &videoPostUI{
		app:        a,
		outFormat:  "mp4",
		formatProp: fluidui.NewProperty("mp4"),
		encoder:    "libx264",
		modeProp:   fluidui.NewProperty("reencode"),
		startProp:  fluidui.NewProperty("0.000"),
		endProp:    fluidui.NewProperty(""),
		playProp:   fluidui.NewProperty("▶"),
		timeProp:   fluidui.NewProperty(""),
		durProp:    fluidui.NewProperty(""),
		selProp:    fluidui.NewProperty(stripHint),
		fpsProp:    fluidui.NewProperty("12"),
		widthProp:  fluidui.NewProperty("800"),
		qualityCRF: 23,
		crfProp:    fluidui.NewProperty("23"),
		statusProp: fluidui.NewProperty(""),
	}
	s.preview = &postPreview{ui: s}
	s.strip = &postStrip{ui: s}
	opts := application.FluidUIWindowOptions{
		Name:          "videopost",
		Title:         "sfjnip 视频编辑",
		Width:         920,
		Height:        620,
		DisableResize: true,
		Hidden:        true,
		Content:       window.Content(s.content),
	}
	s.win = a.app.Window.NewFluidUIWindow(opts)
	s.win.RegisterHook(events.Common.WindowClosing, func(ev *application.WindowEvent) {
		s.closeEditor()
		ev.Cancel()
	})
	a.vpost = s
	return nil
}

// stopPreview halts playback and kills the ffmpeg preview decoder so the
// source file is no longer held open.
func (s *videoPostUI) stopPreview() {
	s.stopPlay()
	if s.decoder != nil {
		s.decoder.close()
		s.decoder = nil
	}
}

// discardTempSource deletes the temporary recording file once this editor no
// longer shows it. Files opened from disk are never removed.
func (s *videoPostUI) discardTempSource() {
	if s.res == nil || !s.res.Temp || s.res.Path == "" {
		return
	}
	path := s.res.Path
	s.res.Path = ""
	removeTempFile(path)
}

// closeEditor stops preview work, hides the window, and removes the
// temporary recording it was showing (files opened from disk stay).
func (s *videoPostUI) closeEditor() {
	s.thumbGen.Add(1)
	s.stopPreview()
	s.discardTempSource()
	s.win.Hide()
}

// removeTempFile deletes a temporary file, retrying briefly while a just
// killed ffmpeg process releases its handle.
func removeTempFile(path string) {
	if path == "" {
		return
	}
	go removeTempFileNow(path)
}

func removeTempFileNow(path string) {
	for i := 0; i < 40; i++ {
		err := os.Remove(path)
		if err == nil || os.IsNotExist(err) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (s *videoPostUI) show(res *record.Result) {
	s.thumbGen.Add(1)
	s.stopPreview()
	s.discardTempSource()
	s.res = res
	s.outFormat = res.Format
	s.curT = 0
	s.decT = 0
	s.preview.lastElapsed = 0
	s.deletes = nil
	s.hasSel = false
	s.thumbs = nil
	s.strip.scrollX = 0
	s.selProp.Set(stripHint)
	s.startProp.Set(fmt3(0))
	s.endProp.Set(fmt3(res.Duration))
	s.statusProp.Set("")
	s.refreshTime()
	s.refreshStats()
	s.refreshPreview()
	s.genThumbs()
	s.win.Show().Focus()
}

// refreshPreview shows the frame at the current position.
func (s *videoPostUI) refreshPreview() {
	if s.inMemoryFrames() {
		if img := s.frameFromMemory(s.curT); img != nil {
			s.preview.setFrame(img)
		}
		return
	}
	s.resetDecoder(s.curT)
}

// resetDecoder restarts sequential decoding just before `from` so the first
// delivered frame is (approximately) the frame at that timestamp.
func (s *videoPostUI) resetDecoder(from float64) {
	if s.decoder != nil {
		s.decoder.close()
		s.decoder = nil
	}
	if from < 0 {
		from = 0
	}
	ff := s.app.ffmpegPath()
	if ff == "" {
		return
	}
	d, err := newDecoder(ff, s.res, from)
	if err != nil {
		return
	}
	s.decoder = d
	s.decT = from
	go func() {
		f, ok := d.waitFrame()
		if !ok {
			return
		}
		application.InvokeSync(func() {
			if s.decoder != d { // superseded by a newer seek
				return
			}
			s.preview.setFrame(f.img)
			s.decT = f.t
			s.refreshTime()
			s.stripDirty.Store(true)
		})
	}()
}

// pullNext displays the exact next frame from the decoder (single stepping).
func (s *videoPostUI) pullNext() {
	d := s.decoder
	if d == nil {
		return
	}
	go func() {
		f, ok := d.waitFrame()
		if !ok {
			return
		}
		application.InvokeSync(func() {
			if s.decoder != d {
				return
			}
			s.preview.setFrame(f.img)
			s.decT = f.t
			s.refreshTime()
			s.stripDirty.Store(true)
		})
	}()
}

func (s *videoPostUI) stopPlay() {
	if s.playing {
		s.playing = false
		s.playProp.Set("▶")
	}
}

func (s *videoPostUI) togglePlay() {
	if s.playing {
		s.stopPlay()
		return
	}
	if !s.inMemoryFrames() {
		if s.app.ffmpegPath() == "" {
			s.statusProp.Set("没有 ffmpeg，无法播放预览")
			return
		}
		if s.decoder == nil || absF(s.decT-s.curT) > 0.05 || s.decT < s.curT {
			s.resetDecoder(s.curT - 0.5*s.frameStep())
		}
	}
	s.playing = true
	s.playProp.Set("⏸")
}

// followCursor scrolls the filmstrip so the playhead stays in view after a
// seek or during playback; without it the cursor lands outside the viewport
// and the user sees no cursor at all.
func (t *postStrip) followCursor() {
	s := t.ui
	total := s.trimEnd()
	if total <= 0 || t.w <= 0 || s.contentW() <= 0 {
		return
	}
	cx := s.curT / total * s.contentW()
	margin := 48.0
	if cx < t.scrollX+margin || cx > t.scrollX+t.w-margin {
		t.scrollX = cx - t.w/2
		t.clampScroll()
		s.stripDirty.Store(true)
	}
}

// cursorOffscreen reports whether the playhead is outside the viewport.
func (t *postStrip) cursorOffscreen() bool {
	s := t.ui
	total := s.trimEnd()
	if total <= 0 || t.w <= 0 || s.contentW() <= 0 {
		return false
	}
	cx := s.curT / total * s.contentW()
	return cx < t.scrollX || cx > t.scrollX+t.w
}

// seekTo jumps to the given timestamp and shows that frame.
func (s *videoPostUI) seekTo(t float64) {
	s.stopPlay()
	start, end := s.trimStart(), s.trimEnd()
	if t < start {
		t = start
	}
	if t > end {
		t = end
	}
	s.curT = t
	s.strip.followCursor()
	if s.inMemoryFrames() {
		s.preview.setFrame(s.frameFromMemory(t))
		s.refreshTime()
		s.stripDirty.Store(true)
		return
	}
	s.resetDecoder(t - 0.5*s.frameStep())
}

// stepFrame moves by one source frame; delta is ±1/fps.
func (s *videoPostUI) stepFrame(delta float64) {
	s.stopPlay()
	target := s.curT + delta
	if target < 0 {
		target = 0
	}
	if end := s.trimEnd(); target > end {
		target = end
	}
	s.curT = target
	s.strip.followCursor()
	if s.inMemoryFrames() {
		s.preview.setFrame(s.frameFromMemory(target))
		s.refreshTime()
		s.stripDirty.Store(true)
		return
	}
	if delta > 0 && s.decoder != nil && absF(s.decT-s.curT+delta) < 0.05 {
		// The decoder sits right at the old position: its next buffered
		// frame is exactly the one we want.
		s.pullNext()
		return
	}
	s.resetDecoder(target - 0.45*s.frameStep())
}

// genThumbs fills the filmstrip in the background, one cell at a time.
func (s *videoPostUI) genThumbs() {
	if s.res == nil {
		return
	}
	res := s.res
	total := res.Duration
	if total <= 0 {
		return
	}
	token := s.thumbGen.Add(1)
	frames := res.Frames
	const cells = thumbCount
	go func() {
		for i := 0; i < cells; i++ {
			if s.thumbGen.Load() != token {
				return
			}
			t := total * (float64(i) + 0.5) / cells
			var img *image.RGBA
			if len(frames) > 0 {
				img = record.ExtractFrameAt(frames, t)
			} else if s.app.ffmpegPath() != "" {
				// Any container ffmpeg can read, not just recordings.
				img = s.extractFrameFile(res.Path, t)
			}
			if s.thumbGen.Load() != token {
				return
			}
			if img == nil {
				continue
			}
			bmp, err := fluidui.NewBitmap(shrinkRGBA(img, 128))
			if err != nil {
				continue
			}
			application.InvokeSync(func() {
				if s.thumbGen.Load() != token {
					return
				}
				s.thumbs = append(s.thumbs, &postThumb{bmp: bmp, t: t})
				sort.Slice(s.thumbs, func(i, j int) bool { return s.thumbs[i].t < s.thumbs[j].t })
				s.stripDirty.Store(true)
			})
		}
	}()
}

// shrinkRGBA box-averages an image down to roughly targetW pixels wide.
func shrinkRGBA(img *image.RGBA, targetW int) *image.RGBA {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	if w <= targetW {
		return img
	}
	dh := h * targetW / w
	out := image.NewRGBA(image.Rect(0, 0, targetW, dh))
	sx := float64(w) / float64(targetW)
	sy := float64(h) / float64(dh)
	for y := 0; y < dh; y++ {
		y0, y1 := int(float64(y)*sy), int(float64(y+1)*sy)
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for x := 0; x < targetW; x++ {
			x0, x1 := int(float64(x)*sx), int(float64(x+1)*sx)
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var rs, gs, bs, n int
			for yy := y0; yy < y1; yy++ {
				for xx := x0; xx < x1; xx++ {
					i := img.PixOffset(xx, yy)
					rs += int(img.Pix[i])
					gs += int(img.Pix[i+1])
					bs += int(img.Pix[i+2])
					n++
				}
			}
			i := out.PixOffset(x, y)
			out.Pix[i], out.Pix[i+1], out.Pix[i+2], out.Pix[i+3] =
				byte(rs/n), byte(gs/n), byte(bs/n), 255
		}
	}
	return out
}

func (s *videoPostUI) refreshTime() {
	s.timeProp.Set(fmtT(s.curT) + " / " + fmtT(s.trimEnd()))
}

// refreshStats updates the kept/removed duration readout.
func (s *videoPostUI) refreshStats() {
	start, end, err := s.trimValues()
	if err != nil {
		return
	}
	keeps := s.keepIntervals(start, end)
	var kept float64
	for _, k := range keeps {
		kept += k.b - k.a
	}
	s.durProp.Set(fmt.Sprintf("保留 %.1f 秒 · 删除 %.1f 秒", kept, (end-start)-kept))
}

// setStartHere / setEndHere clamp the trim points to the playhead.
func (s *videoPostUI) setStartHere() {
	t := s.curT
	if e := s.trimEnd(); t > e-0.2 {
		t = e - 0.2
	}
	s.startProp.Set(fmt3(maxF(t, 0)))
	s.refreshStats()
}

func (s *videoPostUI) setEndHere() {
	t := s.curT
	if st := s.trimStart(); t < st+0.2 {
		t = st + 0.2
	}
	if t > s.res.Duration {
		t = s.res.Duration
	}
	s.endProp.Set(fmt3(t))
	s.refreshStats()
}

func (s *videoPostUI) resetEdit() {
	s.deletes = nil
	s.clearSel()
	s.startProp.Set(fmt3(0))
	s.endProp.Set(fmt3(s.res.Duration))
	s.seekTo(0)
	s.refreshStats()
}

// clearSel drops the current drag selection without touching deletes.
func (s *videoPostUI) clearSel() {
	s.hasSel = false
	s.selA, s.selB = 0, 0
	s.hasAnchor = false
	s.selProp.Set(stripHint)
	s.stripDirty.Store(true)
}

func (s *videoPostUI) deleteSelected() {
	if !s.hasSel || s.selB-s.selA < s.frameStep() {
		s.statusProp.Set("先在时间轴上拖选一段")
		return
	}
	s.deletes = append(s.deletes, seg{s.selA, s.selB})
	sort.Slice(s.deletes, func(i, j int) bool { return s.deletes[i].a < s.deletes[j].a })
	s.hasSel = false
	s.hasAnchor = false
	s.selProp.Set(stripHint)
	s.refreshStats()
	s.stripDirty.Store(true)
}

func (s *videoPostUI) undoDelete() {
	if len(s.deletes) == 0 {
		return
	}
	s.deletes = s.deletes[:len(s.deletes)-1]
	s.refreshStats()
	s.stripDirty.Store(true)
}

// keepIntervals returns [start,end] minus the deleted ranges, clipped,
// sorted and merged.
func (s *videoPostUI) keepIntervals(start, end float64) []seg {
	const minKeep = 0.04
	var ds []seg
	for _, d := range s.deletes {
		a, b := d.a, d.b
		if a < start {
			a = start
		}
		if b > end {
			b = end
		}
		if b > a {
			ds = append(ds, seg{a, b})
		}
	}
	sort.Slice(ds, func(i, j int) bool { return ds[i].a < ds[j].a })
	var keeps []seg
	cur := start
	for _, d := range ds {
		if d.a-cur >= minKeep {
			keeps = append(keeps, seg{cur, d.a})
		}
		if d.b > cur {
			cur = d.b
		}
	}
	if end-cur >= minKeep {
		keeps = append(keeps, seg{cur, end})
	}
	return keeps
}

func (s *videoPostUI) content() fluidui.Element {
	// Left: the editing surface. Right: parameters in a fixed panel.
	left := fluidui.FlexColumn(
		fluidui.NewCustomElement(s.preview, fluidui.CustomElementOptions{Focusable: false}),
		s.playRow(),
		s.stripMenu(),
		s.trimRow(),
		s.deleteRow(),
	).Gap(8).Padding(12, 16, 8, 16).Grow(1)

	body := fluidui.FlexRow(
		left,
		fluidui.NewSeparator(),
		s.rightPanel().Width(fluidui.Px(320)),
	).Grow(1).Gap(0)

	footer := fluidui.FlexRow(
		fluidui.Text("").BindText(s.statusProp).FontSize(12).Muted().Grow(1),
		fluidui.Button("取消并丢弃").Variant(fluidui.Ghost).OnClick(func() {
			s.closeEditor()
		}),
		fluidui.Button("保存到…").Variant(fluidui.Outline).OnClick(func() { s.process(true) }),
		fluidui.Button("保存").Do(func() error { s.process(false); return nil }),
	).Align(fluidui.AlignCenter).Gap(10).Padding(12, 16)

	return fluidui.FlexColumn(body, fluidui.NewSeparator(), footer).Gap(0)
}

// rightPanel builds the fixed-width parameter column of the editor.
func (s *videoPostUI) rightPanel() fluidui.Element {
	return fluidui.FlexColumn(
		sectionTitle("剪辑模式"),
		s.modeSelect(),
		sectionTitle("输出"),
		s.formatSelect(),
		fluidui.FlexRow(
			fluidui.Text("GIF 帧率").FontSize(12).Muted(),
			fluidui.Input().BindValue(s.fpsProp).Width(fluidui.Px(56)),
			fluidui.Text("宽度").FontSize(12).Muted(),
			fluidui.Input().BindValue(s.widthProp).Width(fluidui.Px(64)),
		).Align(fluidui.AlignCenter).Gap(8),
		sectionTitle("编码"),
		fluidui.Text("视频编码器").FontSize(12).Muted(),
		s.encoderSelect(),
		sectionTitle("质量"),
		fluidui.FlexRow(
			fluidui.Text("恒定质量").FontSize(12).Muted(),
			fluidui.Text("").Grow(1),
			fluidui.Text("").BindText(s.crfProp).FontSize(13).Weight(600),
		).Align(fluidui.AlignCenter).Gap(8),
		fluidui.NewSlider(fluidui.SliderProps{
			Value: float64(s.qualityCRF), Min: 14, Max: 50, Step: 1,
			OnChange: func(v float64) {
				s.qualityCRF = int(v)
				s.crfProp.Set(strconv.Itoa(int(v)))
			},
		}),
		fluidui.FlexRow(
			fluidui.Text("更高质量").FontSize(11).Muted(),
			fluidui.Text("").Grow(1),
			fluidui.Text("更小的文件").FontSize(11).Muted(),
		),
	).Gap(6).Padding(12, 4, 12, 16)
}

func (s *videoPostUI) playRow() fluidui.Element {
	return fluidui.FlexRow(
		fluidui.Button("⏮").Variant(fluidui.Ghost).OnClick(func() { s.stepFrame(-s.frameStep()) }),
		fluidui.Button("").BindText(s.playProp).Variant(fluidui.Ghost).OnClick(func() { s.togglePlay() }),
		fluidui.Button("⏭").Variant(fluidui.Ghost).OnClick(func() { s.stepFrame(s.frameStep()) }),
		fluidui.Text("").BindText(s.timeProp).FontSize(12).Muted().Grow(1),
	).Align(fluidui.AlignCenter).Gap(6)
}

func (s *videoPostUI) trimRow() fluidui.Element {
	return fluidui.FlexRow(
		fluidui.Text("开始").FontSize(12).Muted(),
		fluidui.Input().BindValue(s.startProp).Width(fluidui.Px(92)),
		fluidui.Button("|<").Variant(fluidui.Outline).OnClick(func() { s.setStartHere() }),
		fluidui.Text("结束").FontSize(12).Muted(),
		fluidui.Input().BindValue(s.endProp).Width(fluidui.Px(92)),
		fluidui.Button(">|").Variant(fluidui.Outline).OnClick(func() { s.setEndHere() }),
		fluidui.Text("").BindText(s.durProp).FontSize(12).Muted().Grow(1),
		fluidui.Button("↻").Variant(fluidui.Ghost).OnClick(func() { s.resetEdit() }),
	).Align(fluidui.AlignCenter).Gap(8)
}

func (s *videoPostUI) deleteRow() fluidui.Element {
	return fluidui.FlexRow(
		fluidui.Text("").BindText(s.selProp).FontSize(11).Muted().Grow(1),
		fluidui.Button("删除选中段").Variant(fluidui.Outline).OnClick(func() { s.deleteSelected() }),
		fluidui.Button("取消选定").Variant(fluidui.Ghost).OnClick(func() { s.clearSel() }),
		fluidui.Button("撤销删除").Variant(fluidui.Ghost).OnClick(func() { s.undoDelete() }),
	).Align(fluidui.AlignCenter).Gap(8)
}

func (s *videoPostUI) modeSelect() fluidui.Element {
	e := fluidui.NewSelect(fluidui.SelectProps{
		Value: s.modeProp.Get(),
		Options: []fluidui.SelectOption{
			{Value: "reencode", Label: "重新编码（逐帧精确）"},
			{Value: "lossless", Label: "无损（按关键帧剪切）"},
		},
		OnChange: func(v string) { s.lossless = v == "lossless" },
	}).BindValue(s.modeProp).Height(fluidui.Px(36))
	e.Widget.ID = "post-mode-select"
	return e
}

// stripMenu wraps the filmstrip in a context-menu region: a secondary
// click opens the frame actions right where the pointer is.
func (s *videoPostUI) stripMenu() fluidui.Element {
	// The strip cannot sit directly in the context-menu region: a custom
	// element's final bounds are replaced by its intrinsic size whenever its
	// parent is not a flex-kind container, which shrinks the strip to its
	// fallback width. An ordinary flex row in between keeps the placed bounds.
	el := fluidui.NewContextMenu(fluidui.ContextMenuProps{
		Options: []fluidui.SelectOption{
			{Value: menuSetStart, Label: "设为开始"},
			{Value: menuSetEnd, Label: "设为结束"},
			{Value: menuSelHead, Label: "选定到开头"},
			{Value: menuSelTail, Label: "选定到结尾"},
		},
		OnAction: func(v string) { s.stripAction(v) },
	}, fluidui.FlexRow(
		fluidui.NewCustomElement(s.strip, fluidui.CustomElementOptions{Focusable: true}).Grow(1),
	).Gap(0).Grow(1)).Height(fluidui.Px(thumbH))
	// Capture the right-clicked frame when the menu opens at a point.
	el.Widget.OptionsAt = func(x, y float64) []fluidui.SelectOption {
		localX := maxF(0, minF(s.strip.rect.W-1, x-s.strip.rect.X))
		s.ctxT = s.strip.timeAt(localX)
		stripDebugLog("ctx open at=(%.1f,%.1f) rect=%+v localX=%.1f ctxT=%.3f", x, y, s.strip.rect, localX, s.ctxT)
		return el.Widget.Options
	}
	return el
}

// stripAction applies a context-menu choice to the right-clicked frame.
func (s *videoPostUI) stripAction(v string) {
	t := s.ctxT
	stripDebugLog("action=%q ctxT=%.3f", v, t)
	switch v {
	case menuSetStart:
		// 设为开始 marks the selection's first frame; 设为结束 completes
		// the range between the two right-clicked frames.
		s.hasSel = false
		s.selA, s.selB = 0, 0
		s.hasAnchor = true
		s.selAnchor = t
		s.selProp.Set(fmt.Sprintf("起点 %.3f 秒已设：右键终点帧选「设为结束」", t))
	case menuSetEnd:
		if !s.hasAnchor {
			s.selProp.Set("先在起点帧右键选「设为开始」")
			return
		}
		a, bb := s.selAnchor, t
		if a > bb {
			a, bb = bb, a
		}
		s.hasAnchor = false
		s.selA, s.selB = a, bb
		s.hasSel = bb > a
		s.selProp.Set(fmt.Sprintf("已选 %.2f – %.2f 秒（%.2f 秒）", s.selA, s.selB, s.selB-s.selA))
	case menuSelHead:
		s.selA, s.selB = s.trimStart(), t
		s.hasSel = t > s.selA
		s.selProp.Set(fmt.Sprintf("已选 %.2f – %.2f 秒（%.2f 秒）", s.selA, s.selB, s.selB-s.selA))
	case menuSelTail:
		s.selA, s.selB = t, s.trimEnd()
		s.hasSel = s.selB > t
		s.selProp.Set(fmt.Sprintf("已选 %.2f – %.2f 秒（%.2f 秒）", s.selA, s.selB, s.selB-s.selA))
	}
	s.stripDirty.Store(true)
}

func minF(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

// formatSelect renders mp4 / gif as a segmented toggle so the chosen format is
// always visibly highlighted instead of two identical outline buttons.
func (s *videoPostUI) formatSelect() fluidui.Element {
	e := fluidui.NewToggleGroup(fluidui.ToggleGroupProps{
		Options: []fluidui.Choice{
			{Value: "mp4", Text: "mp4"},
			{Value: "gif", Text: "gif"},
		},
		Values:  []string{s.outFormat},
		Variant: fluidui.Outline,
		OnChange: func(values []string) {
			if len(values) == 0 {
				// Clicking the selected segment must not leave the picker empty.
				s.formatProp.Set(s.outFormat)
				return
			}
			s.outFormat = values[0]
			s.statusProp.Set("输出格式：" + s.outFormat)
		},
	}).BindValue(s.formatProp)
	// Keep stable IDs so the group root and its members stay linked after
	// FluidUI's element-ID resolution (placeholder IDs get rewritten).
	old := e.Widget.ID
	e.Widget.ID = "post-format-select"
	for _, child := range e.Children {
		if child.Widget == nil {
			continue
		}
		child.Widget.Group = "post-format-select"
		child.Widget.ID = "post-format-select::" + strings.TrimPrefix(child.Widget.ID, old+"::")
	}
	s.formatGroupID = "post-format-select"
	return e
}

func (s *videoPostUI) encoderSelect() fluidui.Element {
	e := fluidui.NewSelect(fluidui.SelectProps{
		Value: s.encoder,
		Options: []fluidui.SelectOption{
			{Value: "libx264", Label: "H.264 / x264"},
			{Value: "libx265", Label: "H.265 / x265"},
		},
		OnChange: func(v string) { s.encoder = v },
	}).Height(fluidui.Px(36))
	e.Widget.ID = "post-encoder-select"
	return e
}

// sectionTitle renders a bold group heading like the settings pages.
func sectionTitle(title string) fluidui.Element {
	return fluidui.Text(title).FontSize(14).Weight(600).Padding(4, 0)
}

// trimStart/trimEnd parse the trim fields with clamping.
func (s *videoPostUI) trimStart() float64 {
	v, err := strconv.ParseFloat(s.startProp.Get(), 64)
	if err != nil || v < 0 {
		return 0
	}
	return v
}

func (s *videoPostUI) trimEnd() float64 {
	total := 0.0
	if s.res != nil {
		total = s.res.Duration
	}
	v, err := strconv.ParseFloat(s.endProp.Get(), 64)
	if err != nil {
		return total
	}
	if v > total {
		return total
	}
	if v < 0 {
		return 0
	}
	return v
}

// trimValues parses the trim inputs, clamped to the recording duration.
func (s *videoPostUI) trimValues() (start, end float64, err error) {
	start = s.trimStart()
	end = s.trimEnd()
	if end-start < 0.2 {
		return 0, 0, fmt.Errorf("裁剪范围太短")
	}
	return start, end, nil
}

// extractFrameFile dumps one frame of a video file to a PNG via ffmpeg.
func (s *videoPostUI) extractFrameFile(src string, seconds float64) *image.RGBA {
	dir := s.app.autoSaveDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil
	}
	tmp := filepath.Join(dir, fmt.Sprintf("sfjnip-thumb-%d.png", time.Now().UnixNano()))
	defer os.Remove(tmp)
	ff := s.app.ffmpegPath()
	if ff == "" {
		return nil
	}
	cmd := exec.Command(ff, "-y", "-ss", fmt3(seconds),
		"-i", src, "-frames:v", "1", tmp)
	hideExecWindow(cmd)
	if err := cmd.Run(); err != nil {
		return nil
	}
	f, err := os.Open(tmp)
	if err != nil {
		return nil
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		return nil
	}
	if rgba, ok := img.(*image.RGBA); ok {
		return rgba
	}
	b := img.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			r, g, bl, a := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			i := out.PixOffset(x, y)
			out.Pix[i], out.Pix[i+1], out.Pix[i+2], out.Pix[i+3] = byte(r>>8), byte(g>>8), byte(bl>>8), byte(a>>8)
		}
	}
	return out
}

func maxF(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

// fmtT formats seconds as hh:mm:ss.mmm.
func fmtT(t float64) string {
	if t < 0 {
		t = 0
	}
	ms := int(t*1000 + 0.5)
	return fmt.Sprintf("%02d:%02d:%02d.%03d", ms/3600000, (ms/60000)%60, (ms/1000)%60, ms%1000)
}

// fmt3 formats seconds with millisecond precision for ffmpeg arguments.
func fmt3(t float64) string {
	return strconv.FormatFloat(maxF(t, 0), 'f', 3, 64)
}

func (s *videoPostUI) process(askPath bool) {
	if s.busy.Load() || s.res == nil {
		return
	}
	start, end, err := s.trimValues()
	if err != nil {
		s.statusProp.Set(err.Error())
		return
	}
	keeps := s.keepIntervals(start, end)
	if len(keeps) == 0 {
		s.statusProp.Set("没有保留的画面")
		return
	}
	if s.lossless && len(keeps) > 1 {
		s.lossless = false
		s.modeProp.Set("reencode")
		s.statusProp.Set("无损模式不支持中间删除，已改用重新编码")
	}
	fps, _ := strconv.Atoi(s.fpsProp.Get())
	width, _ := strconv.Atoi(s.widthProp.Get())
	if fps < 2 || fps > 30 {
		fps = 12
	}
	if width < 64 {
		width = 800
	}

	s.busy.Store(true)
	s.statusProp.Set("处理中…")
	outExt := s.outFormat

	go func() {
		var outPath string
		var perr error
		switch {
		case s.inMemoryFrames() && s.app.ffmpegPath() == "":
			// No ffmpeg: frame-level GIF re-encode only.
			outPath, perr = s.recordTempFile("gif")
			if perr == nil {
				perr = record.EncodeGIFIntervals(s.res.Frames, segPairs(keeps), fps, width, outPath)
			}
			outExt = "gif"
		case s.outFormat == "mp4" && s.lossless:
			outPath, perr = s.ffmpegCopy(keeps[0])
		case s.outFormat == "mp4":
			outPath, perr = s.ffmpegEncodeSegments(keeps)
		default:
			outPath, perr = s.ffmpegGIFIntervals(keeps, fps, width)
			outExt = "gif"
		}
		if outPath != "" {
			// Whatever stays behind — encode failure, a cancelled save dialog
			// or a failed move — must not linger in the auto-save directory.
			defer os.Remove(outPath)
		}

		application.InvokeSync(func() {
			s.busy.Store(false)
			if perr != nil {
				s.statusProp.Set("处理失败：" + perr.Error())
				return
			}
			if askPath {
				target, err := s.app.app.Dialog.SaveFile().
					AddFilter("文件", "*."+outExt).
					AttachToWindow(s.win).
					PromptForSingleSelection()
				if err != nil || target == "" {
					s.statusProp.Set("已取消保存")
					return
				}
				if err := moveFile(outPath, target); err != nil {
					s.statusProp.Set("保存失败：" + err.Error())
					return
				}
				s.statusProp.Set("已保存：" + target)
				return
			}
			dir := s.app.autoSaveDir()
			name := fmt.Sprintf("sfjnip-%s.%s", time.Now().Format("20060102-150405"), outExt)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				s.statusProp.Set("保存失败：" + err.Error())
				return
			}
			target := filepath.Join(dir, name)
			if err := moveFile(outPath, target); err != nil {
				s.statusProp.Set("保存失败：" + err.Error())
				return
			}
			s.statusProp.Set("已保存：" + target)
		})
	}()
}

// segPairs converts editor intervals for the record package's API.
func segPairs(keeps []seg) [][2]float64 {
	out := make([][2]float64, len(keeps))
	for i, k := range keeps {
		out[i] = [2]float64{k.a, k.b}
	}
	return out
}

// ffmpegCopy trims a single interval without re-encoding (keyframe-aligned).
func (s *videoPostUI) ffmpegCopy(k seg) (string, error) {
	ff := s.app.ffmpegPath()
	if ff == "" {
		return "", fmt.Errorf("找不到 ffmpeg")
	}
	out, err := s.recordTempFile("mp4")
	if err != nil {
		return "", err
	}
	args := []string{"-y",
		"-ss", fmt3(k.a), "-i", s.res.Path,
		"-t", fmt3(k.b - k.a),
		"-c", "copy", "-movflags", "+faststart", out}
	if err := runFFmpegQuiet(ff, args); err != nil {
		os.Remove(out)
		return "", err
	}
	return out, nil
}

// ffmpegEncodeSegments re-encodes every kept interval and concatenates them.
func (s *videoPostUI) ffmpegEncodeSegments(keeps []seg) (string, error) {
	ff := s.app.ffmpegPath()
	if ff == "" {
		return "", fmt.Errorf("找不到 ffmpeg")
	}
	out, err := s.recordTempFile("mp4")
	if err != nil {
		return "", err
	}
	quality := []string{"-crf", strconv.Itoa(s.qualityCRF)}
	var paths []string
	var entries []string
	cleanup := func() {
		for _, p := range paths {
			os.Remove(p)
		}
	}
	defer func() {
		cleanup()
	}()
	for _, k := range keeps {
		p, err := s.recordTempFile("mp4")
		if err != nil {
			os.Remove(out)
			return "", err
		}
		paths = append(paths, p)
		args := []string{"-y",
			"-ss", fmt3(k.a), "-i", s.res.Path,
			"-t", fmt3(k.b - k.a),
			"-c:v", s.encoder, "-preset", "veryfast"}
		args = append(args, quality...)
		args = append(args, "-pix_fmt", "yuv420p", p)
		if err := runFFmpegQuiet(ff, args); err != nil {
			os.Remove(out)
			return "", err
		}
		entries = append(entries, "file '"+filepath.ToSlash(p)+"'")
	}
	list, err := s.recordTempFile("txt")
	if err != nil {
		os.Remove(out)
		return "", err
	}
	defer os.Remove(list)
	if err := os.WriteFile(list, []byte(strings.Join(entries, "\n")), 0o644); err != nil {
		os.Remove(out)
		return "", err
	}
	args := []string{"-y", "-f", "concat", "-safe", "0", "-i", list,
		"-c", "copy", "-movflags", "+faststart", out}
	if err := runFFmpegQuiet(ff, args); err != nil {
		os.Remove(out)
		return "", err
	}
	return out, nil
}

// ffmpegGIFIntervals converts the kept intervals into one optimized GIF.
func (s *videoPostUI) ffmpegGIFIntervals(keeps []seg, fps, width int) (string, error) {
	ff := s.app.ffmpegPath()
	if ff == "" {
		return "", fmt.Errorf("找不到 ffmpeg")
	}
	out, err := s.recordTempFile("gif")
	if err != nil {
		return "", err
	}
	var conds []string
	for _, k := range keeps {
		conds = append(conds, fmt.Sprintf("between(t\\,%s\\,%s)", fmt3(k.a), fmt3(k.b)))
	}
	filter := fmt.Sprintf(
		"select=%s,setpts=N/FRAME_RATE/TB,fps=%d,scale=%d:-2:flags=lanczos,split[s0][s1];[s0]palettegen[p];[s1][p]paletteuse",
		strings.Join(conds, "+"), fps, width)
	args := []string{"-y", "-i", s.res.Path, "-vf", filter, "-loop", "0", out}
	if err := runFFmpegQuiet(ff, args); err != nil {
		os.Remove(out)
		return "", err
	}
	return out, nil
}

// recordTempFile creates a unique in-progress output file inside the
// configured auto-save directory (the recording's cache directory).
func (s *videoPostUI) recordTempFile(ext string) (string, error) {
	dir := s.app.autoSaveDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, "sfjnip-out-*."+ext)
	if err != nil {
		return "", err
	}
	name := f.Name()
	f.Close()
	return name, nil
}

// moveFile relocates a finished file, falling back to a copy.
func moveFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		return err
	}
	os.Remove(src)
	return nil
}

// runFFmpegQuiet runs a synchronous ffmpeg command with no console window.
func runFFmpegQuiet(ff string, args []string) error {
	cmd := exec.Command(ff, args...)
	hideExecWindow(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, lastLine(out))
	}
	return nil
}

func lastLine(b []byte) string {
	s := string(b)
	if len(s) > 200 {
		s = s[len(s)-200:]
	}
	return s
}
