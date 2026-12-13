package session

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/Licoy/sshyard/internal/sshtest"
	"golang.org/x/crypto/ssh"
)

const winVersion = "SSH-2.0-OpenSSH_for_Windows_9.5"

func windowsServer(t *testing.T) *sshtest.Server {
	t.Helper()
	srv := server(t)
	srv.SetVersion(winVersion)
	return srv
}

// quiet sets metricsQuiet for one test.
func quiet(t *testing.T, d time.Duration) {
	t.Helper()
	old := metricsQuiet
	metricsQuiet = d
	t.Cleanup(func() { metricsQuiet = old })
}

// decodeEncodedCommand is the script a powershell -EncodedCommand runs.
func decodeEncodedCommand(t *testing.T, cmd string) string {
	t.Helper()
	const flag = " -EncodedCommand "
	i := strings.Index(cmd, flag)
	if !strings.HasPrefix(cmd, "powershell ") || i < 0 {
		t.Fatalf("not a PowerShell command: %q", cmd)
	}
	raw, err := base64.StdEncoding.DecodeString(cmd[i+len(flag):])
	if err != nil || len(raw)%2 != 0 {
		t.Fatalf("encoded command %q: %v", cmd, err)
	}
	u := make([]uint16, len(raw)/2)
	for j := range u {
		u[j] = uint16(raw[2*j]) | uint16(raw[2*j+1])<<8
	}
	return string(utf16.Decode(u))
}

func TestWindowsServer(t *testing.T) {
	if WindowsServer(nil) {
		t.Fatal("nil client is Windows")
	}
	if WindowsServer(dialClient(t, server(t))) {
		t.Fatal("test server taken for Windows")
	}
	if !WindowsServer(dialClient(t, windowsServer(t))) {
		t.Fatal("Windows OpenSSH not recognized")
	}
}

func TestWindowsMetricsCommandInterval(t *testing.T) {
	for in, want := range map[int]string{1: " 1", 5: " 5", 10: " 10", 7: " 2", 0: " 2"} {
		boot := decodeEncodedCommand(t, WindowsMetricsCommand(in))
		if !strings.Contains(boot, "[ScriptBlock]::Create(") || !strings.HasSuffix(boot, want) {
			t.Fatalf("interval %d: bootstrap %q", in, boot)
		}
	}
}

