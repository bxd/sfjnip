// Package ui builds the FluidUI windows and wires them to the domain modules.
// It depends only on narrow interfaces defined here, never on Win32 details.
package ui

import (
	_ "embed"
	"errors"
	"fmt"
	"image"
	"image/png"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"fluidsnip/internal/actions"
	"fluidsnip/internal/capture"
	"fluidsnip/internal/cliphist"
	"fluidsnip/internal/config"
	"fluidsnip/internal/ffmpeg"
	"fluidsnip/internal/record"
)

//go:embed tray_icon.png
var trayIcon []byte

var errNoCapture = errors.New("还没有可贴图的截图")

// Capturer is the only capture capability the UI uses.
type Capturer interface {
	Bounds() capture.Rect
	Scale() float64
	Capture(capture.Rect) (*image.RGBA, error)
}

// ClipboardWriter is the only clipboard capability the UI uses.
type ClipboardWriter interface {
	WriteImage(image.Image) error
	WriteText(text string) error
}

// HotkeyController is the only hotkey capability the UI uses.
type HotkeyController interface {
	Start(map[actions.ID]string, func(actions.ID)) error
	Reload(map[actions.ID]string) error
	SetSessionBindings(map[string]func()) error
	Stop()
}

// AutoStartService reads and updates the OS "launch at logon" setting.
type AutoStartService interface {
	Enabled() (bool, error)
	Set(bool) error
}

// KeyStateService reports modifier keys currently held, for gestures that check
// modifiers without receiving a key event first.
type KeyStateService interface {
	CtrlAlt() bool
}

// WindowController controls native window properties the recording overlay
// needs to stay out of the way of the windows behind it.
type WindowController interface {
	SetNoActivate(hwnd uintptr, on bool)
	Foreground() uintptr
	RestoreForeground(hwnd uintptr)
	CursorPos() (int, int)
	LeftDown() bool
}

// Services collects the dependencies injected by the composition root.
type Services struct {
	Capture    Capturer
	Clipboard  ClipboardWriter
	Hotkeys    HotkeyController
	ClipReader clipboardReader
	AutoStart  AutoStartService
	KeyState   KeyStateService
	Window     WindowController
	Config     config.Config
}

// clipboardReader is what the clipboard-history listener needs.
type clipboardReader interface {
	ReadText() (string, bool)
	ReadImage() (*image.RGBA, bool)
}

// App owns the tray, the on-demand windows and the session state.
type App struct {
	app      *application.App
	svc      Services
	cfg      config.Config
	overlay  *overlayUI
	pins     *pinManager
	settings *settingsUI
	recBar   *recordBarUI
	vpost    *videoPostUI
	clip     *clipHistUI

	// Lazily-created windows: FluidUI parses the full CJK font set the
	// first time a window is built (~600MB of glyph tables), so tool
	// windows are deferred until first use to keep startup small.
	settingsOnce sync.Once
	recBarOnce   sync.Once
	vpostOnce    sync.Once
	clipOnce     sync.Once

	history *cliphist.Store
	listen  *cliphist.Listener

	recorder *record.Session
	recStop  chan struct{}

	lastImage *image.RGBA
}

// settingsUI returns the settings window, creating it on first use.
func (a *App) settingsUI() *settingsUI {
	a.settingsOnce.Do(func() {
		if err := a.initSettings(); err != nil {
			a.report(err)
		}
	})
	return a.settings
}

// recBarUI returns the recording bar, creating it on first use.
func (a *App) recBarUI() *recordBarUI {
	a.recBarOnce.Do(func() {
		if err := a.initRecordBar(); err != nil {
			a.report(err)
		}
	})
	return a.recBar
}

// vpostUI returns the video editor, creating it on first use.
func (a *App) vpostUI() *videoPostUI {
	a.vpostOnce.Do(func() {
		if err := a.initVideoPost(); err != nil {
			a.report(err)
		}
	})
	return a.vpost
}

