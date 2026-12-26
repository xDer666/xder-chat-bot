//go:build windows

package voice

import (
	"os/exec"
	"syscall"
)

// hideWindow starts child processes without allocating a visible console window.
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}
