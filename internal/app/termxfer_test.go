package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/Licoy/sshyard/internal/assets"
	"github.com/Licoy/sshyard/internal/settings"
	"github.com/Licoy/sshyard/internal/xfer"
	"github.com/Licoy/sshyard/locales"
)

func writeFile(t *testing.T, p, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func receive(t *testing.T, s *localSink, f xfer.File, data string) string {
	t.Helper()
	rel, w, err := s.Create(f)
	if err != nil {
		t.Fatalf("create %q: %v", f.Name, err)
	}
	if _, err := w.Write([]byte(data)); err != nil {
		t.Fatal(err)
	}
	if err := w.Commit(); err != nil {
		t.Fatal(err)
	}
	return rel
}

// TestLocalSinkNoOverwrite: a received file never replaces one there,
// nor one received before it with the same name.
func TestLocalSinkNoOverwrite(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.txt"), "mine")
	s := newLocalSink(dir, false)
	if rel := receive(t, s, xfer.File{Name: "a.txt"}, "one"); rel != "a (1).txt" {
		t.Fatalf("saved as %q", rel)
	}
	if rel := receive(t, s, xfer.File{Name: "a.txt"}, "two"); rel != "a (2).txt" {
		t.Fatalf("saved as %q", rel)
	}
	if rel := receive(t, s, xfer.File{Name: "noext"}, "x"); rel != "noext" {
		t.Fatalf("saved as %q", rel)
	}
	if got := readFile(t, filepath.Join(dir, "a.txt")); got != "mine" {
		t.Fatalf("the file there became %q", got)
	}
	if got := readFile(t, filepath.Join(dir, "a (2).txt")); got != "two" {
		t.Fatalf("got %q", got)
	}
	if s.count() != 3 {
		t.Fatalf("count %d", s.count())
	}
}

// TestLocalSinkPartial: a file is written as .part until it is all
// there, and an aborted one leaves nothing.
func TestLocalSinkPartial(t *testing.T) {
	dir := t.TempDir()
	s := newLocalSink(dir, false)
	rel, w, err := s.Create(xfer.File{Name: "big.bin"})
	if err != nil {
		t.Fatal(err)
	}
	w.Write([]byte("half"))
	if _, err := os.Stat(filepath.Join(dir, rel)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the file shows before it all came")
	}
	if _, err := os.Stat(filepath.Join(dir, rel+".part")); err != nil {
		t.Fatal(err)
	}
	w.Abort()
	left, _ := os.ReadDir(dir)
	if len(left) != 0 {
		t.Fatalf("left %v", left)
	}
	if s.count() != 0 {
		t.Fatalf("count %d", s.count())
	}
}

// TestLocalSinkNames: ZMODEM's names lose the server's folders and an
// unsafe one is skipped; trzsz paths stay below the folder, and an
// unsafe one ends the transfer.
func TestLocalSinkNames(t *testing.T) {
	dir := t.TempDir()
	s := newLocalSink(dir, false)
	if rel := receive(t, s, xfer.File{Name: "/etc/passwd"}, "x"); rel != "passwd" {
		t.Fatalf("saved as %q", rel)
	}
	for _, name := range []string{"..", "a/..", "CON", "bad\x01name", ""} {
		if _, _, err := s.Create(xfer.File{Name: name}); !errors.Is(err, xfer.ErrSkip) {
			t.Fatalf("%q: %v", name, err)
		}
	}
	s = newLocalSink(dir, true)
	for _, name := range []string{"../out", "a/../../out", "a//b", "a/CON"} {
		if _, _, err := s.Create(xfer.File{Name: name}); err == nil || errors.Is(err, xfer.ErrSkip) {
			t.Fatalf("%q: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "out")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("wrote outside the folder")
	}
}

// TestLocalSinkFolders: a folder sent whole whose name is taken is saved
// under a new name, with what is in it.
func TestLocalSinkFolders(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "d", "old"), "mine")
	s := newLocalSink(dir, true)
	rel, w, err := s.Create(xfer.File{Name: "d", Dir: true})
	if err != nil || w != nil || rel != "d (1)" {
		t.Fatalf("%q %v %v", rel, w, err)
	}
	if rel := receive(t, s, xfer.File{Name: "d/sub/x.txt"}, "x"); rel != "d (1)/sub/x.txt" {
		t.Fatalf("saved as %q", rel)
	}
	if got := readFile(t, filepath.Join(dir, "d (1)", "sub", "x.txt")); got != "x" {
		t.Fatalf("got %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "d", "sub")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("wrote into the folder there")
	}
}

// TestLocalSinkMode: a received file is never made a program.
func TestLocalSinkMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no permission bits")
	}
	dir := t.TempDir()
	s := newLocalSink(dir, false)
	at := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	rel := receive(t, s, xfer.File{Name: "run.sh", Mode: 0o4777, ModTime: at}, "x")
	fi, err := os.Stat(filepath.Join(dir, rel))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o644 || fi.Mode()&os.ModeSetuid != 0 {
		t.Fatalf("mode %v", fi.Mode())
	}
	if !fi.ModTime().Equal(at) {
		t.Fatalf("modified %v", fi.ModTime())
	}
}

