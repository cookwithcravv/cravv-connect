package webui

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"path"
	"time"

	"github.com/cookwithcravv/cravv-connect/internal/auth"
	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/ipc"
	"github.com/cookwithcravv/cravv-connect/internal/present"
)

// assets holds the templates and static files; no build step, no external
// requests.
//
//go:embed assets
var assets embed.FS

// views holds one template set per page template: the layout plus the file
// that defines "content".
type views struct {
	byName map[string]*template.Template
}

var funcs = template.FuncMap{
	"time":  fmtTime,
	"short": shortID,
	"peer":  peerText,
	"clean": cleanLine,
	"dash":  dash,
}

// passwordLabel names the password a field takes. Many people sign in to
// Windows with a PIN and take it for the password.
func passwordLabel(goos string) string {
	if goos == "windows" {
		return "Windows password (not your PIN)"
	}
	return "Login password"
}

func loadViews(goos string) (*views, error) {
	label := template.FuncMap{"passwordLabel": func() string { return passwordLabel(goos) }}
	base, err := template.New("layout.html").Funcs(funcs).Funcs(label).ParseFS(assets, "assets/templates/layout.html")
	if err != nil {
		return nil, err
	}
	files, err := fs.Glob(assets, "assets/templates/*.html")
	if err != nil {
		return nil, err
	}
	v := &views{byName: map[string]*template.Template{}}
	for _, f := range files {
		name := path.Base(f)
		if name == "layout.html" {
			continue
		}
		t, err := template.Must(base.Clone()).ParseFS(assets, f)
		if err != nil {
			return nil, fmt.Errorf("template %s: %w", name, err)
		}
		v.byName[name] = t
	}
	return v, nil
}

type navItem struct {
	Path, Title string
	Current     bool
}

// view is what the layout renders.
type view struct {
	Title string
	Nav   []navItem
	Flash []flash
	Error string
	CSRF  string
	Hello bool // Windows Hello can approve password actions
	// NoHello is set on Windows when it cannot; pages that ask for the password
	// then say how to change that.
	NoHello bool
	Data    any
}

// render writes a page, or a plain 500 if the template fails.
func (s *server) render(w http.ResponseWriter, rq *Request, current, title, tmpl string, data any, loadErr error) {
	t, ok := s.views.byName[tmpl]
	if !ok {
		s.deny(w, http.StatusInternalServerError, "Unknown page.")
		return
	}
	v := view{Title: title, Flash: rq.sess.takeFlashes(), CSRF: rq.sess.csrfToken(), Hello: s.hello(), Data: data}
	v.NoHello = s.goos == "windows" && !v.Hello
	for _, p := range s.pages.Pages() {
		v.Nav = append(v.Nav, navItem{Path: p.Path, Title: p.Title, Current: p.Path == current})
	}
	if loadErr != nil {
		v.Error = message(s.goos, loadErr)
	}
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, "layout", v); err != nil {
		s.log.Warn("web UI render", "template", tmpl, "err", err)
		s.deny(w, http.StatusInternalServerError, "The page could not be shown.")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(buf.Bytes())
}

// message is the text shown for an error. Daemon errors keep their own
// wording (they name what to do); the password ones are reworded for a page on
// the system goos.
func message(goos string, err error) string {
	password := "login password"
	if goos == "windows" {
		password = "Windows password"
	}
	switch {
	case errors.Is(err, core.ErrBadPassword):
		if goos == "windows" {
			// The page cannot know how many came before, so this has to be true
			// before the last try and after it.
			n, lock := auth.LimitsOn(goos)
			return fmt.Sprintf("Incorrect password. After %d wrong passwords in a row, no password is accepted for %d minutes.", n, int(lock.Minutes()))
		}
		return "Incorrect password."
	case errors.Is(err, core.ErrLocked):
		_, lock := auth.LimitsOn(goos)
		return fmt.Sprintf("Too many wrong passwords. Password actions are locked for %d minutes.", int(lock.Minutes()))
	case errors.Is(err, core.ErrAuthRequired):
		return "This needs your " + password + "."
	case errors.Is(err, core.ErrKilled):
		return "The kill switch is on. Resume on the Status page first."
	case errors.Is(err, ipc.ErrClosed):
		return "The connection to the daemon ended. Run cravv-connect ui again."
	case errors.Is(err, errHelloEnded):
		return "This approval ended. Start again."
	case ipc.IsKind(err, ipc.KindHelloCancelled):
		return "The Windows Hello prompt was not approved. Try again, or use your " + password + "."
	case ipc.IsKind(err, ipc.KindHelloBusy):
		return "Another Windows Hello prompt is open or was just closed. If a Windows Hello prompt is open now, cancel it. It is not yours. " +
			"Then wait a few seconds and try again, or use your " + password + "."
	case ipc.IsKind(err, ipc.KindHelloBlocked):
		return "Too many Windows Hello prompts were not approved. Use your " + password + ", or try again in 15 minutes."
	case ipc.IsKind(err, ipc.KindHelloUnavailable):
		return "Windows Hello is not available. Use your " + password + "."
	case ipc.IsKind(err, ipc.KindHelloTooLong):
		var refused *helloRefused
		method := ""
		if errors.As(err, &refused) {
			method = refused.method
		}
		return present.HelloTooLong(method, "The Approvals page")
	case errors.Is(err, errFlowEnded):
		return "This pairing ended. Start again on the Devices page."
	}
	return cleanLine(err.Error())
}

func fmtTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.UTC().Format("2006-01-02 15:04 UTC")
}

func shortID(id string) string {
	if len(id) > 16 {
		return id[:16]
	}
	return id
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
