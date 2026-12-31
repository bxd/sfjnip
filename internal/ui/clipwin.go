package ui

import (
	"fmt"
	"image/color"
	"strings"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/window"

	"fluidsnip/internal/cliphist"
)

const (
	clipRowH   = 64.0
	clipRowGap = 6.0
	clipPad    = 10.0
)

// clipHistUI shows the clipboard history for re-copying past content.
type clipHistUI struct {
	app    *App
	win    *application.WebviewWindow
	canvas *clipCanvas
	status *fluidui.Property[string]
}

func (a *App) initClipHist() error {
	s := &clipHistUI{app: a, status: fluidui.NewProperty("")}
	c := &clipCanvas{ui: s, sel: -1}
	s.canvas = c
	opts := application.FluidUIWindowOptions{
		Name:          "cliphist",
		Title:         "sfjnip 剪贴板历史",
		Width:         560,
		Height:        640,
		DisableResize: true,
		Hidden:        true,
		Content: window.Content(func() fluidui.Element {
			return fluidui.FlexColumn(
				fluidui.ScrollArea(
					fluidui.NewCustomElement(c, fluidui.CustomElementOptions{Focusable: true}).Grow(1),
				).Grow(1),
				fluidui.Text("").BindText(s.status).FontSize(12).Muted().Padding(4, 12),
				fluidui.FlexRow(
					fluidui.Button("复制").Variant(fluidui.Outline).OnClick(func() { s.copySel() }),
					fluidui.Button("删除").Variant(fluidui.Ghost).OnClick(func() { s.removeSel() }),
					fluidui.Text("").Grow(1),
					fluidui.Button("清空全部").Variant(fluidui.Ghost).OnClick(func() { s.clearAll() }),
					fluidui.Button("关闭").Variant(fluidui.Ghost).OnClick(func() { s.win.Hide() }),
				).Align(fluidui.AlignCenter).Gap(10).Padding(10, 14),
			).Gap(0)
		}),
	}
	s.win = a.app.Window.NewFluidUIWindow(opts)
	s.win.RegisterHook(events.Common.WindowClosing, func(ev *application.WindowEvent) {
		s.win.Hide()
		ev.Cancel()
	})
	a.clip = s
	return nil
}

// onAdd syncs a newly captured history entry into the list while the window
// is open. Registered once at startup; a nil canvas check is unnecessary
// because onAdd is only reached through the non-nil a.clip guard.
func (s *clipHistUI) onAdd() {
	s.canvas.refresh()
	s.status.Set(fmt.Sprintf("共 %d 条，双击列表项可直接复制", len(s.canvas.entries)))
	s.canvas.invalidate()
}

func (s *clipHistUI) show() {
	s.canvas.refresh()
	s.status.Set(fmt.Sprintf("共 %d 条，双击列表项可直接复制", len(s.canvas.entries)))
	s.win.Show().Focus()
}

func (s *clipHistUI) copySel() {
	e := s.canvas.selected()
	if e == nil {
		s.status.Set("先在列表中选择一项")
		return
	}
	// Remove the entry BEFORE writing: the listener re-captures the copied
	// content as a new entry at the top. If we wrote first, the re-capture
	// would dedup-bump the original entry (no new entry), and the Remove
	// below would erase it entirely.
	removed := *e
	s.app.history.Remove(e.Seq)
	s.canvas.sel = -1
	s.canvas.refresh()
	s.canvas.invalidate()
	var err error
	if removed.Kind == cliphist.Text {
		err = s.app.svc.Clipboard.WriteText(removed.Text)
	} else {
		// Decode the stored PNG on demand: history entries hold compressed
		// bytes, so this is the only moment a full frame exists (~50ms).
		if img := removed.DecodeImage(); img != nil {
			err = s.app.svc.Clipboard.WriteImage(img)
		} else {
			err = fmt.Errorf("图片数据损坏，无法复制")
		}
	}
	if err != nil {
		// Write failed: put the entry back so nothing is lost.
		s.app.history.Add(removed)
		s.canvas.refresh()
		s.canvas.invalidate()
		s.status.Set("复制失败：" + err.Error())
		return
	}
	// Add the copied content ourselves: the top entry must exist right now,
	// regardless of whether/how the listener re-captures it. When the
	// listener does capture the same content, Store.Add dedups it against
	// our entry, so no duplicate is created either way.
	s.app.history.Add(removed)
	s.status.Set("已复制并从列表移除")
}

func (s *clipHistUI) removeSel() {
	e := s.canvas.selected()
	if e == nil {
		return
	}
	s.app.history.Remove(e.Seq)
	s.canvas.refresh()
	s.canvas.invalidate()
}

func (s *clipHistUI) clearAll() {
	s.app.history.Clear()
	s.canvas.refresh()
	s.canvas.invalidate()
}

// clipCanvas renders the history list as one custom element: text entries as
// one-line previews, image entries as thumbnails. Click selects, double
// click copies.
type clipCanvas struct {
	ui      *clipHistUI
	entries []cliphist.Entry
	sel     int
	bitmaps map[uint64]*fluidui.Bitmap
	lastTap time.Time

	dirty atomic.Bool
}

