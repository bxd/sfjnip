package ui

import (
	"image/png"
	"os"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/fluidui"

	"fluidsnip/internal/actions"
	"fluidsnip/internal/config"
)

type fakeAutoStart struct{ enabled bool }

func (f *fakeAutoStart) Enabled() (bool, error) { return f.enabled, nil }
func (f *fakeAutoStart) Set(on bool) error      { f.enabled = on; return nil }

// TestSystemSettingsStartup checks the "系统" category's single switch:
// it reflects the OS startup state, and saving pushes the switch value back.
func TestSystemSettingsStartup(t *testing.T) {
	svc := &fakeAutoStart{enabled: true}
	s := &settingsUI{
		app:         &App{svc: Services{AutoStart: svc}, cfg: config.Default()},
		global:      make(map[actions.ID]*fluidui.Property[string]),
		local:       make(map[actions.LocalID]*fluidui.Property[string]),
		status:      fluidui.NewProperty(""),
		selected:    fluidui.NewProperty("系统"),
		fpsProp:     fluidui.NewProperty("15"),
		maxSecProp:  fluidui.NewProperty("60"),
		formatProp:  fluidui.NewProperty("mp4"),
		ffmpegProp:  fluidui.NewProperty(""),
		dirProp:     fluidui.NewProperty(""),
		clipMax:     fluidui.NewProperty("50"),
		startupProp: fluidui.NewProperty(false),
	}
	for _, id := range actions.All {
		s.global[id] = fluidui.NewProperty("")
	}
	for _, id := range actions.AllLocal {
		s.local[id] = fluidui.NewProperty("")
	}
	s.syncFromConfig()
	if !s.startupProp.Get() {
		t.Fatal("startup switch did not load enabled state")
	}

	ui := fluidui.NewUI()
	if err := ui.AddTree(s.systemPanel()); err != nil {
		t.Fatal(err)
	}
	switches := 0
	for _, w := range ui.Inspect() {
		if w.Kind == fluidui.SwitchKind {
			switches++
			if !w.Checked {
				t.Error("startup switch is not checked while startup is enabled")
			}
		}
	}
	if switches != 1 {
		t.Fatalf("system panel has %d switches, want 1", switches)
	}

	s.startupProp.Set(false)
	ui.Flush()
	if err := s.applyStartup(); err != nil {
		t.Fatal(err)
	}
	if svc.enabled {
		t.Error("disabling startup did not propagate to the OS service")
	}

	// Optional: SFJNIP_UI_PREVIEW=path.png renders the full settings window
	// with the "系统" category selected, for visual inspection.
	if out := os.Getenv("SFJNIP_UI_PREVIEW"); out != "" {
		s.selected.Set("系统")
		s.startupProp.Set(true)
		win := fluidui.NewUI()
		r, err := fluidui.NewRenderer(1440, 1320, 2, fluidui.NeutralLight())
		if err != nil {
			t.Fatalf("preview renderer: %v", err)
		}
		defer r.Close()
		win.SetRendererMeasurer(r)
		if err := win.AddTree(s.content()); err != nil {
			t.Fatal(err)
		}
		if err := win.Layout(fluidui.Rect{W: 720, H: 660}); err != nil {
			t.Fatal(err)
		}
		win.StepEffects()
		win.Draw(r)
		f, err := os.Create(out)
		if err != nil {
			t.Fatalf("create preview: %v", err)
		}
		defer f.Close()
		if err := png.Encode(f, r.Image()); err != nil {
			t.Fatalf("encode preview: %v", err)
		}
	}
}
