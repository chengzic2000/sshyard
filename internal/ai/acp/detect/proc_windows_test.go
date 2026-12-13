//go:build windows

package detect

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestMain(m *testing.M) {
	if strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") == "reg" && len(os.Args) == 3 && os.Args[1] == "query" {
		hwnd, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow").Call()
		if hwnd == 0 {
			fmt.Print("ProxyEnable REG_DWORD 0x1\nProxyServer REG_SZ console-free:8080\n")
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestProbeRunsWithoutConsoleWindow(t *testing.T) {
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s := newScanner(os.Getenv("PATH"))
	out := s.exec(t.Context(), bin, []string{"-test.run=^TestProbeConsoleHelper$", "--", "--console-probe"})
	if out != "console=0" {
		t.Fatalf("probe must run without a console and return its output: %q", out)
	}
}

func TestSystemProxyProbeRunsWithoutConsoleWindow(t *testing.T) {
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// systemProxy looks up reg.exe on PATH. This stand-in reports whether
	// the real query process was given a console instead of reading the registry.
	dir := t.TempDir()
	b, err := os.ReadFile(bin)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "reg.exe"), b, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	got := systemProxy(t.Context(), "windows")
	if got["HTTP_PROXY"] != "http://console-free:8080" {
		t.Fatalf("proxy query must run without a console and parse its output: %v", got)
	}
}

func TestProbeConsoleHelper(t *testing.T) {
	if os.Args[len(os.Args)-1] != "--console-probe" {
		return
	}
	hwnd, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow").Call()
	fmt.Printf("console=%d", hwnd)
	os.Exit(0)
}
