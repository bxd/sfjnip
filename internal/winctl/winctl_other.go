//go:build !windows

// Package winctl controls the few native window properties the recording
// overlay needs. Other platforms have no implementation yet.
package winctl

// Controller is a no-op window controller outside Windows.
type Controller struct{}

// SetNoActivate does nothing outside Windows.
func (c *Controller) SetNoActivate(uintptr, bool) {}

// Foreground returns zero outside Windows.
func (c *Controller) Foreground() uintptr { return 0 }

// RestoreForeground does nothing outside Windows.
func (c *Controller) RestoreForeground(uintptr) {}

// CursorPos returns the origin outside Windows.
func (c *Controller) CursorPos() (int, int) { return 0, 0 }

// LeftDown reports false outside Windows.
func (c *Controller) LeftDown() bool { return false }
