package sftpsvc

import (
	"context"
	"strings"
)

// DriveKind classifies a local drive on platforms with multiple volumes
// (Windows).
type DriveKind int

const (
	DriveUnknown DriveKind = iota
	DriveFixed
	DriveRemovable
	DriveRemote
	DriveOptical
	DriveRAM
)

// Drive describes one local logical drive (such as "C:\") on Windows.
type Drive struct {
	// Root is the drive root path, e.g. "C:\".
	Root string
	// Name is the compact drive label without the trailing separator, e.g. "C:".
	Name string
	// Label is the volume label when available, e.g. "Windows".
	Label string
	Kind  DriveKind
	// Free and Total are byte counts when HasSpace is true.
	Free     int64
	Total    int64
	HasSpace bool
}

// SupportsLocalDrives reports whether this OS has multiple local drive roots
// (Windows).
func SupportsLocalDrives() bool { return supportsLocalDrives() }

// LocalDrivesFast lists local drives using fast kernel metadata queries only,
// without touching physical media or remote shares.
func LocalDrivesFast() []Drive { return localDrivesFast() }

// LocalDrives lists local drives and probes volume labels and capacity
// concurrently with per-drive timeouts so offline shares or empty optical
// drives never block the caller.
func LocalDrives(ctx context.Context) []Drive { return localDrives(ctx) }

// MergeDriveDetails overlays cached volume labels and space information from
// cached onto a fresh fast listing base, matching drives by Root
// case-insensitively.
func MergeDriveDetails(base, cached []Drive) []Drive {
	if len(base) == 0 {
		return nil
	}
	out := make([]Drive, len(base))
	copy(out, base)
	if len(cached) == 0 {
		return out
	}
	byRoot := make(map[string]Drive, len(cached))
	for _, d := range cached {
		byRoot[strings.ToUpper(d.Root)] = d
	}
	for i := range out {
		if prev, ok := byRoot[strings.ToUpper(out[i].Root)]; ok && prev.Kind == out[i].Kind {
			if out[i].Label == "" {
				out[i].Label = prev.Label
			}
			if !out[i].HasSpace && prev.HasSpace {
				out[i].Free, out[i].Total, out[i].HasSpace = prev.Free, prev.Total, true
			}
		}
	}
	return out
}

// ExpandWindowsDriveShorthand expands a bare drive specifier such as "d:" or
// "D:" to its root directory "D:\". It returns ("", false) for any other input.
func ExpandWindowsDriveShorthand(p string) (string, bool) {
	if len(p) != 2 || p[1] != ':' {
		return "", false
	}
	c := p[0]
	if c >= 'a' && c <= 'z' {
		c -= 'a' - 'A'
	}
	if c < 'A' || c > 'Z' {
		return "", false
	}
	return string([]byte{c, ':', '\\'}), true
}

// DriveDisplayName strips a trailing path separator from a volume root so
// "C:\" displays as "C:" and "\\server\share\" displays as "\\server\share".
// "/" is kept as "/".
func DriveDisplayName(root string) string {
	if root == "" || root == "/" || root == `\` {
		return root
	}
	return strings.TrimRight(root, `/\`)
}
