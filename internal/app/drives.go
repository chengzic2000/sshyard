package app

import (
	"context"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Licoy/sshyard/internal/icons"
	"github.com/Licoy/sshyard/internal/sftpsvc"
	"github.com/Licoy/sshyard/internal/theme"
	"github.com/Licoy/sshyard/locales"
	"github.com/egoist/mygo/ui"
)

// Local drive hooks so tests can exercise Windows drive navigation on any OS.
var (
	supportsLocalDrives = sftpsvc.SupportsLocalDrives
	localDrivesFast     = sftpsvc.LocalDrivesFast
	localDrivesDetail   = sftpsvc.LocalDrives
)

// driveCacheTTL is how long cached drive volume labels and free space are
// reused before the path bar dropdown refreshes them in the background.
const driveCacheTTL = 5 * time.Second

// The columns of the local "This PC" drives table, by ID.
const (
	colDriveSpace = "space"
	colDriveKind  = "kind"
)

var driveColumnWidths = map[string]float32{
	colDriveSpace: 145,
	colDriveKind:  110,
}

// driveIcon returns the Remix Icon representing a drive's type.
func driveIcon(k sftpsvc.DriveKind) *icons.Icon {
	switch k {
	case sftpsvc.DriveRemovable:
		return icons.RemovableDrive
	case sftpsvc.DriveRemote:
		return icons.NetworkDrive
	default:
		return icons.Disk
	}
}

// driveKindLabel returns the localized type name of a drive.
func driveKindLabel(k sftpsvc.DriveKind, m locales.Messages) string {
	switch k {
	case sftpsvc.DriveFixed:
		return m.DriveLocal()
	case sftpsvc.DriveRemovable:
		return m.DriveRemovable()
	case sftpsvc.DriveRemote:
		return m.DriveNetwork()
	case sftpsvc.DriveOptical:
		return m.DriveOptical()
	case sftpsvc.DriveRAM:
		return m.DriveRAM()
	default:
		return m.DriveUnknown()
	}
}

// driveTitle formats a drive for list rows and menus: "Windows (C:)" when a
// volume label is available, else "Local Disk (C:)".
func driveTitle(d sftpsvc.Drive, m locales.Messages) string {
	name := d.Name
	if name == "" {
		name = sftpsvc.DriveDisplayName(d.Root)
	}
	label := strings.TrimSpace(d.Label)
	if label == "" {
		label = driveKindLabel(d.Kind, m)
	}
	return shownName(label) + " (" + shownName(name) + ")"
}

// stopDrives cancels any in-flight background drive probe for this side.
func (l *localSide) stopDrives() {
	if l.driveCancel != nil {
		l.driveCancel()
		l.driveCancel = nil
	}
	l.driveSeq++
	l.drivesLoading = false
}

// localParentDir resolves the target of the local "Up One Folder" action.
// At a volume root on Windows, toDrives is true so the pane enters "This PC".
func localParentDir(dir string, hasDrives bool) (parent string, toDrives bool) {
	if dir == "" {
		return "", hasDrives
	}
	clean := filepath.Clean(dir)
	parent = filepath.Dir(clean)
	if parent == clean {
		if hasDrives {
			return "", true
		}
		return clean, false
	}
	return parent, false
}

// localUp navigates one folder up on the local side, or to "This PC" when at a
// Windows volume root.
func (a *App) localUp(l *localSide) {
	if l.drivesView {
		return
	}
	parent, toDrives := localParentDir(l.dir, supportsLocalDrives())
	if toDrives {
		a.openLocalDrives(l)
		return
	}
	a.listLocal(l, parent)
}

// refreshLocal reloads the current local folder, or re-enumerates local drives
// while in the "This PC" view.
func (a *App) refreshLocal(l *localSide) {
	if l.drivesView {
		a.refreshLocalDrives(l, true)
		return
	}
	a.listLocal(l, l.dir)
}

// openLocalDrives switches the local side to the Windows "This PC" drives view.
func (a *App) openLocalDrives(l *localSide) {
	if !supportsLocalDrives() {
		return
	}
	l.closeSearch()
	l.dropSizes()
	l.chosen.Clear()
	l.sel = -1
	l.entries = nil
	l.listed = nil
	l.dir = ""
	l.loaded = true
	l.drivesView = true
	l.driveSel = -1
	l.driveRows = nil
	if l.listErr {
		l.err, l.listErr = "", false
	}
	a.refreshLocalDrives(l, true)
}

