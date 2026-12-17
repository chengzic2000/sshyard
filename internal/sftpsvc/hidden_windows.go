//go:build windows

package sftpsvc

import (
	"io/fs"
	"syscall"
)

// localHidden reports a local file Windows marks hidden.
func localHidden(fi fs.FileInfo) bool {
	d, ok := fi.Sys().(*syscall.Win32FileAttributeData)
	return ok && d.FileAttributes&syscall.FILE_ATTRIBUTE_HIDDEN != 0
}
