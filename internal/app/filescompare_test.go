package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Licoy/sshyard/internal/session"
	"github.com/Licoy/sshyard/internal/settings"
	"github.com/Licoy/sshyard/internal/sftpsvc"
	"github.com/Licoy/sshyard/internal/sshtest"
	"golang.org/x/crypto/ssh"
)

func TestCompareSelection(t *testing.T) {
	k := &compareAsk{}
	k.show([]sftpsvc.Difference{
		{Kind: sftpsvc.DiffSame}, {Kind: sftpsvc.DiffLeftOnly}, {Kind: sftpsvc.DiffRightOnly},
		{Kind: sftpsvc.DiffLeftNewer}, {Kind: sftpsvc.DiffRightNewer},
		{Kind: sftpsvc.DiffConflict}, {Kind: sftpsvc.DiffBlocked},
	})
	check := func(wantUp, wantDown, wantReverse int) {
		t.Helper()
		up, down, reverse := k.selectionCounts()
		if up != wantUp || down != wantDown || reverse != wantReverse {
			t.Fatalf("selection: %d up %d down %d reversed", up, down, reverse)
		}
	}
	if k.filter != compareDifferent || !slices.Equal(k.visible, []int{1, 2, 3, 4, 5, 6}) {
		t.Fatalf("default filter: %v, %v", k.filter, k.visible)
	}
	k.choose(0, sftpsvc.Upload)
	k.choose(1, sftpsvc.Download)
	k.setSelected(5, true)
	k.choose(6, sftpsvc.Download)
	check(0, 0, 0)
	k.setFilter(sftpsvc.DiffLeftNewer)
	k.selectVisible(sftpsvc.Upload)
	check(1, 0, 0)
	k.choose(3, sftpsvc.Download)
	k.choose(3, sftpsvc.Download)
	check(0, 1, 1)
	k.setFilter(compareAll)
	k.selectVisible(sftpsvc.Upload)
	k.selectVisible(sftpsvc.Download)
	check(1, 3, 1)
	if k.rows[5].selected || k.rows[6].selected || k.rows[0].selected {
		t.Fatal("bulk chose an ambiguous, blocked or matching file")
	}
	k.choose(5, sftpsvc.Upload)
	check(2, 3, 1)
	k.setFilter(sftpsvc.DiffLeftNewer)
	k.clearVisible()
	check(2, 2, 0)
	k.setFilter(compareAll)
	k.clearVisible()
	check(0, 0, 0)
}

// Exercise the handlers directly on a local SFTP connection. There are no
// window frames, and callbacks run only when the test drains the dispatch.
func comparisonPane(t *testing.T) (*App, *conn, *dispatchPump) {
	t.Helper()
	skipWindowsSFTP(t)
	server, err := sshtest.Start("127.0.0.1:0", "demo", "secret")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.Close)
	s := session.New(session.Config{
		Addr: server.Addr, User: "demo", HostKey: ssh.FixedHostKey(server.HostKey.PublicKey()),
		Credentials: func(context.Context) (session.Credentials, error) {
			return session.Credentials{Password: "secret"}, nil
		},
	}, session.Options{NoShell: true}, 80, 24)
	t.Cleanup(s.Close)
	s.Start()
	deadline := time.Now().Add(5 * time.Second)
	for s.Client() == nil {
		if st := s.Status(); st.Err != nil || time.Now().After(deadline) {
			t.Fatalf("connect: %+v", st)
		}
		time.Sleep(5 * time.Millisecond)
	}
	client, err := sftpsvc.New(s.Client())
	if err != nil {
		t.Fatal(err)
	}
	fs := newFilesState(nil)
	t.Cleanup(fs.close)
	cn := &conn{s: s, fs: fs}
	pump := newDispatchPump()
	a := &App{p: Platform{Post: pump.post}, settings: settings.Default(), conns: map[int]*conn{cn.id: cn}}
	a.settings.FilesDual, a.settings.UseGitignore = true, true
	fs.remote.client, fs.remote.connects = client, s.Status().Connects
	fs.publish(client, fs.remote.connects, nil)
	fs.transfers.Client = a.transferClient(cn)
	for _, side := range []*sideList{&fs.local.sideList, &fs.remote.sideList} {
		side.dir, err = filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
	}
	return a, cn, pump
}

func TestCompareMixedQueue(t *testing.T) {
	a, cn, pump := comparisonPane(t)
	fs := cn.fs
	write(t, filepath.Join(fs.local.dir, ".gitignore"), "*.ignore\n.gitignore\n")
	write(t, filepath.Join(fs.local.dir, "out.ignore"), "skip")
	write(t, filepath.Join(fs.local.dir, "a", "out"), "up")
	write(t, filepath.Join(fs.remote.dir, "b", "in"), "down")
	write(t, filepath.Join(fs.remote.dir, "other"), "leave here")
	a.compareDirs(cn)
	pump.next(t)
	k := fs.compare
	if k == nil || k.busy || len(k.rows) != 3 {
		t.Fatalf("preview: %+v err=%s", k, fs.remote.err)
	}
	k.selectVisible(sftpsvc.Upload)
	k.setFilter(sftpsvc.DiffRightOnly)
	k.setSelected(k.visible[0], true)
	if len(fs.transfers.List()) != 0 {
		t.Fatal("queued before confirmation")
	}
	a.confirmCompare(cn)
	pump.next(t)
	fs.transfers.Wait()
	trs := fs.transfers.List()
	if len(trs) != 2 || trs[0].Dir != sftpsvc.Upload || trs[1].Dir != sftpsvc.Download ||
		trs[0].State != sftpsvc.Done || trs[1].State != sftpsvc.Done || fs.compare != nil {
		t.Fatalf("transfers: %+v, error: %s", trs, fs.remote.err)
	}
	if read(filepath.Join(fs.remote.dir, "a", "out")) != "up" || read(filepath.Join(fs.local.dir, "b", "in")) != "down" {
		t.Fatal("the selected files did not reach their respective folders")
	}
}

