package scripts

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// Temporary: where the time of one install goes.
func TestZZTiming(t *testing.T) {
	if os.Getenv("ZZ_TIMING") == "" {
		t.Skip()
	}
	r := newFakeRelease(t, "v1.2.3", "v1.2.3", "v1.0.0")
	fmt.Println("cpus", runtime.NumCPU(), "archive bytes", len(releaseArchive(t, "v1.2.3")))
	eachPowerShell(t, func(t *testing.T, shell string) {
		run := func(name, script string, env ...string) {
			p := newPC(t, shell, r)
			for i := range 3 {
				start := time.Now()
				res := p.powershell([]string{"-Command", script}, env...)
				fmt.Printf("%s | %-22s #%d %6d ms | %s %s\n", shell, name, i, time.Since(start).Milliseconds(), strings.Join(strings.Fields(res.stdout), " "), strings.TrimSpace(res.stderr))
			}
		}
		run("start only", "exit 0")
		run("arch", `"$env:PROCESSOR_ARCHITECTURE $PSVersionTable" ; [Diagnostics.Process]::GetCurrentProcess().Modules | ? ModuleName -match 'ni.dll' | % ModuleName`)
		run("Write-Host", "Write-Host x")
		run("irm", "$x = irm $env:TEST_SCRIPT; $x.Length")
		sw := "$s=[Diagnostics.Stopwatch]::StartNew(); "
		end := "; $s.ElapsedMilliseconds"
		run("Add-Type C#", sw+`$null = Add-Type -PassThru -Namespace Zz -Name K -MemberDefinition '[DllImport("kernel32.dll")] public static extern uint GetTickCount();'`+end)
		run("PATH broadcast", sw+`[Environment]::SetEnvironmentVariable('CRAVV_CONNECT_PATH_CHANGED', [NullString]::Value, 'User')`+end)

		b, _ := os.ReadFile("install.ps1")
		s := strings.Replace(string(b), sessionLine, desktopSession, 1)
		s = strings.Replace(s, "    $WarningPreference = 'Continue'\n", "    $WarningPreference = 'Continue'\n    $sw = [Diagnostics.Stopwatch]::StartNew(); function T($n) { [Console]::Out.WriteLine(\"$n=$($sw.ElapsedMilliseconds)\") }\n", 1)
		for _, m := range []struct{ before, name string }{
			{"    $repo = $env:CRAVV_REPO\n", "checked"},
			{"        $name = \"cravv-connect_$($tag", "latest"},
			{"    $want = @()\n", "downloaded"},
			{"    # Session 0 is that", "sha256"},
			{"            Add-Type -AssemblyName", "locked"},
			{"            foreach ($program in $programs) {\n                $entries", "zipopen"},
			{"            $status = $null\n", "unzipped"},
			{"            $swapping = $true\n", "daemon-asked"},
			{"    Say \"Installed cravv-connect", "swapped"},
			{"            try { [Environment]::SetEnvironmentVariable", "path-written"},
			{"            Say ''\n            Say 'Added that", "broadcast"},
			{"    if ($statusUnknown) {\n        Say ''", "end"},
		} {
			if strings.Count(s, m.before) != 1 {
				t.Fatalf("%q", m.before)
			}
			s = strings.Replace(s, m.before, "\nT '"+m.name+"'\n"+m.before, 1)
		}
		p := newPC(t, shell, r)
		r.set("script/install.ps1", []byte(s))
		for i := range 4 {
			start := time.Now()
			res := p.powershell([]string{"-Command", piped})
			var marks []string
			for _, l := range strings.Fields(res.stdout) {
				if strings.Contains(l, "=") {
					marks = append(marks, l)
				}
			}
			fmt.Printf("%s | install #%d %d ms code %d | %s\n", shell, i, time.Since(start).Milliseconds(), res.code, strings.Join(marks, " "))
			if i == 1 {
				p.setDaemon("running", "")
			}
		}
		start := time.Now()
		p.wantPrograms("v1.2.3")
		fmt.Printf("%s | 3 programs run %d ms\n", shell, time.Since(start).Milliseconds())
		for _, n := range []int{1, 2, 4, 8} {
			var wg sync.WaitGroup
			start := time.Now()
			for range n {
				q := newPC(t, shell, r)
				wg.Go(func() { q.powershell([]string{"-Command", piped}) })
			}
			wg.Wait()
			fmt.Printf("%s | %d installs at once %d ms\n", shell, n, time.Since(start).Milliseconds())
		}
	})
}
