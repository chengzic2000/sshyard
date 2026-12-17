//go:build !windows

package sftpsvc

import "io/fs"

// localHidden: only Windows marks files hidden; elsewhere a dot does.
func localHidden(fs.FileInfo) bool { return false }
