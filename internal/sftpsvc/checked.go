package sftpsvc

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
)

// ErrPlanChanged means a previewed transfer needs a new decision.
var ErrPlanChanged = errors.New("sftp: files changed since the transfer was planned")

// CheckedItem is one explicitly selected file in a mixed-direction batch.
type CheckedItem struct {
	Dir         Direction
	Item        Item
	AllowUnsafe bool
}

type expectedFiles struct {
	source, target Stamp
}

func (it CheckedItem) transfer() *Transfer {
	return &Transfer{
		Dir: it.Dir, Name: it.Item.Rel, Src: it.Item.Src, Dst: it.Item.Dst,
		expected:       &expectedFiles{source: it.Item.Source, target: it.Item.Target},
		allowUnsafeDst: it.AllowUnsafe,
	}
}

// AddChecked retains both snapshots, including a target's absence.
func (ts *Transfers) AddChecked(dir Direction, it Item, allowUnsafe bool) int {
	return ts.add(CheckedItem{Dir: dir, Item: it, AllowUnsafe: allowUnsafe}.transfer())
}

// AddCheckedBatch appends the selection in order and schedules it once.
// In particular, adding thousands of files does not rescan the entire
// queue or notify the UI for each file.
func (ts *Transfers) AddCheckedBatch(items []CheckedItem) {
	if len(items) == 0 {
		return
	}
	ts.mu.Lock()
	for _, it := range items {
		ts.appendLocked(it.transfer())
	}
	ts.pump()
	ts.mu.Unlock()
	ts.changed()
}

func (t *Transfer) validatePlan() error {
	if t.Dir != Upload && t.Dir != Download || t.Src == "" || t.Dst == "" || !t.expected.source.Exists {
		return ErrPlanChanged
	}
	if CompareStamps(t.expected.source, t.expected.target) == DiffBlocked {
		return ErrUnsafePath
	}
	check := RemoteName
	if t.Dir == Download {
		check = SafeName
	}
	for name := range strings.SplitSeq(t.Name, "/") {
		if err := check(name); err != nil {
			return err
		}
	}
	return nil
}

// matches is deliberately stricter than CompareStamps. The one-second
// tolerance is for comparing clocks across hosts, never two observations
// of the very same file.
func (s Stamp) matches(now Stamp) bool {
	return s.Exists == now.Exists && s.kind == now.kind && s.Size == now.Size && s.ModTime.Equal(now.ModTime)
}

func (t *Transfer) sourceInfo(src, dst fileSide) (fs.FileInfo, error) {
	if t.expected == nil {
		// A folder where the file goes fails before its part is created.
		if di, err := dst.lstat(t.Dst); err == nil && di.IsDir() {
			return nil, fmt.Errorf("sftp: %s: %w", t.Dst, ErrDstIsDir)
		}
		return src.stat(t.Src)
	}
	if r, ok := src.(remoteFS); ok {
		if err := r.resolve(path.Dir(t.Src)); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil, ErrPlanChanged
			}
			return nil, err
		}
	}
	fi, err := src.lstat(t.Src)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrPlanChanged
	}
	if err != nil {
		return nil, err
	}
	if !t.expected.source.matches(stamp(fi)) {
		return nil, ErrPlanChanged
	}
	target, err := targetStamp(dst.lstat(t.Dst))
	if err != nil {
		return nil, err
	}
	if !t.expected.target.matches(target) {
		return nil, ErrPlanChanged
	}
	return fi, nil
}

// Both a newly completed part and a retried rename pass through here.
// SFTP v3 cannot make the final stat and rename a single operation.
func (t *Transfer) commitPart(src, dst fileSide) error {
	if t.expected != nil {
		if r, ok := dst.(remoteFS); ok {
			if err := r.resolve(path.Dir(t.Dst)); err != nil {
				return err
			}
			unsafe, err := r.parentUnsafe(path.Dir(t.Dst))
			if err != nil {
				return err
			}
			if unsafe && !t.allowUnsafeDst {
				return ErrUnsafeDestination
			}
		}
		if _, err := t.sourceInfo(src, dst); err != nil {
			return err
		}
	}
	return dst.rename(t.part, t.Dst)
}

// A stale preview cannot resume this part. Remove only an owned regular
// part, retaining the pinned local root and remote ancestor checks.
func (ts *Transfers) discardChangedPart(t *Transfer, dst fileSide) error {
	if r, ok := dst.(remoteFS); ok {
		if err := r.resolve(t.part); err != nil {
			return err
		}
	}
	fi, err := dst.lstat(t.part)
	if err == nil {
		if !fi.Mode().IsRegular() || t.Dir == Download && (t.partInfo == nil || !os.SameFile(t.partInfo, fi)) {
			return ErrPartChanged
		}
		err = dst.remove(t.part)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	ts.mu.Lock()
	t.partOwned, t.partReady, t.partUneven, t.Bytes = false, false, false, 0
	ts.mu.Unlock()
	return nil
}
