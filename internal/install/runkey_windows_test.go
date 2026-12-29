package install

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/windows/registry"
)

// testRunKey uses a registry key of its own, never the real startup key.
func testRunKey(t *testing.T) *RunKey {
	t.Helper()
	key := `Software\cravv-connect-runkey-test-` + rand.Text()
	approved := key + "-approved"
	t.Cleanup(func() {
		for _, k := range []string{key, approved} {
			if err := registry.DeleteKey(registry.CURRENT_USER, k); err != nil && !errors.Is(err, registry.ErrNotExist) {
				t.Errorf("delete the test key: %v", err)
			}
		}
	})
	return &RunKey{
		Cfg: ServiceConfig{CravvHome: `C:\Users\José Ünal\日本 state`},
		Key: key, ApprovedKey: approved,
		Launch:    func(string, []string) error { t.Error("something was started"); return nil },
		OnDesktop: func() (bool, error) { return true, nil },
	}
}

// programs makes a folder with the named (empty) programs and returns the
// path of its cravv-connect.exe.
func programs(t *testing.T, names ...string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "José Ünal apps")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dir, programName)
}

func TestRunKeyInstall(t *testing.T) {
	ctx := context.Background()
	r := testRunKey(t)
	if r.Installed() {
		t.Fatal("installed before Install")
	}
	if err := r.Uninstall(ctx); err != nil {
		t.Fatalf("Uninstall without the key: %v", err)
	}
	bin := programs(t, programName, launcherName)
	want := `"` + filepath.Join(filepath.Dir(bin), launcherName) + `" --home "` + r.Cfg.CravvHome + `"`
	for range 2 {
		if err := r.Install(ctx, bin); err != nil {
			t.Fatal(err)
		}
		k, err := registry.OpenKey(registry.CURRENT_USER, r.Key, registry.QUERY_VALUE)
		if err != nil {
			t.Fatal(err)
		}
		names, err := k.ReadValueNames(-1)
		v, typ, verr := k.GetStringValue("cravv-connect")
		k.Close()
		if err != nil || verr != nil || !slices.Equal(names, []string{"cravv-connect"}) || typ != registry.SZ || v != want {
			t.Fatalf("values %q (%v), type %d, value %s (%v), want %s", names, err, typ, v, verr, want)
		}
		if !r.Installed() {
			t.Fatal("not installed after Install")
		}
	}
	for range 2 {
		if err := r.Uninstall(ctx); err != nil {
			t.Fatal(err)
		}
		if r.Installed() {
			t.Fatal("installed after Uninstall")
		}
	}
}

func TestRunKeyInstallRefuses(t *testing.T) {
	for name, c := range map[string]struct{ bin, want string }{
		"no launcher":   {programs(t, programName), launcherName + " is not in"},
		"other program": {filepath.Join(filepath.Dir(programs(t, launcherName)), "cc.exe"), "must be named"},
	} {
		r := testRunKey(t)
		if err := r.Install(context.Background(), c.bin); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
		if r.Installed() {
			t.Errorf("%s: an entry was written", name)
		}
	}
}