func TestCompareCancelAndStaleResults(t *testing.T) {
	a, cn, pump := comparisonPane(t)
	fs := cn.fs
	write(t, filepath.Join(fs.local.dir, "out"), "up")
	a.compareDirs(cn)
	fs.cancelCompare()
	pump.next(t)
	if fs.compare != nil || fs.remote.err != "" {
		t.Fatal("canceled comparison resurfaced")
	}
	a.compareDirs(cn)
	pump.next(t)
	fs.compare.selectVisible(sftpsvc.Upload)
	a.confirmCompare(cn)
	fs.cancelCompare()
	pump.next(t)
	if fs.unsafeDst != nil || len(fs.transfers.List()) != 0 {
		t.Fatal("canceled preparation survived")
	}
	a.compareDirs(cn)
	pump.next(t)
	fs.compare.selectVisible(sftpsvc.Upload)
	fs.local.dir = t.TempDir()
	a.confirmCompare(cn)
	if fs.compare != nil || fs.remote.err != sftpsvc.ErrPlanChanged.Error() || len(fs.transfers.List()) != 0 {
		t.Fatal("accepted a preview for another folder")
	}
}

func TestCompareUnsafeDestination(t *testing.T) {
	a, cn, pump := comparisonPane(t)
	fs := cn.fs
	write(t, filepath.Join(fs.local.dir, "out"), "up")
	write(t, filepath.Join(fs.remote.dir, "in"), "down")
	if err := os.Chmod(fs.remote.dir, 0o777); err != nil {
		t.Fatal(err)
	}
	prepare := func() {
		t.Helper()
		a.compareDirs(cn)
		pump.next(t)
		fs.compare.selectVisible(sftpsvc.Upload)
		fs.compare.selectVisible(sftpsvc.Download)
		a.confirmCompare(cn)
		pump.next(t)
		if len(fs.transfers.List()) != 0 {
			t.Fatal("part of a mixed selection was queued without approval")
		}
	}
	a.settings.UnsafeUploadDir = settings.UnsafeUploadDeny
	prepare()
	if fs.remote.err != sftpsvc.ErrUnsafeDestination.Error() || fs.unsafeDst != nil {
		t.Fatal("deny policy did not stop comparison uploads")
	}
	a.settings.UnsafeUploadDir = settings.UnsafeUploadAsk
	prepare()
	if fs.unsafeDst == nil || !slices.Equal(fs.unsafeDst.dirs, []string{fs.remote.dir}) {
		t.Fatal("unsafe folder was not presented for approval")
	}
	fs.unsafeDst.remember = true
	cn.s.Close()
	a.approveUnsafeDst(cn, fs.unsafeDst)
	if fs.remote.err != sftpsvc.ErrPlanChanged.Error() || len(fs.transfers.List()) != 0 || fs.trustedUnsafeDirs[fs.remote.dir] {
		t.Fatal("expired session accepted approval")
	}
}

func TestCompareCheckedDownload(t *testing.T) {
	a, cn, pump := comparisonPane(t)
	fs := cn.fs
	write(t, filepath.Join(fs.remote.dir, "in"), "server")
	a.compareDirs(cn)
	pump.next(t)
	fs.compare.selectVisible(sftpsvc.Download)
	dst := filepath.Join(fs.local.dir, "in")
	write(t, dst, "appeared after the scan")
	a.confirmCompare(cn)
	fs.transfers.Wait()
	trs := fs.transfers.List()
	if len(trs) != 1 || trs[0].State != sftpsvc.Failed || !errors.Is(trs[0].Err, sftpsvc.ErrPlanChanged) ||
		read(dst) != "appeared after the scan" {
		t.Fatalf("stale download: %+v", trs)
	}
}

func TestCompareUnsafeApproval(t *testing.T) {
	a, cn, pump := comparisonPane(t)
	fs := cn.fs
	write(t, filepath.Join(fs.local.dir, "out"), "up")
	write(t, filepath.Join(fs.remote.dir, "in"), "down")
	if err := os.Chmod(fs.remote.dir, 0o777); err != nil {
		t.Fatal(err)
	}
	a.compareDirs(cn)
	pump.next(t)
	fs.compare.selectVisible(sftpsvc.Upload)
	fs.compare.selectVisible(sftpsvc.Download)
	a.confirmCompare(cn)
	pump.next(t)
	if fs.unsafeDst == nil || len(fs.transfers.List()) != 0 {
		t.Fatal("mixed selection not held for approval")
	}
	fs.unsafeDst.remember = true
	a.approveUnsafeDst(cn, fs.unsafeDst)
	fs.transfers.Wait()
	trs := fs.transfers.List()
	if len(trs) != 2 || trs[0].State != sftpsvc.Done || trs[1].State != sftpsvc.Done ||
		fs.unsafeDst != nil || !fs.trustedUnsafeDirs[fs.remote.dir] {
		t.Fatalf("approved batch: %+v", trs)
	}
}
