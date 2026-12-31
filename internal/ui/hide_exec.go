package ui

import "os/exec"

// hideExecWindow prevents console windows for child processes; the Windows
// build overrides it in hide_exec_windows.go.
var hideExecWindow = func(*exec.Cmd) {}