// clipUI returns the clipboard-history window, creating it on first use.
func (a *App) clipUI() *clipHistUI {
	a.clipOnce.Do(func() {
		if err := a.initClipHist(); err != nil {
			a.report(err)
		}
	})
	return a.clip
}

// New constructs all windows in hidden state and registers the tray.
func New(app *application.App, svc Services) (*App, error) {
	a := &App{app: app, svc: svc, cfg: svc.Config}

	if err := a.initOverlay(); err != nil {
		return nil, err
	}
	if err := a.initPin(); err != nil {
		return nil, err
	}
	// The clipboard history store must exist before the history window is
	// created: initClipHist registers the OnAdd refresh callback on it.
	if a.cfg.Clipboard.Enabled {
		a.history = cliphist.NewStore(a.cfg.Clipboard.Max)
		listen, err := cliphist.StartListener(a.history, a.svc.ClipReader)
		if err != nil {
			// History stays empty but the app keeps working; log and move on.
			a.report(fmt.Errorf("clipboard listener unavailable: %w", err))
		}
		a.listen = listen
		// Live-refresh callback must be registered at startup, independent
		// of the (deferred) history window; a nil clip means the window has
		// not been created yet and refresh() at show time picks up the list.
		a.history.OnAdd(func(cliphist.Entry) {
			application.InvokeSync(func() {
				if c := a.clip; c != nil {
					c.onAdd()
				}
			})
		})
	}
	// Tool windows are created lazily on first use (see settingsUI etc.);
	// FluidUI parses a full copy of every CJK font face a window needs when
	// the window is built (~50-270MB per window, retained forever by the
	// framework's font cache), so deferring keeps startup memory small.
	a.initTray()
	return a, nil
}

// Run installs global hotkeys; app.Run itself is called by the composition root.
func (a *App) Run() error {
	return a.svc.Hotkeys.Start(a.cfg.Hotkeys, a.HandleAction)
}

// Shutdown removes the keyboard hook and stops background services.
func (a *App) Shutdown() {
	a.svc.Hotkeys.Stop()
	if a.listen != nil {
		a.listen.Stop()
	}
	if a.recorder != nil {
		a.recorder.Cancel()
	}
	if a.vpost != nil {
		a.vpost.thumbGen.Add(1)
		if a.vpost.decoder != nil {
			a.vpost.decoder.close()
			a.vpost.decoder = nil
		}
		if a.vpost.res != nil && a.vpost.res.Temp && a.vpost.res.Path != "" {
			removeTempFileNow(a.vpost.res.Path)
			a.vpost.res.Path = ""
		}
	}
}

// hotkeyUIDebug appends to SFJNIP_HOTKEY_DEBUG; TEMPORARY diagnostics for
// the hotkey-to-UI dispatch chain.
func hotkeyUIDebug(format string, args ...any) {
	path := os.Getenv("SFJNIP_HOTKEY_DEBUG")
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, time.Now().Format("15:04:05.000")+" ui: "+format+"\n", args...)
}

// HandleAction executes a user command from a tray item or a global hotkey.
// Tray clicks arrive on the main thread; hotkey events arrive on the engine's
// dispatcher goroutine. All window work must run on the main thread, so it is
// marshaled here (inline when already on the main thread).
func (a *App) HandleAction(id actions.ID) {
	hotkeyUIDebug("handle: %s enter InvokeSync", id)
	application.InvokeSync(func() {
		hotkeyUIDebug("handle: %s running on main thread", id)
		switch id {
		case actions.CaptureRegion:
			a.StartRegion()
		case actions.CaptureFull:
			a.StartFull()
		case actions.PinLast:
			a.PinLast()
		case actions.ShowSettings:
			a.ShowSettings()
		case actions.RecordRegion:
			a.StartRecordRegion()
		case actions.RecordFull:
			a.StartRecordFull()
		case actions.ShowClipHist:
			a.ShowClipHist()
		case actions.VideoEdit:
			a.OpenVideoEdit()
		}
	})
	hotkeyUIDebug("handle: %s InvokeSync returned", id)
}

