package ui

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/window"

	"fluidsnip/internal/actions"
	"fluidsnip/internal/config"
	"fluidsnip/internal/hotkey"
)

// settingsUI is the two-column settings window: categories on the left, the
// chosen category's sections (tabbed, per project convention) on the right.
type settingsUI struct {
	app      *App
	win      *application.WebviewWindow
	global   map[actions.ID]*fluidui.Property[string]
	local    map[actions.LocalID]*fluidui.Property[string]
	status   *fluidui.Property[string]
	selected *fluidui.Property[string]

	// Recording.
	fpsProp    *fluidui.Property[string]
	maxSecProp *fluidui.Property[string]
	formatProp *fluidui.Property[string]
	autoPost   bool
	recAudio   bool
	ffmpegProp *fluidui.Property[string]

	// Auto save.
	autoSaveOn bool
	dirProp    *fluidui.Property[string]

	// Clipboard history.
	clipOn  bool
	clipMax *fluidui.Property[string]

	// System.
	startupProp *fluidui.Property[bool]
}

// categories lists the left column.
var categories = []string{"热键", "录制", "保存", "剪贴板", "系统"}

func (a *App) initSettings() error {
	s := &settingsUI{
		app:        a,
		global:     make(map[actions.ID]*fluidui.Property[string]),
		local:      make(map[actions.LocalID]*fluidui.Property[string]),
		status:     fluidui.NewProperty(""),
		selected:   fluidui.NewProperty(categories[0]),
		fpsProp:    fluidui.NewProperty("15"),
		maxSecProp: fluidui.NewProperty("60"),
		formatProp: fluidui.NewProperty("mp4"),
		autoPost:   true,
		ffmpegProp: fluidui.NewProperty(""),
		autoSaveOn: true,
		dirProp:    fluidui.NewProperty(""),
		clipOn:      true,
		clipMax:     fluidui.NewProperty("50"),
		startupProp: fluidui.NewProperty(false),
	}
	s.syncFromConfig()
	for _, id := range actions.All {
		s.global[id] = fluidui.NewProperty(a.cfg.Hotkeys[id])
	}
	for _, id := range actions.AllLocal {
		s.local[id] = fluidui.NewProperty(a.cfg.LocalHotkeys[id])
	}
	opts := application.FluidUIWindowOptions{
		Name:          "settings",
		Title:         "sfjnip 设置",
		Width:         720,
		Height:        660,
		DisableResize: true,
		Hidden:        true,
		Content:       window.Content(s.content),
	}
	s.win = a.app.Window.NewFluidUIWindow(opts)
	s.win.RegisterHook(events.Common.WindowClosing, func(ev *application.WindowEvent) {
		s.win.Hide()
		ev.Cancel()
	})
	a.settings = s
	return nil
}

// syncFromConfig copies the current config into the editable properties.
func (s *settingsUI) syncFromConfig() {
	cfg := s.app.cfg
	for _, id := range actions.All {
		if s.global[id] != nil {
			s.global[id].Set(cfg.Hotkeys[id])
		}
	}
	for _, id := range actions.AllLocal {
		if s.local[id] != nil {
			s.local[id].Set(cfg.LocalHotkeys[id])
		}
	}
	s.fpsProp.Set(strconv.Itoa(cfg.Record.FPS))
	s.maxSecProp.Set(strconv.Itoa(cfg.Record.MaxSeconds))
	s.formatProp.Set(cfg.Record.Format)
	s.autoPost = cfg.Record.AutoPost
	s.recAudio = cfg.Record.Audio
	s.ffmpegProp.Set(cfg.Record.FFmpegPath)
	s.autoSaveOn = cfg.AutoSave.Enabled
	s.dirProp.Set(cfg.AutoSave.Dir)
	s.clipOn = cfg.Clipboard.Enabled
	s.clipMax.Set(strconv.Itoa(cfg.Clipboard.Max))
	if s.app.svc.AutoStart != nil {
		on, err := s.app.svc.AutoStart.Enabled()
		if err != nil {
			s.app.report(fmt.Errorf("读取随系统启动状态失败: %w", err))
		} else {
			s.startupProp.Set(on)
		}
	}
	s.status.Set("")
}

func (s *settingsUI) show() {
	s.syncFromConfig()
	s.win.Show().Focus()
}