func TestRunKeyStart(t *testing.T) {
	ctx := context.Background()
	r := testRunKey(t)
	if err := r.Start(ctx); err == nil {
		t.Fatal("started without an entry")
	}
	bin := programs(t, programName, launcherName)
	if err := r.Install(ctx, bin); err != nil {
		t.Fatal(err)
	}
	var got []string
	r.Launch = func(bin string, args []string) error { got = append([]string{bin}, args...); return nil }
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if want := []string{filepath.Join(filepath.Dir(bin), launcherName), "--home", r.Cfg.CravvHome}; !slices.Equal(got, want) {
		t.Fatalf("started %q, want %q", got, want)
	}
	got = nil
	r.OnDesktop = func() (bool, error) { return false, nil }
	if err := r.Start(ctx); err == nil || !strings.Contains(err.Error(), "desktop session") || got != nil {
		t.Fatalf("outside a desktop session: %v, started %q", err, got)
	}
	if err := r.Stop(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestRunKeyCanStart(t *testing.T) {
	ctx := context.Background()
	r := testRunKey(t)
	bin := programs(t, programName, launcherName)
	check := func(step, want string) {
		t.Helper()
		if err := r.CanStart(); (want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: CanStart = %v, want %q", step, err, want)
		}
	}
	check("no entry", "")
	r.OnDesktop = func() (bool, error) { return false, nil }
	check("no entry, no desktop", "desktop session")
	r.OwnHome = true
	check("no entry, no desktop, CRAVV_HOME", "")
	r.OnDesktop = func() (bool, error) { return true, nil }
	if err := r.Install(ctx, bin); err != nil {
		t.Fatal(err)
	}
	r.OnDesktop = func() (bool, error) { return false, nil }
	check("entry, no desktop, CRAVV_HOME", "desktop session")
	r.OnDesktop = func() (bool, error) { return false, errors.New("no answer") }
	check("unknown session", "no answer")
	r.OnDesktop = func() (bool, error) { return true, nil }
	check("entry", "")
	if err := r.Problem(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{programName, launcherName} {
		path := filepath.Join(filepath.Dir(bin), name)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		check("without "+name, path+", which is missing")
		if err := r.Problem(); err == nil || !strings.Contains(err.Error(), path) {
			t.Fatalf("without %s: Problem = %v", name, err)
		}
		if err := r.Start(ctx); err == nil {
			t.Fatalf("started without %s", name)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// Over SSH only the daemon of the normal state folder gets an entry.
func TestRunKeyInstallWithoutADesktop(t *testing.T) {
	ctx := context.Background()
	r := testRunKey(t)
	bin := programs(t, programName, launcherName)
	r.OnDesktop = func() (bool, error) { return false, nil }
	r.OwnHome = true
	// First: before a missing launcher, too.
	for _, b := range []string{bin, programs(t, programName)} {
		if err := r.Install(ctx, b); err == nil || !strings.Contains(err.Error(), "desktop session") {
			t.Fatalf("Install with CRAVV_HOME = %v", err)
		}
	}
	if _, err := r.value(); !errors.Is(err, registry.ErrNotExist) {
		t.Fatalf("an entry was written: %v", err)
	}
	r.OwnHome = false
	if err := r.Install(ctx, bin); err != nil || !r.Installed() {
		t.Fatalf("Install = %v, installed %v", err, r.Installed())
	}
}

// CanInstall answers for the time after Install, so CRAVV_HOME is no excuse,
// and it writes nothing.
func TestRunKeyCanInstall(t *testing.T) {
	r := testRunKey(t)
	r.OwnHome = true
	bin := programs(t, programName, launcherName)
	if err := r.CanInstall(bin); err != nil {
		t.Fatal(err)
	}
	if err := r.CanInstall(programs(t, programName)); err == nil || !strings.Contains(err.Error(), "is not in") {
		t.Fatalf("without the launcher: %v", err)
	}
	r.OnDesktop = func() (bool, error) { return false, nil }
	if err := r.CanStart(); err != nil {
		t.Fatalf("CanStart without an entry: %v", err)
	}
	if err := r.CanInstall(bin); err == nil || !strings.Contains(err.Error(), "desktop session") {
		t.Fatalf("no desktop: %v", err)
	}
	if _, err := r.value(); !errors.Is(err, registry.ErrNotExist) {
		t.Fatalf("CanInstall wrote an entry: %v", err)
	}
}

// Another CRAVV_HOME neither uses, replaces nor removes the entry.
func TestRunKeyOfAnotherHome(t *testing.T) {
	ctx := context.Background()
	r := testRunKey(t)
	bin := programs(t, programName, launcherName)
	if err := r.Install(ctx, bin); err != nil {
		t.Fatal(err)
	}
	before, err := r.value()
	if err != nil {
		t.Fatal(err)
	}
	upper := *r
	upper.Cfg.CravvHome = `c:\USERS\José Ünal\日本 STATE`
	if !upper.Installed() {
		t.Error("letter case makes it another folder")
	}
	other := *r
	other.Cfg.CravvHome = `C:\other`
	if other.Installed() {
		t.Error("installed for another folder")
	}
	if err := other.Problem(); err != nil {
		t.Errorf("Problem = %v", err)
	}
	for name, err := range map[string]error{"Install": other.Install(ctx, bin), "CanInstall": other.CanInstall(bin), "Uninstall": other.Uninstall(ctx), "Start": other.Start(ctx)} {
		if err == nil {
			t.Errorf("%s succeeded", name)
		}
	}
	if after, err := r.value(); err != nil || after != before {
		t.Fatalf("the entry is now %q, %v", after, err)
	}
}

func TestRunKeyTurnedOff(t *testing.T) {
	r := testRunKey(t)
	if r.TurnedOff() {
		t.Fatal("off without a value")
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, r.ApprovedKey, registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	for first, want := range map[byte]bool{2: false, 6: false, 3: true, 7: true} {
		if err := k.SetBinaryValue("cravv-connect", append([]byte{first}, make([]byte, 11)...)); err != nil {
			t.Fatal(err)
		}
		if got := r.TurnedOff(); got != want {
			t.Errorf("first byte %d: off %v", first, got)
		}
	}
}

func TestNewServiceUsesTheStartupKey(t *testing.T) {
	s, err := NewService(ServiceConfig{CravvHome: `C:\x`}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r, ok := s.(*RunKey); !ok || r.Key != `Software\Microsoft\Windows\CurrentVersion\Run` ||
		r.ApprovedKey != `Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run` || r.Cfg.CravvHome != `C:\x` {
		t.Fatalf("NewService = %#v", s)
	}
}
