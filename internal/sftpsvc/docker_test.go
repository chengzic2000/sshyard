package sftpsvc

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Licoy/sshyard/internal/scpfs"
	"github.com/Licoy/sshyard/internal/sshtest"
	"golang.org/x/crypto/ssh"
)

func TestContainerArchiveCancellation(t *testing.T) {
	bin := t.TempDir()
	if _, err := exec.LookPath("setsid"); err != nil {
		perl, err := exec.LookPath("perl")
		if err != nil {
			t.Skip("setsid or Perl's POSIX::setsid is needed on the test host")
		}
		cmd := "#!/bin/sh\nexec " + ShellQuote(perl) +
			` -MPOSIX -e 'POSIX::setsid() >= 0 or die $!; exec @ARGV or die $!' -- "$@"`
		if err := os.WriteFile(filepath.Join(bin, "setsid"), []byte(cmd+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	var omitConfirmation atomic.Bool
	conn, root := dialWithout(t, func(srv *sshtest.Server) {
		run := srv.Exec
		srv.Exec = func(ch ssh.Channel, cmd string) int {
			script, ok := strings.CutPrefix(cmd, "docker exec -i 'web' sh -c ")
			if !ok {
				return 99
			}
			if omitConfirmation.Load() && strings.Contains(script, "sshyard-archive-ended") {
				return 1
			}
			return run(ch, "PATH="+ShellQuote(bin)+":$PATH sh -c "+script)
		}
	})
	c, err := NewContainer(t.Context(), conn, "docker", "web")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	dst := filepath.Join(root, "partial.tar")
	if err := c.ContainerArchive(t.Context(), "printf done > "+ShellQuote(dst), dst); err != nil {
		t.Fatalf("normal exit: %v", err)
	}
	if data, err := os.ReadFile(dst); err != nil || string(data) != "done" {
		t.Fatalf("normal output: %q, %v", data, err)
	}
	checkContainerArchiveCanceled(t, c, dst)
	if err := os.WriteFile(dst, []byte("possibly in use"), 0o600); err != nil {
		t.Fatal(err)
	}
	omitConfirmation.Store(true)
	if err := c.ContainerArchive(t.Context(), ":", dst); !errors.Is(err, scpfs.ErrContainerArchiveUnconfirmed) {
		t.Fatalf("unconfirmed exit: %v", err)
	}
	if data, err := os.ReadFile(dst); err != nil || string(data) != "possibly in use" {
		t.Fatalf("unconfirmed output should remain: %q, %v", data, err)
	}
}

func checkContainerArchiveCanceled(t *testing.T, c *Client, dst string) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		script := `sh -c 'printf running > "$1"; sleep 1; printf late > "$1"' sh ` + ShellQuote(dst) + " & wait"
		done <- c.ContainerArchive(ctx, script, dst)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if data, _ := os.ReadFile(dst); string(data) == "running" {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("archive exited before cancellation: %v", err)
		default:
		}
		if !time.Now().Before(deadline) {
			t.Fatal("archive did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatalf("partial output after cancellation: %v", err)
	}
	time.Sleep(time.Second)
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatalf("a surviving writer recreated the output: %v", err)
	}
}
