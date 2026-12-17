package sftpsvc

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Licoy/sshyard/internal/sshtest"
	"github.com/Licoy/sshyard/internal/uploadfilter"
)

func TestCompareStamps(t *testing.T) {
	mod := time.Unix(1_700_000_000, 0)
	left := Stamp{Exists: true, Size: 4, ModTime: mod}
	for _, tc := range []struct {
		right Stamp
		want  DiffKind
	}{
		{Stamp{}, DiffLeftOnly},
		{left, DiffSame},
		{Stamp{Exists: true, Size: 4, ModTime: mod.Add(time.Second)}, DiffSame},
		{Stamp{Exists: true, Size: 5, ModTime: mod.Add(-time.Second)}, DiffConflict},
		{Stamp{Exists: true, Size: 4, ModTime: mod.Add(-time.Second - 1)}, DiffLeftNewer},
		{Stamp{Exists: true, Size: 5, ModTime: mod.Add(time.Second + 1)}, DiffRightNewer},
		{Stamp{Exists: true, Size: 4}, DiffConflict},
		{Stamp{Exists: true, Size: 4, ModTime: time.Unix(0, 0)}, DiffConflict},
		{Stamp{Exists: true, kind: fs.ModeSymlink}, DiffBlocked},
		{Stamp{Exists: true, kind: fs.ModeDir}, DiffBlocked},
	} {
		if got := CompareStamps(left, tc.right); got != tc.want {
			t.Errorf("%+v vs %+v: %v, want %v", left, tc.right, got, tc.want)
		}
	}
	if CompareStamps(Stamp{}, left) != DiffRightOnly {
		t.Error("missing left file")
	}
}

func comparisonFile(t *testing.T, p, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	setComparisonTime(t, p, 0)
}

func setComparisonTime(t *testing.T, p string, offset int64) {
	t.Helper()
	mod := time.Unix(1_700_000_000+offset, 0)
	if err := os.Chtimes(p, mod, mod); err != nil {
		t.Fatal(err)
	}
}

func TestPlanFileSnapshots(t *testing.T) {
	r, remote := queueServer(t)
	c, err := r.get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	local := t.TempDir()
	l, p := filepath.Join(local, "f"), filepath.Join(remote, "f")
	comparisonFile(t, l, "local")
	comparisonFile(t, p, "server")
	setComparisonTime(t, l, 10)
	up, _, err := c.PlanUpload(t.Context(), []string{l}, remote, uploadfilter.Options{})
	if err != nil || len(up) != 1 || !up[0].Exists || up[0].Source.Size != 5 || up[0].Target.Size != 6 ||
		CompareStamps(up[0].Source, up[0].Target) != DiffLeftNewer {
		t.Fatalf("upload: %+v, %v", up, err)
	}
	down, _, err := c.PlanDownload(t.Context(), []string{p}, local)
	if err != nil || len(down) != 1 || !down[0].Exists || down[0].Source != up[0].Target || down[0].Target != up[0].Source ||
		CompareStamps(down[0].Source, down[0].Target) != DiffRightNewer {
		t.Fatalf("download: %+v, %v", down, err)
	}
	if err := os.Symlink(l, filepath.Join(local, "link")); err != nil {
		t.Fatal(err)
	}
	linked, _, err := c.PlanUpload(t.Context(), []string{filepath.Join(local, "link")}, remote, uploadfilter.Options{})
	if err != nil || len(linked) != 1 || CompareStamps(linked[0].Source, linked[0].Target) != DiffBlocked {
		t.Fatalf("smart overwrite would follow a link: %+v, %v", linked, err)
	}
}

func TestCompareDirsPairsAndFilters(t *testing.T) {
	r, remote := queueServer(t)
	c, err := r.get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	local := t.TempDir()
	for rel, data := range map[string]string{
		".gitignore": "*.tmp\ncache/\n", "sub/.gitignore": "*.map\n!keep.map\n",
		"sub/both": "abc", "sub/work.tmp": "local", "l/only": "local",
		"cache/scratch": "skip", "mismatch": "a", "newer": "new", "older": "old",
	} {
		comparisonFile(t, filepath.Join(local, rel), data)
	}
	for rel, data := range map[string]string{
		"sub/both": "xyz", "sub/work.tmp": "remote", "r/only": "remote", "cache/file": "skip",
		"sub/skip.map": "skip", "sub/keep.map": "keep", "r/hidden.tmp": "skip", ".git/config": "skip",
		"Thumbs.db": "skip", "mismatch": "aa", "newer": "old", "older": "new",
	} {
		comparisonFile(t, filepath.Join(remote, rel), data)
	}
	setComparisonTime(t, filepath.Join(local, "newer"), 10)
	setComparisonTime(t, filepath.Join(remote, "older"), 10)
	left, right := snapshot(t, local), snapshot(t, remote)
	opts := uploadfilter.Options{IgnoreSystemFiles: true, UseGitignore: true}
	diffs, err := c.CompareDirs(t.Context(), local, remote, opts)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]DiffKind{
		".gitignore": DiffLeftOnly, "sub/.gitignore": DiffLeftOnly, "sub/keep.map": DiffRightOnly,
		"sub/both": DiffSame, "l/only": DiffLeftOnly, "r/only": DiffRightOnly,
		"mismatch": DiffConflict, "newer": DiffLeftNewer, "older": DiffRightNewer,
	}
	got := make(map[string]DiffKind)
	for _, d := range diffs {
		got[d.Rel] = d.Kind
	}
	if !reflect.DeepEqual(got, want) || !slices.IsSortedFunc(diffs, func(a, b Difference) int { return strings.Compare(a.Rel, b.Rel) }) {
		t.Fatalf("differences: %+v", diffs)
	}
	if !reflect.DeepEqual(left, snapshot(t, local)) || !reflect.DeepEqual(right, snapshot(t, remote)) {
		t.Fatal("preview modified files")
	}
}