// TestLocalSource: files go as they are; a folder only where folders
// go, with what is in it below its name, links left out.
func TestLocalSource(t *testing.T) {
	dir := t.TempDir()
	top := filepath.Join(dir, "top")
	writeFile(t, filepath.Join(top, "a"), "aa")
	writeFile(t, filepath.Join(top, "sub", "b"), "b")
	file := filepath.Join(dir, "f.txt")
	writeFile(t, file, "fff")
	if runtime.GOOS != "windows" {
		if err := os.Symlink(file, filepath.Join(top, "link")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := newLocalSource([]string{file, top}, false); !errors.Is(err, errXferFolder) {
		t.Fatalf("a folder where files go: %v", err)
	}
	s, err := newLocalSource([]string{file, top}, true)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range s.Files() {
		names = append(names, f.Name)
	}
	want := []string{"f.txt", "top", "top/a", "top/sub", "top/sub/b"}
	if !slices.Equal(names, want) {
		t.Fatalf("listed %q", names)
	}
	if s.count() != 3 || s.Files()[0].Size != 3 || !s.Files()[1].Dir {
		t.Fatalf("count %d, %+v", s.count(), s.Files())
	}
	r, err := s.Open(2)
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 8)
	n, _ := r.Read(b)
	r.Close()
	if string(b[:n]) != "aa" {
		t.Fatalf("read %q", b[:n])
	}
}

// TestDroppedFiles: files dropped on a terminal go with the transfer
// over the protocol chosen for them, once, and only for a while.
func TestDroppedFiles(t *testing.T) {
	now := time.Now()
	x := &xferPane{}
	x.drop([]string{"/a"}, protoTrzsz, now.Add(time.Minute))
	if got := x.takeDropped(protoZmodem, now); got != nil {
		t.Fatalf("taken by the other protocol: %v", got)
	}
	x.drop([]string{"/a"}, protoTrzsz, now.Add(time.Minute))
	if got := x.takeDropped(protoTrzsz, now.Add(2*time.Minute)); got != nil {
		t.Fatalf("taken too late: %v", got)
	}
	x.drop([]string{"/a"}, protoTrzsz, now.Add(time.Minute))
	if got := x.takeDropped(protoTrzsz, now); !slices.Equal(got, []string{"/a"}) {
		t.Fatalf("got %v", got)
	}
	if got := x.takeDropped(protoTrzsz, now); got != nil {
		t.Fatalf("taken twice: %v", got)
	}
	// An upload with files dropped for it asks nothing.
	a := &App{winState: testWin()}
	x.drop([]string{"/b"}, protoTrzsz, time.Now().Add(time.Minute))
	r := a.askXfer(context.Background(), x, 1, protoTrzsz, xferUpload)
	if !slices.Equal(r.paths, []string{"/b"}) {
		t.Fatalf("answer %+v", r)
	}
}

// TestHostTransfersOff: a host saved with transfers off keeps them off,
// and its terminals then take none; a new host takes them.
func TestHostTransfersOff(t *testing.T) {
	a, _ := newTestApp(t)
	m := locales.In("en")
	h, err := a.Store().Add(assets.Host{Name: "box", Address: "example.com", Port: 22, User: "demo", Auth: assets.AuthAsk})
	if err != nil {
		t.Fatal(err)
	}
	sz := []byte("**\x18B00000000000000\r\x8a\x11")
	x := &xferPane{seen: map[string]bool{}}
	if at, _, _ := a.findTransfer(x, h.ID, sz); at < 0 {
		t.Fatal("not taken by default")
	}
	a.openEditor(&h)
	if !a.form.transfers {
		t.Fatal("the editor shows transfers off")
	}
	a.form.transfers = false
	if !a.SaveForm(m) {
		t.Fatal(a.form.err)
	}
	if got, _ := a.Store().Get(h.ID); !got.TransfersOff {
		t.Fatal("not stored")
	}
	if at, _, _ := a.findTransfer(x, h.ID, sz); at >= 0 {
		t.Fatal("taken on a host that turned them off")
	}
	h, _ = a.Store().Get(h.ID)
	a.openEditor(&h)
	if a.form.transfers {
		t.Fatal("the editor shows transfers on")
	}
	a.openEditor(nil)
	if !a.form.transfers {
		t.Fatal("a new host has transfers off")
	}
}

// TestFindTransfer: the shell's transfers are taken while the setting
// and the host let them, the first in the output first, and a trzsz one
// once.
func TestFindTransfer(t *testing.T) {
	st, err := assets.Open(filepath.Join(t.TempDir(), "hosts.json"))
	if err != nil {
		t.Fatal(err)
	}
	off, err := st.Add(assets.Host{Name: "off", Address: "example.com", Port: 22, User: "u", TransfersOff: true})
	if err != nil {
		t.Fatal(err)
	}
	on, err := st.Add(assets.Host{Name: "on", Address: "example.com", Port: 22, User: "u"})
	if err != nil {
		t.Fatal(err)
	}
	a := &App{winState: testWin(), store: st}
	sz := []byte("$ sz f\r\n**\x18B00000000000000\r\x8a\x11")
	tsz := []byte("$ tsz f\r\n::TRZSZ:TRANSFER:S:1.1.6:1700000000100\r\n")
	x := &xferPane{seen: map[string]bool{}}
	if at, zo, to := a.findTransfer(x, on.ID, sz); at >= 0 || zo != nil || to != nil {
		t.Fatal("taken with both protocols off")
	}
	// ZMODEM only ignores trzsz.
	a.xferZmodemOn.Store(true)
	if at, _, to := a.findTransfer(x, on.ID, tsz); at >= 0 || to != nil {
		t.Fatal("trzsz taken while only ZMODEM is on")
	}
	if at, zo, _ := a.findTransfer(x, off.ID, sz); at >= 0 || zo != nil {
		t.Fatal("taken on a host that turned them off")
	}
	if at, zo, _ := a.findTransfer(x, on.ID, sz); at != 8 || zo == nil || zo.Upload {
		t.Fatalf("sz: %d %v", at, zo)
	}
	// trzsz only ignores ZMODEM.
	a.xferZmodemOn.Store(false)
	a.xferTrzszOn.Store(true)
	if at, zo, _ := a.findTransfer(x, on.ID, sz); at >= 0 || zo != nil {
		t.Fatal("ZMODEM taken while only trzsz is on")
	}
	// Both enabled: first in stream wins.
	a.xferZmodemOn.Store(true)
	both := append(append([]byte(nil), tsz...), sz...)
	at, zo, to := a.findTransfer(x, on.ID, both)
	if zo != nil || to == nil || at != len(tsz) {
		t.Fatalf("tsz first: %d %v %v", at, zo, to)
	}
	// tmux shows the magic again as it redraws.
	if _, _, to := a.findTransfer(x, on.ID, tsz); to != nil {
		t.Fatal("the same trzsz transfer taken twice")
	}
	// A local terminal has no saved host.
	if at, zo, _ := a.findTransfer(x, "local", sz); at < 0 || zo == nil {
		t.Fatal("not taken on a local terminal")
	}
}

// TestDropOnRemoteBehavior verifies default drag-and-drop protocol dispatch,
// custom rz/trz arguments, folder handling when trzsz is disabled or default
// is ZMODEM, and AltScreen fallback to confirmation.
func TestDropOnRemoteBehavior(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "app.log")
	writeFile(t, file, "log")
	sub := filepath.Join(dir, "bundle")
	writeFile(t, filepath.Join(sub, "a.txt"), "a")

	t.Run("default zmodem sends custom rz args immediately", func(t *testing.T) {
		srv, shell := startScript(t, "ready")
		a, tt := newTestApp(t)
		c := connected(t, a, tt, srv)
		shell.take()
		s := a.Settings()
		s.SetTrzszEnabled(false)
		s.TerminalTransfer.DropProtocol = settings.TermDropZmodem
		s.TerminalTransfer.RzArgs = "-Ebe"
		if err := a.ApplySettings(s); err != nil {
			t.Fatal(err)
		}
		a.dropOnRemote(c, []string{file})
		if a.xfer.drop != nil {
			t.Fatal("drop opened modal instead of sending directly")
		}
		var got string
		want := "rz -Ebe\r"
		waitFor(t, tt, "rz command", func() bool { got += shell.take(); return len(got) >= len(want) })
		if got != want {
			t.Fatalf("sent %q, want %q", got, want)
		}
		if queued := c.xfer.takeDropped(protoZmodem, time.Now()); !slices.Equal(queued, []string{file}) {
			t.Fatalf("queued dropped files = %v, want [%s]", queued, file)
		}
	})

	t.Run("folder with trzsz disabled shows toast instead of modal", func(t *testing.T) {
		srv, shell := startScript(t, "ready")
		a, tt := newTestApp(t)
		c := connected(t, a, tt, srv)
		shell.take()
		s := a.Settings()
		s.SetTrzszEnabled(false)
		s.TerminalTransfer.DropProtocol = settings.TermDropZmodem
		if err := a.ApplySettings(s); err != nil {
			t.Fatal(err)
		}
		a.toasts = nil
		a.dropOnRemote(c, []string{sub})
		if a.xfer.drop != nil {
			t.Fatal("folder drop opened modal while trzsz is disabled")
		}
		if len(a.toasts) == 0 {
			t.Fatal("expected error toast for folder when trzsz is disabled")
		}
		if got := shell.take(); got != "" {
			t.Fatalf("unexpected shell input %q", got)
		}
	})

	t.Run("default trzsz sends folder with -d and custom args", func(t *testing.T) {
		srv, shell := startScript(t, "ready")
		a, tt := newTestApp(t)
		c := connected(t, a, tt, srv)
		shell.take()
		s := a.Settings()
		s.TerminalTransfer.DropProtocol = settings.TermDropTrzsz
		s.TerminalTransfer.TrzArgs = "-y"
		if err := a.ApplySettings(s); err != nil {
			t.Fatal(err)
		}
		a.dropOnRemote(c, []string{sub})
		if a.xfer.drop != nil {
			t.Fatal("drop opened modal instead of sending directly")
		}
		var got string
		want := "trz -d -y\r"
		waitFor(t, tt, "trz command", func() bool { got += shell.take(); return len(got) >= len(want) })
		if got != want {
			t.Fatalf("sent %q, want %q", got, want)
		}
	})

	t.Run("default zmodem with folder asks before falling back to trz", func(t *testing.T) {
		srv, shell := startScript(t, "ready")
		a, tt := newTestApp(t)
		c := connected(t, a, tt, srv)
		shell.take()
		s := a.Settings()
		s.TerminalTransfer.DropProtocol = settings.TermDropZmodem
		if err := a.ApplySettings(s); err != nil {
			t.Fatal(err)
		}
		a.dropOnRemote(c, []string{sub})
		if a.xfer.drop == nil || !a.xfer.drop.dirs {
			t.Fatalf("expected folder confirmation modal, got %+v", a.xfer.drop)
		}
		if got := shell.take(); got != "" {
			t.Fatalf("unexpected shell input %q", got)
		}
	})

	t.Run("alt screen falls back to confirmation modal", func(t *testing.T) {
		srv, shell := startScript(t, "\x1b[?1049hvim")
		a, tt := newTestApp(t)
		c := connected(t, a, tt, srv)
		waitFor(t, tt, "alt screen", func() bool { return c.s.Term.Modes().AltScreen })
		shell.take()
		s := a.Settings()
		s.TerminalTransfer.DropProtocol = settings.TermDropZmodem
		if err := a.ApplySettings(s); err != nil {
			t.Fatal(err)
		}
		a.dropOnRemote(c, []string{file})
		if a.xfer.drop == nil || !a.xfer.drop.altScreen {
			t.Fatalf("expected AltScreen confirmation modal, got %+v", a.xfer.drop)
		}
		if got := shell.take(); got != "" {
			t.Fatalf("unexpected shell input %q", got)
		}
	})
}

