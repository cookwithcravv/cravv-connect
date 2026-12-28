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
	t.Cleanup(func() {
		if err := registry.DeleteKey(registry.CURRENT_USER, key); err != nil && !errors.Is(err, registry.ErrNotExist) {
			t.Errorf("delete the test key: %v", err)
		}
	})
	return &RunKey{
		Cfg:       ServiceConfig{CravvHome: `C:\Users\José Ünal\日本 state`},
		Key:       key,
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

func TestNewServiceUsesTheStartupKey(t *testing.T) {
	s, err := NewService(ServiceConfig{CravvHome: `C:\x`}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r, ok := s.(*RunKey); !ok || r.Key != `Software\Microsoft\Windows\CurrentVersion\Run` || r.Cfg.CravvHome != `C:\x` {
		t.Fatalf("NewService = %#v", s)
	}
}
