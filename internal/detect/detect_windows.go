//go:build windows

package detect

import (
	"fmt"
	"image"
	"os"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"fluidsnip/internal/capture"
)

var (
	user32              = windows.NewLazySystemDLL("user32.dll")
	oleacc              = windows.NewLazySystemDLL("oleacc.dll")
	ole32               = windows.NewLazySystemDLL("ole32.dll")
	procGetWindowRect   = user32.NewProc("GetWindowRect")
	procGetClassNameW   = user32.NewProc("GetClassNameW")
	procGetWindowTextW  = user32.NewProc("GetWindowTextW")
	procAccObjFromPoint = oleacc.NewProc("AccessibleObjectFromPoint")
	procCoInitializeEx  = ole32.NewProc("CoInitializeEx")
	procEnumWindows     = user32.NewProc("EnumWindows")
	procEnumChildWin    = user32.NewProc("EnumChildWindows")
	procGetWindowTID    = user32.NewProc("GetWindowThreadProcessId")
	procIsWindowVisible = user32.NewProc("IsWindowVisible")
	procIsIconic        = user32.NewProc("IsIconic")
	procDwmGetWinAttr   = windows.NewLazySystemDLL("dwmapi.dll").NewProc("DwmGetWindowAttribute")
)

// dwmwaExtendedFrameBounds excludes the DWM drop shadow that GetWindowRect
// includes, so suggested rects align with the visible window edges.
const dwmwaExtendedFrameBounds = 9

// Hit-test state shared with the (created once) EnumWindows callbacks.
// Detection runs on the main UI thread only, so this is safe.
var (
	zTop    uintptr     // result: topmost non-own top-level window containing zPt
	zChild  uintptr     // result: topmost descendant of zTop containing zPt
	zPt     image.Point // the hit-tested point
	ownPID  uint32
	cbTop   uintptr
	cbChild uintptr
)

// windowAt returns the window (or child control) under a physical desktop point.
//
// WindowFromPoint is unusable while our fullscreen overlay is up: the overlay
// is the topmost window at every point, and WS_EX_TRANSPARENT does not remove
// DirectComposition/DX windows from its hit test. Walk the top-level Z order
// ourselves instead, skipping our own process's windows, then descend into
// the winner's children for finer granularity.
func windowAt(pt image.Point) (Element, bool) {
	if ownPID == 0 {
		ownPID = windows.GetCurrentProcessId()
	}
	zTop, zChild = 0, 0
	zPt = pt
	if cbTop == 0 {
		cbTop = windows.NewCallback(func(hwnd, _ uintptr) uintptr {
			if zTop != 0 {
				return 0 // topmost match already found
			}
			if usableWindow(hwnd) && rectContains(windowRect(hwnd)) {
				zTop = hwnd
				return 0
			}
			return 1
		})
	}
	procEnumWindows.Call(cbTop, 0)
	if zTop == 0 {
		dbg("windowAt pt=(%d,%d): none", pt.X, pt.Y)
		return Element{}, false
	}
	// Descend into children (Z order, topmost first) for finer elements.
	hwnd := zTop
	for {
		zChild = 0
		if cbChild == 0 {
			cbChild = windows.NewCallback(func(child, _ uintptr) uintptr {
				if zChild != 0 {
					return 0
				}
				if rectContains(windowRect(child)) {
					zChild = child
					return 0
				}
				return 1
			})
		}
		procEnumChildWin.Call(hwnd, cbChild, 0)
		if zChild == 0 {
			break
		}
		hwnd = zChild
	}
	r, ok := windowRect(hwnd)
	if !ok {
		dbg("windowAt pt=(%d,%d) hwnd=0x%x: no rect", pt.X, pt.Y, hwnd)
		return Element{}, false
	}
	el := Element{Rect: r, Kind: Control, Label: windowLabel(hwnd)}
	dbg("windowAt pt=(%d,%d) hwnd=0x%x rect=%+v label=%q", pt.X, pt.Y, hwnd, r, el.Label)
	return el, true
}

// usableWindow reports whether hwnd is a hit-test candidate: visible, not
// minimized, and not one of our own windows (the overlay is always on top).
func usableWindow(hwnd uintptr) bool {
	if !isVisible(hwnd) || isIconic(hwnd) {
		return false
	}
	var pid uint32
	procGetWindowTID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	return pid != ownPID
}

