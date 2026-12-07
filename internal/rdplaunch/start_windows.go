//go:build windows

package rdplaunch

import (
	"os/exec"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// Supported reports whether this system has the client.
const Supported = true

// startClient starts the client of the system folder on file, never one
// found on PATH.
func startClient(file string) (func() error, error) {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(filepath.Join(dir, "mstsc.exe"), file)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return cmd.Wait, nil
}