// StartRegion captures the desktop and opens the selection overlay.
func (a *App) StartRegion() {
	bounds := a.svc.Capture.Bounds()
	full, err := a.svc.Capture.Capture(bounds)
	if err != nil {
		a.report(err)
		return
	}
	a.overlay.begin(full, bounds, a.svc.Capture.Scale(), false, false)
}

// StartFull captures the entire virtual desktop and annotates in place.
func (a *App) StartFull() {
	bounds := a.svc.Capture.Bounds()
	full, err := a.svc.Capture.Capture(bounds)
	if err != nil {
		a.report(err)
		return
	}
	a.overlay.begin(full, bounds, a.svc.Capture.Scale(), true, false)
}

// StartRecordRegion opens the selection overlay in recording mode.
func (a *App) StartRecordRegion() {
	bounds := a.svc.Capture.Bounds()
	full, err := a.svc.Capture.Capture(bounds)
	if err != nil {
		a.report(err)
		return
	}
	a.overlay.begin(full, bounds, a.svc.Capture.Scale(), false, true)
}

// StartRecordFull starts recording the whole virtual desktop immediately.
func (a *App) StartRecordFull() {
	if a.recorder != nil {
		return
	}
	bounds := a.svc.Capture.Bounds()
	a.beginRecording(capture.Rect{X: bounds.X, Y: bounds.Y, W: bounds.W, H: bounds.H})
}

// beginRecording starts a recording session after the overlay is gone.
func (a *App) beginRecording(region capture.Rect) {
	if a.recorder != nil {
		return
	}
	rc := a.cfg.Record
	session, err := record.Start(a.svc.Capture, record.Params{
		Region:     region,
		FPS:        rc.FPS,
		Format:     rc.Format,
		FFmpeg:     ffmpeg.Resolve(rc.FFmpegPath),
		Audio:      rc.Audio,
		CacheDir:   a.autoSaveDir(),
	})
	if err != nil {
		a.report(err)
		return
	}
	a.recorder = session
	a.recStop = make(chan struct{})
	a.recBarUI().show(region)
	// While recording the toggle stops the session and cancel discards it,
	// from any focused window; both are cleared when the recording ends.
	a.bindSessionHotkeys(map[actions.LocalID]func(){
		actions.LocalRecordToggle: a.stopRecordingFromHotkey,
		actions.LocalRecordCancel: a.cancelRecordingFromHotkey,
	})
	// Watchdog: stop on manual stop — exactly one finalize path per session.
	stopCh := a.recStop
	go func() {
		var res *record.Result
		var err error
		tick := time.NewTicker(250 * time.Millisecond)
		defer tick.Stop()
		stopping := false
		for !stopping {
			select {
			case <-stopCh:
				stopping = true
			case <-tick.C:
				p := session.Progress()
				application.InvokeSync(func() {
					if rb := a.recBar; rb != nil {
						rb.update(p)
					}
				})
			}
		}
		res, err = session.Stop()
		application.InvokeSync(func() { a.finishRecording(res, err) })
	}()
}

// stopRecording finalizes the current recording (cap, bar button or cancel
// all funnel through here).
func (a *App) stopRecording() {
	if a.recStop != nil {
		close(a.recStop)
		a.recStop = nil
	}
}

// cancelRecording aborts the current recording, discarding everything.
func (a *App) cancelRecording() {
	if a.recorder != nil {
		s := a.recorder
		go s.Cancel()
	}
	a.resetRecordingState()
	if rb := a.recBar; rb != nil {
		rb.hide()
	}
	a.endRecordMask()
}

// bindSessionHotkeys installs the given local bindings as temporary global
// hotkeys and clears any earlier ones. Nil or unbound actions are skipped.
func (a *App) bindSessionHotkeys(bindings map[actions.LocalID]func()) {
	if a.svc.Hotkeys == nil {
		return
	}
	raw := make(map[string]func(), len(bindings))
	for id, fn := range bindings {
		bind := strings.TrimSpace(a.cfg.LocalHotkeys[id])
		if bind != "" && fn != nil {
			raw[bind] = fn
		}
	}
	if err := a.svc.Hotkeys.SetSessionBindings(raw); err != nil {
		a.report(err)
	}
}

