package sftpsvc

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Licoy/sshyard/internal/session"
	"github.com/Licoy/sshyard/internal/sshtest"
	"github.com/Licoy/sshyard/internal/uploadfilter"
	"github.com/pkg/sftp"
)

// redialer serves a queue's Client: one connection, dialed again once
// it is dropped.
type redialer struct {
	t   *testing.T
	srv *sshtest.Server
	kh  *session.KnownHosts
	mu  sync.Mutex
	c   *Client
	n   atomic.Int32
}

func (r *redialer) get(ctx context.Context) (*Client, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.c != nil {
		if _, err := r.c.Home(); err == nil {
			return r.c, nil
		}
		r.c.Close()
		r.c = nil
	}
	conn, err := session.Dial(ctx, session.Config{Addr: r.srv.Addr, User: "demo", HostKey: r.kh.Callback(),
		Credentials: func(context.Context) (session.Credentials, error) {
			return session.Credentials{Password: "secret"}, nil
		}})
	if err != nil {
		return nil, err
	}
	r.t.Cleanup(func() { conn.Close() })
	c, err := New(conn)
	if err != nil {
		return nil, err
	}
	r.n.Add(1)
	r.c = c
	return c, nil
}

func queueServer(t *testing.T) (*redialer, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("sftp test server does not support Windows paths")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv, err := sshtest.Start("127.0.0.1:0", "demo", "secret")
	if err != nil {
		t.Fatal(err)
	}
	srv.SFTPRoot = root
	t.Cleanup(srv.Close)
	kh, _ := session.OpenKnownHosts(filepath.Join(t.TempDir(), "kh"))
	kh.Add(srv.Addr, srv.HostKey.PublicKey())
	return &redialer{t: t, srv: srv, kh: kh}, root
}

func newQueue(r *redialer) *Transfers {
	return &Transfers{Client: r.get, Logf: func(string, ...any) {}, Backoff: func(int) time.Duration { return 10 * time.Millisecond }}
}

// tree makes 200 files in 3 levels of folders under dir/name, and an
// empty folder.
func tree(t *testing.T, dir, name string) {
	n := 0
	for a := range 4 {
		for b := range 5 {
			p := filepath.Join(dir, name, fmt.Sprintf("a%d", a), fmt.Sprintf("b%d", b), "c")
			if err := os.MkdirAll(p, 0o755); err != nil {
				t.Fatal(err)
			}
			for f := range 10 {
				body := strings.Repeat(fmt.Sprintf("file %d %d %d\n", a, b, f), n%50+1)
				os.WriteFile(filepath.Join(p, fmt.Sprintf("f%d.log", f)), []byte(body), 0o640)
				n++
			}
		}
	}
	os.MkdirAll(filepath.Join(dir, name, "empty"), 0o755)
}

// snapshot is every path under root with its content's hash.
func snapshot(t *testing.T, root string) map[string]string {
	out := map[string]string{}
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			t.Fatal(err)
		}
		rel, _ := filepath.Rel(root, p)
		if d.IsDir() {
			out[rel] = "dir"
			return nil
		}
		b, _ := os.ReadFile(p)
		out[rel] = fmt.Sprintf("%x", sha256.Sum256(b))
		return nil
	})
	return out
}

// enqueue makes the plan's folders and queues its files, as the app does.
func enqueue(t *testing.T, c *Client, ts *Transfers, items []Item, dir Direction) {
	for _, it := range items {
		switch {
		case it.IsDir && dir == Upload:
			if err := c.MkdirAll(it.Dst); err != nil {
				t.Fatal(err)
			}
		case it.IsDir:
			os.MkdirAll(it.Dst, 0o755)
		default:
			ts.Add(dir, it.Src, it.Dst, it.Rel)
		}
	}
}

// A folder dropped from Finder comes with a trailing separator; it still
// uploads as itself, not just what is in it.
func TestPlanUploadFolderWithTrailingSeparator(t *testing.T) {
	r, root := queueServer(t)
	local := t.TempDir()
	tree(t, local, "logs")
	ts := newQueue(r)
	c, _ := r.get(context.Background())
	items, _, err := c.PlanUpload(context.Background(), []string{filepath.Join(local, "logs") + string(filepath.Separator)}, root, uploadfilter.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if it := items[0]; !it.IsDir || it.Rel != "logs" || it.Dst != root+"/logs" {
		t.Fatalf("first item %+v, want the folder logs", it)
	}
	enqueue(t, c, ts, items, Upload)
	ts.Wait()
	want := snapshot(t, filepath.Join(local, "logs"))
	if got := snapshot(t, filepath.Join(root, "logs")); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("uploaded tree differs: %d vs %d entries", len(got), len(want))
	}
}

