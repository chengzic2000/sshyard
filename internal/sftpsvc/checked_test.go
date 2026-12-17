package sftpsvc

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Licoy/sshyard/internal/sshtest"
	"github.com/Licoy/sshyard/internal/uploadfilter"
	"github.com/pkg/sftp"
)

func TestCheckedBatchCopiesOnlySelectedFiles(t *testing.T) {
	r, remote := queueServer(t)
	c, err := r.get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	local := t.TempDir()
	for _, name := range []string{"up", "down", "untouched"} {
		comparisonFile(t, filepath.Join(local, name), "on disk")
		comparisonFile(t, filepath.Join(remote, name), "on server")
	}
	comparisonFile(t, filepath.Join(local, "a/b/file"), "nested upload")
	comparisonFile(t, filepath.Join(remote, "c/d/file"), "nested download")
	diffs, err := c.CompareDirs(t.Context(), local, remote, uploadfilter.Options{})
	if err != nil {
		t.Fatal(err)
	}
	chosen := map[string]Direction{"up": Upload, "down": Download, "a/b/file": Upload, "c/d/file": Download}
	var batch []CheckedItem
	for _, diff := range diffs {
		if dir, ok := chosen[diff.Rel]; ok {
			batch = append(batch, CheckedItem{Dir: dir, Item: diff.Item(dir)})
		}
	}
	ts := newQueue(r)
	ts.AddCheckedBatch(batch)
	ts.Wait()
	if len(ts.List()) != len(chosen) {
		t.Fatalf("wrong selection: %+v", ts.List())
	}
	for i, tr := range ts.List() {
		if tr.State != Done || tr.Name != batch[i].Item.Rel || tr.Dir != chosen[tr.Name] {
			t.Fatalf("transfer: %+v", tr)
		}
	}
	downloaded(t, filepath.Join(remote, "up"), []byte("on disk"))
	downloaded(t, filepath.Join(local, "down"), []byte("on server"))
	downloaded(t, filepath.Join(remote, "a/b/file"), []byte("nested upload"))
	downloaded(t, filepath.Join(local, "c/d/file"), []byte("nested download"))
	downloaded(t, filepath.Join(remote, "untouched"), []byte("on server"))
	downloaded(t, filepath.Join(local, "untouched"), []byte("on disk"))
}

func TestCheckedTransferRejectsStalePreview(t *testing.T) {
	r, remote := queueServer(t)
	c, err := r.get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	local := t.TempDir()
	for _, name := range []string{"mtime", "removed", "source", "size", "appeared", "deleted"} {
		comparisonFile(t, filepath.Join(local, name), "local")
		if name != "appeared" {
			comparisonFile(t, filepath.Join(remote, name), "remote")
		}
	}
	diffs, err := c.CompareDirs(t.Context(), local, remote, uploadfilter.Options{})
	if err != nil || len(diffs) != 6 {
		t.Fatalf("preview: %+v, %v", diffs, err)
	}
	// The same one-second difference that is tolerated across systems
	// invalidates metadata from the same system.
	setComparisonTime(t, filepath.Join(local, "mtime"), 1)
	setComparisonTime(t, filepath.Join(remote, "source"), 1)
	comparisonFile(t, filepath.Join(remote, "size"), "longer than before")
	comparisonFile(t, filepath.Join(remote, "appeared"), "unexpected")
	for _, name := range []string{"removed", "deleted"} {
		if err := os.Remove(filepath.Join(local, name)); err != nil {
			t.Fatal(err)
		}
	}
	before, other := snapshot(t, local), snapshot(t, remote)
	ts := newQueue(r)
	for _, d := range diffs {
		dir := Upload
		if d.Rel == "source" || d.Rel == "deleted" || d.Rel == "mtime" {
			dir = Download
		}
		ts.AddChecked(dir, d.Item(dir), false)
	}
	ts.Wait()
	for _, tr := range ts.List() {
		if tr.State != Failed || tr.Attempt != 0 || !errors.Is(tr.Err, ErrPlanChanged) {
			t.Errorf("stale transfer: %+v", tr)
		}
	}
	if !reflect.DeepEqual(before, snapshot(t, local)) || !reflect.DeepEqual(other, snapshot(t, remote)) {
		t.Fatal("stale plans wrote files")
	}
}

