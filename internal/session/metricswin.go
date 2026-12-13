package session

import (
	"encoding/base64"
	"strconv"
	"strings"
	"unicode/utf16"

	"golang.org/x/crypto/ssh"
)

// WindowsServer reports whether client's server is Windows' own OpenSSH
// (Win32-OpenSSH), by the version it announced. Its exec runs the user's
// default Windows shell, and an sh found there (Git's, through a Scoop
// shim) can stall the server's whole connection, so the POSIX probes
// (metrics, history, a shell's directory or idleness) never run sh there.
func WindowsServer(client *ssh.Client) bool {
	return client != nil && strings.Contains(string(client.ServerVersion()), "OpenSSH_for_Windows")
}

// WindowsMetricsCommand starts Windows PowerShell reading the metrics
// script from stdin, as MetricsCommand starts sh, with the interval as its
// argument. The bootstrap is an encoded command, so cmd.exe, PowerShell
// and a POSIX default shell all pass it on unchanged.
func WindowsMetricsCommand(interval int) string {
	boot := "$s=@($input) -join [char]10; & ([ScriptBlock]::Create($s)) " + strconv.Itoa(MetricsInterval(interval))
	u := utf16.Encode([]rune(boot))
	b := make([]byte, 0, 2*len(u))
	for _, c := range u {
		b = append(b, byte(c), byte(c>>8))
	}
	return "powershell -NoLogo -NoProfile -NonInteractive -EncodedCommand " + base64.StdEncoding.EncodeToString(b)
}

