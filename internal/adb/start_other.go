//go:build !windows

package adb

import "os/exec"

// hideWindow does nothing: only Windows opens a console window.
func hideWindow(*exec.Cmd) {}
