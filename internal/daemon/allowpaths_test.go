package daemon

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/cookwithcravv/cravv-connect/internal/pathguard"
)

// folderLink makes link lead to dir: a junction on Windows, which needs no
// special right, a symlink elsewhere.
func folderLink(t *testing.T, link, dir string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		if err := os.Symlink(dir, link); err != nil {
			t.Fatal(err)
		}
		return
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, dir).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %v %s", err, out)
	}
}

// The folder a person approves is the one the links lead to at that moment.
// When its place is taken by a link to another folder, it is refused.
// filepath.EvalSymlinks does not follow junctions, so on Windows this needs
// pathguard.RealPath.
func TestAllowPathFollowsAndRefusesRepointedLinks(t *testing.T) {
	ctx := context.Background()
	base, err := pathguard.RealPath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mkdir := func(name string) string {
		p := filepath.Join(base, name)
		if err := os.Mkdir(p, 0o700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	models, secret := mkdir("models"), mkdir("secret")
	link := filepath.Join(base, "link")
	folderLink(t, link, models)
	a := NewAllowPaths(d2Store(t), nil)

	shown, err := a.Resolve(link)
	if err != nil || shown != models {
		t.Fatalf("Resolve(link) = %q, %v; want %q", shown, err, models)
	}
	// Repointing the link the person named changes nothing: the resolved
	// folder is what was approved.
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	folderLink(t, link, secret)
	if again, err := a.Resolve(link); err != nil || again != secret {
		t.Fatalf("Resolve(repointed) = %q, %v; want %q", again, err, secret)
	}
	if err := a.AddResolved(ctx, link, true); !errors.Is(err, ErrFolderMoved) {
		t.Fatalf("AddResolved(link) = %v", err)
	}
	// The approved folder itself is replaced by a link to another one.
	if err := os.Remove(models); err != nil {
		t.Fatal(err)
	}
	folderLink(t, models, secret)
	if err := a.AddResolved(ctx, models, true); !errors.Is(err, ErrFolderMoved) {
		t.Fatalf("AddResolved(replaced) = %v", err)
	}
	if roots, err := a.List(ctx); err != nil || len(roots) != 0 {
		t.Fatalf("stored %v, %v", roots, err)
	}
	if err := a.AddResolved(ctx, secret, true); err != nil {
		t.Fatal(err)
	}
	if roots, _ := a.List(ctx); !slices.Equal(roots, []string{secret}) {
		t.Fatalf("stored %v", roots)
	}
}