// bindRecordAdjustHotkeys makes the recording toggle start the recording and
// the cancel key dismiss the region-adjust overlay from anywhere.
func (a *App) bindRecordAdjustHotkeys() {
	a.bindSessionHotkeys(map[actions.LocalID]func(){
		actions.LocalRecordToggle: a.startRecordingFromHotkey,
		actions.LocalRecordCancel: a.cancelRecordingFromHotkey,
	})
}

// startRecordingFromHotkey starts the pending recording from the region
// adjust phase. Runs on the hotkey goroutine.
func (a *App) startRecordingFromHotkey() {
	application.InvokeSync(func() {
		if o := a.overlay; o != nil && o.canvas.phase == phaseRecord {
			o.confirmSelection(o.canvas.region)
		}
	})
}

// stopRecordingFromHotkey finalizes the active recording.
func (a *App) stopRecordingFromHotkey() {
	application.InvokeSync(a.stopRecording)
}

// cancelRecordingFromHotkey cancels either the pending region recording or
// the active one, whichever is in progress.
func (a *App) cancelRecordingFromHotkey() {
	application.InvokeSync(func() {
		if o := a.overlay; o != nil {
			if o.canvas.phase == phaseRecord {
				o.cancel()
				return
			}
			if o.canvas.phase == phaseRecording {
				a.cancelRecording()
				return
			}
		}
		if a.recorder != nil {
			a.cancelRecording()
		}
	})
}

// clearSessionBinding removes the temporary recording hotkeys (no-op when idle).
func (a *App) clearSessionBinding() {
	if a.svc.Hotkeys == nil {
		return
	}
	if err := a.svc.Hotkeys.SetSessionBindings(nil); err != nil {
		a.report(err)
	}
}

// resetRecordingState clears the session so a new recording can start.
func (a *App) resetRecordingState() {
	a.clearSessionBinding()
	if a.recStop != nil {
		close(a.recStop)
		a.recStop = nil
	}
	a.recorder = nil
}

// finishRecording routes the finished recording to the post window or
// straight to the auto-save directory.
func (a *App) finishRecording(res *record.Result, err error) {
	a.resetRecordingState()
	if rb := a.recBar; rb != nil {
		rb.hide()
	}
	a.endRecordMask()
	if err != nil {
		a.report(err)
		return
	}
	if res == nil || res.Cancelled {
		return
	}
	if a.cfg.Record.AutoPost {
		a.vpostUI().show(res)
		return
	}
	if err := a.finalizeRecording(res, ""); err != nil {
		a.report(err)
	}
}

// ffmpegPath resolves the configured / sidecar / PATH ffmpeg.
func (a *App) ffmpegPath() string {
	return ffmpeg.Resolve(a.cfg.Record.FFmpegPath)
}

// ffmpegAvailable reports whether ffmpeg can be used at all.
func (a *App) ffmpegAvailable() bool {
	return a.ffmpegPath() != ""
}

// finalizeRecording moves the produced file into the auto-save directory.
// An empty name generates a timestamped one.
func (a *App) finalizeRecording(res *record.Result, name string) error {
	if res.Path == "" {
		return errors.New("没有可保存的录制文件")
	}
	dir := a.autoSaveDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if name == "" {
		name = fmt.Sprintf("sfjnip-%s.%s", time.Now().Format("20060102-150405"), res.Format)
	}
	target := filepath.Join(dir, name)
	if err := os.Rename(res.Path, target); err != nil {
		// Cross-volume rename fails; fall back to a copy.
		data, rerr := os.ReadFile(res.Path)
		if rerr != nil {
			return rerr
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			return err
		}
		os.Remove(res.Path)
	}
	log.Printf("sfjnip: 录制已保存 %s", target)
	return nil
}

// PinLast pins the most recent finished screenshot, if any.
func (a *App) PinLast() {
	if a.lastImage == nil {
		a.report(errNoCapture)
		return
	}
	a.pins.show(a.lastImage)
}

