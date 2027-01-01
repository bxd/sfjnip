package ui

import (
	"fmt"
	"math"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/window"

	"fluidsnip/internal/capture"
	"fluidsnip/internal/record"
)

// recordBarUI is the small always-on-top status strip shown while recording.
// It reports elapsed time, frame count and the region/fps being captured.
type recordBarUI struct {
	app      *App
	win      *application.WebviewWindow
	timeProp *fluidui.Property[string]
	infoProp *fluidui.Property[string]
	info     string // static part: region size and fps
}

func (a *App) initRecordBar() error {
	b := &recordBarUI{
		app:      a,
		timeProp: fluidui.NewProperty("00:00"),
		infoProp: fluidui.NewProperty(""),
	}
	opts := application.FluidUIWindowOptions{
		Name:           "recordbar",
		Title:          "sfjnip 录制中",
		Frameless:      true,
		AlwaysOnTop:    true,
		DisableResize:  true,
		Hidden:         true,
		BackgroundType: application.BackgroundTypeTransparent,
		Windows:        application.WindowsWindow{HiddenOnTaskbar: true},
		// Exclude the status/hint strip from the recording even if it sits
		// over the captured region.
		ContentProtectionEnabled: true,
		Content: window.Content(func() fluidui.Element {
			return fluidui.FlexRow(
				recDot(),
				fluidui.Text("").BindText(b.timeProp).FontSize(14).Weight(600),
				fluidui.Text("").BindText(b.infoProp).FontSize(12).Muted().Grow(1),
				fluidui.Button("停止").Variant(fluidui.Outline).OnClick(func() { a.stopRecording() }),
				fluidui.Button("取消").Variant(fluidui.Ghost).OnClick(func() { a.cancelRecording() }),
			).Align(fluidui.AlignCenter).Gap(10).Padding(10, 14)
		}),
	}
	b.win = a.app.Window.NewFluidUIWindow(opts)
	b.win.RegisterHook(events.Common.WindowClosing, func(ev *application.WindowEvent) {
		b.win.Hide()
		ev.Cancel()
	})
	a.recBar = b
	return nil
}

// show positions the bar at the top edge of the recording region.
func (b *recordBarUI) show(region capture.Rect) {
	scale := b.app.svc.Capture.Scale()
	if scale <= 0 {
		scale = 1
	}
	const barW, barH = 360, 44
	x := int(math.Round(float64(region.X) / scale))
	y := int(math.Round(float64(region.Y)/scale)) - barH - 6
	if y < 0 {
		// No room above: place below the region instead of on top of it.
		y = int(math.Round(float64(region.Y+region.H)/scale)) + 6
	}
	b.timeProp.Set("00:00")
	b.info = fmt.Sprintf("%d×%d · %dfps", region.W, region.H, b.app.cfg.Record.FPS)
	b.infoProp.Set(b.info)
	b.win.SetBounds(application.Rect{X: x, Y: y, Width: barW, Height: barH})
	// Never take keyboard focus from the application being recorded: the bar
	// is click-only, and the foreground window stays where the user left it.
	if wc := b.app.svc.Window; wc != nil {
		if hwnd := uintptr(b.win.NativeWindow()); hwnd != 0 {
			wc.SetNoActivate(hwnd, true)
		}
		prev := wc.Foreground()
		b.win.Show()
		if prev != 0 {
			wc.RestoreForeground(prev)
		}
		return
	}
	b.win.Show()
}

func (b *recordBarUI) hide() {
	b.win.Hide()
}

// update refreshes the elapsed time and frame count.
func (b *recordBarUI) update(p record.Progress) {
	b.timeProp.Set(fmt.Sprintf("%02d:%02d", int(p.Seconds)/60, int(p.Seconds)%60))
	b.infoProp.Set(fmt.Sprintf("%s · %d 帧", b.info, p.Frames))
}
