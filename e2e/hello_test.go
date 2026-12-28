package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/cookwithcravv/cravv-connect/internal/cli"
	"github.com/cookwithcravv/cravv-connect/internal/config"
	"github.com/cookwithcravv/cravv-connect/internal/ipc"
)

// approveWithoutForm is the human of n approving item, a task that says what,
// after they dismissed the chat's form: with the code from the desktop, or on
// Windows, where there are no codes, in a Windows Hello prompt. It returns the
// code, "" on Windows.
func approveWithoutForm(t *testing.T, m *mcpAgent, n *Node, item, what string) string {
	t.Helper()
	if testOS == "windows" {
		n.Person.Answers(nil)
		before := len(n.Person.Texts())
		text := m.call("review_pending", nil)
		if !strings.Contains(text, item) || !strings.Contains(text, "approved by the human") || strings.Contains(text, what) {
			t.Fatalf("review_pending with Windows Hello %q", text)
		}
		prompts := n.Person.Texts()[before:]
		if len(prompts) != 1 || !strings.HasSuffix(prompts[0], ": "+what) {
			t.Fatalf("Windows Hello prompts %q", prompts)
		}
		if title, _ := n.Desktop.Last(); strings.Contains(title, "code") {
			t.Fatalf("a code was shown: %q", title)
		}
		return ""
	}
	text := m.call("review_pending", nil)
	code := n.Desktop.Code()
	if len(code) != 4 || !strings.Contains(text, "4-digit code") || !strings.Contains(text, item) || strings.Contains(text, code) || strings.Contains(text, what) {
		t.Fatalf("review_pending %q with code %q", text, code)
	}
	if text := m.call("review_pending", map[string]any{"item": item, "decision": "accept", "code": code}); !strings.Contains(text, "approved by the human") {
		t.Fatalf("the typed code %q", text)
	}
	return code
}

// console is the console window of a person at a Windows PC.
type console struct{ bytes.Buffer }

func (*console) Close() error { return nil }

// runWindowsCLI runs the command line as on Windows, for a person at a console
// who answers questions from prompt.
func runWindowsCLI(n *Node, prompt *scriptPrompter, args ...string) (CLIRun, string) {
	var out, errb bytes.Buffer
	con := &console{}
	env := &cli.Env{
		Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errb, Prompt: prompt, GOOS: "windows",
		Console: func() (io.WriteCloser, error) { return con, nil },
		Paths:   func() (config.Paths, error) { return n.Paths, nil },
		Getwd:   func() (string, error) { return n.Proj, nil },
		Dial:    func(ctx context.Context) (cli.Caller, error) { return ipc.DialContext(ctx, n.Paths.Socket) },
	}
	code := cli.Main(args, env)
	return CLIRun{Code: code, Stdout: out.String(), Stderr: errb.String()}, con.String()
}

var hiddenInput = regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)">`)

// SubmitWithHello presses the Windows Hello button of a form. It returns the
// number the page shows and the page after the person answered.
func (b *UIBrowser) SubmitWithHello(page, action string, form url.Values) (number, result string) {
	b.t.Helper()
	m := uiCSRF.FindStringSubmatch(b.Get(page))
	if m == nil {
		b.t.Fatalf("no form token on %s", page)
	}
	form.Set("csrf", m[1])
	form.Set("approve_with", "hello")
	code, _, body := b.send("POST", action, form)
	shown := regexp.MustCompile(`<p class="code">(\d{4})</p>`).FindStringSubmatch(body)
	if code != http.StatusOK || shown == nil {
		b.t.Fatalf("POST %s with Windows Hello: %d %s", action, code, body)
	}
	next := url.Values{}
	for _, f := range hiddenInput.FindAllStringSubmatch(body, -1) {
		next.Add(html.UnescapeString(f[1]), html.UnescapeString(f[2]))
	}
	code, loc, body := b.send("POST", action, next)
	if code != http.StatusSeeOther {
		b.t.Fatalf("POST %s after Windows Hello: %d %s", action, code, body)
	}
	return shown[1], b.Get(loc)
}

