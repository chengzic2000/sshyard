package app

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Licoy/sshyard/internal/assets"
	"github.com/Licoy/sshyard/internal/sftpsvc"
	"github.com/Licoy/sshyard/locales"
	"github.com/egoist/mygo/ui"
)

func stubLocalDrives(t *testing.T, enabled bool, fast func() []sftpsvc.Drive, detail func(context.Context) []sftpsvc.Drive) {
	t.Helper()
	prevSup, prevFast, prevDetail := supportsLocalDrives, localDrivesFast, localDrivesDetail
	supportsLocalDrives = func() bool { return enabled }
	if fast != nil {
		localDrivesFast = fast
	}
	if detail != nil {
		localDrivesDetail = detail
	}
	t.Cleanup(func() {
		supportsLocalDrives, localDrivesFast, localDrivesDetail = prevSup, prevFast, prevDetail
	})
}

func TestLocalUpTransitionsToDrivesView(t *testing.T) {
	home := t.TempDir()
	root := filepath.VolumeName(home) + string(filepath.Separator)
	sub := filepath.Join(home, "sub")
	write(t, filepath.Join(sub, "a.txt"), "hello")

	fastDrives := []sftpsvc.Drive{
		{Root: `C:\`, Name: "C:", Kind: sftpsvc.DriveFixed},
		{Root: `D:\`, Name: "D:", Kind: sftpsvc.DriveRemovable},
	}
	detailDone := make(chan struct{})
	detailedDrives := []sftpsvc.Drive{
		{Root: `C:\`, Name: "C:", Label: "Windows", Kind: sftpsvc.DriveFixed, Free: 100 << 30, Total: 500 << 30, HasSpace: true},
		{Root: `D:\`, Name: "D:", Label: "USB", Kind: sftpsvc.DriveRemovable, Free: 20 << 30, Total: 64 << 30, HasSpace: true},
	}
	stubLocalDrives(t, true,
		func() []sftpsvc.Drive { return slices.Clone(fastDrives) },
		func(context.Context) []sftpsvc.Drive {
			defer close(detailDone)
			return slices.Clone(detailedDrives)
		},
	)

	a := &App{winState: testWin(), p: Platform{HomeDir: home}}
	fs := newFilesState(nil)
	t.Cleanup(fs.close)
	l := &fs.local
	a.listLocal(l, sub)
	if l.dir != sub || l.drivesView {
		t.Fatalf("start: dir=%q drivesView=%v", l.dir, l.drivesView)
	}

	// Navigating up from a subfolder goes to its parent folder.
	a.localUp(l)
	if l.dir != home || l.drivesView {
		t.Fatalf("after first up: dir=%q drivesView=%v, want %q", l.dir, l.drivesView, home)
	}

	// Navigating up from the volume root enters the "This PC" drives view and
	// closes any active search.
	l.dir = root
	l.toggleSearch()
	if l.search == nil {
		t.Fatal("expected search open")
	}
	a.localUp(l)
	if !l.drivesView || l.dir != "" || !l.loaded {
		t.Fatalf("at drives: drivesView=%v dir=%q loaded=%v", l.drivesView, l.dir, l.loaded)
	}
	if l.search != nil {
		t.Fatal("expected search closed when entering drives view")
	}
	if len(l.drives) != 2 || l.drives[0].Root != `C:\` || l.drives[1].Root != `D:\` {
		t.Fatalf("fast drives = %+v", l.drives)
	}

	// Background detail probe enriches volume labels and free space once drained.
	select {
	case <-detailDone:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for background drive detail probe")
	}
	deadline := time.Now().Add(5 * time.Second)
	for l.drivesLoading && time.Now().Before(deadline) {
		a.drain()
		time.Sleep(5 * time.Millisecond)
	}
	a.drain()
	if l.drivesLoading || len(l.drives) != 2 || l.drives[0].Label != "Windows" || !l.drives[0].HasSpace {
		t.Fatalf("detailed drives = %+v (loading=%v)", l.drives, l.drivesLoading)
	}

	// On non-Windows platforms, going up from root stays at root and never enters drivesView.
	stubLocalDrives(t, false, nil, nil)
	l2 := &newFilesState(nil).local
	a.listLocal(l2, root)
	a.localUp(l2)
	if l2.drivesView || l2.dir != root {
		t.Fatalf("non-Windows up from root: drivesView=%v dir=%q, want %q", l2.drivesView, l2.dir, root)
	}
}

func TestLocalDriveOpenAndFailureKeepsDrivesView(t *testing.T) {
	validDir := t.TempDir()
	missingDir := filepath.Join(validDir, "unready-drive")
	write(t, filepath.Join(validDir, "ok.txt"), "ok")

	stubLocalDrives(t, true,
		func() []sftpsvc.Drive {
			return []sftpsvc.Drive{
				{Root: validDir, Name: "C:", Kind: sftpsvc.DriveFixed},
				{Root: missingDir, Name: "F:", Kind: sftpsvc.DriveOptical},
			}
		},
		func(context.Context) []sftpsvc.Drive { return nil },
	)

	a := &App{winState: testWin(), p: Platform{HomeDir: validDir}}
	fs := newFilesState(nil)
	t.Cleanup(fs.close)
	l := &fs.local
	a.openLocalDrives(l)

	// Opening an unreadable/unready drive reports an error while keeping the user in drivesView.
	a.listLocal(l, missingDir)
	if !l.drivesView || l.dir != "" || l.err == "" || !l.listErr {
		t.Fatalf("after failed open: drivesView=%v dir=%q err=%q listErr=%v", l.drivesView, l.dir, l.err, l.listErr)
	}

	// Opening a valid drive exits drivesView and clears the listing error.
	a.listLocal(l, validDir)
	if l.drivesView || l.dir != validDir || l.err != "" || l.listErr {
		t.Fatalf("after valid open: drivesView=%v dir=%q err=%q listErr=%v", l.drivesView, l.dir, l.err, l.listErr)
	}
}

func TestLocalDrivesViewSafetyGuards(t *testing.T) {
	home := t.TempDir()
	fastCalls := 0
	stubLocalDrives(t, true,
		func() []sftpsvc.Drive {
			fastCalls++
			return []sftpsvc.Drive{
				{Root: `C:\`, Name: "C:", Label: "System", Kind: sftpsvc.DriveFixed},
				{Root: `D:\`, Name: "D:", Kind: sftpsvc.DriveFixed},
			}
		},
		func(context.Context) []sftpsvc.Drive { return nil },
	)

	picked := make(chan string, 1)
	a := &App{
		winState: testWin(),
		p: Platform{
			HomeDir: home,
			PickFolder: func(_, start string) (string, error) {
				picked <- start
				return "", nil
			},
		},
	}
	a.settings.FilesDual = true
	a.settings.DownloadDir = home
	a.conns = map[int]*conn{}

	fs := newFilesState(nil)
	t.Cleanup(fs.close)
	cn := &conn{id: 1, host: assets.Host{ID: "h1"}, fs: fs}
	a.conns[1] = cn
	a.openLocalDrives(&fs.local)

	// Mkdir and NewFile are rejected in drivesView.
	if err := a.Mkdir(cn, false, "folder"); !errors.Is(err, errLocalDirNotDir) {
		t.Fatalf("Mkdir in drivesView: %v, want errLocalDirNotDir", err)
	}
	if err := a.doAsk(cn, &nameAsk{kind: askNewFile, remote: false, value: "a.txt"}); !errors.Is(err, errLocalDirNotDir) {
		t.Fatalf("NewFile in drivesView: %v, want errLocalDirNotDir", err)
	}

	// Paste into local side is disabled in drivesView.
	a.fileClip = &fileClip{pane: 1, remote: true, paths: []string{"/remote.txt"}}
	if a.canPaste(cn, false) {
		t.Fatal("canPaste(local) = true in drivesView, want false")
	}

	// Downloading from remote while local is in drivesView falls back to folder picker.
	m := locales.In("en")
	a.downloadTo(cn, []string{"/remote.txt"}, m)
	select {
	case start := <-picked:
		if start != home {
			t.Fatalf("picker start = %q, want %q", start, home)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("downloadTo did not fall back to PickFolder in drivesView")
	}

	// refreshSides keeps the local pane in drivesView instead of jumping to Home.
	beforeCalls := fastCalls
	a.refreshSides(cn)
	if !fs.local.drivesView || fs.local.dir != "" {
		t.Fatalf("refreshSides escaped drivesView: drivesView=%v dir=%q", fs.local.drivesView, fs.local.dir)
	}
	if fastCalls <= beforeCalls {
		t.Fatal("refreshSides did not refresh local drives")
	}

	// Context menu in drivesView exposes only safe actions.
	fs.local.driveSel = -1
	if got := menuLabels(a.driveContextEntries(cn, m)); !slices.Equal(got, []string{m.Refresh()}) {
		t.Fatalf("blank drive context menu = %q, want [%q]", got, m.Refresh())
	}
	fs.local.driveSel = 0
	want := []string{m.OpenFolder(), m.CopyPath(), "-", m.Refresh()}
	if got := menuLabels(a.driveContextEntries(cn, m)); !slices.Equal(got, want) {
		t.Fatalf("selected drive context menu = %q, want %q", got, want)
	}
}

func TestDriveMenuEntriesAndTypedPath(t *testing.T) {
	dirA, dirB := t.TempDir(), t.TempDir()
	write(t, filepath.Join(dirB, "target.txt"), "ok")
	rootA := filepath.VolumeName(dirA) + string(filepath.Separator)

	stubLocalDrives(t, true,
		func() []sftpsvc.Drive {
			return []sftpsvc.Drive{
				{Root: rootA, Name: sftpsvc.DriveDisplayName(rootA), Label: "Main", Kind: sftpsvc.DriveFixed, Free: 50 << 30, Total: 200 << 30, HasSpace: true},
				{Root: dirB, Name: "D:", Label: "Data", Kind: sftpsvc.DriveFixed},
			}
		},
		func(context.Context) []sftpsvc.Drive { return nil },
	)

	a := &App{winState: testWin(), p: Platform{HomeDir: dirA}}
	fs := newFilesState(nil)
	t.Cleanup(fs.close)
	cn := &conn{id: 7, fs: fs}
	a.listLocal(&fs.local, dirA)
	a.refreshLocalDrives(&fs.local, false)

	m := locales.In("en")
	entries := a.driveMenuEntries(cn, m)
	// Two drives + separator + "This PC".
	if len(entries) != 4 {
		t.Fatalf("menu len = %d, want 4 (%+v)", len(entries), entries)
	}
	if !entries[0].Checked || entries[0].InlineNote == "" {
		t.Errorf("current drive entry = %+v, want Checked and InlineNote", entries[0])
	}
	if entries[1].Checked || entries[3].Label != m.ThisPC() || entries[3].Checked {
		t.Errorf("other entries = %+v", entries)
	}

	// Clicking another drive navigates to it.
	entries[1].Do()
	if fs.local.dir != dirB || fs.local.drivesView {
		t.Fatalf("after clicking D: dir=%q drivesView=%v, want %q", fs.local.dir, fs.local.drivesView, dirB)
	}

	// Clicking "This PC" enters drivesView.
	entries[3].Do()
	if !fs.local.drivesView || fs.local.dir != "" {
		t.Fatalf("after clicking This PC: drivesView=%v dir=%q", fs.local.drivesView, fs.local.dir)
	}
	if !a.driveMenuEntries(cn, m)[3].Checked {
		t.Error("expected This PC entry checked while in drivesView")
	}

	// Typed Windows drive shorthand expands to root, and relative paths are ignored in drivesView.
	if got := typedPath("d:", dirA, dirA, false); got != `D:\` {
		t.Errorf("typedPath(d:) = %q, want %q", got, `D:\`)
	}
	if got := typedPath("  'c:'  ", "", dirA, false); got != `C:\` {
		t.Errorf("typedPath('c:') = %q, want %q", got, `C:\`)
	}
	if got := typedPath("relative", "", dirA, false); got != "" {
		t.Errorf("typedPath(relative) in drivesView = %q, want empty", got)
	}
	if got := typedPath("~", "", dirA, false); got != dirA {
		t.Errorf("typedPath(~) in drivesView = %q, want %q", got, dirA)
	}

	// Typing an existing absolute path from drivesView exits drivesView.
	a.goToTyped(cn, false, dirB)
	if fs.local.drivesView || fs.local.dir != dirB {
		t.Fatalf("goToTyped from drivesView: drivesView=%v dir=%q, want %q", fs.local.drivesView, fs.local.dir, dirB)
	}

	// Non-Windows keeps bare "d:" as a regular relative path.
	stubLocalDrives(t, false, nil, nil)
	if got := typedPath("d:", dirA, dirA, false); got != filepath.Join(dirA, "d:") {
		t.Errorf("non-Windows typedPath(d:) = %q, want %q", got, filepath.Join(dirA, "d:"))
	}
}

func TestLocalDrivesViewInteraction(t *testing.T) {
	skipWindowsSFTP(t)
	dirC, dirD := t.TempDir(), t.TempDir()
	write(t, filepath.Join(dirC, "from-c.txt"), "c")
	write(t, filepath.Join(dirD, "from-d.txt"), "d")

	drives := []sftpsvc.Drive{
		{Root: dirC, Name: "C:", Label: "Main", Kind: sftpsvc.DriveFixed, Free: 80 << 30, Total: 256 << 30, HasSpace: true},
		{Root: dirD, Name: "D:", Label: "Data", Kind: sftpsvc.DriveFixed, Free: 200 << 30, Total: 512 << 30, HasSpace: true},
	}
	stubLocalDrives(t, true,
		func() []sftpsvc.Drive { return slices.Clone(drives) },
		func(context.Context) []sftpsvc.Drive { return slices.Clone(drives) },
	)

	a, tt, fc, _ := filesPane(t)
	a.listLocal(&fc.fs.local, dirC)
	tt.Frame()

	// Switch drive from the path-bar dropdown.
	mustClick(t, tt, "Switch Drive")
	tt.Frame()
	waitFor(t, tt, "drive dropdown", func() bool { return tt.HasText("Data (D:)") })
	mustClick(t, tt, "Data (D:)")
	waitFor(t, tt, "switched to D", func() bool { return !fc.fs.local.drivesView && fc.fs.local.dir == dirD })

	// Enter "This PC" from the dropdown, then open C: from the drives table.
	mustClick(t, tt, "Switch Drive")
	tt.Frame()
	waitFor(t, tt, "This PC entry", func() bool { return tt.HasText("This PC") })
	mustClick(t, tt, "This PC")
	waitFor(t, tt, "drives view", func() bool { return fc.fs.local.drivesView && tt.HasText("Main (C:)") })

	mustClick(t, tt, "Main (C:)")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	waitFor(t, tt, "entered C", func() bool { return !fc.fs.local.drivesView && fc.fs.local.dir == dirC })
}