// rectContains reports whether the window rect contains the probe point.
func rectContains(r capture.Rect, ok bool) bool {
	return ok && zPt.X >= r.X && zPt.X < r.X+r.W && zPt.Y >= r.Y && zPt.Y < r.Y+r.H
}

// isVisible reports whether the window is shown.
func isVisible(hwnd uintptr) bool {
	v, _, _ := procIsWindowVisible.Call(hwnd)
	return v != 0
}

func isIconic(hwnd uintptr) bool {
	v, _, _ := procIsIconic.Call(hwnd)
	return v != 0
}

// dbg writes to the file in SFJNIP_DETECT_DEBUG when set; diagnostics only.
var (
	dbgOnce   sync.Once
	dbgWriter *os.File
)

func dbg(format string, args ...any) {
	dbgOnce.Do(func() {
		if p := os.Getenv("SFJNIP_DETECT_DEBUG"); p != "" {
			f, err := os.Create(p)
			if err == nil {
				dbgWriter = f
			}
		}
	})
	if dbgWriter != nil {
		fmt.Fprintf(dbgWriter, time.Now().Format("15:04:05.000 ")+" "+format+"\n", args...)
	}
}

type point struct{ X, Y int32 }

type rect struct {
	Left, Top, Right, Bottom int32
}

// iidIAccessible is IID_IAccessible.
var iidIAccessible = windows.GUID{
	Data1: 0x618736e0,
	Data2: 0x3c3d,
	Data3: 0x11cf,
	Data4: [8]byte{0x81, 0x0c, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71},
}

const (
	coinitApmt   = 0x2
	roleLink     = 0x1E
	roleGraphic  = 0x28
	roleStaticTx = 0x2A
	rolePushBtn  = 0x2B
	roleText     = 0x2E
)

// packPoint packs a POINT for APIs that take it BY VALUE — on x64 the 8-byte
// struct rides in one register (low dword X, high dword Y). Passing a pointer
// instead makes the API read the pointer's value as coordinates and always
// miss; this silently broke all hit-testing before it was caught.
func packPoint(pt image.Point) uintptr {
	return uintptr(uint64(uint32(pt.X)) | uint64(uint32(pt.Y))<<32)
}

func windowRect(hwnd uintptr) (capture.Rect, bool) {
	var r rect
	ok, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	if ok == 0 || r.Right <= r.Left || r.Bottom <= r.Top {
		return capture.Rect{}, false
	}
	// Prefer the DWM extended frame bounds: GetWindowRect pads the rect with
	// the drop shadow on every side.
	if hr, _, _ := procDwmGetWinAttr.Call(hwnd, dwmwaExtendedFrameBounds,
		uintptr(unsafe.Pointer(&r)), unsafe.Sizeof(r)); hr == 0 &&
		r.Right > r.Left && r.Bottom > r.Top {
		return capture.Rect{X: int(r.Left), Y: int(r.Top), W: int(r.Right - r.Left), H: int(r.Bottom - r.Top)}, true
	}
	return capture.Rect{X: int(r.Left), Y: int(r.Top), W: int(r.Right - r.Left), H: int(r.Bottom - r.Top)}, true
}

func windowLabel(hwnd uintptr) string {
	buf := make([]uint16, 128)
	procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	title := windows.UTF16ToString(buf)
	classBuf := make([]uint16, 64)
	procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&classBuf[0])), uintptr(len(classBuf)))
	class := windows.UTF16ToString(classBuf)
	if title != "" {
		return title
	}
	return class
}

// accessibleAt returns the accessible element (text/graphic/button) under a
// physical desktop point, when MSAA can see one. AccessibleObjectFromPoint
// uses WindowFromPoint internally, so while the overlay is up it usually
// describes our own fullscreen window; reject anything that big.
func accessibleAt(pt image.Point) (Element, bool) {
	ensureCOM()
	var child variant
	var acc *iAccessible
	// AccessibleObjectFromPoint(POINT pt, ...) takes POINT by value.
	ret, _, _ := procAccObjFromPoint.Call(
		packPoint(pt),
		uintptr(unsafe.Pointer(&acc)),
		uintptr(unsafe.Pointer(&child)))
	if ret != 0 {
		acc = nil
	}
	if acc == nil {
		dbg("accessibleAt pt=(%d,%d): none", pt.X, pt.Y)
		return Element{}, false
	}
	defer acc.release()
	el, ok := describe(acc, child.i4())
	if ok {
		vb := capture.VirtualBounds()
		area := el.Rect.W * el.Rect.H
		if area*10 >= vb.W*vb.H*9 {
			ok = false // our own fullscreen overlay, not real content
		}
	}
	dbg("accessibleAt pt=(%d,%d): ok=%v %+v", pt.X, pt.Y, ok, el)
	return el, ok
}

