//go:build windows

package ui

import (
	"os/exec"
	"syscall"
)

const uiCreateNoWindow = 0x08000000

func init() {
	hideExecWindow = func(cmd *exec.Cmd) {
		cmd.SysProcAttr = &syscall.SysProcAttr{
			HideWindow:    true,
			CreationFlags: uiCreateNoWindow,
		}
	}
}
