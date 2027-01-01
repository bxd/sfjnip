//go:build windows

// Package keymod reads the system's current modifier key state, for gestures
// that depend on modifiers held without a key event at the moment of action.
package keymod

import "golang.org/x/sys/windows"

var procGetAsyncKeyState = windows.NewLazySystemDLL("user32.dll").NewProc("GetAsyncKeyState")

// CtrlAlt reports whether Ctrl and Alt are held down right now.
func (s *State) CtrlAlt() bool {
	const (
		vkControl = 0x11
		vkMenu    = 0x12
	)
	ctrl, _, _ := procGetAsyncKeyState.Call(vkControl)
	if ctrl&0x8000 == 0 {
		return false
	}
	alt, _, _ := procGetAsyncKeyState.Call(vkMenu)
	return alt&0x8000 != 0
}

// State reads modifier keys from the OS.
type State struct{}