func (s *settingsUI) content() fluidui.Element {
	catButtons := make([]fluidui.Element, 0, len(categories)+1)
	catButtons = append(catButtons,
		fluidui.Text("设置").FontSize(15).Weight(600).Padding(14, 8))
	for _, name := range categories {
		catButtons = append(catButtons, s.categoryButton(name))
	}
	left := fluidui.FlexColumn(catButtons...).Width(fluidui.Px(148)).Gap(2).Padding(10, 0)

	// One scrollable right column holding every category's panel; each panel
	// is visible only while selected.
	panels := make([]fluidui.Element, 0, len(categories))
	panels = append(panels, s.panel("热键", s.hotkeyPanel()))
	panels = append(panels, s.panel("录制", s.recordPanel()))
	panels = append(panels, s.panel("保存", s.savePanel()))
	panels = append(panels, s.panel("剪贴板", s.clipPanel()))
	panels = append(panels, s.panel("系统", s.systemPanel()))

	right := fluidui.FlexColumn(panels...).Gap(6).Padding(16, 24, 16, 8)

	body := fluidui.FlexRow(
		left,
		fluidui.NewSeparator(),
		fluidui.ScrollArea(right).Grow(1),
	).Grow(1).Gap(0)

	footer := fluidui.FlexRow(
		fluidui.Text("").BindText(s.status).FontSize(12).Muted().Grow(1),
		fluidui.Button("恢复热键默认").Variant(fluidui.Outline).OnClick(func() {
			def := config.Default()
			for id, prop := range s.global {
				prop.Set(def.Hotkeys[id])
			}
			for id, prop := range s.local {
				prop.Set(def.LocalHotkeys[id])
			}
			s.status.Set("热键已恢复默认，点保存生效")
		}),
		fluidui.Button("关闭").Variant(fluidui.Ghost).OnClick(func() { s.win.Hide() }),
		fluidui.Button("保存").Do(s.save),
	).Align(fluidui.AlignCenter).Gap(8).Padding(12, 16)

	return fluidui.FlexColumn(body, fluidui.NewSeparator(), footer).Gap(0)
}

// panel wraps one category's content with visibility binding.
func (s *settingsUI) panel(name string, content fluidui.Element) fluidui.Element {
	visible := fluidui.Computed(s.selected, func(sel string) bool { return sel == name })
	return fluidui.FlexColumn(content).Grow(1).BindVisible(visible)
}

func (s *settingsUI) categoryButton(name string) fluidui.Element {
	return fluidui.Button(name).Variant(fluidui.Ghost).OnClick(func() { s.selected.Set(name) })
}

// hotkeyPanel keeps the established tab layout: global / local tabs.
func (s *settingsUI) hotkeyPanel() fluidui.Element {
	return fluidui.FlexColumn(
		fluidui.NewTabs(fluidui.TabsProps{
			Items: []fluidui.TabItem{
				{Value: "global", Text: "全局热键", Children: []fluidui.Element{
					fluidui.Text("系统全局触发，任何应用获得焦点时均可使用").FontSize(11).Muted(),
					s.globalRows(),
				}},
				{Value: "local", Text: "局部热键", Children: []fluidui.Element{
					fluidui.Text("截图标注画面（选区与工具栏）下可用").FontSize(11).Muted(),
					s.localRows(),
				}},
			},
		}),
	).Grow(1)
}

func (s *settingsUI) recordPanel() fluidui.Element {
	return fluidui.FlexColumn(
		s.groupTitle("录制参数"),
		s.fieldRow("帧率 FPS", fluidui.Input().BindValue(s.fpsProp).Width(fluidui.Px(90)), "5–30，越高越流畅、文件越大"),
		s.fieldRow("时长上限（秒）", fluidui.Input().BindValue(s.maxSecProp).Width(fluidui.Px(90)), "5–300"),
		s.fieldRow("默认格式", s.formatSelect(), "MP4 需要 ffmpeg 随程序提供"),
		s.fieldRow("系统声音", fluidui.NewSwitch(fluidui.SwitchProps{
			Checked:  s.recAudio,
			OnChange: func(on bool) { s.recAudio = on },
		}), "MP4 录制包含系统声音（GIF 无声）"),
		s.groupTitle("录制完成"),
		fluidui.NewSwitch(fluidui.SwitchProps{
			Checked:  s.autoPost,
			OnChange: func(on bool) { s.autoPost = on },
		}),
		s.groupTitle("ffmpeg"),
		s.fieldRow("ffmpeg 路径", fluidui.Input().BindValue(s.ffmpegProp).Width(fluidui.Px(300)),
			"留空则使用程序同目录的 ffmpeg.exe"),
		fluidui.Button("浏览…").Variant(fluidui.Outline).OnClick(func() { s.browseFFmpeg() }),
	).Gap(8)
}