// TestXferAutoDir: a download skips the question only when the setting
// says so and the folder chosen for it is still there and takes files.
func TestXferAutoDir(t *testing.T) {
	root := t.TempDir()
	term, shared := filepath.Join(root, "term"), filepath.Join(root, "shared")
	for _, d := range []string{term, shared} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	gone := filepath.Join(root, "gone")
	for _, tc := range []struct {
		name, mode, termDir, sharedDir, dir, want string
	}{
		{"ask", settings.TermDownloadAsk, term, "", term, ""},
		{"unset asks", "", term, "", term, ""},
		{"terminal folder", settings.TermDownloadDefault, term, "", term, term},
		{"shared folder", settings.TermDownloadDefault, "", shared, shared, shared},
		{"fallback folder", settings.TermDownloadDefault, "", "", shared, shared},
		{"terminal folder gone", settings.TermDownloadDefault, gone, shared, shared, ""},
		{"shared folder gone", settings.TermDownloadDefault, "", gone, term, ""},
		{"no folder", settings.TermDownloadDefault, "", "", "", ""},
		{"fallback gone", settings.TermDownloadDefault, "", "", gone, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := settings.Default()
			s.TerminalTransfer.DownloadAsk = tc.mode
			s.TerminalTransfer.DownloadDir, s.DownloadDir = tc.termDir, tc.sharedDir
			if got := xferAutoDir(s, tc.dir); got != tc.want {
				t.Fatalf("xferAutoDir = %q, want %q", got, tc.want)
			}
		})
	}
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		locked := filepath.Join(root, "locked")
		if err := os.Mkdir(locked, 0o500); err != nil {
			t.Fatal(err)
		}
		s := settings.Default()
		s.TerminalTransfer.DownloadAsk, s.TerminalTransfer.DownloadDir = settings.TermDownloadDefault, locked
		if got := xferAutoDir(s, locked); got != "" {
			t.Fatalf("read-only folder taken: %q", got)
		}
	}
	if entries, _ := os.ReadDir(term); len(entries) != 0 {
		t.Fatalf("probe left %d entries", len(entries))
	}
}