// TestCollectorWindowsRunsPowerShell: a Windows OpenSSH server gets the
// PowerShell script on stdin, never sh, and its frames are read as usual.
func TestCollectorWindowsRunsPowerShell(t *testing.T) {
	srv := windowsServer(t)
	var cmds atomic.Value
	var stdin atomic.Value
	srv.Exec = func(ch ssh.Channel, cmd string) int {
		cmds.Store(cmd)
		in, _ := io.ReadAll(ch)
		stdin.Store(string(in))
		ch.Write([]byte(twoFrames()))
		for {
			if _, err := io.WriteString(ch, ".\n"); err != nil {
				return 0
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	c := NewCollector()
	defer c.Stop()
	c.Start(dialClient(t, srv), 5, "/data")
	waitFor(t, "cpu", func() bool {
		r, reason := c.View()
		return reason == "" && r.CPUOK && r.CPU == 50
	})
	cmd, _ := cmds.Load().(string)
	if strings.Contains(cmd, "sh -s") || !strings.HasSuffix(decodeEncodedCommand(t, cmd), " 5") {
		t.Fatalf("command %q", cmd)
	}
	if in, _ := stdin.Load().(string); in != windowsMetricsScript {
		t.Fatalf("stdin was not the Windows script: %.80q", in)
	}
}

// TestCollectorTimeoutSticksAcrossClients: a command that prints nothing
// is given up, and a reconnect (a new client) does not run it again until
// Retry.
func TestCollectorTimeoutSticksAcrossClients(t *testing.T) {
	quiet(t, 200*time.Millisecond)
	srv := server(t)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	var starts atomic.Int32
	srv.Exec = func(ch ssh.Channel, cmd string) int {
		starts.Add(1)
		io.Copy(io.Discard, ch)
		<-release
		return 0
	}
	c := NewCollector()
	defer c.Stop()
	c.Start(dialClient(t, srv), 2, "")
	waitFor(t, "timeout", func() bool {
		_, reason := c.View()
		return reason == ReasonTimeout
	})

	second := dialClient(t, srv)
	c.Start(second, 2, "")
	time.Sleep(400 * time.Millisecond)
	if n := starts.Load(); n != 1 {
		t.Fatalf("a new client ran a timed-out command again: starts %d", n)
	}
	if _, reason := c.View(); reason != ReasonTimeout {
		t.Fatalf("reason %q after a new client", reason)
	}

	c.Retry()
	c.Start(second, 2, "")
	waitFor(t, "retry", func() bool { return starts.Load() == 2 })
}

// TestCollectorHeartbeatsKeepCommand: heartbeats between frames keep a
// command alive past metricsQuiet.
func TestCollectorHeartbeatsKeepCommand(t *testing.T) {
	quiet(t, 150*time.Millisecond)
	srv := server(t)
	var starts atomic.Int32
	srv.Exec = func(ch ssh.Channel, cmd string) int {
		starts.Add(1)
		ch.Write([]byte(twoFrames()))
		for {
			if _, err := io.WriteString(ch, ".\n"); err != nil {
				return 0
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	c := NewCollector()
	defer c.Stop()
	c.Start(dialClient(t, srv), 2, "")
	waitFor(t, "cpu", func() bool {
		r, _ := c.View()
		return r.CPUOK
	})
	time.Sleep(600 * time.Millisecond)
	if _, reason := c.View(); reason != "" || starts.Load() != 1 {
		t.Fatalf("reason %q starts %d", reason, starts.Load())
	}
}

// TestWindowsServerSkipsShProbes: on a Windows OpenSSH server the POSIX
// probes open no exec channel and report themselves unavailable.
func TestWindowsServerSkipsShProbes(t *testing.T) {
	srv := windowsServer(t)
	var execs atomic.Int32
	srv.Exec = func(ch ssh.Channel, cmd string) int {
		execs.Add(1)
		io.Copy(io.Discard, ch)
		return 0
	}
	ctx := context.Background()
	client := dialClient(t, srv)
	if h, err := ReadHistory(ctx, client); err != nil || len(h.Entries) != 0 {
		t.Fatalf("ReadHistory = (%+v, %v)", h, err)
	}
	if _, err := ShellCwd(ctx, client, ""); !errors.Is(err, ErrNoCwd) {
		t.Fatalf("ShellCwd err %v", err)
	}
	if _, err := ReadProcs(ctx, client); !errors.Is(err, ErrNoProcs) {
		t.Fatalf("ReadProcs err %v", err)
	}
	if _, err := DockerList(ctx, client); !errors.Is(err, ErrNoDocker) {
		t.Fatalf("DockerList err %v", err)
	}
	if _, err := TmuxList(ctx, client, ""); !errors.Is(err, ErrNoTmux) {
		t.Fatalf("TmuxList err %v", err)
	}

	s := New(Config{Addr: srv.Addr, User: "demo", Credentials: password("secret"), HostKey: trusted(t, srv).Callback()}, Options{}, 80, 24)
	defer s.Close()
	s.Start()
	waitState(t, s, Connected)
	if _, err := s.ProbeShellIdle(ctx); !errors.Is(err, ErrNoShellIdle) {
		t.Fatalf("ProbeShellIdle err %v", err)
	}
	if _, err := s.ProbeCwd(ctx); !errors.Is(err, ErrNoCwd) {
		t.Fatalf("ProbeCwd err %v", err)
	}
	if n := execs.Load(); n != 0 {
		t.Fatalf("%d exec channels opened on a Windows server", n)
	}
}

// windowsMetricsMocks stands in for the counters windowsMetricsScript
// reads, so the script itself runs on any PowerShell.
const windowsMetricsMocks = `
function Get-CimInstance {
  param([string]$ClassName, [string]$Filter)
  switch ($ClassName) {
    'Win32_OperatingSystem' { [pscustomobject]@{ Caption = 'Microsoft Windows 11 Pro'; Version = '10.0.22631'; TotalVisibleMemorySize = 16777216; FreePhysicalMemory = 8388608 } }
    'Win32_PerfRawData_Counters_ProcessorInformation' {
      if (-not $noProcessorInformation) {
        [pscustomobject]@{ Name = '_Total'; PercentUserTime = 2000000000; PercentPrivilegedTime = 1000000000; PercentIdleTime = 7000000000 }
        [pscustomobject]@{ Name = '1,0'; PercentUserTime = 3000000000; PercentPrivilegedTime = 0; PercentIdleTime = 1000000000 }
        [pscustomobject]@{ Name = '0,_Total'; PercentUserTime = 9000000000; PercentPrivilegedTime = 0; PercentIdleTime = 0 }
        [pscustomobject]@{ Name = '0,10'; PercentUserTime = 2000000000; PercentPrivilegedTime = 0; PercentIdleTime = 2000000000 }
        [pscustomobject]@{ Name = '0,2'; PercentUserTime = 1000000000; PercentPrivilegedTime = 0; PercentIdleTime = 3000000000 }
      }
    }
    'Win32_PerfRawData_PerfOS_Processor' {
      [pscustomobject]@{ Name = '_Total'; PercentUserTime = 2000000000; PercentPrivilegedTime = 1000000000; PercentIdleTime = 7000000000 }
      [pscustomobject]@{ Name = '0'; PercentUserTime = 1000000000; PercentPrivilegedTime = 500000000; PercentIdleTime = 3500000000 }
    }
    'Win32_PageFileUsage' { [pscustomobject]@{ AllocatedBaseSize = 2048; CurrentUsage = 512 } }
    'Win32_PerfRawData_Tcpip_NetworkInterface' { [pscustomobject]@{ Name = 'Intel(R) Ethernet'; BytesReceivedPersec = 1000; BytesSentPersec = 2000 } }
    'Win32_LogicalDisk' {
      [pscustomobject]@{ DeviceID = 'D:'; Size = 1099511627776; FreeSpace = 549755813888 }
      [pscustomobject]@{ DeviceID = 'C:'; Size = 549755813888; FreeSpace = 137438953472 }
    }
  }
}
function nvidia-smi { '45, 1024, 8192, 60' }
`

// TestWindowsMetricsScriptFrame runs windowsMetricsScript on a local
// PowerShell, as WindowsMetricsCommand starts it, over mocked counters:
// its first frame must carry every record, since the script silences its
// own errors and a broken line would only go missing.
func TestWindowsMetricsScriptFrame(t *testing.T) {
	s := windowsMetricsFrame(t, "")
	if s.OS != "windows" || s.OSName != "Microsoft Windows 11 Pro" || s.Kernel != "10.0.22631" || s.CPUCount <= 0 {
		t.Fatalf("host %q %q %q cpus %d", s.OS, s.OSName, s.Kernel, s.CPUCount)
	}
	if !s.CPUOK || s.CPU != (CPU{User: 20000, System: 10000, Idle: 70000}) {
		t.Fatalf("cpu %v %+v", s.CPUOK, s.CPU)
	}
	// Processor Information's CPUs, every group's, in group then index
	// order, without the groups' own totals.
	wantCores := []CPU{{User: 10000, Idle: 30000}, {User: 20000, Idle: 20000}, {User: 30000, Idle: 10000}}
	if !slices.Equal(s.Cores, wantCores) {
		t.Fatalf("cores %+v", s.Cores)
	}
	if !s.MemOK || s.MemTotal != 16777216 || s.MemAvail != 8388608 || s.SwapTotal != 2097152 || s.SwapFree != 1572864 {
		t.Fatalf("mem %v %d %d %d %d", s.MemOK, s.MemTotal, s.MemAvail, s.SwapTotal, s.SwapFree)
	}
	if len(s.NICs) != 1 || s.NICs[0] != (NIC{Name: "Intel(R)_Ethernet", RX: 1000, TX: 2000}) {
		t.Fatalf("nics %+v", s.NICs)
	}
	wantVols := []Vol{{TotalKB: 536870912, UsedKB: 402653184, Mount: "C:"}, {TotalKB: 1073741824, UsedKB: 536870912, Mount: "D:"}}
	if len(s.Vols) != 2 || s.Vols[0] != wantVols[0] || s.Vols[1] != wantVols[1] {
		t.Fatalf("vols %+v", s.Vols)
	}
	if len(s.GPUs) != 1 || s.GPUs[0] != (GPU{Util: 45, MemUsed: 1024, MemTotal: 8192, Temp: 60, UtilOK: true, MemOK: true, TempOK: true}) {
		t.Fatalf("gpus %+v", s.GPUs)
	}
}

// TestWindowsMetricsScriptProcessorFallback reads the Processor counters
// where Processor Information has no instances.
func TestWindowsMetricsScriptProcessorFallback(t *testing.T) {
	s := windowsMetricsFrame(t, "$noProcessorInformation = $true\n")
	if !s.CPUOK || s.CPU != (CPU{User: 20000, System: 10000, Idle: 70000}) {
		t.Fatalf("cpu %v %+v", s.CPUOK, s.CPU)
	}
	if len(s.Cores) != 1 || s.Cores[0] != (CPU{User: 10000, System: 5000, Idle: 35000}) {
		t.Fatalf("cores %+v", s.Cores)
	}
}

// windowsMetricsFrame runs windowsMetricsScript on a local PowerShell, as
// WindowsMetricsCommand starts it, over the mocked counters with prelude
// before them, and returns its first frame.
func windowsMetricsFrame(t *testing.T, prelude string) Sample {
	t.Helper()
	bin, err := exec.LookPath("powershell")
	if err != nil {
		if bin, err = exec.LookPath("pwsh"); err != nil {
			t.Skip("no PowerShell")
		}
	}
	boot := decodeEncodedCommand(t, WindowsMetricsCommand(1))
	wrapper := prelude + windowsMetricsMocks + boot
	u := utf16.Encode([]rune(wrapper))
	b := make([]byte, 0, 2*len(u))
	for _, c := range u {
		b = append(b, byte(c), byte(c>>8))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", base64.StdEncoding.EncodeToString(b))
	cmd.Stdin = strings.NewReader(windowsMetricsScript)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		cmd.Wait()
	}()
	var d Decoder
	var s Sample
	buf := make([]byte, 4096)
	for got := false; !got; {
		n, rerr := out.Read(buf)
		samples, derr := d.Write(buf[:n])
		if derr != nil {
			t.Fatalf("decode: %v", derr)
		}
		if len(samples) > 0 {
			s, got = samples[0], true
			break
		}
		if rerr != nil {
			t.Fatalf("no frame: %v", rerr)
		}
	}
	return s
}