func (s *settingsUI) savePanel() fluidui.Element {
	return fluidui.FlexColumn(
		s.groupTitle("自动保存"),
		fluidui.NewSwitch(fluidui.SwitchProps{
			Checked:  s.autoSaveOn,
			OnChange: func(on bool) { s.autoSaveOn = on },
		}),
		s.fieldRow("保存目录", fluidui.Input().BindValue(s.dirProp).Width(fluidui.Px(300)),
			"留空使用 图片\\sfjnip"),
		fluidui.Button("浏览…").Variant(fluidui.Outline).OnClick(func() { s.browseDir() }),
	).Gap(8)
}

func (s *settingsUI) clipPanel() fluidui.Element {
	return fluidui.FlexColumn(
		s.groupTitle("剪贴板历史"),
		fluidui.NewSwitch(fluidui.SwitchProps{
			Checked:  s.clipOn,
			OnChange: func(on bool) { s.clipOn = on },
		}),
		s.fieldRow("保留条数", fluidui.Input().BindValue(s.clipMax).Width(fluidui.Px(90)), "5–500"),
		fluidui.Text("历史仅保存在内存中，退出程序即清空").FontSize(11).Muted(),
	).Gap(8)
}

func (s *settingsUI) systemPanel() fluidui.Element {
	return fluidui.FlexColumn(
		s.fieldRow("随系统启动", fluidui.NewSwitch(fluidui.SwitchProps{
			Checked: s.startupProp.Get(),
		}).BindChecked(s.startupProp), "登录 Windows 后自动启动 sfjnip"),
	).Gap(8)
}

func (s *settingsUI) groupTitle(title string) fluidui.Element {
	return fluidui.Text(title).FontSize(14).Weight(600).Padding(6, 0)
}

func (s *settingsUI) fieldRow(label string, input fluidui.Element, hint string) fluidui.Element {
	return fluidui.FlexRow(
		fluidui.FlexColumn(
			fluidui.Text(label).FontSize(13).Weight(500),
			fluidui.Text(hint).FontSize(11).Muted(),
		).Gap(1).Grow(1),
		input,
	).Align(fluidui.AlignCenter).Gap(16)
}

// formatSelect shows the chosen recording format as a highlighted segment.
func (s *settingsUI) formatSelect() fluidui.Element {
	return fluidui.NewToggleGroup(fluidui.ToggleGroupProps{
		Options: []fluidui.Choice{
			{Value: "mp4", Text: "mp4"},
			{Value: "gif", Text: "gif"},
		},
		Values:  []string{s.formatProp.Get()},
		Variant: fluidui.Outline,
		OnChange: func(values []string) {
			if len(values) == 0 {
				s.formatProp.Set(s.formatProp.Get())
				return
			}
			s.status.Set("默认录制格式：" + values[0])
		},
	}).BindValue(s.formatProp)
}

// browseFFmpeg lets the user pick an ffmpeg.exe.
func (s *settingsUI) browseFFmpeg() {
	path, err := s.app.app.Dialog.OpenFile().
		AddFilter("ffmpeg", "ffmpeg.exe;*.exe").
		AttachToWindow(s.win).
		PromptForSingleSelection()
	if err != nil || path == "" {
		return
	}
	s.ffmpegProp.Set(path)
}

// browseDir lets the user pick the auto-save directory.
func (s *settingsUI) browseDir() {
	path, err := s.app.app.Dialog.OpenFile().
		CanChooseDirectories(true).
		CanChooseFiles(false).
		AttachToWindow(s.win).
		PromptForSingleSelection()
	if err != nil || path == "" {
		return
	}
	s.dirProp.Set(path)
}

func (s *settingsUI) globalRows() fluidui.Element {
	rows := make([]fluidui.Element, 0, len(actions.All))
	for _, id := range actions.All {
		rows = append(rows, s.bindingRow(id.Label(), actionHint(id), s.global[id]))
	}
	return fluidui.FlexColumn(rows...).Gap(8)
}