// ShowSettings opens the settings window.
func (a *App) ShowSettings() {
	a.settingsUI().show()
}

// ShowClipHist opens the clipboard history window.
func (a *App) ShowClipHist() {
	if a.history == nil {
		a.report(errors.New("剪贴板历史未启用，可在设置中开启"))
		return
	}
	a.clipUI().show()
}

// OpenVideoEdit shows a file picker and opens the chosen video in the editor,
// so film-strip editing is not limited to recordings made this session.
func (a *App) OpenVideoEdit() {
	path, err := a.app.Dialog.OpenFile().
		SetTitle("选择要编辑的视频").
		AddFilter("视频文件", "*.mp4;*.mov;*.mkv;*.webm;*.avi;*.m4v;*.gif;*.ts;*.flv").
		CanChooseFiles(true).
		PromptForSingleSelection()
	if err != nil || path == "" {
		return // 用户取消选择
	}
	meta, perr := probeVideo(a.cfg.Record.FFmpegPath, path)
	if perr != nil {
		a.app.Dialog.Error().SetTitle("视频编辑").
			SetMessage("无法打开该视频：" + perr.Error()).Show()
		return
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(path), "."))
	if ext == "" {
		ext = meta.Format
	}
	a.vpostUI().show(&record.Result{
		Path:   path,
		Format: ext,
		Width:  meta.Width,
		Height: meta.Height,
		// Count lets fpsOf derive the frame step for ±1-frame navigation.
		Count:    int(meta.FPS * meta.Duration),
		Duration: meta.Duration,
	})
}

// autoSaveDir resolves the configured directory (or the default).
func (a *App) autoSaveDir() string {
	if a.cfg.AutoSave.Dir != "" {
		return a.cfg.AutoSave.Dir
	}
	return config.DefaultAutoSaveDir()
}

// autoSave writes img into the auto-save directory when enabled.
func (a *App) autoSave(img *image.RGBA) {
	if !a.cfg.AutoSave.Enabled || img == nil {
		return
	}
	if _, err := a.saveAutoPNG(img); err != nil {
		a.report(err)
	}
}

// saveAutoPNG writes img into the auto-save directory regardless of the
// auto-save switch. Ctrl+S uses it to save even when automatic saving is off.
func (a *App) saveAutoPNG(img *image.RGBA) (string, error) {
	if img == nil {
		return "", errors.New("没有可保存的图片")
	}
	dir := a.autoSaveDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	base := fmt.Sprintf("sfjnip-%s", time.Now().Format("20060102-150405"))
	path := filepath.Join(dir, base+".png")
	for i := 2; ; i++ {
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			break
		}
		path = filepath.Join(dir, fmt.Sprintf("%s-%d.png", base, i))
	}
	f, err := os.Create(path)
	if err != nil {
		return "", err
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	log.Printf("sfjnip: 截图已保存 %s", path)
	return path, nil
}

// applyConfig replaces the active config and refreshes everything that reads it.
func (a *App) applyConfig(cfg config.Config) {
	a.cfg = cfg
	if err := a.svc.Hotkeys.Reload(cfg.Hotkeys); err != nil {
		a.report(err)
	}
	if a.history != nil {
		a.history.SetMax(cfg.Clipboard.Max)
	}
}

// remember stores the finished image so PinLast can reuse it.
func (a *App) remember(img *image.RGBA) {
	if img != nil {
		a.lastImage = img
		a.autoSave(img)
	}
}

func (a *App) report(err error) {
	if err != nil {
		log.Printf("sfjnip: %v", err)
	}
}

