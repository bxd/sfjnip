//go:build !windows

package autostart

import "errors"

// Service is the narrow capability the settings UI needs.
type Service interface {
	Enabled() (bool, error)
	Set(enabled bool) error
}

type manager struct{}

// New returns a no-op service on platforms without Windows Run keys.
func New() Service { return manager{} }

func (manager) Enabled() (bool, error) { return false, nil }

func (manager) Set(bool) error { return errors.New("随系统启动仅支持 Windows") }