// refreshLocalDrives updates l.drives immediately via the fast kernel listing
// (merging cached labels/space to prevent flicker) and kicks off an async
// probe for labels and capacity when forced or stale.
func (a *App) refreshLocalDrives(l *localSide, force bool) {
	if !supportsLocalDrives() {
		return
	}
	fast := localDrivesFast()
	same := sameDriveSet(l.drives, fast)
	l.drives = sftpsvc.MergeDriveDetails(fast, l.drives)
	if l.driveSel >= len(l.drives) {
		l.driveSel = -1
	}
	if !force && same && !l.drivesAt.IsZero() && time.Since(l.drivesAt) < driveCacheTTL {
		return
	}
	if l.drivesLoading && !force {
		return
	}
	if l.driveCancel != nil {
		l.driveCancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	l.driveCancel = cancel
	l.driveSeq++
	l.drivesLoading = true
	seq := l.driveSeq
	probe := localDrivesDetail
	go func() {
		defer cancel()
		detailed := probe(ctx)
		a.post(func() {
			if l.driveSeq != seq {
				return
			}
			l.drivesLoading = false
			l.driveCancel = nil
			l.drivesAt = time.Now()
			if detailed != nil {
				l.drives = detailed
			}
			if l.driveSel >= len(l.drives) {
				l.driveSel = -1
			}
		})
	}()
}

func sameDriveSet(a, b []sftpsvc.Drive) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !strings.EqualFold(a[i].Root, b[i].Root) || a[i].Kind != b[i].Kind {
			return false
		}
	}
	return true
}

// driveMenuEntries builds the path-bar dropdown menu listing all local drives
// plus a "This PC" entry at the bottom.
func (a *App) driveMenuEntries(cn *conn, m locales.Messages) []menuEntry {
	l := &cn.fs.local
	curRoot := ""
	if !l.drivesView && l.dir != "" {
		if cs := crumbsOf(l.dir, false); len(cs) > 0 {
			curRoot = cs[0].path
		}
	}
	var out []menuEntry
	if len(l.drives) == 0 {
		label := m.NoDrives()
		if l.drivesLoading {
			label = m.Loading()
		}
		out = append(out, menuEntry{Label: label, Disabled: true})
	} else {
		out = make([]menuEntry, 0, len(l.drives)+2)
		for _, d := range l.drives {
			root := d.Root
			en := menuEntry{
				Icon:    driveIcon(d.Kind),
				Label:   driveTitle(d, m),
				Checked: curRoot != "" && strings.EqualFold(curRoot, root),
				Do:      func() { a.listLocal(l, root) },
			}
			if d.HasSpace {
				en.InlineNote = m.DriveFree(humanSize(d.Free))
			}
			out = append(out, en)
		}
	}
	out = append(out, menuSep, menuEntry{
		Icon:    icons.LocalDisk,
		Label:   m.ThisPC(),
		Checked: l.drivesView,
		Do:      func() { a.openLocalDrives(l) },
	})
	return out
}

// driveContextEntries builds the safe context menu for the "This PC" view:
// Open, Copy Path (when a drive is selected) and Refresh only.
func (a *App) driveContextEntries(cn *conn, m locales.Messages) []menuEntry {
	l := &cn.fs.local
	var out []menuEntry
	if l.driveSel >= 0 && l.driveSel < len(l.drives) {
		d := l.drives[l.driveSel]
		root := d.Root
		out = append(out,
			menuEntry{Icon: icons.OpenFile, Label: m.OpenFolder(), Do: func() { a.listLocal(l, root) }},
			menuEntry{Icon: icons.CopyPath, Label: m.CopyPath(), Do: func() { a.svc.WriteClipboard(root) }},
			menuSep,
		)
	}
	return append(out, menuEntry{
		Icon:  icons.Refresh,
		Label: m.Refresh(),
		Do:    func() { a.refreshLocalDrives(l, true) },
	})
}

func driveTableColumns(w, zoom float32, widths map[string]float32, shown []string) []string {
	ids := []string{colName}
	if w == 0 {
		return append(ids, colDriveSpace)
	}
	used := nameLeast * zoom
	for _, id := range []string{colDriveSpace, colDriveKind} {
		cw := driveColumnWidths[id] * zoom
		if u, ok := widths[id]; ok && u > 0 && u < cw {
			cw = u
		}
		room := w
		if slices.Contains(shown, id) {
			room += columnSlack * zoom
		}
		if used+cw > room {
			break
		}
		used += cw
		ids = append(ids, id)
	}
	return ids
}

// driveRowMark records a rendered drive row's index and vertical span.
type driveRowMark struct {
	row         int
	top, bottom float32
}

// driveRowAt returns the index of the drive row nearest y from the previous frame.
func (l *localSide) driveRowAt(y float32) (int, bool) {
	const room = 8
	best, dist := -1, float32(room+1)
	for _, r := range l.driveRows {
		d := max(r.top-y, y-r.bottom, 0)
		if d < dist {
			best, dist = r.row, d
		}
	}
	return best, best >= 0 && dist <= room
}

