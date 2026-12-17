package app

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/Licoy/sshyard/internal/layout"
	"github.com/Licoy/sshyard/internal/settings"
	"github.com/Licoy/sshyard/internal/sftpsvc"
	"github.com/egoist/mygo/ui"
)

func TestHiddenFileToggleKeepsOnlyVisibleSelections(t *testing.T) {
	fs := newFilesState(nil)
	es := []sftpsvc.Entry{{Name: "..", IsDir: true}, {Name: ".hidden", IsDir: true}, {Name: "regular"}}
	fs.local.show("/local", es)
	fs.local.only(1)
	fs.local.chosen.Add("regular")
	fs.local.reveal = "pending"
	fs.local.search = &fileSearch{query: "hidden", results: []sftpsvc.Match{{Entry: es[1]}}, sel: 0}

	fs.local.setShowHidden(false)
	if !slices.Equal(fs.local.entries, []sftpsvc.Entry{es[0], es[2]}) {
		t.Fatalf("wrong visibility after hiding: %v", fs.local.entries)
	}
	if fs.local.sel != -1 || !slices.Equal(fs.local.picked(), []sftpsvc.Entry{es[2]}) {
		t.Fatalf("wrong selection after hiding: row %d, chosen %v", fs.local.sel, fs.local.picked())
	}
	if fs.local.reveal != "pending" {
		t.Fatal("visibility change consumed the pending reveal")
	}
	if sr := fs.local.search; sr.query != "hidden" || len(sr.results) != 0 || sr.sel != -1 {
		t.Fatalf("search retained old results or dropped its query: %+v", sr)
	}
	fs.local.sort = ui.SortOrder{Column: colSize}
	fs.local.resort()
	if len(fs.local.entries) != 2 {
		t.Fatal("sorting restored hidden entries")
	}
	fs.local.setShowHidden(true)
	if len(fs.local.entries) != 3 || fs.local.chosen.Has(".hidden") {
		t.Fatal("showing hidden entries did not restore the listing or restored a hidden selection")
	}
}

// A side's toggle (its toolbar and menu) saves its own setting: that
// side of every pane and of the next panes follows, the other side not.
func TestHiddenFileToggleSavesSettingPerSide(t *testing.T) {
	a, _ := newTestApp(t)
	fs := a.newFiles()
	a.conns[1] = &conn{id: 1, kind: layout.Files, fs: fs}
	es := []sftpsvc.Entry{{Name: ".hidden"}, {Name: "regular"}}
	fs.remote.show("/remote", es)
	fs.local.show("/local", es)

	a.toggleHidden(false)
	if !a.settings.HideHiddenLocal || a.settings.HideHiddenRemote {
		t.Fatalf("local toggle changed the wrong side: %+v", a.settings)
	}
	if fs.local.showHidden || len(fs.local.entries) != 1 || !fs.remote.showHidden || len(fs.remote.entries) != 2 {
		t.Fatalf("sides after hiding local: local %v, remote %v", fs.local.entries, fs.remote.entries)
	}
	if n := a.newFiles(); n.local.showHidden || !n.remote.showHidden {
		t.Fatal("a new pane does not follow the sides")
	}
	if saved, err := settings.Load(filepath.Join(a.p.DataDir, "settings.json")); err != nil || !saved.HideHiddenLocal || saved.HideHiddenRemote {
		t.Fatalf("toggle was not saved: %+v %v", saved, err)
	}

	a.toggleHidden(true)
	a.toggleHidden(false)
	if a.settings.HideHiddenLocal || !a.settings.HideHiddenRemote || !fs.local.showHidden || fs.remote.showHidden {
		t.Fatalf("sides did not switch on their own: %+v", a.settings)
	}
}

// The shortcut switches the side of the focused files pane its input last
// went to, the remote one while the pane shows no local side, and nothing
// with no files pane focused.
func TestHiddenFileShortcutTogglesActiveSide(t *testing.T) {
	a, _ := newTestApp(t)
	a.page = pageWorkspace
	term := &conn{id: 1, kind: layout.Terminal}
	files := &conn{id: 2, kind: layout.Files, fs: a.newFiles()}
	a.conns[term.id], a.conns[files.id] = term, files
	a.nextConn = 2
	a.ws.Open(term.item())
	tab := a.ws.Open(files.item())

	a.ws.Activate(term.id)
	a.runAction(actToggleHidden)
	if a.settings.HideHiddenLocal || a.settings.HideHiddenRemote {
		t.Fatal("the shortcut acted without a files pane focused")
	}

	a.ws.Activate(files.id)
	if tab.Focused().ID != files.id {
		t.Fatal("files pane not focused")
	}
	s := a.settings
	s.FilesDual = true
	if err := a.ApplySettings(s); err != nil {
		t.Fatal(err)
	}
	files.fs.localActive = true
	a.runAction(actToggleHidden)
	if !a.settings.HideHiddenLocal || a.settings.HideHiddenRemote {
		t.Fatalf("shortcut on the local side: %+v", a.settings)
	}
	files.fs.localActive = false
	a.runAction(actToggleHidden)
	if !a.settings.HideHiddenLocal || !a.settings.HideHiddenRemote {
		t.Fatalf("shortcut on the remote side: %+v", a.settings)
	}

	// Without the local side, the remote one is switched whatever the
	// input last went to.
	s = a.settings
	s.FilesDual = false
	if err := a.ApplySettings(s); err != nil {
		t.Fatal(err)
	}
	files.fs.localActive = true
	a.runAction(actToggleHidden)
	if !a.settings.HideHiddenLocal || a.settings.HideHiddenRemote {
		t.Fatalf("shortcut without a local side: %+v", a.settings)
	}
}

func TestHiddenFileSettingsApplyToExistingAndNewPanes(t *testing.T) {
	a, _ := newTestApp(t)
	fs := a.newFiles()
	a.conns[1] = &conn{id: 1, kind: layout.Files, fs: fs}
	s := a.settings
	s.HideHiddenLocal, s.HideHiddenRemote = true, true
	if err := a.ApplySettings(s); err != nil {
		t.Fatal(err)
	}
	for _, current := range []*filesState{fs, a.newFiles()} {
		if current.remote.showHidden || current.local.showHidden {
			t.Fatal("saved settings did not hide both sides")
		}
	}

	s.HideHiddenRemote = false
	if err := a.ApplySettings(s); err != nil {
		t.Fatal(err)
	}
	if !fs.remote.showHidden || fs.local.showHidden {
		t.Fatal("existing pane did not follow the changed side alone")
	}
}

// Windows' hidden mark hides an entry as a leading dot does; ".." stays.
func TestHiddenEntriesIncludeMarkedHidden(t *testing.T) {
	es := []sftpsvc.Entry{{Name: "..", IsDir: true}, {Name: ".git", IsDir: true}, {Name: "desktop.ini", Hidden: true}, {Name: "src", IsDir: true}}
	if got := visibleEntries(es, false); !slices.Equal(got, []sftpsvc.Entry{es[0], es[3]}) {
		t.Fatalf("visible entries = %v", got)
	}
	if got := visibleEntries(es, true); len(got) != len(es) {
		t.Fatalf("showing hidden entries dropped some: %v", got)
	}
}