func (a *App) initTray() {
	menu := a.app.Menu.New()
	menu.Add(actions.CaptureRegion.Label()).OnClick(func(*application.Context) { a.StartRegion() })
	menu.Add(actions.CaptureFull.Label()).OnClick(func(*application.Context) { a.StartFull() })
	menu.Add(actions.RecordRegion.Label()).OnClick(func(*application.Context) { a.StartRecordRegion() })
	menu.Add(actions.RecordFull.Label()).OnClick(func(*application.Context) { a.StartRecordFull() })
	menu.Add(actions.PinLast.Label()).OnClick(func(*application.Context) { a.PinLast() })
	menu.Add(actions.ShowClipHist.Label()).OnClick(func(*application.Context) { a.ShowClipHist() })
	menu.Add(actions.VideoEdit.Label()).OnClick(func(*application.Context) { a.OpenVideoEdit() })
	menu.AddSeparator()
	menu.Add(actions.ShowSettings.Label()).OnClick(func(*application.Context) { a.ShowSettings() })
	menu.AddSeparator()
	menu.Add("退出").OnClick(func(*application.Context) { a.app.Quit() })

	tray := a.app.SystemTray.New()
	tray.SetTooltip("sfjnip")
	tray.SetIcon(trayIcon).SetDarkModeIcon(trayIcon)
	tray.SetMenu(menu)
}

func transparentOptions(name, title string) application.FluidUIWindowOptions {
	return application.FluidUIWindowOptions{
		Name:             name,
		Title:            title,
		Frameless:        true,
		AlwaysOnTop:      true,
		DisableResize:    true,
		Hidden:           true,
		BackgroundType:   application.BackgroundTypeTransparent,
		BackgroundColour: application.NewRGBA(0, 0, 0, 0),
		Windows:          application.WindowsWindow{HiddenOnTaskbar: true},
	}
}

// finishCopy renders the annotation, copies it and closes the overlay.
func (o *overlayUI) finishCopy() {
	img, err := o.canvas.finished()
	if err != nil {
		o.app.report(err)
		return
	}
	if err := o.app.svc.Clipboard.WriteImage(img); err != nil {
		o.app.report(err)
		return
	}
	o.app.remember(img)
	o.closed()
}

// finishSave renders the annotation, asks for a path and saves a PNG.
func (o *overlayUI) finishSave() {
	img, err := o.canvas.finished()
	if err != nil {
		o.app.report(err)
		return
	}
	path, err := o.app.app.Dialog.SaveFile().
		AddFilter("PNG 图片", "*.png").
		AttachToWindow(o.win).
		PromptForSingleSelection()
	if err != nil || path == "" {
		return
	}
	f, err := os.Create(path)
	if err != nil {
		o.app.report(err)
		return
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		o.app.report(err)
		return
	}
	o.app.remember(img)
	o.closed()
}

// finishAutoSave renders the annotation and saves it straight into the
// auto-save directory, even when automatic saving is turned off.
func (o *overlayUI) finishAutoSave() {
	img, err := o.canvas.finished()
	if err != nil {
		o.app.report(err)
		return
	}
	if _, err := o.app.saveAutoPNG(img); err != nil {
		o.app.report(err)
		return
	}
	o.app.lastImage = img
	o.closed()
}

// finishPin renders the annotation and pins it to the screen.
func (o *overlayUI) finishPin() {
	img, err := o.canvas.finished()
	if err != nil {
		o.app.report(err)
		return
	}
	o.app.remember(img)
	o.closed()
	o.app.pins.show(img)
}

// endRecordMask removes the recording dim veil when a recording ends, if one
// was shown (region recordings show it; full-desktop recordings do not).
func (a *App) endRecordMask() {
	if a.overlay != nil && a.overlay.canvas.phase == phaseRecording {
		a.overlay.endRecording()
	}
}

// confirmSelection is called by the overlay when a region is chosen; in
// record mode it keeps the overlay as a dimming mask and starts a recording.
func (o *overlayUI) confirmSelection(region image.Rectangle) {
	if o.recordMode {
		o.enterRecording(region, capture.Rect{
			X: o.canvas.bounds.X + region.Min.X,
			Y: o.canvas.bounds.Y + region.Min.Y,
			W: region.Dx(),
			H: region.Dy(),
		})
		return
	}
	o.closed()
}

// cancel closes the overlay without producing anything.
func (o *overlayUI) cancel() {
	o.closed()
}