// driveTable renders the local "This PC" drive list in place of fileTable.
// Drives can only be opened or copied as paths; destructive or transfer file
// actions are intentionally absent.
func (a *App) driveTable(c *ui.Context, cn *conn, m locales.Messages, tok theme.Tokens) {
	l := &cn.fs.local
	ds := l.drives
	if len(ds) == 0 {
		msg := m.NoDrives()
		if l.drivesLoading {
			msg = m.Loading()
		}
		ui.Column(c.Key("ldrives:empty")).Grow(1).FillWidth().Center().Children(func() {
			ui.Text(c, msg).FontSize(theme.Footnote).TextColor(tok.TextMuted)
		})
		return
	}
	l.driveList.Selected = &l.driveSel
	l.driveList.RoundRows = true
	l.driveList.Key = func(i int) any { return ds[i].Root }
	l.driveList.Label = func(i int) string { return driveTitle(ds[i], m) }

	zoom := a.settings.FilesScale()
	ids := driveTableColumns(l.driveWidth, zoom, l.driveList.Columns.Widths, l.driveCols)
	l.driveCols = ids
	cols := make([]ui.TableColumn, len(ids))
	for i, id := range ids {
		switch id {
		case colName:
			cols[i] = ui.TableColumn{ID: id, Title: m.ColName()}
		case colDriveSpace:
			cols[i] = ui.TableColumn{ID: id, Title: m.ColFreeSpace(), Width: driveColumnWidths[id] * zoom, Align: ui.End}
		case colDriveKind:
			cols[i] = ui.TableColumn{ID: id, Title: m.InfoKind(), Width: driveColumnWidths[id] * zoom}
		}
	}

	entries := func() []menuEntry { return a.driveContextEntries(cn, m) }
	menu := func(x, y float32) {
		if idx, ok := l.driveRowAt(y); ok {
			l.driveSel = idx
		} else {
			l.driveSel = -1
		}
		a.openContext(x, y, entries)
		l.refocus = true
	}

	l.driveRows = l.driveRows[:0]
	dense := theme.Dense(*c.Theme())
	dense.FontSize, dense.Spacing = dense.FontSize*zoom, dense.Spacing*zoom
	var tb ui.Element
	ui.Themed(c.Key("ldrives:dense"), dense).Background(ui.Transparent).Grow(1).FillWidth().MinHeight(0).Children(func() {
		tb = ui.Table(c.Key("ldrives"), &l.driveList, cols, len(ds), func(row, col int) {
			d := ds[row]
			on := l.driveSel == row
			muted := tok.TextMuted
			if on {
				muted = tok.AccentText
			}
			switch ids[col] {
			case colName:
				cell := ui.Row(c).Gap(6).Grow(1).MinWidth(0).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, driveIcon(d.Kind).SVG).Size(14*zoom, 14*zoom).Shrink(0).TextColor(muted)
					ui.Text(c, driveTitle(d, m)).SingleLine().Shrink(1)
				})
				cb := cell.Bounds()
				if cb.H > 0 {
					l.driveRows = append(l.driveRows, driveRowMark{row: row, top: cb.Y, bottom: cb.Y + cb.H})
				} else {
					c.Invalidate()
				}
			case colDriveSpace:
				ui.Row(c).Grow(1).Justify(ui.End).AlignItems(ui.Center).Children(func() {
					if d.HasSpace {
						ui.Text(c, humanSize(d.Free)+" / "+humanSize(d.Total)).TextColor(muted).SingleLine()
					}
				})
			case colDriveKind:
				ui.Text(c, driveKindLabel(d.Kind, m)).TextColor(muted).SingleLine().Grow(1)
			}
		}).Grow(1).FillWidth().Label(m.ThisPC())
	})
	b := tb.Bounds()
	if b.W != l.driveWidth {
		l.driveWidth = b.W
		if !slices.Equal(driveTableColumns(b.W, zoom, l.driveList.Columns.Widths, ids), ids) {
			c.Invalidate()
		}
	}
	zoomInput := a.filesZoomInput(cn.fs)
	tb.HandleInput(func(ev ui.InputEvent) bool {
		if zoomInput(ev) {
			return true
		}
		if ev.Kind != ui.InputPointerDown || ev.Button != 1 {
			return false
		}
		menu(b.X+ev.X, b.Y+ev.Y)
		return true
	})
	if l.refocus && a.menu.key != ctxMenuKey {
		l.refocus = false
		tb.Focus()
	}
	if tb.Shortcut(0, ui.KeyEscape) {
		l.driveSel = -1
	}
	if tb.Shortcut(ui.Shift, ui.KeyF10) {
		a.openContext(b.X+theme.Space(6), b.Y+theme.Space(8), entries)
	}
	if tb.Submitted() && l.driveSel >= 0 && l.driveSel < len(ds) {
		a.listLocal(l, ds[l.driveSel].Root)
	}
}

// driveMenuKey is the drop-down menu key for a pane's local drive switcher.
func driveMenuKey(cn *conn) string {
	return "drives:" + strconv.Itoa(cn.id)
}

// driveCrumbLabel is the compact label shown in the local drive switcher button.
func driveCrumbLabel(dir string, drivesView bool, m locales.Messages) string {
	if drivesView {
		return m.ThisPC()
	}
	if cs := crumbsOf(dir, false); len(cs) > 0 {
		return shownName(sftpsvc.DriveDisplayName(cs[0].path))
	}
	return m.ThisPC()
}

// driveCrumbIcon returns the icon for the current local drive switcher button.
func (l *localSide) driveCrumbIcon(curRoot string) *icons.Icon {
	if l.drivesView {
		return icons.LocalDisk
	}
	for _, d := range l.drives {
		if strings.EqualFold(d.Root, curRoot) {
			return driveIcon(d.Kind)
		}
	}
	return icons.Disk
}