func TestPlanUploadFiltersFolders(t *testing.T) {
	r, remote := queueServer(t)
	c, err := r.get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	local := t.TempDir()
	folder := filepath.Join(local, "project")
	for name, content := range map[string]string{
		"project/.gitignore":    "*.tmp\n!.git/\n",
		"project/.git/config":   "git metadata",
		"project/.Trashes/item": "system file",
		"project/sub/THUMBS.DB": "system file",
		"project/sub/work.tmp":  "ignored",
		"project/sub/keep.txt":  "keep",
		".DS_Store":             "selected",
		"explicit.tmp":          "selected",
	} {
		file := filepath.Join(local, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name        string
		opts        uploadfilter.Options
		wantSkipped []string
	}{
		{name: "both off"},
		{name: "system", opts: uploadfilter.Options{IgnoreSystemFiles: true}, wantSkipped: []string{"project/.Trashes", "project/sub/THUMBS.DB"}},
		{name: "gitignore", opts: uploadfilter.Options{UseGitignore: true}, wantSkipped: []string{"project/.git", "project/sub/work.tmp"}},
		{name: "both on", opts: uploadfilter.Options{IgnoreSystemFiles: true, UseGitignore: true}, wantSkipped: []string{"project/.Trashes", "project/.git", "project/sub/THUMBS.DB", "project/sub/work.tmp"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srcs := []string{folder, filepath.Join(local, ".DS_Store"), filepath.Join(local, "explicit.tmp")}
			items, skipped, err := c.PlanUpload(t.Context(), srcs, remote, tc.opts)
			if err != nil || !slices.Equal(skipped, tc.wantSkipped) {
				t.Fatalf("skipped = %q, err = %v; want %q", skipped, err, tc.wantSkipped)
			}
			want := []string{"project", "project/.Trashes", "project/.Trashes/item", "project/.git", "project/.git/config", "project/.gitignore", "project/sub", "project/sub/THUMBS.DB", "project/sub/keep.txt", "project/sub/work.tmp", ".DS_Store", "explicit.tmp"}
			want = slices.DeleteFunc(want, func(name string) bool {
				return slices.ContainsFunc(tc.wantSkipped, func(skip string) bool {
					return name == skip || strings.HasPrefix(name, skip+"/")
				})
			})
			var got []string
			for _, item := range items {
				got = append(got, item.Rel)
			}
			if !slices.Equal(got, want) {
				t.Fatalf("items = %q; want %q", got, want)
			}
		})
	}
}

func TestQueueUploadsAndDownloadsTrees(t *testing.T) {
	for _, n := range []int{1, 5} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			r, root := queueServer(t)
			local := t.TempDir()
			tree(t, local, "logs")
			ts := newQueue(r)
			ts.SetConcurrency(n)
			var mu sync.Mutex
			most := 0
			ts.OnChange = func() {
				running := 0
				for _, tr := range ts.List() {
					if tr.State == Running {
						running++
					}
				}
				mu.Lock()
				most = max(most, running)
				mu.Unlock()
			}
			ts.onWrite = func(*Transfer, int64) { time.Sleep(time.Millisecond) }
			c, _ := r.get(context.Background())
			items, _, err := c.PlanUpload(context.Background(), []string{filepath.Join(local, "logs")}, root, uploadfilter.Options{})
			if err != nil {
				t.Fatal(err)
			}
			if len(items) != 200+1+4+20+20+1 {
				t.Fatalf("%d items", len(items))
			}
			enqueue(t, c, ts, items, Upload)
			ts.Wait()
			for _, tr := range ts.List() {
				if tr.State != Done {
					t.Fatalf("%s: %v %v", tr.Name, tr.State, tr.Err)
				}
			}
			want := snapshot(t, filepath.Join(local, "logs"))
			if got := snapshot(t, filepath.Join(root, "logs")); fmt.Sprint(got) != fmt.Sprint(want) {
				t.Fatalf("uploaded tree differs: %d vs %d entries", len(got), len(want))
			}
			mu.Lock()
			if most > n {
				t.Errorf("%d ran at once, limit %d", most, n)
			}
			mu.Unlock()

			// and back down
			back := t.TempDir()
			items, _, err = c.PlanDownload(context.Background(), []string{root + "/logs"}, back)
			if err != nil {
				t.Fatal(err)
			}
			enqueue(t, c, ts, items, Download)
			ts.Wait()
			if got := snapshot(t, filepath.Join(back, "logs")); fmt.Sprint(got) != fmt.Sprint(want) {
				t.Fatalf("downloaded tree differs: %d vs %d entries", len(got), len(want))
			}
			// planned again, everything is there already
			items, _, err = c.PlanUpload(context.Background(), []string{filepath.Join(local, "logs")}, root, uploadfilter.Options{})
			if err != nil {
				t.Fatal(err)
			}
			for _, it := range items {
				if !it.IsDir && !it.Exists {
					t.Fatalf("%s not seen as existing", it.Rel)
				}
			}
		})
	}
}

