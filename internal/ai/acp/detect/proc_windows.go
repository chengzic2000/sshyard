//go:build windows

package detect

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// HideWindow runs background probes, here and elsewhere, without a console
// window of their own.
func HideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
}
