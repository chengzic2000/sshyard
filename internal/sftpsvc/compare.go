package sftpsvc

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Licoy/sshyard/internal/uploadfilter"
)

// CompareDirs pairs files by their paths below the two selected folders.
// Only names and metadata are compared. Both sides use the local upload
// filter, including for files that are present only on the server.
func (c *Client) CompareDirs(ctx context.Context, local, remote string, opts uploadfilter.Options) ([]Difference, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if local == "" || remote == "" {
		return nil, ErrUnsafePath
	}
	root, err := destinationRoot(filepath.Join(local, ".sshyard-compare"))
	if err != nil {
		return nil, err
	}
	defer root.root.Close()
	resolved, err := withCtx(ctx, func() (string, error) { return c.resolvePath(ctx, remote) })
	if err != nil {
		return nil, err
	}
	pager, err := c.openPager(ctx)
	if err != nil && !errors.Is(err, errNoPager) {
		return nil, err
	}
	if pager != nil {
		defer pager.Close()
	}
	scan := comparison{
		ctx: ctx, client: c, pager: pager, local: root,
		filter: uploadfilter.New(local, opts), seen: make(map[string]bool),
	}
	if err := scan.walk(compareDir{local: local, remote: resolved, left: true, right: true}); err != nil {
		return nil, err
	}
	slices.SortFunc(scan.files, func(a, b Difference) int { return strings.Compare(a.Rel, b.Rel) })
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return scan.files, nil
}

type comparison struct {
	ctx    context.Context
	client *Client
	pager  *dirPager
	local  localDestination
	filter *uploadfilter.Filter
	seen   map[string]bool
	count  int
	files  []Difference
}

type compareDir struct {
	local, remote, rel string
	left, right        bool
	depth              int
}

type filePair struct{ left, right Stamp }

// List both sides of one folder before descending. That lets us prune a
// whole subtree on a link, an ignored folder or a file/directory mismatch.
func (s *comparison) walk(dir compareDir) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if dir.depth >= PlanMaxDepth {
		return ErrPlanTooDeep
	}
	pairs := make(map[string]filePair)
	if dir.left {
		if err := s.listLocal(dir.local, pairs); err != nil {
			return err
		}
	}
	if dir.right {
		if err := s.listRemote(dir.remote, pairs); err != nil {
			return err
		}
	}
	for name, pair := range pairs {
		if err := s.ctx.Err(); err != nil {
			return err
		}
		if err := s.compare(dir, name, pair); err != nil {
			return err
		}
	}
	return nil
}

func (s *comparison) compare(dir compareDir, name string, pair filePair) error {
	rel := path.Join(dir.rel, name)
	d := Difference{Rel: rel, Local: pair.left, Remote: pair.right, Kind: DiffBlocked}
	if SafeName(name) != nil {
		s.files = append(s.files, d)
		return nil
	}
	left, right := pair.left.kind.IsDir(), pair.right.kind.IsDir()
	if skip, err := s.filter.Skip(rel, left || right); err != nil || skip {
		return err
	}
	// Descend only when every existing entry here is a directory.
	if (left || right) && left == pair.left.Exists && right == pair.right.Exists {
		return s.walk(compareDir{
			local: filepath.Join(dir.local, name), remote: path.Join(dir.remote, name),
			rel: rel, left: left, right: right, depth: dir.depth + 1,
		})
	}
	d.Kind = CompareStamps(pair.left, pair.right)
	if d.Kind != DiffBlocked {
		d.LocalPath, d.RemotePath = filepath.Join(dir.local, name), path.Join(dir.remote, name)
	}
	s.files = append(s.files, d)
	return nil
}

func (s *comparison) listLocal(dir string, pairs map[string]filePair) error {
	rel := s.local.relative(dir)
	fi, err := s.local.root.Lstat(rel)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return ErrUnsafePath
	}
	f, err := s.local.root.Open(rel)
	if err != nil {
		return err
	}
	defer f.Close()
	for {
		entries, err := f.ReadDir(256)
		for _, e := range entries {
			if err := s.ctx.Err(); err != nil {
				return err
			}
			s.count++
			if s.count > PlanMaxEntries {
				return ErrPlanTooLarge
			}
			info, err := e.Info()
			if err != nil {
				return err
			}
			pairs[e.Name()] = filePair{left: stamp(info)}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (s *comparison) listRemote(dir string, pairs map[string]filePair) error {
	key, err := withCtx(s.ctx, func() (string, error) { return s.client.c.RealPath(dir) })
	if err != nil {
		return err
	}
	if s.seen[key] {
		return ErrPlanLoop
	}
	s.seen[key] = true
	if s.pager == nil {
		// SCP, sudo, containers and servers with only one SFTP channel.
		entries, err := s.client.readDir(s.ctx, dir)
		if err != nil {
			return err
		}
		return s.pairRemote(entries, pairs)
	}
	err = s.pager.each(dir, func(batch []fs.FileInfo) error { return s.pairRemote(batch, pairs) })
	if cerr := s.ctx.Err(); cerr != nil {
		return cerr
	}
	return err
}

func (s *comparison) pairRemote(batch []fs.FileInfo, pairs map[string]filePair) error {
	for _, info := range batch {
		if err := s.ctx.Err(); err != nil {
			return err
		}
		name := info.Name()
		pair := pairs[name]
		if pair.right.Exists {
			return ErrPlanChanged // inconsistent listing
		}
		if !pair.left.Exists {
			s.count++
			if s.count > PlanMaxEntries {
				return ErrPlanTooLarge
			}
		}
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") {
			continue // impossible names never become paths
		}
		pair.right = stamp(info)
		pairs[name] = pair
	}
	return nil
}