func TestCheckedTransferRechecksBeforeRename(t *testing.T) {
	r, remote := queueServer(t)
	c, err := r.get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	local := t.TempDir()
	for _, name := range []string{"up", "down", "new"} {
		comparisonFile(t, filepath.Join(local, name), "local")
		if name != "new" {
			comparisonFile(t, filepath.Join(remote, name), "remote")
		}
	}
	diffs, err := c.CompareDirs(t.Context(), local, remote, uploadfilter.Options{})
	if err != nil || len(diffs) != 3 {
		t.Fatalf("preview: %+v, %v", diffs, err)
	}
	ts := newQueue(r)
	ts.beforePartCheck = func(tr *Transfer, _ string) {
		p := tr.Dst
		if tr.Dir == Download {
			p = tr.Src
		}
		if err := os.WriteFile(p, []byte("concurrent change"), 0o600); err != nil {
			t.Error(err)
		}
	}
	for _, d := range diffs {
		dir := Upload
		if d.Rel == "down" {
			dir = Download
		}
		ts.AddChecked(dir, d.Item(dir), false)
	}
	ts.Wait()
	for _, tr := range ts.List() {
		if tr.State != Failed || tr.Attempt != 0 || !errors.Is(tr.Err, ErrPlanChanged) || tr.partOwned {
			t.Fatalf("rename accepted a changed file: %+v", tr)
		}
		downloaded(t, filepath.Join(remote, tr.Name), []byte("concurrent change"))
		downloaded(t, filepath.Join(local, tr.Name), []byte("local"))
	}
}

func TestCheckedRetryKeepsOriginalSnapshots(t *testing.T) {
	r, _ := queueServer(t)
	fake := &sshtest.FakeFS{Files: map[string][]byte{"/f": []byte("original")}}
	r.srv.SFTPHandlers = func() sftp.Handlers {
		h := fake.Handlers()
		h.FileCmd = refuseRename{h.FileCmd}
		return h
	}
	c, err := r.get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "f")
	comparisonFile(t, src, "replacement")
	items, _, err := c.PlanUpload(t.Context(), []string{src}, "/", uploadfilter.Options{})
	if err != nil || len(items) != 1 {
		t.Fatalf("plan: %+v, %v", items, err)
	}
	ts := newQueue(r)
	id := ts.AddChecked(Upload, items[0], false)
	ts.Wait()
	tr := ts.List()[0]
	var status *sftp.StatusError
	if tr.State != Failed || !errors.As(tr.Err, &status) || status.FxCode() != sftp.ErrSSHFxFailure ||
		tr.Attempt != MaxRetries || !tr.partReady {
		t.Fatalf("need a completed part left by a failed rename: %+v", tr)
	}
	setComparisonTime(t, src, 1)
	ts.Retry(id)
	ts.Wait()
	if tr := ts.List()[0]; tr.State != Failed || !errors.Is(tr.Err, ErrPlanChanged) || tr.partOwned {
		t.Fatalf("retry reused stale plan: %+v", tr)
	}
	if string(fake.File("/f")) != "original" || !reflect.DeepEqual(fake.Names(), []string{"/f"}) {
		t.Fatalf("unexpected server files: %v", fake.Names())
	}
}

func TestCheckedUploadHonorsUnsafePolicy(t *testing.T) {
	r, remote := queueServer(t)
	c, err := r.get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(remote, 0o777); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "source")
	comparisonFile(t, src, "approved")
	items, _, err := c.PlanUpload(t.Context(), []string{src}, remote, uploadfilter.Options{})
	if err != nil || len(items) != 1 {
		t.Fatalf("plan: %+v, %v", items, err)
	}
	ts := newQueue(r)
	ts.AddChecked(Upload, items[0], false)
	ts.Wait()
	if tr := ts.List()[0]; tr.State != Failed || !errors.Is(tr.Err, ErrUnsafeDestination) {
		t.Fatalf("without consent: %+v", tr)
	}
	ts.AddChecked(Upload, items[0], true)
	ts.Wait()
	if tr := ts.List()[1]; tr.State != Done {
		t.Fatalf("after consent: %+v", tr)
	}
	downloaded(t, items[0].Dst, []byte("approved"))
}
