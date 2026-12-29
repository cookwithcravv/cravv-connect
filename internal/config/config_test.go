package config

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/cookwithcravv/cravv-connect/internal/auth"
	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/privfile/privtest"
)

func testPaths(t *testing.T) Paths {
	t.Helper()
	t.Setenv(EnvHome, filepath.Join(t.TempDir(), "state"))
	p, err := ResolvePaths()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestResolvePathsUsesCravvHomeAndClosesIt(t *testing.T) {
	home := filepath.Join(t.TempDir(), "state")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvHome, home)
	p, err := ResolvePaths()
	if err != nil {
		t.Fatal(err)
	}
	privtest.Private(t, home)
	want := Paths{
		Home: home, Config: filepath.Join(home, "config.toml"), DB: filepath.Join(home, "store.db"),
		Audit: filepath.Join(home, "audit.log"), Socket: SocketPath(home),
		Files: filepath.Join(home, "files"), Log: filepath.Join(home, "daemon.log"),
	}
	if p != want {
		t.Fatalf("paths = %+v\nwant   %+v", p, want)
	}
}

func TestResolvePathsDefaultsToHomeDir(t *testing.T) {
	fake := t.TempDir()
	t.Setenv(EnvHome, "")
	t.Setenv("HOME", fake)
	t.Setenv("USERPROFILE", fake) // the home folder on Windows
	p, err := ResolvePaths()
	if err != nil {
		t.Fatal(err)
	}
	if p.Home != filepath.Join(fake, ".cravv-connect") {
		t.Fatalf("Home = %q", p.Home)
	}
}

func TestLoadMissingFileGivesDefaults(t *testing.T) {
	p := testPaths(t)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	wantPAM := "login"
	switch runtime.GOOS {
	case "darwin":
		wantPAM = "chkpasswd"
	case "windows":
		wantPAM = "windows"
	}
	if c.PeerQuota != core.DefaultPeerQuota || c.PAMService != wantPAM || c.RelayURL != "" || c.DeviceName == "" {
		t.Fatalf("defaults = %+v", c)
	}
	if strings.Contains(c.DeviceName, ".") {
		t.Fatalf("device name should be the short hostname, got %q", c.DeviceName)
	}
}

func TestLoadParsesStringsIntsAndComments(t *testing.T) {
	p := testPaths(t)
	content := `# top comment

relay_url = "https://relay.example.com"   # trailing comment
device_name="gpu \"box\" #1"
  peer_quota = 2_147_483_648
unknown_key = "ignored"
pam_service = "PAMSVC"
`
	content = strings.Replace(content, "PAMSVC", altPAMService(t), 1)
	if err := os.WriteFile(p.Config, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	want := Config{RelayURL: "https://relay.example.com", DeviceName: `gpu "box" #1`, PeerQuota: 2147483648, PAMService: altPAMService(t)}
	if c != want {
		t.Fatalf("Load = %+v, want %+v", c, want)
	}
}

func TestLoadRejectsMalformedLines(t *testing.T) {
	cases := map[string]string{
		"no equals":         "relay_url \"x\"\n",
		"unquoted string":   "relay_url = https://x\n",
		"unterminated":      "relay_url = \"https://x\n",
		"junk after string": "relay_url = \"x\" y\n",
		"non-integer":       "peer_quota = \"lots\"\n",
		"float":             "peer_quota = 1.5\n",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			p := testPaths(t)
			if err := os.WriteFile(p.Config, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := Load(p)
			if err == nil {
				t.Fatalf("Load accepted %q", content)
			}
			if !strings.Contains(err.Error(), "line 1") {
				t.Fatalf("error does not name the line: %v", err)
			}
		})
	}
}

func TestSaveThenLoadRoundTripInAPrivateFile(t *testing.T) {
	p := testPaths(t)
	in := Config{RelayURL: "http://127.0.0.1:8787", DeviceName: "laptop \\ \"x\" # y", PeerQuota: 12345, PAMService: altPAMService(t)}
	if err := Save(p, in); err != nil {
		t.Fatal(err)
	}
	privtest.Private(t, p.Config)
	out, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if out != in {
		t.Fatalf("round trip = %+v, want %+v", out, in)
	}
	entries, _ := os.ReadDir(p.Home)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".config-") {
			t.Fatalf("temp file left behind: %s", e.Name())
		}
	}
}

// altPAMService returns an allowlisted PAM service other than the default
// where there is one.
func altPAMService(t *testing.T) string {
	t.Helper()
	for _, s := range auth.AllowedPAMServices() {
		if s != auth.DefaultPAMService() {
			return s
		}
	}
	return auth.DefaultPAMService() // the only one, as on Windows
}

func TestLoadRejectsPAMServiceNotAllowed(t *testing.T) {
	for _, svc := range []string{"sudo", "passwd", "su", "other", ""} {
		t.Run(svc, func(t *testing.T) {
			p := testPaths(t)
			if err := os.WriteFile(p.Config, []byte("pam_service = \""+svc+"\"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := Load(p)
			if !errors.Is(err, auth.ErrServiceNotAllowed) {
				t.Fatalf("Load with pam_service=%q: err = %v, want ErrServiceNotAllowed", svc, err)
			}
			if !strings.Contains(err.Error(), "pam_service") {
				t.Fatalf("error does not name the key: %v", err)
			}
		})
	}
}

func TestDefaultPAMServiceComesFromAuth(t *testing.T) {
	if got := Defaults().PAMService; got != auth.DefaultPAMService() {
		t.Fatalf("Defaults().PAMService = %q, want auth.DefaultPAMService() = %q", got, auth.DefaultPAMService())
	}
}

func TestLoadRejectsNonPositivePeerQuota(t *testing.T) {
	for _, v := range []string{"0", "-1", "-9_000"} {
		t.Run(v, func(t *testing.T) {
			p := testPaths(t)
			if err := os.WriteFile(p.Config, []byte("peer_quota = "+v+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "peer_quota") {
				t.Fatalf("Load with peer_quota = %s: err = %v, want an error naming peer_quota", v, err)
			}
		})
	}
}

func TestLoadKeepsDefaultPeerQuotaWhenAbsent(t *testing.T) {
	p := testPaths(t)
	if err := os.WriteFile(p.Config, []byte("relay_url = \"https://r\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.PeerQuota != core.DefaultPeerQuota {
		t.Fatalf("PeerQuota = %d, want default %d", c.PeerQuota, core.DefaultPeerQuota)
	}
}
