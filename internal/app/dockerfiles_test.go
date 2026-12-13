package app

import (
	"bufio"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Licoy/sshyard/internal/layout"
	"github.com/Licoy/sshyard/internal/session"
	"github.com/Licoy/sshyard/internal/sftpsvc"
	"github.com/Licoy/sshyard/internal/sshtest"
	"github.com/Licoy/sshyard/locales"
	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"
)

func TestDockerFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the test server runs commands with /bin/sh")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	hostRoot := t.TempDir()
	p := filepath.Join(root, "container ' notes.txt")
	write(t, p, "from container\n")
	write(t, filepath.Join(hostRoot, "host.txt"), "from host\n")

	var stopped atomic.Bool
	var shellStarts atomic.Int32
	stopped.Store(true)
	run := sshtest.ShellExec(root)
	srv := startMetricSrv(t, func(ch ssh.Channel, cmd string) int {
		script, ok := strings.CutPrefix(cmd, "sudo -n docker exec -i 'c0ffee000001' sh -c ")
		if !ok {
			return 99 // files execs must not run on the SSH host
		}
		if stopped.Load() {
			ch.Stderr().Write([]byte("Error response from daemon: container is not running\n"))
			return 1
		}
		return run(ch, "sh -c "+script)
	})
	srv.SFTPRoot = hostRoot
	srv.Shell = func(ch ssh.Channel, _ sshtest.PTY, _ <-chan sshtest.PTY) int {
		io.WriteString(ch, "$ ")
		in := bufio.NewReader(ch)
		for {
			line, err := in.ReadString('\r')
			if err != nil {
				return 0
			}
			if strings.Contains(line, "sudo -n docker exec -it c0ffee000001 ") {
				shellStarts.Add(1)
			}
		}
	}

	a, tt := newTestApp(t)
	disableAutoReconnect(t, a)
	host := connected(t, a, tt, srv)
	a.docker = &dockerState{conn: host.id, info: session.DockerInfo{Sudo: true,
		Containers: []session.Container{{ID: "c0ffee000001", Name: "web"}}}}
	a.dockerFiles(host, "web")
	tab := a.ws.ActiveTab()
	tc, fc := a.tabPane(tab, layout.Terminal), a.tabPane(tab, layout.Files)
	if tc == nil || tc == host || fc == nil || tc.containerName() != "web" || fc.dockerTarget != tc.dockerTarget {
		t.Fatalf("container tab did not bind its terminal and files: %v", tab.Items())
	}
	a.ShowTool(layout.Files)
	if a.tabPane(tab, layout.Files) != fc {
		t.Fatal("showing an open files pane replaced it")
	}
	waitFor(t, tt, "stopped container", func() bool {
		return fc.fs.remote.openErr != nil && strings.Contains(fc.fs.remote.err, "container is not running")
	})
	if host.s.Status().State != session.Connected {
		t.Fatal("the Docker error affected the host session")
	}
	stopped.Store(false)
	a.listAgain(fc, true)
	waitDockerFiles(t, tt, fc, p)
	checkDockerFileTransfers(t, a, tt, fc, p, &stopped)
	waitFor(t, tt, "initial container shell", func() bool { return shellStarts.Load() == 1 })

	stopped.Store(true)
	a.listAgain(fc, true)
	waitFor(t, tt, "listing error for stopped container", func() bool {
		return strings.Contains(fc.fs.remote.err, "container is not running")
	})
	stopped.Store(false)
	a.listAgain(fc, true)
	waitFor(t, tt, "listing after restart", func() bool { return fc.fs.remote.err == "" })

	hostFileID, err := a.OpenFiles(host.host.ID, openAt{}, host)
	if err != nil {
		t.Fatal(err)
	}
	hostFiles := a.conns[hostFileID]
	waitDockerFiles(t, tt, hostFiles, "host.txt")
	if sameServer(fc, hostFiles) || a.editorWin(hostFiles, true) != nil {
		t.Fatal("a container filesystem was reused for the host")
	}

	srv.Drop()
	waitFor(t, tt, "disconnected files and terminal", func() bool {
		return a.canReconnect(fc) && a.canReconnect(tc)
	})
	a.showPane(tc)
	a.reconnectPane(tc)
	a.reconnectPane(fc)
	waitDockerFiles(t, tt, fc, p)
	waitFor(t, tt, "container shell after reconnect", func() bool {
		return tc.s.Status().Connects == 2 && fc.fs.remote.connects == 2 &&
			shellStarts.Load() == 2
	})
}

