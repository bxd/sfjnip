// Package actions defines the shared vocabulary of user commands.
//
// It has no dependencies on capture, hotkey, clipboard or UI packages so that
// every module can refer to action IDs without coupling to another module.
package actions

// ID identifies a command that can be triggered by a tray item or a hotkey.
type ID string

const (
	CaptureRegion ID = "capture.region"
	CaptureFull   ID = "capture.full"
	PinLast       ID = "pin.last"
	ShowSettings  ID = "settings.show"
	RecordRegion  ID = "record.region"
	RecordFull    ID = "record.full"
	ShowClipHist  ID = "clip.history"
	VideoEdit     ID = "video.edit"
)

// All lists every bindable action in display order.
var All = []ID{CaptureRegion, CaptureFull, RecordRegion, RecordFull, PinLast, ShowClipHist, VideoEdit, ShowSettings}

// Label returns the human-readable name of an action.
func (id ID) Label() string {
	switch id {
	case CaptureRegion:
		return "区域截图"
	case CaptureFull:
		return "全屏截图"
	case PinLast:
		return "贴图上一次截图"
	case ShowSettings:
		return "设置"
	case RecordRegion:
		return "区域录制"
	case RecordFull:
		return "全屏录制"
	case ShowClipHist:
		return "剪贴板历史"
	case VideoEdit:
		return "视频编辑"
	default:
		return string(id)
	}
}

// LocalID identifies a command that is available while annotating on screen.
type LocalID string

const (
	LocalToolRect     LocalID = "tool.rect"
	LocalToolEllipse  LocalID = "tool.ellipse"
	LocalToolArrow    LocalID = "tool.arrow"
	LocalToolText     LocalID = "tool.text"
	LocalToolMosaic   LocalID = "tool.mosaic"
	LocalUndo         LocalID = "edit.undo"
	LocalRedo         LocalID = "edit.redo"
	LocalConfirm      LocalID = "flow.confirm"
	LocalCancel       LocalID = "flow.cancel"
	LocalRecordToggle LocalID = "record.toggle"
	LocalRecordCancel LocalID = "record.cancel"
	LocalCopy         LocalID = "out.copy"
	LocalSave         LocalID = "out.save"
	LocalPin          LocalID = "out.pin"
)

// AllLocal lists every local action in binding order.
var AllLocal = []LocalID{
	LocalToolRect, LocalToolEllipse, LocalToolArrow, LocalToolText, LocalToolMosaic,
	LocalUndo, LocalRedo,
	LocalConfirm, LocalCancel,
	LocalRecordToggle, LocalRecordCancel,
	LocalCopy, LocalSave, LocalPin,
}

// Label returns the human-readable name of a local action.
func (id LocalID) Label() string {
	switch id {
	case LocalToolRect:
		return "矩形"
	case LocalToolEllipse:
		return "椭圆"
	case LocalToolArrow:
		return "箭头"
	case LocalToolText:
		return "文字"
	case LocalToolMosaic:
		return "马赛克"
	case LocalUndo:
		return "撤销"
	case LocalRedo:
		return "重做"
	case LocalConfirm:
		return "完成并复制"
	case LocalCancel:
		return "取消截图"
	case LocalRecordToggle:
		return "开始/结束录制"
	case LocalRecordCancel:
		return "取消录制"
	case LocalCopy:
		return "复制到剪贴板"
	case LocalSave:
		return "保存为文件"
	case LocalPin:
		return "贴图"
	default:
		return string(id)
	}
}

// Hint explains what a local action does, for toolbar tooltips.
func (id LocalID) Hint() string {
	switch id {
	case LocalToolRect:
		return "在选区内拖动绘制矩形"
	case LocalToolEllipse:
		return "在选区内拖动绘制椭圆"
	case LocalToolArrow:
		return "拖动绘制带箭头的直线"
	case LocalToolText:
		return "在选区内点击后直接输入文字"
	case LocalToolMosaic:
		return "拖动涂抹以打马赛克"
	case LocalUndo:
		return "撤销上一步标注"
	case LocalRedo:
		return "恢复被撤销的标注"
	case LocalConfirm:
		return "应用标注并复制到剪贴板"
	case LocalCancel:
		return "放弃本次截图"
	case LocalRecordToggle:
		return "录制区域调整阶段按它开始录制；录制中再按一次结束录制"
	case LocalRecordCancel:
		return "录制区域调整或录制过程中取消并丢弃本次录制"
	case LocalCopy:
		return "应用标注并复制到剪贴板"
	case LocalSave:
		return "应用标注并保存为 PNG"
	case LocalPin:
		return "应用标注并贴到屏幕上"
	default:
		return ""
	}
}
