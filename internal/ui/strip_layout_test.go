package ui

import (
	"image/png"
	"os"
	"strings"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/fluidui"

	"fluidsnip/internal/record"
)

// newPostFixture builds a videoPostUI with just enough state for its layout
// methods to run, plus the recording geometry of a real capture.
func newPostFixture() *videoPostUI {
	s := &videoPostUI{
		res:        &record.Result{Path: "x.mp4", Format: "mp4", Width: 5120, Height: 1440, Duration: 3.875},
		encoder:    "libx264",
		outFormat:  "mp4",
		formatProp: fluidui.NewProperty("mp4"),
		modeProp:   fluidui.NewProperty("reencode"),
		startProp:  fluidui.NewProperty("0.000"),
		endProp:    fluidui.NewProperty("3.875"),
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
	return s
}

// TestEditorRightPanelControls pins the right-hand parameter column: the two
// selects stay at their natural 36px height instead of stretching to fill the
// column, and the mp4/gif toggle group always shows one highlighted choice.
// Set SFJNIP_UI_PREVIEW to a path to dump a rendered PNG of the panel.
func TestEditorRightPanelControls(t *testing.T) {
	s := newPostFixture()
	panel := s.rightPanel().Width(fluidui.Px(320))
	panel.Widget.ID = "test-right-panel"
	ui := fluidui.NewUI()
	ui.ReducedMotion = true // settle selection transitions immediately in headless tests
	var r *fluidui.Renderer
	if out := os.Getenv("SFJNIP_UI_PREVIEW"); out != "" {
		var err error
		r, err = fluidui.NewRenderer(640, 1240, 2, fluidui.NeutralLight())
		if err != nil {
			t.Fatalf("preview renderer: %v", err)
		}
		defer r.Close()
		ui.SetRendererMeasurer(r)
	}
	if err := ui.AddTree(panel); err != nil {
		t.Fatal(err)
	}
	if err := ui.Layout(fluidui.Rect{W: 320, H: 620}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"post-mode-select", "post-encoder-select"} {
		b, ok := ui.Bounds(id)
		if !ok {
			t.Fatalf("select %q not laid out", id)
		}
		if b.H != 36 {
			t.Errorf("select %q height %.1f, want 36 (Grow in a FlexColumn stretches height)", id, b.H)
		}
		if b.W < 250 {
			t.Errorf("select %q width %.1f, want ~288", id, b.W)
		}
	}
	if got, ok := ui.GroupValue(s.formatGroupID); !ok || got != "mp4" {
		t.Errorf("format selection = %q (%v), want mp4", got, ok)
	}
	savePreview := func(path string) {
		ui.StepEffects()
		r.Clear()
		ui.Draw(r)
		fh, err := os.Create(path)
		if err != nil {
			t.Fatalf("create preview: %v", err)
		}
		defer fh.Close()
		if err := png.Encode(fh, r.Image()); err != nil {
			t.Fatalf("encode preview: %v", err)
		}
	}
	if out := os.Getenv("SFJNIP_UI_PREVIEW"); out != "" {
		savePreview(out)
	}
	s.formatProp.Set("gif")
	ui.Flush()
	if got, ok := ui.GroupValue(s.formatGroupID); !ok || got != "gif" {
		t.Errorf("format selection after set = %q (%v), want gif", got, ok)
	}
	if out := os.Getenv("SFJNIP_UI_PREVIEW"); out != "" {
		savePreview(strings.TrimSuffix(out, ".png") + "-gif.png")
	}
}

// TestEditorLayoutAtWindowSize lays out the editor's real component tree and
// pins the three invariants that once regressed:
//
//  1. the filmstrip fills its context-menu wrapper (custom elements inside a
//     ContextMenuKind parent get their bounds replaced by intrinsic size —
//     a flex row in between preserves the placed bounds),
//  2. the wrapper never overflows into the parameter panel,
//  3. the parameter panel keeps its full 320px width (custom elements must
//     report constant intrinsic widths or the window's shrink cascade
//     squeezes the panel).
func TestEditorLayoutAtWindowSize(t *testing.T) {
	s := newPostFixture()

	left := fluidui.FlexColumn(
		fluidui.NewCustomElement(s.preview, fluidui.CustomElementOptions{Focusable: false}),
		s.playRow(),
		func() fluidui.Element {
			e := s.stripMenu()
			e.Widget.ID = "menu"
			return e
		}(),
		s.trimRow(),
		s.deleteRow(),
	).Gap(8).Padding(12, 16, 8, 16).Grow(1)
	right := fluidui.FlexColumn(
		sectionTitle("剪辑模式"),
	).Gap(6).Padding(12, 4, 12, 16)
	right.Widget.ID = "right"
	body := fluidui.FlexRow(
		left,
		fluidui.NewSeparator(),
		right.Width(fluidui.Px(320)),
	).Grow(1).Gap(0)
	footer := fluidui.FlexRow(
		fluidui.Text("").FontSize(12).Muted().Grow(1),
		fluidui.Button("保存").Do(func() error { return nil }),
	).Align(fluidui.AlignCenter).Gap(10).Padding(12, 16)
	root := fluidui.FlexColumn(body, fluidui.NewSeparator(), footer).Gap(0)

	ui := fluidui.NewUI()
	if err := ui.AddTree(root); err != nil {
		t.Fatal(err)
	}
	if err := ui.Layout(fluidui.Rect{W: 920, H: 620}); err != nil {
		t.Fatal(err)
	}

	menu, ok := ui.Bounds("menu")
	if !ok {
		t.Fatal("context-menu wrapper not laid out")
	}
	// 920 - 320 (panel) - 1 (separator) - 32 (column padding) = 567
	if menu.W < 566 || menu.W > 569 || menu.H != thumbH {
		t.Errorf("strip wrapper bounds %+v, want ~567x%d", menu, thumbH)
	}
	if s.strip.w != menu.W {
		t.Errorf("filmstrip width %.1f does not fill its wrapper %.1f", s.strip.w, menu.W)
	}
	panel, ok := ui.Bounds("right")
	if !ok {
		t.Fatal("parameter panel not laid out")
	}
	if panel.W != 320 {
		t.Errorf("parameter panel width %.1f, want 320 (shrink cascade is back)", panel.W)
	}
	if menu.X+menu.W > panel.X {
		t.Errorf("strip overflows into the panel: ends at %.1f, panel starts at %.1f", menu.X+menu.W, panel.X)
	}
}

// TestStripWheelAroundReset drives the reported broken sequence: wheel-scroll
// the filmstrip, reset the edits, then wheel again — scrolling must survive.
//
// Note: headless pointer presses never reach custom elements (verified with a
// minimal probe, press_probe was removed for that reason), so drag-select and
// cursor-scrub interactions can only be validated in the running app.
func TestStripWheelAroundReset(t *testing.T) {
	s := newPostFixture()
	s.app = &App{} // no ffmpeg beside the test binary: decode paths stay no-ops

	left := fluidui.FlexColumn(
		fluidui.NewCustomElement(s.preview, fluidui.CustomElementOptions{Focusable: false}),
		s.playRow(),
		func() fluidui.Element {
			e := s.stripMenu()
			e.Widget.ID = "menu"
			return e
		}(),
		s.trimRow(),
		s.deleteRow(),
	).Gap(8).Padding(12, 16, 8, 16).Grow(1)
	right := fluidui.FlexColumn(sectionTitle("剪辑模式")).Gap(6).Padding(12, 4, 12, 16)
	body := fluidui.FlexRow(left, fluidui.NewSeparator(), right.Width(fluidui.Px(320))).Grow(1).Gap(0)
	root := fluidui.FlexColumn(body, fluidui.NewSeparator(), fluidui.FlexRow(
		fluidui.Text("").Grow(1),
		func() fluidui.Element {
			b := fluidui.Button("↻").Variant(fluidui.Ghost).OnClick(func() { s.resetEdit() })
			b.Widget.ID = "reset"
			return b
		}(),
	).Align(fluidui.AlignCenter).Gap(10).Padding(12, 16)).Gap(0)

	ui := fluidui.NewUI()
	if err := ui.AddTree(root); err != nil {
		t.Fatal(err)
	}
	if err := ui.Layout(fluidui.Rect{W: 920, H: 620}); err != nil {
		t.Fatal(err)
	}

	menu, ok := ui.Bounds("menu")
	if !ok {
		t.Fatal("strip wrapper not laid out")
	}
	cx, cy := menu.X+menu.W*0.4, menu.Y+menu.H/2

	// 1. wheel scrolls the strip
	ui.PointerMove(cx, cy)
	ui.Wheel(cx, cy, 120, 0)
	if s.strip.scrollX <= 0 {
		t.Fatalf("wheel did not scroll the strip (scrollX=%.1f)", s.strip.scrollX)
	}
	before := s.strip.scrollX

	// 2. press the reset button
	s.startProp.Set("1.500") // marker so we can see resetEdit ran
	rb, ok := ui.Bounds("reset")
	if !ok {
		t.Fatal("reset button not laid out")
	}
	bx, by := rb.X+rb.W/2, rb.Y+rb.H/2
	ui.PointerMove(bx, by)
	ui.PointerDown(bx, by)
	ui.PointerUp(bx, by)
	if got := s.startProp.Get(); got != "0.000" {
		t.Logf("note: headless button press did not fire OnClick (start=%q); calling resetEdit directly", got)
		s.resetEdit()
	}

	// 3. resetEdit seeks back to 0 and the strip follows the playhead, so the
	// viewport returns to the start of the timeline.
	if s.strip.scrollX >= before {
		t.Fatalf("reset did not follow the playhead back (scrollX=%.1f, before=%.1f)", s.strip.scrollX, before)
	}

	// 4. wheel again at the same spot scrolls forward once more
	ui.Wheel(cx, cy, 120, 0)
	if s.strip.scrollX <= 0 {
		t.Fatalf("wheel after reset does not scroll (scrollX=%.1f)", s.strip.scrollX)
	}
}

// TestStripContextMenuCaptureAndActions drives the real secondary-click path:
// SecondaryPointerDown -> OptionsAt (viewport coords) -> stripAction, and pins
// the four menu actions' observable state. 选定到开头 regressed once by leaving
// ctxT at ~0, which made sel-head a zero-width veil while sel-tail still lit
// up (its veil reached the clip end regardless of ctxT).
func TestStripContextMenuCaptureAndActions(t *testing.T) {
	s := newPostFixture()
	s.app = &App{}

	left := fluidui.FlexColumn(
		fluidui.NewCustomElement(s.preview, fluidui.CustomElementOptions{Focusable: false}),
		s.playRow(),
		func() fluidui.Element {
			e := s.stripMenu()
			e.Widget.ID = "menu"
			return e
		}(),
		s.trimRow(),
		s.deleteRow(),
	).Gap(8).Padding(12, 16, 8, 16).Grow(1)
	right := fluidui.FlexColumn(sectionTitle("剪辑模式")).Gap(6).Padding(12, 4, 12, 16)
	body := fluidui.FlexRow(left, fluidui.NewSeparator(), right.Width(fluidui.Px(320))).Grow(1).Gap(0)
	root := fluidui.FlexColumn(body).Gap(0)

	ui := fluidui.NewUI()
	if err := ui.AddTree(root); err != nil {
		t.Fatal(err)
	}
	if err := ui.Layout(fluidui.Rect{W: 920, H: 620}); err != nil {
		t.Fatal(err)
	}
	menu, ok := ui.Bounds("menu")
	if !ok {
		t.Fatal("strip wrapper not laid out")
	}

	// Right-click 40% into the strip; the strip starts unscrolled.
	px, py := menu.X+menu.W*0.4, menu.Y+menu.H/2
	s.strip.rect = fluidui.Rect{X: menu.X, Y: menu.Y, W: menu.W, H: menu.H}
	ui.SecondaryPointerDown(px, py)

	total := s.trimEnd()
	wantT := (px - menu.X) / s.contentW() * total
	if absF(s.ctxT-wantT) > total*0.01 {
		t.Fatalf("ctxT=%.3f, want ~%.3f (click x=%.1f strip.rect.X=%.1f)", s.ctxT, wantT, px, s.strip.rect.X)
	}

	// 选定到开头: veil from the trim start to the clicked frame.
	s.stripAction(menuSelHead)
	if !s.hasSel {
		t.Fatalf("sel-head: hasSel=false, want [%.3f,%.3f]", s.trimStart(), s.ctxT)
	}
	if absF(s.selA-s.trimStart()) > 1e-6 || absF(s.selB-s.ctxT) > 1e-6 {
		t.Fatalf("sel-head range [%.3f,%.3f], want [%.3f,%.3f]", s.selA, s.selB, s.trimStart(), s.ctxT)
	}

	// 选定到结尾: veil from the clicked frame to the trim end.
	s.clearSel()
	s.stripAction(menuSelTail)
	if !s.hasSel || absF(s.selA-s.ctxT) > 1e-6 || absF(s.selB-total) > 1e-6 {
		t.Fatalf("sel-tail: hasSel=%v [%.3f,%.3f], want [%.3f,%.3f]", s.hasSel, s.selA, s.selB, s.ctxT, total)
	}

	// 设为开始/设为结束 build the same selection a drag does, in two steps.
	s.clearSel()

	// 设为结束 without a pending start mark must not fabricate a selection.
	s.stripAction(menuSetEnd)
	if s.hasSel || s.hasAnchor {
		t.Fatalf("set-end without set-start fabricated a selection (hasSel=%v anchor=%v)", s.hasSel, s.hasAnchor)
	}

	// set-start marks the anchor; nothing veiled yet.
	s.stripAction(menuSetStart)
	if !s.hasAnchor || absF(s.selAnchor-s.ctxT) > 1e-6 {
		t.Fatalf("set-start: anchor=%.3f want %.3f", s.selAnchor, s.ctxT)
	}
	if s.hasSel {
		t.Fatalf("set-start must not complete the selection itself")
	}

	// A second right-click at another frame, then set-end completes the
	// range — identical state to what a drag selection leaves behind.
	anchorT := s.ctxT
	second := total * 0.7
	s.ctxT = second
	s.stripAction(menuSetEnd)
	if !s.hasSel || s.hasAnchor {
		t.Fatalf("set-end: hasSel=%v anchorPending=%v", s.hasSel, s.hasAnchor)
	}
	if absF(s.selA-anchorT) > 1e-6 || absF(s.selB-second) > 1e-6 {
		t.Fatalf("set-end range [%.3f,%.3f], want [%.3f,%.3f]", s.selA, s.selB, anchorT, second)
	}
}

// TestStripPointerRoutesThroughHandleEvent pins the delivery contract: the
// framework dispatches custom-element pointer input as CustomPointer events
// through HandleEvent; it never calls a separate HandlePointer method. A
// regression to a standalone handler silently kills all strip interaction
// (drag-select, cursor scrub, click-to-seek) while wheel and keys keep
// working, because those arrive through the same HandleEvent.
func TestStripPointerRoutesThroughHandleEvent(t *testing.T) {
	s := newPostFixture()
	s.strip.w = 567
	ctx := fluidui.CustomElementContext{}
	total := s.trimEnd()

	send := func(phase fluidui.PointerPhase, x float64) {
		s.strip.HandleEvent(ctx, fluidui.CustomElementEvent{
			Kind:    fluidui.CustomPointer,
			Pointer: fluidui.PointerEvent{Phase: phase, X: x, Y: 32},
		})
	}
	send(fluidui.PointerPress, 100)
	send(fluidui.PointerMove, 300)
	send(fluidui.PointerRelease, 300)
	if !s.hasSel || s.selB <= s.selA {
		t.Fatalf("drag selection did not register via HandleEvent (hasSel=%v a=%.2f b=%.2f)", s.hasSel, s.selA, s.selB)
	}
	want := 300 / s.contentW() * total
	if absF(s.selB-want) > total*0.01 {
		t.Fatalf("selection end %.3f, want %.3f", s.selB, want)
	}

	// The clear-selection button path clears it again.
	s.clearSel()
	if s.hasSel || s.selA != 0 || s.selB != 0 {
		t.Fatalf("clearSel did not reset the selection")
	}

	// Wheel still flows through the same HandleEvent.
	s.strip.HandleEvent(ctx, fluidui.CustomElementEvent{Kind: fluidui.CustomWheel, DeltaY: -40})
	if s.strip.scrollX != 0 {
		t.Fatalf("negative wheel delta moved scrollX to %.1f, want clamped 0", s.strip.scrollX)
	}
}
