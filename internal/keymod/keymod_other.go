//go:build !windows

// Package keymod reads the system's current modifier key state, for gestures
// that depend on modifiers held without a key event at the moment of action.
package keymod

// State reads modifier keys from the OS. Other platforms do not report them.
type State struct{}

// CtrlAlt reports whether Ctrl and Alt are held down right now.
func (s *State) CtrlAlt() bool { return false }
