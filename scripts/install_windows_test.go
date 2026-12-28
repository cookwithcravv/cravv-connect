package scripts

import (
	"archive/zip"
	"bufio"
	"bytes"
	"crypto/rand"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// The tests of scripts/install.ps1 run it in Windows PowerShell 5.1 and in
// PowerShell 7 against a fake release server, with LOCALAPPDATA in a temporary
// folder and a temporary registry key in place of the user's PATH.

const archiveExt = ".zip"

var windowsPrograms = []string{"cravv-connect.exe", "cravv-connect-background.exe", "cravv-relay.exe"}

var fakePrograms = map[string][]byte{} // by tag

// fakeProgram builds testdata/fakeprogram, which plays every program.
func fakeProgram(t *testing.T, tag string) []byte {
	t.Helper()
	if b, ok := fakePrograms[tag]; ok {
		return b
	}
	bin := filepath.Join(t.TempDir(), "fake.exe")
	build := exec.Command("go", "build", "-ldflags", "-s -w -X main.tag="+tag, "-o", bin, "./testdata/fakeprogram")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build the fake program: %v\n%s", err, out)
	}
	b, err := os.ReadFile(bin)
	if err != nil {
		t.Fatal(err)
	}
	fakePrograms[tag] = b
	return b
}

func releaseArchive(t *testing.T, tag string) []byte {
	return zipOf(t, tag, append([]string{"cravv-conformance.exe", "README.md"}, windowsPrograms...)...)
}

