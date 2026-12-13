//go:build windows

package sftpsvc

import (
	"context"
	"math"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const driveProbeTimeout = 1500 * time.Millisecond

var procSetThreadErrorMode = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetThreadErrorMode")

var (
	driveProbeMu       sync.Mutex
	driveProbeInFlight = map[string]bool{}
)

func supportsLocalDrives() bool { return true }

func localDrivesFast() []Drive {
	mask, err := windows.GetLogicalDrives()
	if err != nil || mask == 0 {
		return nil
	}
	var out []Drive
	for i := range 26 {
		if mask&(1<<uint(i)) == 0 {
			continue
		}
		name := string([]byte{byte('A' + i), ':'})
		root := name + `\`
		p, err := windows.UTF16PtrFromString(root)
		if err != nil {
			continue
		}
		dt := windows.GetDriveType(p)
		if dt == windows.DRIVE_NO_ROOT_DIR {
			continue
		}
		out = append(out, Drive{
			Root: root,
			Name: name,
			Kind: driveKindOf(dt),
		})
	}
	return out
}

func driveKindOf(dt uint32) DriveKind {
	switch dt {
	case windows.DRIVE_FIXED:
		return DriveFixed
	case windows.DRIVE_REMOVABLE:
		return DriveRemovable
	case windows.DRIVE_REMOTE:
		return DriveRemote
	case windows.DRIVE_CDROM:
		return DriveOptical
	case windows.DRIVE_RAMDISK:
		return DriveRAM
	default:
		return DriveUnknown
	}
}

type driveDetail struct {
	label    string
	free     int64
	total    int64
	hasSpace bool
}

func localDrives(ctx context.Context) []Drive {
	ds := localDrivesFast()
	if len(ds) == 0 {
		return nil
	}
	probeCtx, cancel := context.WithTimeout(ctx, driveProbeTimeout)
	defer cancel()

	var wg sync.WaitGroup
	results := make([]driveDetail, len(ds))
	for i := range ds {
		root := ds[i].Root
		// If a previous probe for a stalled drive (e.g. disconnected SMB share)
		// has not returned from the OS yet, skip spawning another blocked call.
		if !claimDriveProbe(root) {
			continue
		}
		wg.Add(1)
		go func(idx int, root string) {
			defer wg.Done()
			done := make(chan driveDetail, 1)
			go func() {
				defer releaseDriveProbe(root)
				done <- probeDriveDetail(root)
			}()
			select {
			case res := <-done:
				results[idx] = res
			case <-probeCtx.Done():
			}
		}(i, root)
	}
	wg.Wait()
	for i := range ds {
		ds[i].Label = results[i].label
		ds[i].Free = results[i].free
		ds[i].Total = results[i].total
		ds[i].HasSpace = results[i].hasSpace
	}
	return ds
}

func claimDriveProbe(root string) bool {
	driveProbeMu.Lock()
	defer driveProbeMu.Unlock()
	if driveProbeInFlight[root] {
		return false
	}
	driveProbeInFlight[root] = true
	return true
}

func releaseDriveProbe(root string) {
	driveProbeMu.Lock()
	delete(driveProbeInFlight, root)
	driveProbeMu.Unlock()
}

func probeDriveDetail(root string) driveDetail {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	// Suppress OS modal popups for empty optical drives or unready media.
	var oldMode uint32
	var restore bool
	if procSetThreadErrorMode.Find() == nil {
		const mode = windows.SEM_FAILCRITICALERRORS | windows.SEM_NOOPENFILEERRORBOX
		r1, _, _ := procSetThreadErrorMode.Call(uintptr(mode), uintptr(unsafe.Pointer(&oldMode)))
		restore = r1 != 0
	}
	if restore {
		defer procSetThreadErrorMode.Call(uintptr(oldMode), 0)
	}

	p, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return driveDetail{}
	}
	var out driveDetail
	var volBuf [windows.MAX_PATH + 1]uint16
	if err := windows.GetVolumeInformation(p, &volBuf[0], uint32(len(volBuf)), nil, nil, nil, nil, 0); err == nil {
		out.label = strings.TrimSpace(windows.UTF16ToString(volBuf[:]))
	}
	var freeAvail, total uint64
	if err := windows.GetDiskFreeSpaceEx(p, &freeAvail, &total, nil); err == nil && total > 0 {
		out.free = clampInt64(freeAvail)
		out.total = clampInt64(total)
		out.hasSpace = true
	}
	return out
}

func clampInt64(v uint64) int64 {
	if v > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(v)
}