func (c *clipCanvas) refresh() {
	if c.ui.app.history == nil {
		return
	}
	c.entries = c.ui.app.history.List()
	if c.bitmaps == nil {
		c.bitmaps = map[uint64]*fluidui.Bitmap{}
	}
	seen := make(map[uint64]struct{}, len(c.entries))
	for i := range c.entries {
		e := &c.entries[i]
		seen[e.Seq] = struct{}{}
		if e.Kind == cliphist.Image && e.Thumb != nil {
			if _, ok := c.bitmaps[e.Seq]; !ok {
				bmp, _ := fluidui.NewBitmap(e.Thumb)
				c.bitmaps[e.Seq] = bmp
			}
		}
	}
	// Drop thumbnails of entries that were removed or trimmed from history,
	// otherwise their pixels stay pinned for the life of the window.
	for seq := range c.bitmaps {
		if _, ok := seen[seq]; !ok {
			delete(c.bitmaps, seq)
		}
	}
	if c.sel >= len(c.entries) {
		c.sel = -1
	}
	c.dirty.Store(true)
}

func (c *clipCanvas) invalidate() { c.dirty.Store(true) }

func (c *clipCanvas) selected() *cliphist.Entry {
	if c.sel < 0 || c.sel >= len(c.entries) {
		return nil
	}
	return &c.entries[c.sel]
}

func (c *clipCanvas) Measure(cons fluidui.ElementConstraints) fluidui.ElementSize {
	n := len(c.entries)
	h := float64(n)*(clipRowH+clipRowGap) + clipPad
	if n == 0 {
		h = 80
	}
	if cons.AvailableHeight > 0 && h > cons.AvailableHeight {
		h = cons.AvailableHeight
	}
	if h < 80 {
		h = 80
	}
	return fluidui.ElementSize{Width: cons.AvailableWidth, Height: h}
}

func (c *clipCanvas) Layout(fluidui.ElementSize) {}

func (c *clipCanvas) Update(fluidui.CustomElementContext, time.Duration) bool {
	return c.dirty.Swap(false)
}

func (c *clipCanvas) Paint(r *fluidui.Renderer, ctx fluidui.CustomPaintContext) {
	b := ctx.Bounds
	if len(c.entries) == 0 {
		r.Text(b, "剪贴板历史为空（复制任何文本或图片后自动记录）", 13, 400, tooltipText, true)
		return
	}
	y := b.Y + clipPad
	for i := range c.entries {
		if y+clipRowH > b.Y+b.H {
			break
		}
		row := fluidui.Rect{X: b.X + clipPad, Y: y, W: b.W - clipPad*2, H: clipRowH}
		back := tooltipBack
		if i == c.sel {
			back = fluiduiRowSelected
		}
		r.Fill(row, 6, back)
		e := &c.entries[i]
		textColor := tooltipText
		if e.Kind == cliphist.Text {
			first := firstLine(e.Text, 56)
			r.Text(row.Inset(10), first, 13, 400, textColor, false)
			r.Text(fluidui.Rect{X: row.X + 10, Y: row.Y + row.H - 22, W: row.W - 20, H: 18},
				fmt.Sprintf("文本 · %d 字符 · %s", len([]rune(e.Text)), e.Time.Format("15:04")), 11, 400, textColor, true)
		} else {
			if bmp := c.bitmaps[e.Seq]; bmp != nil {
				r.DrawBitmap(fluidui.Rect{X: row.X + 10, Y: row.Y + 4, W: 96, H: row.H - 8}, bmp, fluidui.ImageContain, 2)
			}
			info := fluidui.Rect{X: row.X + 116, Y: row.Y, W: row.W - 126, H: row.H}
			r.Text(info, fmt.Sprintf("图片 %dx%d", e.W, e.H), 13, 400, textColor, false)
			r.Text(fluidui.Rect{X: row.X + 116, Y: row.Y + row.H - 22, W: row.W - 126, H: 18},
				e.Time.Format("15:04"), 11, 400, textColor, true)
		}
		y += clipRowH + clipRowGap
	}
}

func (c *clipCanvas) HandleEvent(ctx fluidui.CustomElementContext, e fluidui.CustomElementEvent) bool {
	if e.Kind != fluidui.CustomPointer {
		return false
	}
	p := e.Pointer
	switch p.Phase {
	case fluidui.PointerPress:
		idx := c.rowAt(p.Y)
		dbl := time.Now().Sub(c.lastTap) < 400*time.Millisecond
		c.lastTap = time.Now()
		c.sel = idx
		c.dirty.Store(true)
		if dbl && idx >= 0 {
			c.ui.copySel()
		}
		return true
	}
	return false
}

func (c *clipCanvas) rowAt(y float64) int {
	top := clipPad
	for i := range c.entries {
		if y >= top && y < top+clipRowH {
			return i
		}
		top += clipRowH + clipRowGap
	}
	return -1
}

// firstLine returns the first non-empty line trimmed to n runes.
func firstLine(s string, n int) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		r := []rune(line)
		if len(r) > n {
			return string(r[:n]) + "…"
		}
		return line
	}
	return "(空文本)"
}

var fluiduiRowSelected = color.NRGBA{R: 70, G: 110, B: 200, A: 120}
