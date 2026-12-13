package sftpsvc

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
)

var (
	ErrUnsafePath        = errors.New("sftp: symbolic link or unsafe path is not allowed")
	ErrUnsafeDestination = errors.New("sftp: destination folder is writable by everyone")
	ErrPartChanged       = errors.New("sftp: partial file identity changed")
)

// ErrUnsafeRemoteName is a name one server sent that is not safe as a
// name on another (a relay).
var ErrUnsafeRemoteName = errors.New("sftp: not a safe file name on a server")

// ErrIntoItself is a folder copied into itself or a folder in it.
var ErrIntoItself = errors.New("sftp: a folder can't be copied into itself")

// RemoteName checks a name a server sent before it becomes a name on
// another server (or another folder of the same one): a single name, not
// "." or "..", without "/", NUL or "\" (a separator on Windows servers,
// so "..\x" would leave the folder chosen there). Everything else is
// allowed, as servers allow it.
func RemoteName(name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
		return fmt.Errorf("%w: %q", ErrUnsafeRemoteName, name)
	}
	return nil
}

// RemotePath joins rel, slash-separated names from a server, below the
// remote folder dir: each name must pass RemoteName, and the result
// stays inside dir.
func RemotePath(dir, rel string) (string, error) {
	for _, n := range strings.Split(rel, "/") {
		if err := RemoteName(n); err != nil {
			return "", err
		}
	}
	d := path.Clean(dir)
	p := path.Join(d, rel)
	if !RemoteWithin(d, p) || p == d {
		return "", fmt.Errorf("%w: %q (outside %s)", ErrUnsafeRemoteName, rel, dir)
	}
	return p, nil
}

// RemoteWithin says the remote path p is dir or inside it.
func RemoteWithin(dir, p string) bool {
	dir, p = path.Clean(dir), path.Clean(p)
	return p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, "/")+"/")
}

// CheckInto refuses copying the remote paths srcs into the folder dir of
// the same server when dir is one of them or inside one (its copy would
// hold itself).
func CheckInto(srcs []string, dir string) error {
	for _, s := range srcs {
		if RemoteWithin(s, dir) {
			return ErrIntoItself
		}
	}
	return nil
}

// ResolvePath rejects symlinks in every existing component. SFTP v3 has no
// openat/no-follow operation: this is a conservative check, not an atomic
// guarantee against a server changing its namespace concurrently.
func (c *Client) ResolvePath(ctx context.Context, p string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var resolved string
	err := c.withOperation(ctx, true, func(sub *Client) (err error) {
		resolved, err = sub.resolvePath(ctx, p)
		return err
	})
	if err != nil {
		return "", err
	}
	return resolved, nil
}

func (c *Client) resolvePath(ctx context.Context, p string) (string, error) {
	if strings.ContainsRune(p, 0) || p == "" {
		return "", errors.New("sftp: invalid path")
	}
	if !path.IsAbs(p) {
		home, err := c.Home()
		if err != nil {
			return "", err
		}
		p = path.Join(home, p)
	}
	p = path.Clean(p)
	cur := "/"
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	for i, name := range parts {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		cur = path.Join(cur, name)
		fi, err := c.c.Lstat(cur)
		if errors.Is(err, fs.ErrNotExist) && i == len(parts)-1 {
			return p, nil
		}
		if err != nil {
			return "", err
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			return "", ErrUnsafePath
		}
		if i < len(parts)-1 && !fi.IsDir() {
			return "", errors.New("sftp: parent is not a directory")
		}
	}
	return p, nil
}

// checkTransferParent permits missing descendants, but checks every existing
// ancestor before mkdir. create checks the final directory again afterwards.
func (c *Client) checkTransferParent(ctx context.Context, p string) error {
	return checkParents(p, func(p string) error {
		_, err := c.ResolvePath(ctx, p)
		return err
	})
}

// UnsafeDestinationMode reports whether a destination folder's mode lets any
// local user unlink or replace entries in it (world-writable without the
// sticky bit, such as 0777).
func UnsafeDestinationMode(mode fs.FileMode) bool {
	return mode.Perm()&0o002 != 0 && mode&fs.ModeSticky == 0
}

// UnsafeDestinations lists the unique existing remote parent folders of the
// file items in items that satisfy UnsafeDestinationMode, in the order first
// encountered. Missing parents (created during enqueue) are skipped and checked
// again when files are created.
func (c *Client) UnsafeDestinations(ctx context.Context, items []Item) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, it := range items {
		if it.IsDir {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		dir := path.Clean(path.Dir(it.Dst))
		if seen[dir] {
			continue
		}
		seen[dir] = true
		fi, err := withCtx(ctx, func() (os.FileInfo, error) { return c.c.Stat(dir) })
		if cerr := ctx.Err(); cerr != nil {
			return nil, cerr
		}
		if err != nil {
			continue
		}
		if UnsafeDestinationMode(fi.Mode()) {
			out = append(out, dir)
		}
	}
	return out, nil
}

// checkParents is checkTransferParent with resolve checking one path.
func checkParents(p string, resolve func(string) error) error {
	for {
		err := resolve(p)
		if err == nil {
			return nil
		}
		if !errors.Is(err, fs.ErrNotExist) || p == path.Dir(p) {
			return err
		}
		p = path.Dir(p)
	}
}
