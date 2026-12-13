//go:build !windows

package sftpsvc

import "context"

func supportsLocalDrives() bool { return false }

func localDrivesFast() []Drive { return nil }

func localDrives(context.Context) []Drive { return nil }