// A person at a Windows PC approves with Windows Hello, never with a password
// or a code: a link request in the chat, one in the terminal and one in the web
// UI, the last two at tasks-auto. The terminal and the page show the number of
// their own prompt. It runs on every system; only the prompt is faked.
func TestWindowsHelloInChatTerminalAndWebUI(t *testing.T) {
	t.Parallel()
	person := &helloPerson{}
	r := NewRelay(t)
	alice := NewNode(t, r, "alice", NodeOptions{AdminToken: AdminToken})
	pc := NewNode(t, r, "pc", NodeOptions{Hello: person})
	Pair(t, alice, pc)
	pc.AgentOS = "windows"
	trainer, _ := newClaudeAgent(t, pc, "chat-trainer", nil) // no forms, as in VS Code
	shareChat(t, trainer, "trainer", "all-peers")

	request := func(from, permission string) (out, in ipc.LinkView) {
		t.Helper()
		out = Connect(t, alice.Share("claude", from, "private"), "pc/trainer", permission, "")
		return out, pc.WaitLink(wait, "the request of "+from, func(l ipc.LinkView) bool {
			return l.State == "pending" && l.RemoteSession == from
		})
	}
	granted := func(out ipc.LinkView, permission string) {
		t.Helper()
		alice.WaitLink(wait, "accepted at "+permission, func(l ipc.LinkView) bool {
			return l.Link == out.Link && l.State == "active" && l.PermissionOut == permission
		})
	}
	// lastPrompt checks the newest prompt and returns the number in it.
	lastPrompt := func(from, permission string, count int) string {
		t.Helper()
		texts := person.Texts()
		if len(texts) != count || !strings.Contains(texts[count-1], "Accept alice/"+from+" ") || !strings.Contains(texts[count-1], " at "+permission+" ") {
			t.Fatalf("prompts %q, want %d, the last for %s at %s", texts, count, from, permission)
		}
		number, _, _ := strings.Cut(strings.TrimPrefix(texts[count-1], "Number "), ".")
		return number
	}

	// The chat grants tasks-ask at most, and has no number: the model would
	// be the one to show it.
	out, in := request("one", "tasks-auto")
	if text := trainer.call("review_pending", nil); !strings.Contains(text, "accepted") || !strings.Contains(text, "tasks-ask") {
		t.Fatalf("review_pending %q", text)
	}
	granted(out, "tasks-ask")
	if strings.HasPrefix(person.Texts()[0], "Number ") {
		t.Fatalf("prompt %q", person.Texts())
	}
	lastPrompt("one", "tasks-ask", 1)

	// The terminal, without any question.
	out, in = request("two", "tasks-auto")
	run, seen := runWindowsCLI(pc, &scriptPrompter{}, "link", "accept", strconv.FormatInt(in.Link, 10))
	if run.Code != 0 || !strings.Contains(run.Stdout, "alice/two may now use tasks-auto") {
		t.Fatalf("link accept %+v", run)
	}
	granted(out, "tasks-auto")
	if n := lastPrompt("two", "tasks-auto", 2); !strings.Contains(seen, "It must show the number "+n+".") {
		t.Fatalf("the console says %q, the prompt has %s", seen, n)
	}

	// The web UI.
	out, in = request("three", "tasks-auto")
	page := OpenUI(t, pc)
	number, result := page.SubmitWithHello("/approvals", "/approvals/link/accept",
		url.Values{"link": {strconv.FormatInt(in.Link, 10)}, "permission": {"tasks-auto"}})
	wantPage(t, result, "alice/three may now use tasks-auto.")
	granted(out, "tasks-auto")
	if n := lastPrompt("three", "tasks-auto", 3); n != number {
		t.Fatalf("the page shows %s, the prompt %s", number, n)
	}

	// A held task: its text is in the prompt, not in the chat's answer.
	lead := alice.Share("claude", "four", "private")
	link := Connect(t, lead, "pc/trainer", "tasks-ask", "")
	in = pc.WaitLink(wait, "the request of four", func(l ipc.LinkView) bool { return l.State == "pending" && l.RemoteSession == "four" })
	trainer.call("review_pending", nil)
	granted(link, "tasks-ask")
	var task ipc.TaskCreateResult
	Call(t, lead.C, ipc.MethodTaskCreate, ipc.TaskCreateParams{Link: link.Link, Instructions: "HELLO-TASK count the lines"}, &task)
	taskState(t, lead.C, task.TaskID, "awaiting_approval")
	if text := trainer.call("review_pending", nil); !strings.Contains(text, "approved by the human") || strings.Contains(text, "HELLO-TASK") {
		t.Fatalf("review_pending %q", text)
	}
	if texts := person.Texts(); !strings.HasSuffix(texts[len(texts)-1], ": HELLO-TASK count the lines") {
		t.Fatalf("prompts %q", texts)
	}

	// Not approved: nothing changes, and the terminal asks for the password.
	person.Answers(errors.New("closed"))
	out, in = request("five", "tasks-auto")
	run, seen = runWindowsCLI(pc, &scriptPrompter{steps: []promptStep{{ask: "password", answer: Password, password: true}}},
		"link", "accept", strconv.FormatInt(in.Link, 10))
	if run.Code != 0 || !strings.Contains(seen, "was not approved. Use your password instead.") {
		t.Fatalf("link accept after a cancel %+v, console %q", run, seen)
	}
	granted(out, "tasks-auto")

	if title, _ := pc.Desktop.Last(); strings.Contains(title, "code") {
		t.Fatalf("a code was shown: %q", title)
	}
	var st json.RawMessage
	Call(t, pc.Conn(), ipc.MethodStatus, nil, &st)
	if !strings.Contains(string(st), `"hello"`) {
		t.Fatalf("status does not offer Windows Hello: %s", st)
	}
}
