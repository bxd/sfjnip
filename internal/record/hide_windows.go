//go:build windows

package record

import (
	"os/exec"
	"syscall"
)

const createNoWindow = 0x08000000

func init() {
	hideWindow = func(cmd *exec.Cmd) {
		cmd.SysProcAttr = &syscall.SysProcAttr{
			HideWindow:    true,
			CreationFlags: createNoWindow,
		}
	}
}