// TestAskXferDownloadDefault: with the default folder chosen a download
// is saved there unasked; asking, or with the folder gone, the question
// opens.
func TestAskXferDownloadDefault(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "sz")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	a := &App{winState: testWin(), p: Platform{HomeDir: home}, conns: map[int]*conn{1: {}}}
	// ask runs a download's question and reports the answer, or nil when
	// the question opened (which it then refuses).
	ask := func() *xferReply {
		t.Helper()
		done := make(chan xferReply, 1)
		go func() { done <- a.askXfer(context.Background(), &xferPane{}, 1, protoZmodem, xferDownload) }()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			a.drain()
			if q := a.xfer.ask; q != nil {
				a.answerXfer(q, xferReply{})
				<-done
				a.drain()
				return nil
			}
			select {
			case r := <-done:
				a.drain()
				return &r
			case <-time.After(5 * time.Millisecond):
			}
		}
		t.Fatal("no answer")
		return nil
	}
	a.settings.TerminalTransfer.DownloadDir = dir
	a.settings.TerminalTransfer.DownloadAsk = settings.TermDownloadAsk
	if r := ask(); r != nil {
		t.Fatalf("asking setting answered %+v", *r)
	}
	a.settings.TerminalTransfer.DownloadAsk = settings.TermDownloadDefault
	if r := ask(); r == nil || r.dir != dir || !r.ok() {
		t.Fatalf("default setting: %+v", r)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if r := ask(); r != nil {
		t.Fatalf("folder gone answered %+v", *r)
	}
}