func waitDockerFiles(t *testing.T, tt *ui.Tester, cn *conn, p string) {
	t.Helper()
	waitFor(t, tt, "files for "+filepath.Base(p), func() bool {
		s := &cn.fs.remote
		return s.client != nil && slices.ContainsFunc(s.entries, func(e sftpsvc.Entry) bool {
			return e.Name == filepath.Base(p)
		})
	})
}

func checkDockerFileTransfers(t *testing.T, a *App, tt *ui.Tester, fc *conn, p string, stopped *atomic.Bool) {
	t.Helper()
	c := fc.fs.remote.client
	if fc.fs.remote.home != filepath.Dir(p) {
		t.Fatalf("container home was %q", fc.fs.remote.home)
	}
	upload := filepath.Join(t.TempDir(), "upload.bin")
	write(t, upload, "uploaded")
	remote, err := c.Upload(t.Context(), upload, fc.fs.remote.dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	download, err := c.Download(t.Context(), remote, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(download); err != nil || string(data) != "uploaded" {
		t.Fatalf("download: %q, %v", data, err)
	}
	text, ver, err := c.ReadFile(p)
	if err != nil || string(text) != "from container\n" {
		t.Fatalf("preview read: %q, %v", text, err)
	}
	wins := fakeWindows(a)
	stopped.Store(true)
	a.openFileEditor(fc, true, p, text, ver)
	_, et, ec := openedWindow(t, a, tt, wins, 1)
	if ec.dockerTarget != fc.dockerTarget {
		t.Fatal("editor lost its container binding")
	}
	waitFor(t, et, "editor open error", func() bool { return ec.fs.remote.openErr != nil })
	stopped.Store(false)
	a.treeReload(ec)
	waitFor(t, et, "editor files reconnected", func() bool {
		return ec.fs.remote.openErr == nil && ec.fs.remote.client != nil
	})
	ed := shown(ec)
	ed.st.Buffer.Set("edited\n")
	a.saveTab(ec, ed, false)
	waitFor(t, et, "save finished", func() bool { return !ed.saving })
	if data, err := os.ReadFile(p); err != nil || string(data) != "edited\n" || ed.err != "" {
		t.Fatalf("editor save: %q, %v, %s", data, err, ed.err)
	}
}

func TestDockerFilesErrorPrivacy(t *testing.T) {
	a := &App{}
	d := &dockerTarget{id: "deadbeefcafebabedeadbeef", name: "private-web"}
	cn := &conn{dockerTarget: d}
	m := locales.In("en")
	for _, raw := range []string{
		"container " + d.id + " (private-web) is not running on 192.0.2.34",
		"archive failed for " + shortID(d.id) + " (private-web) on 192.0.2.34",
	} {
		a.settings.Privacy = false
		msg, detail := a.containerFilesText(cn, m, errors.New(raw))
		if !strings.Contains(msg+detail, d.name) {
			t.Fatalf("error lost its unmasked detail: %q %q", msg, detail)
		}
		a.settings.Privacy = true
		msg, detail = a.containerFilesText(cn, m, errors.New(raw))
		for _, private := range []string{d.name, shortID(d.id), "192.0.2.34"} {
			if strings.Contains(msg+detail, private) {
				t.Fatalf("error exposed %q: %q %q", private, msg, detail)
			}
		}
	}
}
