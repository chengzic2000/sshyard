//go:build !windows

package detect

import "os/exec"

// HideWindow only matters on Windows, where a probe would open a console.
func HideWindow(cmd *exec.Cmd) {}