// windowsMetricsScript prints the frames metricsScript prints, from
// Windows' own counters: cumulative processor times (in 10 ms units, as
// jiffies), memory and page files, interface byte counts, fixed disks
// (the system drive first) and NVIDIA GPUs. Windows has no load average
// and no sessions list fit to parse, so those stay absent. It writes
// UTF-8 to the raw output stream, away from the console code page, and
// ends when that stream closes. Keep it ASCII. Inside a method call's
// parentheses a comma separates the method's arguments, so a -f there is
// wrapped in its own parentheses.
//
// shortcut: at most 512 per-core lines, dropped once a frame nears maxFrame.
const windowsMetricsScript = `
param([int]$Interval = 2)
if (@(1, 2, 5, 10) -notcontains $Interval) { $Interval = 2 }
$ErrorActionPreference = 'SilentlyContinue'
$nl = [string][char]10
$out = [Console]::OpenStandardOutput()
$enc = New-Object Text.UTF8Encoding($false)
function Send([string]$t) {
  $b = $enc.GetBytes($t)
  try { $out.Write($b, 0, $b.Length); $out.Flush() } catch { exit 0 }
}
function Clean([string]$t) {
  if (-not $t) { return '' }
  $t = ($t -replace '[\x00-\x1f\x7f]', ' ').Trim()
  if ($t.Length -gt 64) { $t = $t.Substring(0, 64) }
  return $t
}
function Word([string]$t) {
  $w = (Clean $t) -replace '\s+', '_'
  if ($w.Length -gt 32) { $w = $w.Substring(0, 32) }
  return $w
}
function Ticks($v) { return [uint64][math]::Floor([double]$v / 100000) }
function CpuLine($p) {
  return '{0} 0 {1} {2} 0 0 0 0' -f (Ticks $p.PercentUserTime), (Ticks $p.PercentPrivilegedTime), (Ticks $p.PercentIdleTime)
}
$osName = ''
$kernel = ''
$os0 = Get-CimInstance Win32_OperatingSystem
if ($os0) {
  $osName = Clean $os0.Caption
  $kernel = Clean $os0.Version
}
$ncpu = [Environment]::ProcessorCount
$sysDrive = $env:SystemDrive
$hasGpu = [bool](Get-Command nvidia-smi -ErrorAction SilentlyContinue)
function Frame {
  $l = New-Object Collections.Generic.List[string]
  $l.Add('os windows')
  if ($osName) { $l.Add('osname ' + $osName) }
  if ($kernel) { $l.Add('kernel ' + $kernel) }
  if ($ncpu -gt 0) { $l.Add('cpus ' + $ncpu) }
  # Processor Information names its instances group,index and covers
  # every processor group; Processor sees only the first 64 CPUs.
  $procs = @(Get-CimInstance Win32_PerfRawData_Counters_ProcessorInformation)
  $cores = @($procs | Where-Object { $_.Name -match '^\d+,\d+$' } | Sort-Object { [int]($_.Name.Split(',')[0]) }, { [int]($_.Name.Split(',')[1]) })
  if ($cores.Count -eq 0) {
    $procs = @(Get-CimInstance Win32_PerfRawData_PerfOS_Processor)
    $cores = @($procs | Where-Object { $_.Name -match '^\d+$' } | Sort-Object { [int]$_.Name })
  }
  $total = $procs | Where-Object { $_.Name -eq '_Total' } | Select-Object -First 1
  if ($total) { $l.Add('cpu ' + (CpuLine $total)) }
  $os = Get-CimInstance Win32_OperatingSystem
  if ($os) {
    $swT = [int64]0
    $swF = [int64]0
    foreach ($pf in @(Get-CimInstance Win32_PageFileUsage)) {
      $a = [int64]$pf.AllocatedBaseSize
      $u = [int64]$pf.CurrentUsage
      $swT += $a * 1024
      if ($a -gt $u) { $swF += ($a - $u) * 1024 }
    }
    $l.Add(('mem {0} {1} {2} {3}' -f [uint64]$os.TotalVisibleMemorySize, [uint64]$os.FreePhysicalMemory, $swT, $swF))
  }
  foreach ($n in @(Get-CimInstance Win32_PerfRawData_Tcpip_NetworkInterface | Select-Object -First 16)) {
    $name = Word $n.Name
    if ($name) { $l.Add(('nic {0} {1} {2}' -f $name, [uint64]$n.BytesReceivedPersec, [uint64]$n.BytesSentPersec)) }
  }
  $disks = @(Get-CimInstance Win32_LogicalDisk -Filter 'DriveType=3' | Sort-Object { $_.DeviceID -ne $sysDrive }, DeviceID | Select-Object -First 8)
  foreach ($d in $disks) {
    $size = [uint64]$d.Size
    $free = [uint64]$d.FreeSpace
    if ($size -gt 0 -and $size -ge $free) { $l.Add(('vol {0} {1} {2}' -f ($size -shr 10), (($size - $free) -shr 10), (Clean $d.DeviceID))) }
  }
  if ($hasGpu) {
    $rows = @(& nvidia-smi --query-gpu=utilization.gpu,memory.used,memory.total,temperature.gpu --format=csv,noheader,nounits 2>$null)
    foreach ($row in ($rows | Select-Object -First 8)) {
      $f = @(([string]$row) -split ',' | ForEach-Object { $v = $_.Trim(); if ($v -match '^\d+$') { $v } else { '-' } })
      if ($f.Count -eq 4) { $l.Add('gpu ' + ($f -join ' ')) }
    }
  }
  $body = ($l -join $nl) + $nl
  if ($total) {
    foreach ($p in ($cores | Select-Object -First 512)) {
      $line = 'core ' + (CpuLine $p) + $nl
      if ($body.Length + $line.Length -gt 60000) { break }
      $body += $line
    }
  }
  Send ('<<<SSHYARD' + $nl + $body + '>>>' + $nl)
}
$sent = 0
while ($true) {
  $start = [DateTime]::UtcNow
  Frame
  $gap = $Interval
  if ($sent -eq 0) {
    $gap = 1
    $start = [DateTime]::UtcNow
  }
  $sent++
  $until = $start.AddSeconds($gap)
  while ([DateTime]::UtcNow -lt $until) {
    Send ('.' + $nl)
    Start-Sleep -Seconds 1
  }
}
`
