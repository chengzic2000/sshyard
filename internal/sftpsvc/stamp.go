package sftpsvc

import (
	"context"
	"errors"
	"io/fs"
	"time"
)

// Stamp is metadata from a listing or stat. An absent path is distinct
// from an empty file. A zero ModTime means no usable timestamp.
type Stamp struct {
	Exists  bool
	Size    int64
	ModTime time.Time
	kind    fs.FileMode
}

func missingTime(mod time.Time) bool {
	// pkg/sftp decodes omitted v3 timestamps as the Unix epoch.
	return mod.IsZero() || mod.Equal(time.Unix(0, 0))
}

func stamp(fi fs.FileInfo) Stamp {
	mod := fi.ModTime()
	if missingTime(mod) {
		mod = time.Time{}
	}
	return Stamp{Exists: true, Size: fi.Size(), ModTime: mod, kind: fi.Mode().Type()}
}

func targetStamp(fi fs.FileInfo, err error) (Stamp, error) {
	if errors.Is(err, fs.ErrNotExist) {
		return Stamp{}, nil
	}
	if err != nil {
		return Stamp{}, err
	}
	return stamp(fi), nil
}

func (c *Client) targetStamp(ctx context.Context, p string) (Stamp, error) {
	fi, err := withCtx(ctx, func() (fs.FileInfo, error) { return c.c.Lstat(p) })
	if cerr := ctx.Err(); cerr != nil {
		return Stamp{}, cerr
	}
	return targetStamp(fi, err)
}

// DiffKind describes two files without choosing a transfer direction.
type DiffKind int

const (
	DiffSame DiffKind = iota
	DiffLeftOnly
	DiffRightOnly
	DiffLeftNewer
	DiffRightNewer
	DiffConflict
	DiffBlocked
)

// CompareStamps takes the local file first for directory comparison, or
// the source first for one-way transfers. SFTP v3 has second precision.
func CompareStamps(left, right Stamp) DiffKind {
	switch {
	case !left.kind.IsRegular() || !right.kind.IsRegular() || left.Size < 0 || right.Size < 0:
		return DiffBlocked
	case !left.Exists && !right.Exists:
		return DiffSame
	case !right.Exists:
		return DiffLeftOnly
	case !left.Exists:
		return DiffRightOnly
	case missingTime(left.ModTime) || missingTime(right.ModTime):
		return DiffConflict
	case left.ModTime.Sub(right.ModTime) > time.Second:
		return DiffLeftNewer
	case right.ModTime.Sub(left.ModTime) > time.Second:
		return DiffRightNewer
	case left.Size != right.Size:
		return DiffConflict
	default:
		return DiffSame
	}
}

// Difference pairs the two paths under the compared directories. Blocked
// entries can be shown but are never transfer candidates.
type Difference struct {
	Rel                   string
	Local, Remote         Stamp
	Kind                  DiffKind
	LocalPath, RemotePath string
}

// Item converts an explicit upload or download choice to a checked plan.
func (d Difference) Item(dir Direction) Item {
	it := Item{Rel: d.Rel, Src: d.LocalPath, Dst: d.RemotePath, Source: d.Local, Target: d.Remote}
	if dir == Download {
		it.Src, it.Dst = it.Dst, it.Src
		it.Source, it.Target = it.Target, it.Source
	}
	it.Size, it.Exists = it.Source.Size, it.Target.Exists
	return it
}
