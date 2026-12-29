package scripts

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// fakeRelease serves <base>/latest (a redirect to <base>/tag/<latest>) and
// <base>/download/<tag>/<file> for each tag, like GitHub releases.
type fakeRelease struct {
	latest string
	mu     sync.Mutex
	files  map[string][]byte // "<tag>/<file>"
	srv    *httptest.Server
}

func (r *fakeRelease) file(k string) ([]byte, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	b, ok := r.files[k]
	return b, ok
}

func (r *fakeRelease) set(k string, b []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.files[k] = b
}

func archiveName(tag string) string {
	return fmt.Sprintf("cravv-connect_%s_%s_%s", strings.TrimPrefix(tag, "v"), runtime.GOOS, runtime.GOARCH)
}

// newFakeRelease serves this system's archive (releaseArchive, archiveExt) of
// each tag, with SHA256SUMS.
func newFakeRelease(t *testing.T, latest string, tags ...string) *fakeRelease {
	r := &fakeRelease{latest: latest, files: map[string][]byte{}}
	for _, tag := range tags {
		archive := releaseArchive(t, tag)
		name := archiveName(tag) + archiveExt
		r.files[tag+"/"+name] = archive
		r.files[tag+"/SHA256SUMS"] = []byte(sumLine(archive, name) + strings.Repeat("0", 64) + "  cravv-connect_other_linux_s390x.tar.gz\n")
	}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch p := req.URL.Path; {
		case p == "/releases/latest":
			http.Redirect(w, req, "/releases/tag/"+r.latest, http.StatusFound)
		case strings.HasPrefix(p, "/releases/tag/"):
			w.Write([]byte("<html>release</html>"))
		case strings.HasPrefix(p, "/releases/download/"):
			b, ok := r.file(strings.TrimPrefix(p, "/releases/download/"))
			if !ok {
				http.NotFound(w, req)
				return
			}
			w.Write(b)
		default:
			http.NotFound(w, req)
		}
	}))
	t.Cleanup(r.srv.Close)
	return r
}

// sumLine is the SHA256SUMS line of a file.
func sumLine(b []byte, name string) string {
	return fmt.Sprintf("%x  %s\n", sha256.Sum256(b), name)
}
