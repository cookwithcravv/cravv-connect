package scripts

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Temporary: what powershell.exe waits for on a fresh ARM runner.
func TestZZTiming(t *testing.T) {
	if os.Getenv("ZZ_TIMING") == "" {
		t.Skip()
	}
	r := newFakeRelease(t, "v1.2.3", "v1.2.3", "v1.0.0")
	p := newPC(t, "powershell.exe", r)
	// Who does powershell.exe talk to, and what else is busy, while it waits?
	watch := exec.Command("pwsh.exe", "-NoProfile", "-Command", `for ($i = 0; $i -lt 150; $i++) {
  $ids = @(Get-Process powershell -ErrorAction SilentlyContinue | % Id)
  if ($ids) { Get-NetTCPConnection -ErrorAction SilentlyContinue | ? { $ids -contains $_.OwningProcess -and $_.RemoteAddress -ne '0.0.0.0' } | % { "  net $($_.State) $($_.RemoteAddress):$($_.RemotePort)" } }
  Get-NetTCPConnection -State SynSent -ErrorAction SilentlyContinue | % { "  syn $((Get-Process -Id $_.OwningProcess).ProcessName) $($_.RemoteAddress):$($_.RemotePort)" }
  if ($i % 20 -eq 0) { "  busy " + (@(Get-Process | Sort-Object CPU -Descending | Select-Object -First 6 | % { "$($_.ProcessName)=$([int]$_.CPU)" }) -join ' ') }
  Start-Sleep -Milliseconds 700 }`)
	watch.Stdout = os.Stdout
	watch.Stderr = os.Stdout
	watch.Start()
	defer watch.Process.Kill()
	run := func(name, script string, env ...string) {
		for i := range 2 {
			start := time.Now()
			res := p.powershell([]string{"-Command", script}, env...)
			fmt.Printf("%-26s #%d %6d ms | %s %s\n", name, i, time.Since(start).Milliseconds(), strings.Join(strings.Fields(res.stdout), " "), strings.TrimSpace(res.stderr))
		}
	}
	sw := "$s=[Diagnostics.Stopwatch]::StartNew(); "
	end := "; [Console]::Out.WriteLine($s.ElapsedMilliseconds)"
	run("start only", "exit 0")
	run("import utility", sw+"Import-Module Microsoft.PowerShell.Utility"+end)
	run("Write-Host", sw+"Write-Host x"+end)
	run("irm", sw+"$x = irm $env:TEST_SCRIPT"+end)
	run("irm, no proxy", "[Net.WebRequest]::DefaultWebProxy = $null; "+sw+"$x = irm $env:TEST_SCRIPT"+end)
	run("WebRequest default proxy", sw+"[Net.WebRequest]::Create($env:TEST_SCRIPT).GetResponse().Close()"+end)
	run("WebRequest no proxy", sw+"$q=[Net.WebRequest]::Create($env:TEST_SCRIPT); $q.Proxy=$null; $q.GetResponse().Close()"+end)
	run("proxy lookup", sw+"[Net.WebRequest]::GetSystemWebProxy().GetProxy($env:TEST_SCRIPT).AbsoluteUri"+end)
	run("install", piped)
	run("real LOCALAPPDATA", sw+"Write-Host x"+end, "LOCALAPPDATA="+os.Getenv("LOCALAPPDATA"))
	run("start only again", "exit 0")
	run("irm again", sw+"$x = irm $env:TEST_SCRIPT"+end)
}

// Temporary: why TestInstallPs1Processor fails on ARM.
func TestZZProcessor(t *testing.T) {
	if os.Getenv("ZZ_TIMING") == "" {
		t.Skip()
	}
	r := newFakeRelease(t, "v1.2.3", "v1.2.3")
	eachPowerShell(t, func(t *testing.T, shell string) {
		p := newPC(t, shell, r)
		for _, env := range [][]string{{}, {"PROCESSOR_ARCHITECTURE=x86"}, {"PROCESSOR_ARCHITECTURE=x86", "PROCESSOR_ARCHITEW6432=ARM64"}} {
			res := p.powershell([]string{"-Command", `"A=$env:PROCESSOR_ARCHITECTURE W=$env:PROCESSOR_ARCHITEW6432"`}, env...)
			fmt.Printf("%s %q -> %s\n", shell, env, strings.TrimSpace(res.stdout))
		}
	})
}
