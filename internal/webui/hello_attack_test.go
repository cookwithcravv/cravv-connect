package webui

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/cookwithcravv/cravv-connect/internal/ipc"
)

// The password that started a pairing leaves its connection unlocked for 10
// minutes. The Windows Hello button must not ride on that: it shows a prompt,
// and what runs is what the prompt was about.
func TestHelloFinishAfterAPasswordStart(t *testing.T) {
	for name, start := range map[string]func(b *browser) string{
		"pair": func(b *browser) string {
			flow := flowID(t, b.post("/devices", "/devices/pair", url.Values{"password": {"pw"}}).body)
			b.post("/devices", "/devices/pair/wait", url.Values{"flow": {flow}})
			return flow
		},
		"join": func(b *browser) string {
			return flowID(t, b.post("/devices", "/devices/join", url.Values{"code": {"ABCD-2345"}, "password": {"pw"}}).body)
		},
	} {
		t.Run(name, func(t *testing.T) {
			fd := devicesDaemon(t)
			u, p := helloUI(t, fd)
			b := u.open()
			finish := url.Values{"flow": {start(b)}, "alias": {"gpu"}, "machine": {"M"}, "approve_with": {"hello"}}
			finalized := func() int { return len(fd.called(ipc.MethodPairFinalize)) }

			r := b.post("/devices", "/devices/pair/finish", finish)
			if finalized() != 0 || len(p.prompts()) != 1 {
				t.Fatalf("finalized %d times with %d prompts", finalized(), len(p.prompts()))
			}
			// Another name than the one that was approved.
			form := helloForm(t, r, "/devices/pair/finish")
			form.Set("alias", "evil")
			p.answer <- nil
			wantContains(t, b.post("/devices", "/devices/pair/finish", form).body, "This needs your Windows password.")
			if finalized() != 0 {
				t.Fatal("finished with a name nobody approved")
			}

			form = helloForm(t, b.post("/devices", "/devices/pair/finish", finish), "/devices/pair/finish")
			cookie := b.cookie.Value
			p.answer <- nil
			if r := b.post("/devices", "/devices/pair/finish", form); r.code != http.StatusSeeOther || finalized() != 1 {
				t.Fatalf("approved finish: %d, finalized %d times", r.code, finalized())
			}
			if b.cookie.Value == cookie {
				t.Fatal("the cookie did not rotate")
			}
		})
	}
}

// Leaving the naming page closes no connection, because the pairing goes on.
// Its prompt must not stay open behind it.
func TestLeavingTheNamingPageWithdrawsItsPrompt(t *testing.T) {
	fd := devicesDaemon(t)
	u, p := helloUI(t, fd)
	b := u.open()
	flow := flowID(t, b.post("/devices", "/devices/join", url.Values{"code": {"ABCD-2345"}, "password": {"pw"}}).body)
	form := helloForm(t, b.post("/devices", "/devices/pair/finish", url.Values{"flow": {flow}, "alias": {"gpu"}, "approve_with": {"hello"}}), "/devices/pair/finish")
	form.Set("csrf", b.csrf("/devices"))

	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, "POST", b.base+"/devices/pair/finish", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", b.base)
	req.AddCookie(b.cookie)
	time.AfterFunc(50*time.Millisecond, cancel)
	if _, err := b.client.Do(req); err == nil {
		t.Fatal("the wait ended by itself")
	}
	for range 5000 {
		p.mu.Lock()
		n := len(p.cancelled)
		p.mu.Unlock()
		if n == 1 {
			if u.pipes.Load() != 2 {
				t.Fatal("the pairing ended too")
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("the prompt is still open")
}