func (s *settingsUI) localRows() fluidui.Element {
	rows := make([]fluidui.Element, 0, len(actions.AllLocal))
	for _, id := range actions.AllLocal {
		rows = append(rows, s.bindingRow(id.Label(), id.Hint(), s.local[id]))
	}
	return fluidui.FlexColumn(rows...).Gap(8)
}

func actionHint(id actions.ID) string {
	switch id {
	case actions.CaptureRegion:
		return "拖动选择屏幕区域后就地标注"
	case actions.CaptureFull:
		return "整屏进入就地标注"
	case actions.PinLast:
		return "把最近一次完成的截图贴到屏幕上"
	case actions.ShowSettings:
		return "打开本窗口"
	case actions.RecordRegion:
		return "先选区，再录制该区域屏幕"
	case actions.RecordFull:
		return "立即录制整个桌面"
	case actions.ShowClipHist:
		return "查看并重新复制历史剪贴板内容"
	}
	return ""
}

// bindingRow is one label + key-input pair.
func (s *settingsUI) bindingRow(label, hint string, prop *fluidui.Property[string]) fluidui.Element {
	text := fluidui.FlexColumn(
		fluidui.Text(label).FontSize(13).Weight(500),
		fluidui.Text(hint).FontSize(11).Muted(),
	).Gap(1).Grow(1)
	return fluidui.FlexRow(
		text,
		fluidui.Input().Placeholder("留空不绑定").BindValue(prop).Width(fluidui.Px(180)),
	).Align(fluidui.AlignCenter).Gap(16)
}

func (s *settingsUI) save() error {
	hotkeys := make(map[actions.ID]string, len(actions.All))
	for _, id := range actions.All {
		raw := strings.TrimSpace(s.global[id].Get())
		if raw != "" {
			seq, err := hotkey.Parse(raw)
			if err != nil {
				s.status.Set(fmt.Sprintf("%s 无效：%v", id.Label(), err))
				return err
			}
			// Store the canonical compact form: user-typed spaces and casing
			// are normalized away, so the config stays clean.
			raw = seq.String()
		}
		hotkeys[id] = raw
	}
	local := make(map[actions.LocalID]string, len(actions.AllLocal))
	for _, id := range actions.AllLocal {
		raw := strings.TrimSpace(s.local[id].Get())
		if raw != "" {
			seq, err := hotkey.Parse(raw)
			if err != nil {
				s.status.Set(fmt.Sprintf("%s 无效：%v", id.Label(), err))
				return err
			}
			if len(seq) != 1 {
				s.status.Set(fmt.Sprintf("%s 必须是单个按键组合，不支持多步序列", id.Label()))
				return fmt.Errorf("%s: 需要单个按键组合", id.Label())
			}
			raw = seq.String()
		}
		local[id] = raw
	}

	fps, errFps := strconv.Atoi(strings.TrimSpace(s.fpsProp.Get()))
	maxSec, errMax := strconv.Atoi(strings.TrimSpace(s.maxSecProp.Get()))
	clipMax, errClip := strconv.Atoi(strings.TrimSpace(s.clipMax.Get()))
	for _, e := range []error{errFps, errMax, errClip} {
		if e != nil {
			s.status.Set("数字字段格式不正确")
			return e
		}
	}

	cfg := config.Config{
		Hotkeys:      hotkeys,
		LocalHotkeys: local,
		Record: config.RecordConfig{
			FPS:        fps,
			Format:     s.formatProp.Get(),
			MaxSeconds: maxSec,
			AutoPost:   s.autoPost,
			FFmpegPath: strings.TrimSpace(s.ffmpegProp.Get()),
			Audio:      s.recAudio,
		},
		AutoSave: config.AutoSaveConfig{
			Enabled: s.autoSaveOn,
			Dir:     strings.TrimSpace(s.dirProp.Get()),
		},
		Clipboard: config.ClipboardConfig{
			Enabled: s.clipOn,
			Max:     clipMax,
		},
	}
	cfg.Normalize()
	if err := cfg.Save(); err != nil {
		s.status.Set("保存失败：" + err.Error())
		return err
	}
	s.app.applyConfig(cfg)
	if err := s.applyStartup(); err != nil {
		return err
	}
	s.status.Set("已保存并生效")
	return nil
}

func (s *settingsUI) applyStartup() error {
	if s.app.svc.AutoStart == nil {
		return nil
	}
	if err := s.app.svc.AutoStart.Set(s.startupProp.Get()); err != nil {
		s.status.Set("随系统启动设置失败：" + err.Error())
		return err
	}
	return nil
}