// An uploaded file keeps its mode and modification time, not the part
// file's 0600 and the time it was written.
func TestQueueUploadKeepsModeAndTime(t *testing.T) {
	r, root := queueServer(t)
	local := t.TempDir()
	mod := time.Date(2024, 3, 4, 5, 6, 7, 0, time.UTC)
	for name, mode := range map[string]fs.FileMode{"index.html": 0o644, "run.sh": 0o755} {
		p := filepath.Join(local, name)
		os.WriteFile(p, []byte(name), mode)
		os.Chmod(p, mode)
		os.Chtimes(p, mod, mod)
	}
	ts := newQueue(r)
	ts.Add(Upload, filepath.Join(local, "index.html"), root+"/index.html", "index.html")
	ts.Add(Upload, filepath.Join(local, "run.sh"), root+"/run.sh", "run.sh")
	ts.Wait()
	for name, want := range map[string]fs.FileMode{"index.html": 0o644, "run.sh": 0o755} {
		fi, err := os.Stat(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != want {
			t.Errorf("%s: mode %v, want %v", name, fi.Mode().Perm(), want)
		}
		if !fi.ModTime().Equal(mod) {
			t.Errorf("%s: time %v, want %v", name, fi.ModTime(), mod)
		}
	}
}

func TestQueueUploadMode(t *testing.T) {
	r, root := queueServer(t)
	folder := filepath.Join(t.TempDir(), "folder")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(folder, "nested.txt")
	if err := os.WriteFile(src, []byte("file contents"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "folder"), 0o700); err != nil {
		t.Fatal(err)
	}
	c, err := r.get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	items, _, err := c.PlanUpload(t.Context(), []string{folder}, root, uploadfilter.Options{})
	if err != nil {
		t.Fatal(err)
	}
	ts := newQueue(r)
	ts.SetConcurrency(1)
	ts.SetUploadMode(0o640, true)
	ts.Add(Upload, src, root+"/single.txt", "single.txt")
	enqueue(t, c, ts, items, Upload)
	ts.SetUploadMode(0, true)
	ts.Add(Upload, src, root+"/zero.txt", "zero.txt")
	ts.SetUploadMode(0, false)
	ts.Add(Upload, src, root+"/source.txt", "source.txt")
	ts.Wait()
	for _, tr := range ts.List() {
		if tr.State != Done {
			t.Fatalf("%s: upload state %v, error %v", tr.Name, tr.State, tr.Err)
		}
	}
	for rel, want := range map[string]fs.FileMode{"single.txt": 0o640, "folder/nested.txt": 0o640, "folder": 0o700, "zero.txt": 0, "source.txt": 0o600} {
		info, err := os.Stat(filepath.Join(root, rel))
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s mode = %03o, want %03o", rel, got, want)
		}
	}
}

type rejectingUploadMode struct{ sftp.FileCmder }

func (r rejectingUploadMode) Filecmd(req *sftp.Request) error {
	if req.Method == "Setstat" && req.AttrFlags().Permissions && req.Attributes().FileMode().Perm() == 0o640 {
		return sftp.ErrSSHFxPermissionDenied
	}
	return r.FileCmder.Filecmd(req)
}

func TestQueueUploadModeRejected(t *testing.T) {
	r, _ := queueServer(t)
	h := sftp.InMemHandler()
	h.FileCmd = rejectingUploadMode{h.FileCmd}
	r.srv.SFTPHandlers = func() sftp.Handlers { return h }
	src := filepath.Join(t.TempDir(), "upload.txt")
	if err := os.WriteFile(src, []byte("file contents"), 0o600); err != nil {
		t.Fatal(err)
	}
	ts := newQueue(r)
	ts.SetUploadMode(0o640, true)
	ts.Add(Upload, src, "/upload.txt", "upload.txt")
	ts.Wait()
	if tr := ts.List()[0]; tr.State != Failed || tr.Attempt != 0 || !errors.Is(tr.Err, fs.ErrPermission) {
		t.Fatalf("upload state %v, error %v, want a permission failure", tr.State, tr.Err)
	}
	c, err := r.get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.c.Lstat("/upload.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("final file after denied permissions: %v, want not exist", err)
	}
}

// Uploads go into group-writable (umask 002, shared) and sticky (/tmp)
// folders; only a folder anyone may write to without the sticky bit is
// refused, at once rather than after retries.
func TestQueueUploadDestinationFolderModes(t *testing.T) {
	r, root := queueServer(t)
	src := filepath.Join(t.TempDir(), "install.txt")
	os.WriteFile(src, []byte("install"), 0o644)
	cases := []struct {
		name string
		mode fs.FileMode
		ok   bool
	}{
		{"group", 0o775, true},
		{"setgid", 0o775 | fs.ModeSetgid, true},
		{"sticky", 0o777 | fs.ModeSticky, true},
		{"open", 0o777, false},
	}
	ts := newQueue(r)
	for _, tc := range cases {
		dir := filepath.Join(root, tc.name)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, tc.mode); err != nil {
			t.Fatal(err)
		}
		ts.Add(Upload, src, dir+"/install.txt", tc.name)
	}
	ts.Wait()
	for i, tr := range ts.List() {
		tc := cases[i]
		_, statErr := os.Stat(filepath.Join(root, tc.name, "install.txt"))
		if tc.ok && (tr.State != Done || statErr != nil) {
			t.Errorf("%s: %v %v, upload refused", tc.name, tr.State, tr.Err)
		}
		if !tc.ok && (tr.State != Failed || !errors.Is(tr.Err, ErrUnsafeDestination) || tr.Attempt != 0 || statErr == nil) {
			t.Errorf("%s: %v %v after %d retries, want ErrUnsafeDestination at once", tc.name, tr.State, tr.Err, tr.Attempt)
		}
	}
}