func ensureCOM() {
	// S_FALSE when already initialized is fine; we never uninitialize a
	// shared main-thread COM apartment.
	procCoInitializeEx.Call(0, coinitApmt)
}

// variant is a minimal 24-byte VARIANT.
type variant struct {
	Typ uint16
	_   [6]byte
	Val int64
	_   [8]byte
}

func (v *variant) i4() int32 {
	if v.Typ == 3 { // VT_I4
		return int32(v.Val)
	}
	return 0
}

// iAccessible is a vtable view of IAccessible. Only the methods we call are
// named; the rest stay unnamed but keep the correct offsets.
type iAccessible struct {
	vtbl *iAccessibleVtbl
}

type iAccessibleVtbl struct {
	queryInterface   uintptr
	addRef           uintptr
	release          uintptr
	getTypeInfoCount uintptr
	getTypeInfo      uintptr
	getIDsOfNames    uintptr
	invoke           uintptr
	accParent        uintptr
	accChildCount    uintptr
	accChild         uintptr
	accName          uintptr
	accValue         uintptr
	accDescription   uintptr
	accRole          uintptr
	accState         uintptr
	accHelp          uintptr
	accHelpTopic     uintptr
	accKeyShortcut   uintptr
	accFocus         uintptr
	accSelection     uintptr
	accDefaultAction uintptr
	accSelect        uintptr
	accLocation      uintptr
	accNavigate      uintptr
	accHitTest       uintptr
	accDoDefault     uintptr
}

func (a *iAccessible) release() {
	slot := *(*uintptr)(unsafe.Pointer(&a.vtbl.release))
	syscall.SyscallN(slot, uintptr(unsafe.Pointer(a)))
}

// inVariant builds a VT_I4 VARIANT for child-id arguments. MSAA methods take
// VARIANT BY VALUE, which on x64 means a hidden pointer to a copy (structs
// larger than 8 bytes are never passed in registers), so callers pass &in.
func inVariant(child int32) variant {
	return variant{Typ: 3, Val: int64(child)}
}

// role returns get_accRole for a child id (0 = self).
func (a *iAccessible) role(child int32) int32 {
	slot := *(*uintptr)(unsafe.Pointer(&a.vtbl.accRole))
	in := inVariant(child)
	var out variant
	syscall.SyscallN(slot, uintptr(unsafe.Pointer(a)), uintptr(unsafe.Pointer(&in)), uintptr(unsafe.Pointer(&out)))
	if out.Typ == 3 {
		return int32(out.Val)
	}
	return 0
}

// location fills get_accLocation for a child id (0 = self).
func (a *iAccessible) location(child int32) (int, int, int, int, bool) {
	slot := *(*uintptr)(unsafe.Pointer(&a.vtbl.accLocation))
	var x, y, w, h int32
	in := inVariant(child)
	syscall.SyscallN(slot, uintptr(unsafe.Pointer(a)), uintptr(unsafe.Pointer(&in)),
		uintptr(unsafe.Pointer(&x)), uintptr(unsafe.Pointer(&y)),
		uintptr(unsafe.Pointer(&w)), uintptr(unsafe.Pointer(&h)))
	if w <= 0 || h <= 0 {
		return 0, 0, 0, 0, false
	}
	return int(x), int(y), int(w), int(h), true
}

// describe maps an accessible object to an Element using MSAA location.
func describe(acc *iAccessible, child int32) (Element, bool) {
	x, y, w, h, ok := acc.location(child)
	if !ok {
		return Element{}, false
	}
	kind := Control
	switch acc.role(child) {
	case roleText, roleStaticTx:
		kind = Text
	case roleGraphic:
		kind = Graphic
	case rolePushBtn, roleLink:
		kind = Control
	}
	return Element{
		Rect: capture.Rect{X: x, Y: y, W: w, H: h},
		Kind: kind,
	}, true
}