// zipOf is a release archive of tag that holds the fake program under names.
func zipOf(t *testing.T, tag string, names ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, name := range names {
		w, err := zw.Create(archiveName(tag) + "/" + name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write(fakeProgram(t, tag))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// eachPowerShell runs f with both PowerShells. Windows always has 5.1; a
// developer's PC may lack 7, CI may not.
func eachPowerShell(t *testing.T, f func(t *testing.T, shell string)) {
	for _, shell := range []string{"powershell.exe", "pwsh.exe"} {
		t.Run(shell, func(t *testing.T) {
			if _, err := exec.LookPath(shell); err != nil {
				if shell == "pwsh.exe" && os.Getenv("CI") == "" {
					t.Skip("PowerShell 7 is not installed")
				}
				t.Fatal(err)
			}
			f(t, shell)
		})
	}
}

// pc is a stand-in for one person's PC.
type pc struct {
	t            *testing.T
	shell        string
	r            *fakeRelease
	localAppData string
	dir          string // where the programs go
	daemon       string // the fake daemon's state
	pathKey      string // under HKEY_CURRENT_USER
}

func newPC(t *testing.T, shell string, r *fakeRelease) *pc {
	t.Helper()
	// A user name can have spaces, an apostrophe and non-ASCII letters.
	local := filepath.Join(longPath(t, t.TempDir()), "Zo\u00eb O'Neil", "AppData", "Local")
	if err := os.MkdirAll(local, 0o755); err != nil {
		t.Fatal(err)
	}
	p := &pc{
		t: t, shell: shell, r: r,
		localAppData: local,
		dir:          filepath.Join(local, "Programs", "cravv-connect"),
		daemon:       t.TempDir(),
		pathKey:      `Software\cravv-connect-test\` + rand.Text(),
	}
	t.Cleanup(func() {
		registry.DeleteKey(registry.CURRENT_USER, p.pathKey)
		// Fails, as it should, while another test's key is in it.
		registry.DeleteKey(registry.CURRENT_USER, `Software\cravv-connect-test`)
	})
	script, err := os.ReadFile("install.ps1")
	if err != nil {
		t.Fatal(err)
	}
	r.set("script/install.ps1", script)
	// A person at the PC, wherever the tests run: CI may be in session 0.
	p.patchScript(sessionLine, desktopSession)
	return p
}

// longPath resolves 8.3 names: %TEMP% has one on GitHub's runners.
func longPath(t *testing.T, path string) string {
	t.Helper()
	return convertPath(t, path, windows.GetLongPathName)
}

func shortPath(t *testing.T, path string) string {
	t.Helper()
	return convertPath(t, path, windows.GetShortPathName)
}

func convertPath(t *testing.T, path string, convert func(path, buf *uint16, buflen uint32) (uint32, error)) string {
	t.Helper()
	from, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	if _, err := convert(from, &buf[0], uint32(len(buf))); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return windows.UTF16ToString(buf)
}

// sessionLine finds out which Windows session the script runs in. Session 0
// is that of services and of SSH, where no window can appear.
const (
	sessionLine    = "    $session = [Diagnostics.Process]::GetCurrentProcess().SessionId"
	desktopSession = "    $session = 1"
	sshSession     = "    $session = 0"
)

type psResult struct {
	code           int
	stdout, stderr string
}

// piped runs the documented one-liner. The error goes to stderr unwrapped, and
// the line after it shows that the session goes on, with its own settings.
const piped = `$before = [Net.ServicePointManager]::SecurityProtocol
$failed = $false
$global:LASTEXITCODE = 7
try { irm $env:TEST_SCRIPT | iex } catch { [Console]::Error.WriteLine($_.Exception.Message); $failed = $true }
Write-Host "session goes on: $ErrorActionPreference $($before -eq [Net.ServicePointManager]::SecurityProtocol) $(Test-Path function:Get-Url) $global:LASTEXITCODE"
if ($failed) { exit 1 }
exit 0`

func (p *pc) install(env ...string) psResult {
	p.t.Helper()
	res := p.powershell([]string{"-Command", piped}, env...)
	if !strings.Contains(res.stdout, "session goes on: Continue True False 7") {
		p.t.Errorf("the script closed or changed the session:\n%s\n%s", res.stdout, res.stderr)
	}
	return res
}

func (p *pc) mustInstall(env ...string) psResult {
	p.t.Helper()
	res := p.install(env...)
	if res.code != 0 {
		p.t.Fatalf("code %d\nstdout %s\nstderr %s", res.code, res.stdout, res.stderr)
	}
	return res
}

func (p *pc) powershell(args []string, env ...string) psResult {
	p.t.Helper()
	cmd := exec.Command(p.shell, append([]string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass"}, args...)...)
	for _, kv := range os.Environ() {
		// PowerShell 7 sets PSModulePath to its own modules, which break 5.1.
		// The CRAVV_ variables of whoever runs the tests stay out.
		if k := strings.ToUpper(kv); !strings.HasPrefix(k, "PSMODULEPATH=") && !strings.HasPrefix(k, "CRAVV_") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env,
		"LOCALAPPDATA="+p.localAppData,
		"CRAVV_TEST_PATH_KEY="+p.pathKey,
		"CRAVV_BASE_URL="+p.r.srv.URL+"/releases",
		"TEST_SCRIPT="+p.r.srv.URL+"/releases/download/script/install.ps1",
		"FAKE_DAEMON="+p.daemon,
		"POWERSHELL_UPDATECHECK=Off", "POWERSHELL_TELEMETRY_OPTOUT=1")
	cmd.Env = append(cmd.Env, env...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) {
		p.t.Fatal(err)
	}
	return psResult{cmd.ProcessState.ExitCode(), out.String(), errb.String()}
}

// files lists the install folder.
func (p *pc) files() []string {
	p.t.Helper()
	entries, err := os.ReadDir(p.dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		p.t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// wantPrograms checks that the folder holds the three programs of tag, and
// nothing else.
func (p *pc) wantPrograms(tag string) {
	p.t.Helper()
	want := slices.Sorted(slices.Values(windowsPrograms))
	if got := slices.Sorted(slices.Values(p.files())); !slices.Equal(got, want) {
		p.t.Fatalf("installed %q, want %q", got, want)
	}
	for _, name := range windowsPrograms {
		out, err := exec.Command(filepath.Join(p.dir, name)).Output()
		if want := strings.TrimSuffix(name, ".exe") + " " + tag + "\n"; err != nil || string(out) != want {
			p.t.Fatalf("%s: %v %q, want %q", name, err, out, want)
		}
	}
}

func (p *pc) wantNothing() {
	p.t.Helper()
	if got := p.files(); len(got) != 0 {
		p.t.Fatalf("installed %q", got)
	}
	if v, _ := p.path(); v != "" {
		p.t.Fatalf("PATH is %q", v)
	}
}

// path is the redirected PATH value, unexpanded, and its registry type.
func (p *pc) path() (string, uint32) {
	p.t.Helper()
	k, err := registry.OpenKey(registry.CURRENT_USER, p.pathKey, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return "", 0
	} else if err != nil {
		p.t.Fatal(err)
	}
	defer k.Close()
	v, typ, err := k.GetStringValue("Path")
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		p.t.Fatal(err)
	}
	return v, typ
}

func (p *pc) setPath(set func(registry.Key) error) {
	p.t.Helper()
	k, _, err := registry.CreateKey(registry.CURRENT_USER, p.pathKey, registry.SET_VALUE)
	if err != nil {
		p.t.Fatal(err)
	}
	defer k.Close()
	if err := set(k); err != nil {
		p.t.Fatal(err)
	}
}

// calls returns what the fake cravv-connect was asked since the last call.
func (p *pc) calls() []string {
	b, _ := os.ReadFile(filepath.Join(p.daemon, "calls"))
	os.Remove(filepath.Join(p.daemon, "calls"))
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func (p *pc) setDaemon(file, content string) {
	p.t.Helper()
	if err := os.WriteFile(filepath.Join(p.daemon, file), []byte(content), 0o600); err != nil {
		p.t.Fatal(err)
	}
}

func wantText(t *testing.T, got string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
}

// The one-liner installs the three programs of the latest release, not a
// newer prerelease, and adds the folder to PATH.
func TestInstallPs1Latest(t *testing.T) {
	r := newFakeRelease(t, "v1.2.3", "v1.2.3", "v1.3.0-rc.1")
	eachPowerShell(t, func(t *testing.T, shell string) {
		p := newPC(t, shell, r)
		res := p.mustInstall()
		p.wantPrograms("v1.2.3")
		if v, typ := p.path(); v != p.dir || typ != registry.EXPAND_SZ {
			t.Fatalf("PATH is %q (type %d), want %q", v, typ, p.dir)
		}
		wantText(t, res.stdout,
			"Test mode: HKEY_CURRENT_USER\\"+p.pathKey+" is changed instead of your PATH.",
			"Downloading cravv-connect v1.2.3 for windows/"+runtime.GOARCH+"...",
			"Installed cravv-connect v1.2.3 and cravv-relay to ",
			"close and reopen them",
			"Next, on the first machine:  cravv-connect setup")
	})
}

// The script also runs as a file, where a failure is the exit code.
func TestInstallPs1AsFile(t *testing.T) {
	r := newFakeRelease(t, "v1.2.3", "v1.2.3")
	eachPowerShell(t, func(t *testing.T, shell string) {
		p := newPC(t, shell, r)
		if res := p.powershell([]string{"-File", "install.ps1"}, "CRAVV_VERSION=v9.9.9"); res.code != 1 {
			t.Fatalf("missing release: code %d\n%s\n%s", res.code, res.stdout, res.stderr)
		}
		p.wantNothing()
		if res := p.powershell([]string{"-File", "install.ps1"}); res.code != 0 {
			t.Fatalf("code %d\n%s\n%s", res.code, res.stdout, res.stderr)
		}
		p.wantPrograms("v1.2.3")
	})
}

func TestInstallPs1PinnedVersion(t *testing.T) {
	r := newFakeRelease(t, "v1.2.3", "v1.2.3", "v1.0.0", "v1.3.0-rc.1")
	eachPowerShell(t, func(t *testing.T, shell string) {
		p := newPC(t, shell, r)
		for _, tag := range []string{"v1.0.0", "v1.3.0-rc.1"} {
			p.mustInstall("CRAVV_VERSION=" + tag)
			p.wantPrograms(tag)
		}
	})
}

// A download that does not match SHA256SUMS, is missing from it, or lacks a
// program installs nothing.
func TestInstallPs1ChecksTheDownload(t *testing.T) {
	name := archiveName("v1.2.3") + archiveExt
	eachPowerShell(t, func(t *testing.T, shell string) {
		r := newFakeRelease(t, "v1.2.3", "v1.2.3")
		p := newPC(t, shell, r)
		good, _ := r.file("v1.2.3/" + name)
		r.set("v1.2.3/"+name, append(slices.Clone(good), 0))
		res := p.install()
		if res.code == 0 {
			t.Error("installed a tampered archive")
		}
		wantText(t, res.stderr, "install.ps1: checksum mismatch for "+name)
		p.wantNothing()

		r.set("v1.2.3/"+name, good)
		r.set("v1.2.3/SHA256SUMS", []byte(strings.Repeat("0", 64)+"  cravv-connect_other_linux_s390x.tar.gz\n"))
		if res = p.install(); res.code == 0 {
			t.Error("installed an archive that SHA256SUMS lacks")
		}
		wantText(t, res.stderr, "install.ps1: SHA256SUMS has no entry for "+name)
		p.wantNothing()

		partial := zipOf(t, "v1.2.3", "cravv-connect.exe", "../cravv-connect-background.exe", "cravv-relay.exe")
		r.set("v1.2.3/"+name, partial)
		r.set("v1.2.3/SHA256SUMS", []byte(sumLine(partial, name)))
		if res = p.install(); res.code == 0 {
			t.Error("installed an archive without the launcher")
		}
		wantText(t, res.stderr, "install.ps1: the archive has no cravv-connect-background.exe")
		p.wantNothing()
		if _, err := os.Stat(p.dir); err == nil {
			t.Error("left an empty install folder")
		}
	})
}

func TestInstallPs1BadInput(t *testing.T) {
	r := newFakeRelease(t, "latest-junk", "v1.2.3")
	elsewhere := httptest.NewServer(http.RedirectHandler("http://example.invalid/releases/tag/v1.2.3", http.StatusFound))
	defer elsewhere.Close()
	eachPowerShell(t, func(t *testing.T, shell string) {
		p := newPC(t, shell, r)
		refusedURL := "install.ps1: CRAVV_BASE_URL must be an https URL (plain http only for http://127.0.0.1 or http://localhost): "
		for _, c := range []struct{ env, want string }{
			{"X=", "install.ps1: not a release tag: latest-junk"},
			{"CRAVV_VERSION=v1;rm", "install.ps1: not a release tag: v1;rm"},
			{"CRAVV_VERSION=v1/../../x", "install.ps1: not a release tag: v1/../../x"},
			{"CRAVV_VERSION=v9.9.9", "install.ps1: download failed: " + r.srv.URL + "/releases/download/v9.9.9/"},
			{"CRAVV_BASE_URL=http://example.com/releases", refusedURL + "http://example.com/releases"},
			{"CRAVV_BASE_URL=http://127.0.0.1.example.com/releases", refusedURL},
			{"CRAVV_BASE_URL=http://localhost.example.com/releases", refusedURL},
			{"CRAVV_BASE_URL=http://localhost:80@example.com/releases", refusedURL},
			{"CRAVV_BASE_URL=ftp://example.com/releases", refusedURL},
			{"CRAVV_BASE_URL=github.com/cookwithcravv/cravv-connect/releases", refusedURL},
			{"CRAVV_BASE_URL=" + elsewhere.URL, "refused a redirect to http://example.invalid/"},
			// Only a test key can stand in for PATH.
			{`CRAVV_TEST_PATH_KEY=Software\Microsoft\Windows\CurrentVersion\Run`, "install.ps1: CRAVV_TEST_PATH_KEY must be a key directly under"},
			{`CRAVV_TEST_PATH_KEY=Software\cravv-connect-test\..\x`, "install.ps1: CRAVV_TEST_PATH_KEY must be a key directly under"},
		} {
			res := p.install(c.env)
			if res.code == 0 {
				t.Errorf("%s: installed", c.env)
			}
			wantText(t, res.stderr, c.want)
			p.wantNothing()
		}
		// Set inside PowerShell, which writes to the folder when it starts.
		res := p.powershell([]string{"-Command", `$env:LOCALAPPDATA = 'C:\a;b'` + "\n" + piped})
		if res.code == 0 {
			t.Error("installed to a folder that PATH cannot hold")
		}
		wantText(t, res.stderr, `install.ps1: LOCALAPPDATA is not a usable folder: C:\a;b`)
	})
}

// http://localhost is accepted too.
func TestInstallPs1Localhost(t *testing.T) {
	r := newFakeRelease(t, "v1.2.3", "v1.2.3")
	eachPowerShell(t, func(t *testing.T, shell string) {
		p := newPC(t, shell, r)
		p.mustInstall("CRAVV_BASE_URL=" + strings.Replace(r.srv.URL, "127.0.0.1", "localhost", 1) + "/releases")
		p.wantPrograms("v1.2.3")
	})
}

// The folder is added to PATH once, after what is there. Entries with
// variables stay unexpanded and the value keeps its type.
func TestInstallPs1Path(t *testing.T) {
	r := newFakeRelease(t, "v1.2.3", "v1.2.3")
	eachPowerShell(t, func(t *testing.T, shell string) {
		p := newPC(t, shell, r)
		p.setPath(func(k registry.Key) error { return k.SetExpandStringValue("Path", `%USERPROFILE%\bin;C:\tools;`) })
		want := `%USERPROFILE%\bin;C:\tools;` + p.dir
		for range 2 {
			p.mustInstall()
			if v, typ := p.path(); v != want || typ != registry.EXPAND_SZ {
				t.Fatalf("PATH is %q (type %d), want %q", v, typ, want)
			}
		}
		// The same folder written another way counts.
		same := `C:\tools;%LOCALAPPDATA%\programs\Cravv-Connect\`
		p.setPath(func(k registry.Key) error { return k.SetExpandStringValue("Path", same) })
		if res := p.mustInstall(); strings.Contains(res.stdout, "Added that folder") {
			t.Errorf("says it changed PATH:\n%s", res.stdout)
		}
		if v, _ := p.path(); v != same {
			t.Fatalf("PATH is %q, want %q", v, same)
		}
		p.setPath(func(k registry.Key) error { return k.SetStringValue("Path", `C:\tools`) })
		p.mustInstall()
		if v, typ := p.path(); v != `C:\tools;`+p.dir || typ != registry.SZ {
			t.Fatalf("PATH is %q (type %d)", v, typ)
		}
	})
}

// A short (8.3) name of the folder is the same folder, in LOCALAPPDATA and in
// PATH.
func TestInstallPs1ShortNames(t *testing.T) {
	r := newFakeRelease(t, "v1.2.3", "v1.2.3")
	eachPowerShell(t, func(t *testing.T, shell string) {
		p := newPC(t, shell, r)
		short := shortPath(t, p.localAppData)
		if short == p.localAppData {
			t.Skip("this drive has no short names")
		}
		for _, local := range []string{short, p.localAppData, short} {
			p.mustInstall("LOCALAPPDATA=" + local)
			if v, _ := p.path(); v != p.dir {
				t.Fatalf("LOCALAPPDATA %q: PATH is %q, want %q", local, v, p.dir)
			}
		}
		entry := shortPath(t, p.dir)
		p.setPath(func(k registry.Key) error { return k.SetStringValue("Path", entry) })
		p.mustInstall()
		if v, _ := p.path(); v != entry {
			t.Fatalf("PATH is %q, want %q", v, entry)
		}
	})
}

// An update works while cravv-connect.exe runs (Windows locks its file), and
// the old file is gone after the next update.
func TestInstallPs1UpdateWhileRunning(t *testing.T) {
	r := newFakeRelease(t, "v1.2.3", "v1.2.3", "v1.0.0")
	eachPowerShell(t, func(t *testing.T, shell string) {
		p := newPC(t, shell, r)
		p.mustInstall("CRAVV_VERSION=v1.0.0")

		held := exec.Command(filepath.Join(p.dir, "cravv-connect.exe"), "hold")
		stdin, _ := held.StdinPipe()
		stdout, _ := held.StdoutPipe()
		if err := held.Start(); err != nil {
			t.Fatal(err)
		}
		defer held.Process.Kill()
		if line, err := bufio.NewReader(stdout).ReadString('\n'); err != nil {
			t.Fatalf("%q %v", line, err)
		}

		if res := p.mustInstall(); strings.Contains(res.stdout, "Next, on the first machine") {
			t.Errorf("an update says how to set up:\n%s", res.stdout)
		} else {
			wantText(t, res.stdout, "Claude Code chats that are open keep the old version until you restart them.")
		}
		old := slices.DeleteFunc(p.files(), func(n string) bool { return slices.Contains(windowsPrograms, n) })
		if len(old) != 1 || !strings.HasPrefix(old[0], "cravv-connect.exe.") || !strings.HasSuffix(old[0], ".old") {
			t.Fatalf("besides the programs the folder has %q", old)
		}
		out, err := exec.Command(filepath.Join(p.dir, "cravv-connect.exe")).Output()
		if err != nil || string(out) != "cravv-connect v1.2.3\n" {
			t.Fatalf("%v %q", err, out)
		}

		stdin.Close()
		if err := held.Wait(); err != nil {
			t.Fatal(err)
		}
		p.mustInstall()
		p.wantPrograms("v1.2.3")
	})
}

// A running daemon is stopped with the old program and started with the new
// one. A daemon that was not running stays that way.
func TestInstallPs1RestartsTheDaemon(t *testing.T) {
	r := newFakeRelease(t, "v1.2.3", "v1.2.3", "v1.0.0")
	eachPowerShell(t, func(t *testing.T, shell string) {
		p := newPC(t, shell, r)
		p.mustInstall("CRAVV_VERSION=v1.0.0")
		if got := p.calls(); !slices.Equal(got, []string{""}) {
			t.Fatalf("a first install asked %q", got)
		}
		p.mustInstall()
		if got, want := p.calls(), []string{"v1.2.3 daemon status"}; len(got) != 1 || !strings.HasSuffix(got[0], "daemon status") {
			t.Fatalf("asked %q, want %q", got, want)
		}
		p.mustInstall("CRAVV_VERSION=v1.0.0")
		p.calls()
		p.setDaemon("running", "")
		p.mustInstall()
		if got, want := p.calls(), []string{"v1.0.0 daemon status", "v1.0.0 daemon stop", "v1.2.3 daemon start"}; !slices.Equal(got, want) {
			t.Fatalf("asked %q, want %q", got, want)
		}

		// A daemon that will not stop: nothing is replaced.
		p.setDaemon("stuck", "")
		res := p.install("CRAVV_VERSION=v1.0.0")
		if res.code == 0 {
			t.Error("replaced the programs of a daemon that did not stop")
		}
		wantText(t, res.stderr, "install.ps1: the daemon did not stop, so nothing was replaced", "daemon did not stop within 10s")
		p.wantPrograms("v1.2.3")
		// It may have stopped after all, so it is started if it is not there.
		if got, want := p.calls(), []string{"v1.2.3 daemon status", "v1.2.3 daemon stop", "v1.2.3 daemon start"}; !slices.Equal(got, want) {
			t.Fatalf("asked %q, want %q", got, want)
		}
	})
}

// A failed `daemon status` does not mean that no daemon runs: stop tells.
func TestInstallPs1UnknownDaemonStatus(t *testing.T) {
	r := newFakeRelease(t, "v1.2.3", "v1.2.3", "v1.0.0")
	const hint = "Could not tell whether the daemon runs"
	eachPowerShell(t, func(t *testing.T, shell string) {
		for _, c := range []struct {
			name  string
			state []string
			want  []string
			hint  bool
		}{
			{"running", []string{"mute", "running"}, []string{"v1.0.0 daemon status", "v1.0.0 daemon stop", "v1.2.3 daemon start"}, false},
			{"not running", []string{"mute"}, []string{"v1.0.0 daemon status", "v1.0.0 daemon stop"}, false},
			{"stop fails too", []string{"mute", "running", "stuck"}, []string{"v1.0.0 daemon status", "v1.0.0 daemon stop"}, true},
		} {
			p := newPC(t, shell, r)
			p.mustInstall("CRAVV_VERSION=v1.0.0")
			for _, file := range c.state {
				p.setDaemon(file, "")
			}
			res := p.mustInstall()
			if got := p.calls(); !slices.Equal(got, c.want) {
				t.Errorf("%s: asked %q, want %q", c.name, got, c.want)
			}
			if strings.Contains(res.stdout, hint) != c.hint {
				t.Errorf("%s: hint wanted: %v\n%s", c.name, c.hint, res.stdout)
			}
			p.wantPrograms("v1.2.3")
		}
	})
}

// A daemon that refuses this window (it runs with other rights) is running for
// sure, so nothing is replaced, whichever command finds out.
func TestInstallPs1DaemonWithOtherRights(t *testing.T) {
	r := newFakeRelease(t, "v1.2.3", "v1.2.3", "v1.0.0")
	eachPowerShell(t, func(t *testing.T, shell string) {
		for _, c := range []struct {
			name  string
			state []string
			want  []string
		}{
			{"status", []string{"running", "refuse-status"}, []string{"v1.0.0 daemon status"}},
			{"stop", []string{"running", "refuse-stop"}, []string{"v1.0.0 daemon status", "v1.0.0 daemon stop"}},
			{"stop after an unclear status", []string{"running", "mute", "refuse-stop"}, []string{"v1.0.0 daemon status", "v1.0.0 daemon stop"}},
		} {
			p := newPC(t, shell, r)
			p.mustInstall("CRAVV_VERSION=v1.0.0")
			for _, file := range c.state {
				p.setDaemon(file, "")
			}
			before := p.files()
			res := p.install()
			if res.code == 0 {
				t.Errorf("%s: the update went on\n%s", c.name, res.stdout)
			}
			wantText(t, res.stderr, "runs with other rights than this window, so nothing was replaced", "normal PowerShell window")
			if got := p.calls(); !slices.Equal(got, c.want) {
				t.Errorf("%s: asked %q, want %q", c.name, got, c.want)
			}
			p.wantPrograms("v1.0.0")
			if after := p.files(); !slices.Equal(after, before) {
				t.Errorf("%s: files %q, want %q", c.name, after, before)
			}
		}
	})
}

// Staged files can disappear before they are moved in (antivirus). The
// previous programs stay, whether none or some were already replaced.
func TestInstallPs1StagedFilesVanish(t *testing.T) {
	r := newFakeRelease(t, "v1.2.3", "v1.2.3", "v1.0.0")
	eachPowerShell(t, func(t *testing.T, shell string) {
		for _, pattern := range []string{"*.new", "cravv-connect-background.exe.*.new", "cravv-relay.exe.*.new"} {
			p := newPC(t, shell, r)
			p.mustInstall("CRAVV_VERSION=v1.0.0")
			p.setDaemon("running", "")
			p.setDaemon("vanish", pattern)
			res := p.install()
			if res.code == 0 {
				t.Errorf("%s: reported success", pattern)
			}
			wantText(t, res.stderr, "install.ps1: cannot replace the programs in ")
			p.wantPrograms("v1.0.0")
		}
	})
}

// Over SSH the daemon could be stopped but not started again, so an update
// stops before that. Without a daemon, or with CRAVV_HOME set, it goes on.
func TestInstallPs1OverSSH(t *testing.T) {
	r := newFakeRelease(t, "v1.2.3", "v1.2.3", "v1.0.0")
	const atThePC = "Run the update at the PC itself"
	eachPowerShell(t, func(t *testing.T, shell string) {
		p := newPC(t, shell, r)
		p.patchScript(desktopSession, sshSession)
		res := p.mustInstall("CRAVV_VERSION=v1.0.0")
		p.wantPrograms("v1.0.0")
		wantText(t, res.stdout, "cravv-connect setup must be run at the PC itself")

		for _, state := range []string{"running", "mute"} { // mute: status fails
			p.calls()
			p.setDaemon(state, "")
			res := p.install()
			if res.code == 0 {
				t.Errorf("%s: updated", state)
			}
			wantText(t, res.stderr, "install.ps1: ", "nothing was changed", atThePC)
			if got, want := p.calls(), []string{"v1.0.0 daemon status"}; !slices.Equal(got, want) {
				t.Errorf("%s: asked %q, want %q", state, got, want)
			}
			p.wantPrograms("v1.0.0")
			if err := os.Remove(filepath.Join(p.daemon, state)); err != nil {
				t.Errorf("%s: the daemon's state changed: %v", state, err)
			}
		}

		p.mustInstall()
		if got, want := p.calls(), []string{"v1.0.0 daemon status"}; !slices.Equal(got, want) {
			t.Errorf("nothing running: asked %q, want %q", got, want)
		}
		p.wantPrograms("v1.2.3")

		p.setDaemon("running", "")
		p.mustInstall("CRAVV_VERSION=v1.0.0", "CRAVV_HOME="+t.TempDir())
		if got, want := p.calls(), []string{"v1.2.3 daemon status", "v1.2.3 daemon stop", "v1.0.0 daemon start"}; !slices.Equal(got, want) {
			t.Errorf("CRAVV_HOME: asked %q, want %q", got, want)
		}
		p.wantPrograms("v1.0.0")
	})
}

// patchScript changes one line of the script this PC gets, to stage what no
// test can time from outside.
func (p *pc) patchScript(line, patched string) {
	p.t.Helper()
	b, _ := p.r.file("script/install.ps1")
	if n := bytes.Count(b, []byte(line+"\n")); n != 1 {
		p.t.Fatalf("install.ps1 has %q %d times", line, n)
	}
	p.r.set("script/install.ps1", bytes.Replace(b, []byte(line), []byte(patched), 1))
}

// recordLine notes that a program was put in place.
const recordLine = "$placed += $program"

// When a program cannot be put back, its previous version stays in the folder
// and the message names the file.
func TestInstallPs1KeepsWhatItCannotPutBack(t *testing.T) {
	r := newFakeRelease(t, "v1.2.3", "v1.2.3", "v1.0.0")
	eachPowerShell(t, func(t *testing.T, shell string) {
		p := newPC(t, shell, r)
		p.mustInstall("CRAVV_VERSION=v1.0.0")
		// The second program fails, and a file is in the way of the first.
		p.patchScript(recordLine, recordLine+`
if ($program -eq 'cravv-connect-background.exe') { [IO.File]::WriteAllText("$main.$id.new", ''); throw 'injected' }`)
		// Even for someone whose warnings stop scripts.
		res := p.powershell([]string{"-Command", "$WarningPreference = 'Stop'\n" + piped})
		if res.code == 0 {
			t.Error("reported success")
		}
		wantText(t, res.stderr, "install.ps1: cannot replace the programs in ", "injected")
		old := slices.DeleteFunc(p.files(), func(n string) bool { return slices.Contains(windowsPrograms, n) })
		if len(old) != 1 || !strings.HasPrefix(old[0], "cravv-connect.exe.") || !strings.HasSuffix(old[0], ".old") {
			t.Fatalf("besides the programs the folder has %q", old)
		}
		b, err := os.ReadFile(filepath.Join(p.dir, old[0]))
		if err != nil || !bytes.Equal(b, fakeProgram(t, "v1.0.0")) {
			t.Errorf("the kept file is not the previous version (%v)", err)
		}
		// PowerShell wraps warnings anywhere.
		wantText(t, strings.Join(strings.Fields(res.stdout+res.stderr), ""), old[0])
		for _, name := range windowsPrograms[1:] {
			if out, err := exec.Command(filepath.Join(p.dir, name)).Output(); err != nil || !strings.HasSuffix(string(out), " v1.0.0\n") {
				t.Errorf("%s: %v %q", name, err, out)
			}
		}
	})
}

// Stopped right after a program was put in place, before that was noted.
func TestInstallPs1StoppedBeforeTheRecord(t *testing.T) {
	r := newFakeRelease(t, "v1.2.3", "v1.2.3", "v1.0.0")
	eachPowerShell(t, func(t *testing.T, shell string) {
		p := newPC(t, shell, r)
		p.mustInstall("CRAVV_VERSION=v1.0.0")
		p.patchScript(recordLine, "throw 'injected'")
		if res := p.install(); res.code == 0 {
			t.Error("reported success")
		}
		p.wantPrograms("v1.0.0")
	})
}

// The lock ends with the run, even when the cleanup fails: the session may
// stay open for days.
func TestInstallPs1ReleasesTheLock(t *testing.T) {
	r := newFakeRelease(t, "v1.2.3", "v1.2.3")
	eachPowerShell(t, func(t *testing.T, shell string) {
		p := newPC(t, shell, r)
		p.mustInstall()
		p.setDaemon("running", "")
		p.patchScript("Say 'Starting the daemon again...'", "throw 'injected'")
		lock := filepath.Join(p.dir, "install.lock")
		res := p.powershell([]string{"-Command", strings.Replace(piped, "exit 1", `Write-Host "locked: $([IO.File]::Exists($env:TEST_LOCK))"; exit 1`, 1)}, "TEST_LOCK="+lock)
		wantText(t, res.stderr, "injected")
		wantText(t, res.stdout, "locked: False")
	})
}

// A second installer stops before it touches anything, and the first one
// finishes.
func TestInstallPs1TwoAtOnce(t *testing.T) {
	r := newFakeRelease(t, "v1.2.3", "v1.2.3", "v1.0.0")
	eachPowerShell(t, func(t *testing.T, shell string) {
		p := newPC(t, shell, r)
		p.mustInstall("CRAVV_VERSION=v1.0.0")
		p.setDaemon("running", "")
		p.setDaemon("pause", "")
		p.calls()
		resume := func() { os.Remove(filepath.Join(p.daemon, "pause")) }
		first := make(chan psResult, 1)
		go func() { first <- p.powershell([]string{"-Command", piped}) }()
		defer resume()
		for deadline := time.Now().Add(time.Minute); ; time.Sleep(50 * time.Millisecond) {
			if _, err := os.Stat(filepath.Join(p.daemon, "paused")); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the first installer did not get to stopping the daemon")
			}
		}
		before := p.files()
		second := p.install("CRAVV_VERSION=v1.0.0")
		if second.code == 0 {
			t.Error("two installers ran at once")
		}
		wantText(t, second.stderr, "install.ps1: cannot lock ", "Is another install running?")
		if got := p.files(); !slices.Equal(got, before) {
			t.Errorf("the second installer changed the folder from %q to %q", before, got)
		}
		resume()
		if res := <-first; res.code != 0 {
			t.Fatalf("first: code %d\n%s\n%s", res.code, res.stdout, res.stderr)
		}
		p.wantPrograms("v1.2.3")
		if got, want := p.calls(), []string{"v1.0.0 daemon status", "v1.0.0 daemon stop", "v1.2.3 daemon start"}; !slices.Equal(got, want) {
			t.Fatalf("asked %q, want %q", got, want)
		}
	})
}

// When one program cannot be replaced, the ones already replaced are put back
// and the daemon runs again.
func TestInstallPs1PutsBackAfterAFailure(t *testing.T) {
	r := newFakeRelease(t, "v1.2.3", "v1.2.3", "v1.0.0")
	eachPowerShell(t, func(t *testing.T, shell string) {
		p := newPC(t, shell, r)
		p.mustInstall("CRAVV_VERSION=v1.0.0")
		p.setDaemon("running", "")
		p.calls()
		// Open without FILE_SHARE_DELETE, so it cannot even be renamed. It is
		// the last of the three.
		name, err := syscall.UTF16PtrFromString(filepath.Join(p.dir, "cravv-relay.exe"))
		if err != nil {
			t.Fatal(err)
		}
		h, err := syscall.CreateFile(name, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
		if err != nil {
			t.Fatal(err)
		}
		res := p.install()
		syscall.CloseHandle(h)
		if res.code == 0 {
			t.Error("reported success")
		}
		wantText(t, res.stderr, "install.ps1: cannot replace the programs in ")
		p.wantPrograms("v1.0.0")
		if got, want := p.calls(), []string{"v1.0.0 daemon status", "v1.0.0 daemon stop", "v1.0.0 daemon start"}; !slices.Equal(got, want) {
			t.Fatalf("asked %q, want %q", got, want)
		}
	})
}

// A 32-bit PowerShell names the PC's processor in PROCESSOR_ARCHITEW6432.
func TestInstallPs1Processor(t *testing.T) {
	r := newFakeRelease(t, "v1.2.3", "v1.2.3")
	eachPowerShell(t, func(t *testing.T, shell string) {
		p := newPC(t, shell, r)
		// Set inside PowerShell: Windows gives a new process its own values,
		// on ARM always and elsewhere sometimes.
		on := func(processor, real string) psResult {
			return p.powershell([]string{"-Command", "$env:PROCESSOR_ARCHITECTURE = '" + processor + "'; $env:PROCESSOR_ARCHITEW6432 = '" + real + "'\n" + piped})
		}
		res := on("x86", "")
		if res.code == 0 {
			t.Error("installed on x86")
		}
		wantText(t, res.stderr, "install.ps1: unsupported processor x86 (releases exist for amd64 and arm64)")
		p.wantNothing()
		if res = on("x86", strings.ToUpper(runtime.GOARCH)); res.code != 0 {
			t.Fatalf("code %d\nstdout %s\nstderr %s", res.code, res.stdout, res.stderr)
		}
		p.wantPrograms("v1.2.3")
	})
}