func TestCompareDirsBlocksUnsafeEntries(t *testing.T) {
	r, remote := queueServer(t)
	c, err := r.get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	local := t.TempDir()
	comparisonFile(t, filepath.Join(local, "folder", "nested"), "local")
	comparisonFile(t, filepath.Join(remote, "folder"), "file")
	comparisonFile(t, filepath.Join(remote, "aux.txt"), "bad name")
	comparisonFile(t, filepath.Join(remote, "other", "nested"), "remote")
	if err := os.Symlink(".", filepath.Join(local, "other")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("folder", filepath.Join(remote, "link")); err != nil {
		t.Fatal(err)
	}
	diffs, err := c.CompareDirs(t.Context(), local, remote, uploadfilter.Options{})
	if err != nil || len(diffs) != 4 {
		t.Fatalf("unsafe scan: %+v, %v", diffs, err)
	}
	for _, d := range diffs {
		if d.Kind != DiffBlocked || d.Item(Upload).Dst != "" || d.Item(Download).Dst != "" {
			t.Fatalf("unsafe result has a usable path: %+v", d)
		}
	}
	if _, err := c.CompareDirs(t.Context(), filepath.Join(local, "other"), remote, uploadfilter.Options{}); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("local root link: %v", err)
	}
	if _, err := c.CompareDirs(t.Context(), local, remote+"/link", uploadfilter.Options{}); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("remote root link: %v", err)
	}
}

func TestCompareDirsPagedLimits(t *testing.T) {
	limit, depth := PlanMaxEntries, PlanMaxDepth
	t.Cleanup(func() { PlanMaxEntries, PlanMaxDepth = limit, depth })
	PlanMaxEntries, PlanMaxDepth = 250, 4
	local := t.TempDir()
	wide := &sshtest.FakeFS{Many: func(s string) (int, bool) { return 100_000, s == "/wide" }}
	c := connectFake(t, wide)
	if diffs, err := c.CompareDirs(t.Context(), local, "/wide", uploadfilter.Options{}); !errors.Is(err, ErrPlanTooLarge) || len(diffs) != 0 {
		t.Fatalf("huge folder: %d results, %v", len(diffs), err)
	}
	if n := wide.Served.Load(); n > int64(PlanMaxEntries)+200 {
		t.Fatalf("pager read %d names", n)
	}
	deep := func(string) ([]sshtest.FakeEntry, bool) {
		return []sshtest.FakeEntry{{Name: "sub", Dir: true}}, true
	}
	for _, tc := range []struct {
		real func(string) string
		want error
	}{
		{nil, ErrPlanTooDeep},
		{func(string) string { return "/deep" }, ErrPlanLoop},
	} {
		c := connectFake(t, &sshtest.FakeFS{List: deep, Real: tc.real})
		if _, err := c.CompareDirs(t.Context(), local, "/deep", uploadfilter.Options{}); !errors.Is(err, tc.want) {
			t.Fatalf("deep folder: %v, want %v", err, tc.want)
		}
	}
}

func TestCompareDirsCancelAndNoPager(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f := &sshtest.FakeFS{
		Many:    func(string) (int, bool) { return 120, true },
		Listing: func(string) { cancel() },
	}
	c := connectFake(t, f)
	local := t.TempDir()
	if files, err := c.CompareDirs(ctx, local, "/tree", uploadfilter.Options{}); !errors.Is(err, context.Canceled) || files != nil {
		t.Fatalf("canceled comparison: %d, %v", len(files), err)
	}
	withoutPager(t)
	files, err := c.CompareDirs(t.Context(), local, "/tree", uploadfilter.Options{})
	if err != nil || len(files) != 120 || files[0].Kind != DiffRightOnly {
		t.Fatalf("single channel: %d, %v", len(files), err)
	}
}
