//go:build windows

package detect

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// hideWindow runs background probes without a console window of their own.
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
}
