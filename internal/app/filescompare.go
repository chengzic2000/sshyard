package app

import (
	"context"

	"github.com/Licoy/sshyard/internal/session"
	"github.com/Licoy/sshyard/internal/sftpsvc"
	"github.com/Licoy/sshyard/internal/uploadfilter"
	"github.com/egoist/mygo/ui"
)

const (
	compareDifferent sftpsvc.DiffKind  = -1
	compareAll       sftpsvc.DiffKind  = -2
	compareUndecided sftpsvc.Direction = -1
)

// A comparison is a preview. Neither opening it nor changing the filter picks
// files. A conflict has no suggested direction, even when both files exist.
type compareRow struct {
	sftpsvc.Difference
	dir      sftpsvc.Direction
	selected bool
}

func suggestedDirection(kind sftpsvc.DiffKind) sftpsvc.Direction {
	switch kind {
	case sftpsvc.DiffLeftOnly, sftpsvc.DiffLeftNewer:
		return sftpsvc.Upload
	case sftpsvc.DiffRightOnly, sftpsvc.DiffRightNewer:
		return sftpsvc.Download
	}
	return compareUndecided
}

func (r *compareRow) can(dir sftpsvc.Direction) bool {
	switch r.Kind {
	case sftpsvc.DiffLeftOnly:
		return dir == sftpsvc.Upload
	case sftpsvc.DiffRightOnly:
		return dir == sftpsvc.Download
	case sftpsvc.DiffLeftNewer, sftpsvc.DiffRightNewer, sftpsvc.DiffConflict:
		return dir == sftpsvc.Upload || dir == sftpsvc.Download
	}
	return false
}

type compareAsk struct {
	local, remote               string
	client                      *sftpsvc.Client
	options                     uploadfilter.Options
	open, busy                  bool
	preparing                   bool
	cancel                      context.CancelFunc
	rows                        []compareRow
	kinds                       [sftpsvc.DiffBlocked + 1]int
	filter                      sftpsvc.DiffKind
	visible                     []int
	list                        ui.ListState
	uploads, downloads, reverse int
}

func (k *compareAsk) show(diffs []sftpsvc.Difference) {
	k.busy = false
	k.rows = make([]compareRow, len(diffs))
	for i, diff := range diffs {
		k.rows[i] = compareRow{Difference: diff, dir: suggestedDirection(diff.Kind)}
		k.kinds[diff.Kind]++
	}
	k.setFilter(compareDifferent)
}

func (k *compareAsk) setFilter(filter sftpsvc.DiffKind) {
	k.filter, k.list = filter, ui.ListState{}
	k.visible = k.visible[:0]
	for i := range k.rows {
		kind := k.rows[i].Kind
		if filter == compareAll || kind == filter || filter == compareDifferent && kind != sftpsvc.DiffSame {
			k.visible = append(k.visible, i)
		}
	}
}

// Keep the full selection count independent of the current filter and the
// size of the virtual list. A manual reversal can replace a newer file.
func (k *compareAsk) setSelected(i int, selected bool) {
	r := &k.rows[i]
	if r.selected == selected || !r.can(r.dir) {
		return
	}
	delta := 1
	if !selected {
		delta = -1
	}
	r.selected = selected
	if r.dir == sftpsvc.Upload {
		k.uploads += delta
	} else {
		k.downloads += delta
	}
	if suggested := suggestedDirection(r.Kind); suggested != compareUndecided && suggested != r.dir {
		k.reverse += delta
	}
}

func (k *compareAsk) choose(i int, dir sftpsvc.Direction) {
	r := &k.rows[i]
	if r.can(dir) {
		k.setSelected(i, false)
		r.dir = dir
		k.setSelected(i, true)
	}
}

// Bulk selection never picks an ambiguous file or overwrites a newer copy.
// Preserve explicit choices, including those outside the current filter.
func (k *compareAsk) selectVisible(dir sftpsvc.Direction) {
	for _, i := range k.visible {
		r := &k.rows[i]
		if !r.selected && suggestedDirection(r.Kind) == dir {
			k.choose(i, dir)
		}
	}
}

func (k *compareAsk) clearVisible() {
	for _, i := range k.visible {
		k.setSelected(i, false)
	}
}

func (k *compareAsk) selectionCounts() (uploads, downloads, reverse int) {
	return k.uploads, k.downloads, k.reverse
}

