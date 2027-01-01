//go:build windows

// Package winctl controls the few native window properties the recording
// overlay needs: pass-through focus behaviour, restoring the foreground
// window, and reading the pointer position for hit-zone polling.
package winctl

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32               = windows.NewLazySystemDLL("user32.dll")
	procGetWindowLongW   = user32.NewProc("GetWindowLongW")
	procSetWindowLongW   = user32.NewProc("SetWindowLongW")
	procSetWindowPos     = user32.NewProc("SetWindowPos")
	procGetForeground    = user32.NewProc("GetForegroundWindow")
	procSetForeground    = user32.NewProc("SetForegroundWindow")
	procIsWindow         = user32.NewProc("IsWindow")
	procGetCursorPos     = user32.NewProc("GetCursorPos")
	procGetAsyncKeyState = user32.NewProc("GetAsyncKeyState")
)

const (
	gwlExStyle      = ^uintptr(19) // GWL_EXSTYLE (-20) in the low 32 bits
	wsExNoActivate  = 0x08000000
	swpNoSize       = 0x0001
	swpNoMove       = 0x0002
	swpNoZOrder     = 0x0004
	swpNoActivate   = 0x0010
	swpFrameChanged = 0x0020
	vkLeftButton    = 0x01
)

type point struct {
	x, y int32
}

// Controller implements the UI's window-layer interface on Windows.
type Controller struct{}

// SetNoActivate toggles whether clicking the window can take the foreground
// and keyboard focus away from the window behind it.
func (c *Controller) SetNoActivate(hwnd uintptr, on bool) {
	if hwnd == 0 {
		return
	}
	ex, _, _ := procGetWindowLongW.Call(hwnd, uintptr(gwlExStyle))
	if on {
		ex |= wsExNoActivate
	} else {
		ex &^= wsExNoActivate
	}
	procSetWindowLongW.Call(hwnd, uintptr(gwlExStyle), ex)
	procSetWindowPos.Call(hwnd, 0, 0, 0, 0, 0,
		swpNoMove|swpNoSize|swpNoZOrder|swpNoActivate|swpFrameChanged)
}

// Foreground returns the native handle of the current foreground window.
func (c *Controller) Foreground() uintptr {
	h, _, _ := procGetForeground.Call()
	return h
}

// RestoreForeground gives the foreground back to a previously captured window.
func (c *Controller) RestoreForeground(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	if ok, _, _ := procIsWindow.Call(hwnd); ok == 0 {
		return
	}
	procSetForeground.Call(hwnd)
}

// CursorPos returns the pointer position in physical screen pixels.
func (c *Controller) CursorPos() (int, int) {
	var p point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	return int(p.x), int(p.y)
}

// LeftDown reports whether the primary mouse button is currently pressed.
func (c *Controller) LeftDown() bool {
	state, _, _ := procGetAsyncKeyState.Call(vkLeftButton)
	return state&0x8000 != 0
}
