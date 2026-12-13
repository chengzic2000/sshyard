package scpfs

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Licoy/sshyard/internal/sshtest"
	"golang.org/x/crypto/ssh"
)

func TestContainerCommandShells(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the container uses /bin/sh")
	}
	sample := "file ' \\ $ `\n"
	cmd := (&Container{prefix: "sh -c "}).Command("printf %s " + quote(sample))
	if strings.Contains(cmd, `'\''`) || strings.ContainsRune(cmd, '\n') {
		t.Fatalf("the host command contains an unencoded delimiter: %q", cmd)
	}
	for _, name := range []string{"sh", "dash", "bash", "zsh", "fish", "busybox"} {
		t.Run(name, func(t *testing.T) {
			shell, err := exec.LookPath(name)
			if err != nil {
				t.Skipf("%s is unavailable", name)
			}
			args := []string{"-c", cmd}
			if name == "busybox" {
				args = []string{"ash", "-c", strings.ReplaceAll(cmd, "sh -c ", "busybox ash -c ")}
			}
			out, err := exec.CommandContext(t.Context(), shell, args...).CombinedOutput()
			if err != nil || string(out) != sample {
				t.Fatalf("round trip: %q, %v", out, err)
			}
		})
	}
}

func fakeDocker(t *testing.T, root string) *ssh.Client {
	t.Helper()
	bin := t.TempDir()
	scripts := map[string]string{
		"sudo": `[ "$1" = -n ] && shift
[ "$1" = docker ] || exit 99
export FROM_SUDO=yes
exec "$@"`,
		"docker": `[ "$1" = exec ] && [ "$2" = -i ] && [ "$4" = sh ] && [ "$5" = -c ] && [ "$#" = 8 ] || exit 99
case "$3" in
  "space and ' quote") [ -z "$FROM_SUDO" ] || exit 99 ;;
  elevated) [ "$FROM_SUDO" = yes ] || exit 99 ;;
  noshell) echo 'OCI runtime exec failed: exec: "sh": executable file not found in $PATH' >&2; exit 127 ;;
  badencoding) case "$8" in *backslash*) printf altered; exit 0 ;; esac ;;
  *) exit 99 ;;
esac
if [ -e .stopped ]; then
  echo 'Error response from daemon: container is not running' >&2
  exit 1
fi
exec /bin/sh -c "$6" "$7" "$8"`,
	}
	for name, script := range scripts {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	run := sshtest.ShellExec(root)
	return dialExec(t, func(ch ssh.Channel, cmd string) int {
		return run(ch, "PATH="+quote(bin)+":$PATH "+cmd)
	})
}

func TestContainerRead(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the test server runs commands with /bin/sh")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	name := "file ' \\ $ `\nwith spaces"
	p := filepath.Join(root, name)
	if err := os.WriteFile(p, []byte("container data"), 0o600); err != nil {
		t.Fatal(err)
	}
	conn := fakeDocker(t, root)
	for docker, ref := range map[string]string{"docker": "space and ' quote", "sudo -n docker": "elevated", "sudo docker": "elevated"} {
		t.Run(docker, func(t *testing.T) {
			c, err := OpenContainer(t.Context(), conn, docker, ref)
			if err != nil {
				t.Fatal(err)
			}
			client, err := c.NewClient()
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			if home, err := client.Getwd(); err != nil || home != root {
				t.Fatalf("working directory: %q, %v", home, err)
			}
			if entries, err := client.ReadDir(root); err != nil || len(entries) != 1 || entries[0].Name() != name {
				t.Fatalf("listing: %v, %v", entries, err)
			}
			f, err := client.Open(p)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if data, err := io.ReadAll(f); err != nil || string(data) != "container data" {
				t.Fatalf("read: %q, %v", data, err)
			}
		})
	}
	if _, err := OpenContainer(t.Context(), conn, "docker", "noshell"); !errors.Is(err, ErrContainerNoShell) {
		t.Fatalf("no sh: %v", err)
	}
	if _, err := OpenContainer(t.Context(), conn, "docker", "badencoding"); !errors.Is(err, ErrContainerShellEncoding) {
		t.Fatalf("encoding check: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, ".stopped"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenContainer(context.Background(), conn, "docker", "space and ' quote"); err == nil || errors.Is(err, ErrNoShell) {
		t.Fatalf("stopped container: %v", err)
	}
}

func TestContainerWrite(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the test server runs commands with /bin/sh")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	conn := fakeDocker(t, root)
	c, err := OpenContainer(t.Context(), conn, "sudo -n docker", "elevated")
	if err != nil {
		t.Fatal(err)
	}
	client, err := c.NewClient()
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	dir := filepath.Join(root, "dir ' quoted")
	if err := client.Mkdir(dir); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "upload ' \\ $ `\nfile")
	f, err := client.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("binary\x00data\n")); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	renamed := filepath.Join(dir, "renamed ' file")
	if err := client.Rename(p, renamed); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(renamed); err != nil || string(data) != "binary\x00data\n" {
		t.Fatalf("written bytes: %q, %v", data, err)
	}
	if err := client.Remove(renamed); err != nil {
		t.Fatal(err)
	}
	if err := client.RemoveDirectory(dir); err != nil {
		t.Fatal(err)
	}
}