func (fs *filesState) cancelCompare() {
	if k := fs.compare; k != nil {
		k.cancel()
		k.open, fs.compare = false, nil
	}
}

func (a *App) canCompare(cn *conn) bool {
	fs := cn.fs
	return a.settings.FilesDual && fs.compare == nil && fs.planning == nil &&
		fs.conflict == nil && fs.unsafeDst == nil && !fs.local.drivesView &&
		fs.local.dir != "" && fs.remote.dir != "" && fs.remote.client != nil &&
		a.filesSessionCurrent(cn, fs.remote.client)
}

func (a *App) filesSessionCurrent(cn *conn, client *sftpsvc.Client) bool {
	if a.conns[cn.id] != cn || cn.fs.remote.client != client {
		return false
	}
	st := cn.s.Status()
	return st.State == session.Connected && st.Connects == cn.fs.remote.connects
}

// A terminal following another folder or a reconnect can change the pane
// while a preview or the unsafe destination question is still open.
func (a *App) compareCurrent(cn *conn, k *compareAsk) bool {
	fs := cn.fs
	return a.filesSessionCurrent(cn, k.client) && a.settings.FilesDual && !fs.local.drivesView &&
		fs.local.dir == k.local && fs.remote.dir == k.remote && a.settings.UploadFilterOptions() == k.options
}

func (a *App) compareDirs(cn *conn) {
	if !a.canCompare(cn) {
		return
	}
	fs := cn.fs
	a.filesErr(cn, true, nil)
	ctx, cancel := context.WithCancel(context.Background())
	k := &compareAsk{
		local: fs.local.dir, remote: fs.remote.dir, client: fs.remote.client,
		options: a.settings.UploadFilterOptions(), open: true, busy: true, cancel: cancel,
	}
	fs.compare = k
	go func() {
		defer cancel()
		diffs, err := k.client.CompareDirs(ctx, k.local, k.remote, k.options)
		a.post(func() {
			if a.compareReady(cn, k, err) {
				k.show(diffs)
			}
		})
	}()
}

func (a *App) compareReady(cn *conn, k *compareAsk, err error) bool {
	if cn.fs.compare != k {
		return false // canceled or superseded
	}
	if err == nil && !a.compareCurrent(cn, k) {
		err = sftpsvc.ErrPlanChanged
	}
	if err != nil {
		cn.fs.cancelCompare()
		a.filesErr(cn, true, err)
		return false
	}
	return true
}

// Only the selected uploads require the remote destination check. Downloads
// in the same selection wait too, so canceling the question queues nothing.
func (a *App) confirmCompare(cn *conn) {
	k := cn.fs.compare
	if k == nil || k.busy || !k.open || !a.compareReady(cn, k, nil) {
		return
	}
	up, down, _ := k.selectionCounts()
	if up+down == 0 {
		return
	}
	ask := &conflictAsk{dir: sftpsvc.Upload, compared: k}
	if up == 0 {
		cn.fs.cancelCompare()
		a.enqueueCompared(cn, ask)
		return
	}
	uploads := make([]sftpsvc.Item, 0, up)
	for i := range k.rows {
		r := &k.rows[i]
		if r.selected && r.dir == sftpsvc.Upload && r.can(r.dir) {
			uploads = append(uploads, r.Item(r.dir))
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	k.busy, k.preparing, k.cancel = true, true, cancel
	go func() {
		defer cancel()
		dirs, err := k.client.UnsafeDestinations(ctx, uploads)
		a.post(func() {
			if a.compareReady(cn, k, err) {
				cn.fs.cancelCompare()
				a.checkUnsafeDst(cn, ask, dirs)
			}
		})
	}()
}

func (a *App) enqueueCompared(cn *conn, ask *conflictAsk) {
	batch := make([]sftpsvc.CheckedItem, 0, ask.compared.uploads+ask.compared.downloads)
	for i := range ask.compared.rows {
		r := &ask.compared.rows[i]
		if !r.selected || !r.can(r.dir) {
			continue
		}
		it := r.Item(r.dir)
		batch = append(batch, sftpsvc.CheckedItem{
			Dir: r.dir, Item: it,
			AllowUnsafe: r.dir == sftpsvc.Upload && ask.allowsUnsafe(it.Dst),
		})
	}
	cn.fs.transfers.AddCheckedBatch(batch)
}