func TestQueueUploadAllowUnsafeHardening(t *testing.T) {
	r, root := queueServer(t)
	openDir := filepath.Join(root, "open")
	if err := os.Mkdir(openDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(openDir, 0o777); err != nil {
		t.Fatal(err)
	}
	safeDir := filepath.Join(root, "safe")
	if err := os.Mkdir(safeDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Authorized upload succeeds into 0777 and skips post-close chtimes by path,
	// whereas a normal 0755 folder preserves mtime.
	src := filepath.Join(t.TempDir(), "di.php")
	if err := os.WriteFile(src, []byte("<?php echo 1;"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldMod := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(src, oldMod, oldMod); err != nil {
		t.Fatal(err)
	}
	ts := newQueue(r)
	ts.AddAllowUnsafe(Upload, src, openDir+"/di.php", "di.php")
	ts.Add(Upload, src, safeDir+"/di.php", "di.php")
	ts.Wait()
	list := ts.List()
	if list[0].State != Done || list[1].State != Done {
		t.Fatalf("uploads failed: %+v", list)
	}
	got, err := os.ReadFile(filepath.Join(openDir, "di.php"))
	if err != nil || string(got) != "<?php echo 1;" {
		t.Fatalf("open upload content = %q, %v", got, err)
	}
	openInfo, err := os.Stat(filepath.Join(openDir, "di.php"))
	if err != nil {
		t.Fatal(err)
	}
	if openInfo.ModTime().Equal(oldMod) {
		t.Fatalf("0777 upload unexpectedly ran chtimes by path: %v", openInfo.ModTime())
	}
	safeInfo, err := os.Stat(filepath.Join(safeDir, "di.php"))
	if err != nil {
		t.Fatal(err)
	}
	if !safeInfo.ModTime().Equal(oldMod) {
		t.Fatalf("0755 upload lost mtime: got %v want %v", safeInfo.ModTime(), oldMod)
	}

	// 2. Resuming in a 0777 folder never reopens the prior part by path: even
	// if an attacker replaces the prior part with a symlink to an outside file,
	// resume creates a fresh O_EXCL part and leaves the outside file untouched.
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("untouched"), 0o600); err != nil {
		t.Fatal(err)
	}
	bigPath := filepath.Join(t.TempDir(), "big.bin")
	big := bigFile(t, bigPath, 256<<10)
	ts2 := newQueue(r)
	paused := make(chan struct{}, 1)
	hold := make(chan struct{})
	var pauseOnce sync.Once
	ts2.onWrite = func(tr *Transfer, done int64) {
		pauseOnce.Do(func() {
			paused <- struct{}{}
			<-hold
		})
	}
	id := ts2.AddAllowUnsafe(Upload, bigPath, openDir+"/big.bin", "big.bin")
	<-paused
	ts2.Pause(id)
	close(hold)
	ts2.Wait()
	firstPart := ts2.List()[0].part
	_ = os.Remove(firstPart)
	if err := os.Symlink(outside, firstPart); err != nil {
		t.Fatal(err)
	}
	ts2.onWrite = nil
	ts2.Resume(id)
	ts2.Wait()
	tr := ts2.List()[0]
	if tr.State != Done {
		t.Fatalf("resumed 0777 upload failed: %+v", tr)
	}
	if tr.part == firstPart {
		t.Fatalf("0777 resume reused previous part name %q", firstPart)
	}
	if got, _ := os.ReadFile(outside); string(got) != "untouched" {
		t.Fatalf("outside symlink target modified during 0777 resume: %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(openDir, "big.bin")); !bytes.Equal(got, big) {
		t.Fatalf("resumed 0777 file content mismatch (got %d bytes, want %d)", len(got), len(big))
	}

	// 3. If the closed part is swapped for a symlink before rename, transfer
	// fails immediately with ErrPartChanged and does not create the destination.
	ts3 := newQueue(r)
	ts3.beforePartCheck = func(tr *Transfer, part string) {
		_ = os.Remove(part)
		_ = os.Symlink(outside, part)
	}
	ts3.AddAllowUnsafe(Upload, src, openDir+"/swapped.php", "swapped.php")
	ts3.Wait()
	tr = ts3.List()[0]
	if tr.State != Failed || !errors.Is(tr.Err, ErrPartChanged) || tr.Attempt != 0 {
		t.Fatalf("swapped symlink part accepted: %+v", tr)
	}
	if _, err := os.Lstat(filepath.Join(openDir, "swapped.php")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("swapped destination created: %v", err)
	}
	if got, _ := os.ReadFile(outside); string(got) != "untouched" {
		t.Fatalf("outside modified: %q", got)
	}

	// 4. Ancestor symlinks remain forbidden even when unsafe destinations are allowed.
	link := filepath.Join(root, "link-open")
	if err := os.Symlink(openDir, link); err != nil {
		t.Fatal(err)
	}
	ts4 := newQueue(r)
	ts4.AddAllowUnsafe(Upload, src, link+"/via-link.php", "via-link.php")
	ts4.Wait()
	tr = ts4.List()[0]
	if tr.State != Failed || !errors.Is(tr.Err, ErrUnsafePath) || tr.Attempt != 0 {
		t.Fatalf("symlink ancestor allowed with AddAllowUnsafe: %+v", tr)
	}
}

func TestUnsafeDestinationsPlanDetection(t *testing.T) {
	r, root := queueServer(t)
	c, err := r.get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	mk := func(rel string, mode fs.FileMode) string {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	open1 := mk("open1", 0o777)
	open2 := mk("safe/open2", 0o777)
	safe := mk("safe", 0o755)
	group := mk("group", 0o775)
	sticky := mk("sticky", 0o777|fs.ModeSticky)
	items := []Item{
		{Dst: open1, IsDir: true},
		{Dst: open1 + "/a.php"},
		{Dst: open1 + "/b.php"},
		{Dst: safe + "/c.php"},
		{Dst: group + "/d.php"},
		{Dst: sticky + "/e.php"},
		{Dst: open2 + "/f.php"},
		{Dst: safe + "/missing-new-sub/g.php"},
	}
	got, err := c.UnsafeDestinations(t.Context(), items)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{open1, open2}
	if !slices.Equal(got, want) {
		t.Fatalf("UnsafeDestinations = %v, want %v", got, want)
	}
}

func bigFile(t *testing.T, p string, n int) []byte {
	data := make([]byte, n)
	rand.Read(data)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return data
}

func waitState(t *testing.T, ts *Transfers, id int, st TransferState) Transfer {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		for _, tr := range ts.List() {
			if tr.ID == id && tr.State == st {
				return tr
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("transfer %d never %v: %+v", id, st, ts.List())
	return Transfer{}
}

func TestQueuePauseResumesAtOffset(t *testing.T) {
	r, root := queueServer(t)
	data := bigFile(t, filepath.Join(root, "big.bin"), 8<<20)
	local := t.TempDir()
	ts := newQueue(r)
	var logs []string
	var mu sync.Mutex
	ts.Logf = func(f string, a ...any) { mu.Lock(); logs = append(logs, fmt.Sprintf(f, a...)); mu.Unlock() }
	var once sync.Once
	var id int
	ts.onWrite = func(tr *Transfer, done int64) {
		if done >= int64(len(data))*4/10 {
			once.Do(func() { go ts.Pause(id) })
			time.Sleep(time.Millisecond)
		}
	}
	dst := filepath.Join(local, "big.bin")
	id = ts.Add(Download, root+"/big.bin", dst, "big.bin")
	waitState(t, ts, id, Paused)
	ts.Wait() // stopped: what it copied is counted
	tr := ts.List()[0]
	if tr.State != Paused {
		t.Fatalf("settled %v", tr.State)
	}
	if tr.Bytes < int64(len(data))*4/10 || tr.Bytes >= int64(len(data)) {
		t.Fatalf("paused at %d", tr.Bytes)
	}
	if LocalExists(dst) {
		t.Fatal("a paused download is at its destination")
	}
	if fi, err := os.Stat(tr.part); err != nil || fi.Size() == 0 {
		t.Fatalf("part file: %v", err)
	}
	ts.onWrite = nil
	ts.Resume(id)
	ts.Wait()
	tr = ts.List()[0]
	if tr.State != Done || tr.Offset <= 0 {
		t.Fatalf("resumed: %+v", tr)
	}
	got, _ := os.ReadFile(dst)
	if sha256.Sum256(got) != sha256.Sum256(data) {
		t.Fatal("sha256 differs after resume")
	}
	if LocalExists(tr.part) {
		t.Error("part file left")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(logs) != 1 || !strings.Contains(logs[0], "at offset ") || strings.Contains(logs[0], "at offset 0 ") {
		t.Errorf("logs %q", logs)
	}
}

func TestQueueCancelLeavesNothing(t *testing.T) {
	r, root := queueServer(t)
	local := t.TempDir()
	bigFile(t, filepath.Join(local, "up.bin"), 4<<20)
	bigFile(t, filepath.Join(root, "down.bin"), 4<<20)
	ts := newQueue(r)
	ts.onWrite = func(*Transfer, int64) { time.Sleep(time.Millisecond) }
	up := ts.Add(Upload, filepath.Join(local, "up.bin"), root+"/sub/up.bin", "up.bin")
	down := ts.Add(Download, root+"/down.bin", filepath.Join(local, "down.bin"), "down.bin")
	paused := ts.Add(Download, root+"/down.bin", filepath.Join(local, "p.bin"), "p.bin")
	ts.Pause(paused)
	for _, tr := range ts.List() {
		if tr.State != Running && tr.ID != paused {
			t.Fatalf("%+v", tr)
		}
	}
	time.Sleep(50 * time.Millisecond)
	ts.CancelAll()
	ts.Wait()
	time.Sleep(100 * time.Millisecond) // the upload's part goes after its goroutine ends
	for _, p := range []string{filepath.Join(root, "sub", "up.bin"), ts.List()[0].part, filepath.Join(local, "down.bin"), ts.List()[1].part} {
		if LocalExists(p) {
			t.Errorf("%s left", p)
		}
	}
	for _, tr := range ts.List() {
		if tr.State != Canceled {
			t.Errorf("%s %v", tr.Name, tr.State)
		}
	}
	// A canceled transfer can be retried, from the start.
	ts.onWrite = nil
	ts.Retry(up)
	ts.Retry(down)
	ts.Wait()
	if l := ts.List(); l[0].State != Done || l[1].State != Done || l[0].Offset != 0 {
		t.Fatalf("%+v", l)
	}
}

// A server that stops answering mid-transfer while SSH lives on: a
// pause or a cancel ends the request under way at once, its slot goes to
// the next transfer, and the shared client and the part file's
// semantics (resumed when paused, removed when canceled) are kept.
func TestQueueStopStalledServer(t *testing.T) {
	for _, tc := range []struct {
		name string
		dir  Direction
		stop string
	}{{"download pause", Download, "pause"}, {"download cancel", Download, "cancel"}, {"upload cancel", Upload, "cancel"}} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := queueServer(t)
			data := bytes.Repeat([]byte("0123456789abcdef"), 8<<16) // 8 MiB: more than in flight
			fake := &sshtest.FakeFS{Files: map[string][]byte{"/next": []byte("next")}}
			local := t.TempDir()
			src, dst := "/big", filepath.Join(local, "big")
			if tc.dir == Upload {
				src, dst = dst, "/big"
				if err := os.WriteFile(src, data, 0o644); err != nil {
					t.Fatal(err)
				}
			} else {
				fake.Files["/big"] = data
			}
			r.srv.SFTPHandlers, r.srv.SFTPConn = fake.Handlers, fake.Conn
			defer fake.Resume()
			shared, err := r.get(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			ts := newQueue(r)
			ts.SetConcurrency(1)
			stalled := make(chan struct{})
			var once sync.Once
			ts.onWrite = func(*Transfer, int64) { once.Do(func() { fake.Stop(); close(stalled) }) }
			big := ts.Add(tc.dir, src, dst, "big")
			next := ts.Add(Download, "/next", filepath.Join(local, "next"), "next")
			select {
			case <-stalled:
			case <-time.After(5 * time.Second):
				t.Fatal("the transfer did not start")
			}
			time.Sleep(50 * time.Millisecond) // requests now wait for answers
			if tc.stop == "pause" {
				ts.Pause(big)
			} else {
				ts.Cancel(big)
			}
			deadline := time.Now().Add(time.Second)
			for {
				l := ts.List()
				if !l[0].stopping && l[1].State == Running {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("still stopping a second later: %+v", l)
				}
				time.Sleep(5 * time.Millisecond)
			}
			fake.Resume()
			if _, err := shared.Home(); err != nil {
				t.Fatalf("shared client closed: %v", err)
			}
			// onWrite stays: the transfer goroutine reads it, and once
			// keeps it from stopping the server again.
			if tc.stop == "pause" {
				ts.Resume(big)
			}
			ts.Wait()
			l := ts.List()
			if l[1].ID != next || l[1].State != Done {
				t.Fatalf("next: %+v", l[1])
			}
			if got, _ := os.ReadFile(filepath.Join(local, "next")); string(got) != "next" {
				t.Fatalf("next copied %q", got)
			}
			switch {
			case tc.stop == "pause":
				if l[0].State != Done || l[0].Offset <= 0 {
					t.Fatalf("resumed: %+v", l[0])
				}
				if got, _ := os.ReadFile(dst); !bytes.Equal(got, data) {
					t.Fatal("resumed download differs")
				}
			case l[0].State != Canceled:
				t.Fatalf("canceled: %+v", l[0])
			case tc.dir == Download && (LocalExists(dst) || LocalExists(l[0].part)):
				t.Fatalf("download left %v", l[0].part)
			case tc.dir == Upload && (fake.File(dst) != nil || fake.File(l[0].part) != nil):
				t.Fatalf("upload left %v", fake.Names())
			}
			if n := r.n.Load(); n != 1 {
				t.Fatalf("dialed %d times", n)
			}
		})
	}
}

// Closing the shared client (sudo switched, say) ends the transfers on
// channels it opened: they go on with the next one, as before.
func TestQueueSharedCloseEndsTransferChannel(t *testing.T) {
	r, root := queueServer(t)
	data := bigFile(t, filepath.Join(root, "big.bin"), 4<<20)
	dst := filepath.Join(t.TempDir(), "big.bin")
	ts := newQueue(r)
	var once sync.Once
	ts.onWrite = func(*Transfer, int64) {
		once.Do(func() {
			r.mu.Lock()
			r.c.Close()
			r.mu.Unlock()
		})
	}
	ts.Add(Download, root+"/big.bin", dst, "big.bin")
	ts.Wait()
	tr := ts.List()[0]
	if tr.State != Done || tr.Attempt != 1 || r.n.Load() != 2 {
		t.Fatalf("%+v, dialed %d times", tr, r.n.Load())
	}
	if got, _ := os.ReadFile(dst); !bytes.Equal(got, data) {
		t.Fatal("download differs")
	}
}

func TestQueueRetriesAfterDrop(t *testing.T) {
	r, root := queueServer(t)
	local := t.TempDir()
	data := bigFile(t, filepath.Join(local, "up.bin"), 6<<20)
	ts := newQueue(r)
	var once sync.Once
	// The upload hook counts source reads. Read past the 64 in-flight
	// 32 KiB writes so the client has received replies before we drop.
	// The test server replies in request order, confirming a prefix.
	ts.onWrite = func(_ *Transfer, done int64) {
		if done > 4<<20 {
			once.Do(r.srv.Drop)
		}
	}
	id := ts.Add(Upload, filepath.Join(local, "up.bin"), root+"/up.bin", "up.bin")
	ts.Wait()
	tr := ts.List()[0]
	if tr.ID != id || tr.State != Done || tr.Attempt < 1 || tr.Offset <= 0 {
		t.Fatalf("%+v", tr)
	}
	got, _ := os.ReadFile(filepath.Join(root, "up.bin"))
	if !bytes.Equal(got, data) {
		t.Fatal("content differs after the retry")
	}
	if r.n.Load() < 2 {
		t.Error("never dialed again")
	}
}

// failingPut fails the first write at offset at, and takes the rest.
type failingPut struct {
	sftp.FileWriter
	at   int64
	once *sync.Once
}

func (p failingPut) Filewrite(r *sftp.Request) (io.WriterAt, error) {
	w, err := p.FileWriter.Filewrite(r)
	return failingWriter{w, p}, err
}

type failingWriter struct {
	io.WriterAt
	p failingPut
}

func (w failingWriter) WriteAt(b []byte, off int64) (int, error) {
	failed := false
	if off == w.p.at {
		w.p.once.Do(func() { failed = true })
	}
	if failed {
		return 0, errors.New("disk hiccup")
	}
	return w.WriterAt.WriteAt(b, off)
}

// An upload's writes go out together: one failing leaves the part longer
// than what is good, so the retry resumes where it failed, not at the
// part's end, and leaves no gap.
func TestQueueUploadResumesBeforeFailedWrite(t *testing.T) {
	r, _ := queueServer(t)
	h := sftp.InMemHandler() // one file system for every channel
	h.FilePut = failingPut{h.FilePut, 1 << 20, &sync.Once{}}
	r.srv.SFTPHandlers = func() sftp.Handlers { return h }
	local := t.TempDir()
	data := bigFile(t, filepath.Join(local, "up.bin"), 4<<20)
	ts := newQueue(r)
	ts.Add(Upload, filepath.Join(local, "up.bin"), "/up.bin", "up.bin")
	ts.Wait()
	tr := ts.List()[0]
	if tr.State != Done || tr.Attempt != 1 || tr.Offset != 1<<20 {
		t.Fatalf("%+v", tr)
	}
	c, err := r.get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := c.ReadFileContext(t.Context(), "/up.bin", 8<<20)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("content differs after the retry: %v", err)
	}
}

func TestQueueGivesUpAfterRetries(t *testing.T) {
	r, root := queueServer(t)
	ts := newQueue(r)
	ts.Client = func(ctx context.Context) (*Client, error) { return nil, errors.New("down") }
	id := ts.Add(Download, root+"/x", filepath.Join(t.TempDir(), "x"), "x")
	ts.Wait()
	tr := ts.List()[0]
	if tr.State != Failed || tr.Attempt != MaxRetries {
		t.Fatalf("%+v", tr)
	}
	// missing files fail at once
	ts.Client = r.get
	ts.Retry(id)
	ts.Wait()
	if tr := ts.List()[0]; tr.State != Failed || tr.Attempt != 0 || !errors.Is(tr.Err, fs.ErrNotExist) {
		t.Fatalf("%+v", tr)
	}
	ts.ClearFinished()
	if len(ts.List()) != 0 {
		t.Error("clear")
	}
}

func TestQueueSourceChangedStartsOver(t *testing.T) {
	r, root := queueServer(t)
	src := filepath.Join(root, "f.bin")
	bigFile(t, src, 2<<20)
	local := t.TempDir()
	ts := newQueue(r)
	var once sync.Once
	var id int
	ts.onWrite = func(tr *Transfer, done int64) {
		if done > 1<<20 {
			once.Do(func() { go ts.Pause(id) })
			time.Sleep(time.Millisecond)
		}
	}
	dst := filepath.Join(local, "f.bin")
	id = ts.Add(Download, src, dst, "f.bin")
	waitState(t, ts, id, Paused)
	ts.Wait()
	data := bigFile(t, src, 3<<20) // the source changed
	ts.onWrite = nil
	ts.Resume(id)
	ts.Wait()
	tr := ts.List()[0]
	got, _ := os.ReadFile(dst)
	if tr.State != Done || tr.Offset != 0 || !bytes.Equal(got, data) {
		t.Fatalf("%+v", tr)
	}
}

func TestOps(t *testing.T) {
	c, root := connect(t)
	p, err := c.CreateFile(root, "a.conf")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.CreateFile(root, "a.conf"); err == nil {
		t.Error("created twice")
	}
	v, err := c.WriteFile(p, []byte("one\n"), Version{})
	if err != nil {
		t.Fatal(err)
	}
	b, v2, err := c.ReadFile(p)
	if err != nil || string(b) != "one\n" || v2 != v {
		t.Fatalf("read %q %v %v/%v", b, err, v, v2)
	}
	// someone else writes it
	time.Sleep(10 * time.Millisecond)
	os.WriteFile(filepath.Join(root, "a.conf"), []byte("theirs\n"), 0o644)
	os.Chtimes(filepath.Join(root, "a.conf"), time.Now().Add(time.Minute), time.Now().Add(time.Minute))
	if _, err := c.WriteFile(p, []byte("mine\n"), v); !errors.Is(err, ErrChanged) {
		t.Fatalf("conflict not seen: %v", err)
	}
	if _, err := c.WriteFile(p, []byte("mine\n"), Version{}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "a.conf")); string(b) != "mine\n" {
		t.Fatalf("%q", b)
	}
	if err := c.Chmod(p, 0o600); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(filepath.Join(root, "a.conf")); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
	q, err := c.Rename(p, "b.conf")
	if err != nil || q != root+"/b.conf" || c.Exists(p) {
		t.Fatalf("rename %q %v", q, err)
	}
	c.CreateFile(root, "c.conf")
	if _, err := c.Rename(q, "c.conf"); !errors.Is(err, fs.ErrExist) {
		t.Errorf("renamed over a file: %v", err)
	}
	os.MkdirAll(filepath.Join(root, "d", "e"), 0o755)
	os.WriteFile(filepath.Join(root, "d", "e", "f"), []byte("x"), 0o644)
	if err := c.Remove(root + "/d"); err != nil || LocalExists(filepath.Join(root, "d")) {
		t.Fatalf("remove dir: %v", err)
	}
	if err := c.Remove(q); err != nil || c.Exists(q) {
		t.Fatalf("remove file: %v", err)
	}

	local := t.TempDir()
	lp, err := CreateLocalFile(local, "x.txt")
	if err != nil {
		t.Fatal(err)
	}
	if lq, err := RenameLocal(lp, "y.txt"); err != nil || LocalExists(lp) || !LocalExists(lq) {
		t.Fatalf("local rename %v", err)
	}
	os.MkdirAll(filepath.Join(local, "z", "w"), 0o755)
	if err := RemoveLocal(filepath.Join(local, "z")); err != nil || LocalExists(filepath.Join(local, "z")) {
		t.Fatal(err)
	}
}

func TestUniqueNameModeAndText(t *testing.T) {
	taken := map[string]bool{"/r/a.txt": true, "/r/a (2).txt": true, "/r/Makefile": true}
	has := func(p string) bool { return taken[p] }
	if got := UniqueName("/r/a.txt", true, has); got != "/r/a (3).txt" {
		t.Error(got)
	}
	if got := UniqueName("/r/Makefile", true, has); got != "/r/Makefile (2)" {
		t.Error(got)
	}
	if got := UniqueName("/r/new.txt", true, has); got != "/r/new.txt" {
		t.Error(got)
	}
	if got := UniqueName("/r/.bashrc", true, func(p string) bool { return p == "/r/.bashrc" }); got != "/r/.bashrc (2)" {
		t.Error(got)
	}
	once := func(p string) func(string) bool { return func(q string) bool { return q == p } }
	for in, want := range map[string]string{
		"/r/report.tar.gz": "/r/report (2).tar.gz",
		"/r/b.TAR.XZ":      "/r/b (2).TAR.XZ",
		"/r/x.gz":          "/r/x (2).gz",
		"/r/.tar.gz":       "/r/.tar (2).gz",
		"/r/v1.2.tar":      "/r/v1.2 (2).tar",
		"/r/notes.star.gz": "/r/notes.star (2).gz",
	} {
		if got := UniqueName(in, true, once(in)); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
	if got := UniqueName(filepath.Join("l", "r.tar.gz"), false, once(filepath.Join("l", "r.tar.gz"))); got != filepath.Join("l", "r (2).tar.gz") {
		t.Error(got)
	}
	for in, want := range map[string]fs.FileMode{"644": 0o644, "0755": 0o755, " 600 ": 0o600} {
		if m, err := ParseMode(in); err != nil || m != want {
			t.Errorf("%q: %v %v", in, m, err)
		}
	}
	for _, bad := range []string{"", "8", "1777", "rwx", "-1"} {
		if _, err := ParseMode(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
	if !IsText([]byte("server {\n  listen 80;\n}\n")) || !IsText([]byte("中文")) || IsText([]byte{0x7f, 'E', 'L', 'F', 0, 1}) || IsText([]byte{0xff, 0xfe, 0x41}) {
		t.Error("IsText")
	}
	gbk := []byte{'-', '-', ' ', 0xd6, 0xd0, 0xce, 0xc4, '\n'} // "-- 中文" in GBK
	if IsText(gbk) || !LooksText(gbk) || LooksText([]byte{0x7f, 'E', 'L', 'F', 0, 1}) {
		t.Error("LooksText")
	}
}
