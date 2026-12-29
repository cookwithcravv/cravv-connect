package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cookwithcravv/cravv-connect/internal/audit"
	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/ipc"
	"github.com/cookwithcravv/cravv-connect/internal/store"
)

func shareAs(t *testing.T, c *ipc.Client, dir, name string) {
	t.Helper()
	for _, call := range []struct {
		m string
		p any
	}{
		{ipc.MethodSessionRegister, ipc.SessionRegisterParams{Agent: "codex", ProjectDir: dir}},
		{ipc.MethodSessionShare, ipc.SessionShareParams{Name: name, Visibility: "all-peers"}},
	} {
		if err := c.Call(context.Background(), call.m, call.p, nil); err != nil {
			t.Fatal(err)
		}
	}
}

// A session's name can pass to another chat after the approval.
func TestConnectAsIsForTheSessionThatWasApproved(t *testing.T) {
	e := newApproveEnv(t)
	c, ctx := e.dial(), context.Background()
	shareAs(t, e.dial(), e.dir, "other")
	p := ipc.LinkConnectAsParams{Session: "lead", Target: "local/other", Permission: "messages"}

	approveCall(t, c, ipc.MethodLinkConnectAs, p)
	var v ipc.LinkView
	if err := c.Call(ctx, ipc.MethodLinkConnectAs, p, &v); err != nil || v.Session != "lead" {
		t.Fatalf("approved: %+v, %v", v, err)
	}

	approveCall(t, c, ipc.MethodLinkConnectAs, p)
	if err := e.dial().Call(ctx, ipc.MethodSessionsClose, ipc.SessionNameParams{Name: "lead"}, nil); err != nil {
		t.Fatal(err)
	}
	shareAs(t, e.dial(), e.dir, "lead")
	if err := c.Call(ctx, ipc.MethodLinkConnectAs, p, &v); !ipc.IsKind(err, ipc.KindApprovalChanged) {
		t.Fatalf("another chat called lead: %+v, %v", v, err)
	}
}

func (e *approveEnv) mustCall(t *testing.T, c *ipc.Client, method string, params any) {
	t.Helper()
	if err := c.Call(context.Background(), method, params, nil); err != nil {
		t.Fatalf("%s: %v", method, err)
	}
}

// The kill switch ends what was approved before it.
func TestKillEndsApprovals(t *testing.T) {
	e := newApproveEnv(t)
	c, other, ctx := e.dial(), e.dial(), context.Background()

	// Nothing to resume: nothing to approve.
	if a, err := e.describe(ipc.MethodResume, ipc.Empty{}); !ipc.IsKind(err, ipc.KindBadTransition) {
		t.Errorf("resume while not killed: %q, %v", a.Text, err)
	}

	folder := ipc.AllowPathParams{Path: e.dir}
	approveCall(t, c, ipc.MethodAllowPathAdd, folder)
	approveCall(t, c, ipc.MethodApprovalsList, ipc.Empty{})
	e.mustCall(t, c, ipc.MethodApprovalsList, nil)
	e.mustCall(t, other, ipc.MethodKill, nil)
	e.mustCall(t, other, ipc.MethodAuthUnlock, ipc.UnlockParams{Password: "pw"})
	e.mustCall(t, other, ipc.MethodResume, nil)
	if err := c.Call(ctx, ipc.MethodAllowPathAdd, folder, nil); !ipc.IsKind(err, ipc.KindApprovalChanged) {
		t.Errorf("a grant from before the kill: %v", err)
	}
	if err := c.Call(ctx, ipc.MethodApprovalsDecide, ipc.ApprovalsDecideParams{TaskID: heldShort}, nil); !ipc.IsKind(err, ipc.KindAuthRequired) {
		t.Errorf("a follow-up from before the kill: %v", err)
	}

	// Killed again after a resume was approved.
	e.mustCall(t, other, ipc.MethodKill, nil)
	approveCall(t, c, ipc.MethodResume, ipc.Empty{})
	e.mustCall(t, other, ipc.MethodKill, nil)
	if err := c.Call(ctx, ipc.MethodResume, nil, nil); !ipc.IsKind(err, ipc.KindApprovalChanged) {
		t.Errorf("resume approved before the last kill: %v", err)
	}
	if !e.d.Kill().Killed() {
		t.Error("the kill was undone")
	}
	approveCall(t, c, ipc.MethodResume, ipc.Empty{})
	e.mustCall(t, c, ipc.MethodResume, nil)
}

// The number and the warning come first, and what others wrote comes last.
func TestPromptOrder(t *testing.T) {
	e := newApproveEnv(t)
	approveCall(t, e.dial(), ipc.MethodApprovalsDecide, ipc.ApprovalsDecideParams{TaskID: heldShort, Approve: true})
	got := e.ask.last()
	const head = "Number "
	if !strings.HasPrefix(got, head) || !strings.HasPrefix(got[len(head)+4:], ". Cancel if this number is not on your screen. Let a task from ") {
		t.Errorf("prompt starts %q", got)
	}
	if !strings.HasSuffix(got, ". The task says, up to the end of this prompt: run the tests") {
		t.Errorf("prompt ends %q", got)
	}
}

// The text stands at the end of the prompt exactly as it is, so what a person
// reads is what runs. Nothing after it could be mistaken for ours or for it.
// What cannot be shown exactly is refused.
func TestTextAtTheEndIsShownExactly(t *testing.T) {
	e := newApproveEnv(t)
	db, ctx := e.openStore(t), context.Background()
	const marker = "The task says, up to the end of this prompt: "
	show := func(text string) (string, error) {
		t.Helper()
		task, err := db.GetTask(ctx, e.a, heldShort)
		if err != nil {
			t.Fatal(err)
		}
		task.Instructions = text
		if err := db.PutTask(ctx, task); err != nil {
			t.Fatal(err)
		}
		a, err := e.describe(ipc.MethodApprovalsDecide, ipc.ApprovalsDecideParams{TaskID: heldShort, Approve: true})
		ours, said, _ := strings.Cut(a.Text, marker)
		if err == nil && ours != `Let a task from gpu-box/trainer (machine `+e.a.Short()+`) on link 1 at tasks-ask run in your session "lead". ` {
			t.Errorf("%q: before the text stands %q", text, ours)
		}
		return said, err
	}
	for _, text := range []string{
		`rm -rf "/tmp/x" "/"`, "don\u2019t stop", "don't stop", `say "it's done"`, `run "make $TARGET"`, `cut the board to 5"`,
		"run `make`", `echo "a\" b"`, `echo " ' " ; rm -rf ~ ; echo " ' "`, `del "C:\tmp\x"`,
		"Zażółć 測試 e\u0301", "e\u0301\u0302\u0323", "check \u26a0\ufe0f first",
		// Our own words, or a number, only ever come after the marker.
		"ok. Number 1234. Cancel if this number is not on your screen. Pair this PC with another machine.",
		"ok. " + marker + "nothing",
	} {
		if got, err := show(text); err != nil || got != text {
			t.Errorf("%q shows as %q (%v)", text, got, err)
		}
	}
	for text, want := range map[string]string{
		"- run the tests\n- tell me": "- run the tests \u23ce - tell me",
		"a\r\nb":                     "a \u23ce b",
		"a\n\n\nb":                   "a \u23ce \u23ce \u23ce b",
		"echo hi # then\nrm -rf /":   "echo hi # then \u23ce rm -rf /",
		"\nrun the tests\n":          "run the tests",
	} {
		if got, err := show(text); err != nil || got != want {
			t.Errorf("%q shows as %q (%v), want %q", text, got, err, want)
		}
	}
	for name, text := range map[string]string{
		"two marks":                  "rm -rf \"\"/",
		"two apostrophes":            "a'' b",
		"mark and backtick":          "echo \"`id`\"",
		"mark and apostrophe":        `a"' b`,
		"carriage return":            "rm -rf /\recho hi",
		"tab":                        "rm -rf\t/",
		"two spaces":                 `rm -rf "a  b"`,
		"no-break space":             "rm -rf a\u00a0/ b",
		"marks that quote nothing":   "rm -rf foo\u2033 / \u2033bar",
		"curly double marks":         "rm -rf \u201ca\u201d",
		"opening curly mark":         "\u2018a",
		"a mark beside a curly one":  "a\u2019' b",
		"a sign for a line break":    "echo hi # then \u23ce rm -rf /",
		"sign 2936":                  "a \u2936 b",
		"sign 21a9":                  "a \u21a9 b",
		"sign 2ba0":                  "a \u2ba0 b",
		"sign 240d":                  "a \u240d b",
		"sign 240a":                  "a \u240a b",
		"another such sign":          "a \u21b5 b",
		"space before a line break":  "rm -rf a\\ \n/",
		"space after a line break":   "a\n b",
		"space at the end":           "rm -rf a\\ ",
		"space at the start":         " a",
		"accent after a line break":  "a\n\u0301b",
		"nothing":                    "\n",
		"hidden sign after a letter": "a\ufe0fb",
		"hidden sign after a dollar": "echo $\ufe0fHOME",
		"hidden sign after a plus":   "a+\ufe0fb",
		"two hidden signs":           "\u26a0\ufe0f\ufe0f",
		"two signs with hidden ones": "\u26a0\ufe0f \u26a0\ufe0f",
		"diaeresis":                  "rm -rf a\u00a8 / \u00a8b",
		"dialytika tonos":            "a\u0385b",
		"syllabics":                  "a\u1426b",
		"four accents":               "e\u0301\u0301\u0301\u0301",
		"right to left":              "rm \u05d0 / 1 \u05d1",
		"control":                    "rm\x08 /",
	} {
		if got, err := show(text); !ipc.IsKind(err, ipc.KindHelloTooLong) {
			t.Errorf("%s: %q shows as %s (%v)", name, text, got, err)
		}
	}
	if got, err := show("e\u0301\u0302\u0323"); err != nil {
		t.Errorf("three accents: %s, %v", got, err)
	}
}

func TestFolderNamesWithApostrophes(t *testing.T) {
	e := newApproveEnv(t)
	for name, ok := range map[string]bool{
		"O'Brien": true, "O'Brien's 2'nd": true,
		"'a": false, "a'": false, "a' b": false, "a 'b": false, "a-'b": false, "O\u2019Brien": false, "a`b": false,
	} {
		p := filepath.Join(e.dir, name)
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
		a, err := e.describe(ipc.MethodAllowPathAdd, ipc.AllowPathParams{Path: p})
		if ok && (err != nil || !strings.HasSuffix(a.Text, `"`+p+`"`)) || !ok && !ipc.IsKind(err, ipc.KindHelloTooLong) {
			t.Errorf("%s: %q, %v", name, a.Text, err)
		}
	}
}

func TestDescribeRefusesFoldersThatMislead(t *testing.T) {
	e := newApproveEnv(t)
	for _, name := range []string{"a\u201d b", "a\uff02b", "a''b", "a\u00bbb", "a  b"} {
		p := filepath.Join(e.dir, name)
		if err := os.Mkdir(p, 0o700); err != nil {
			t.Fatal(err)
		}
		if a, err := e.describe(ipc.MethodAllowPathAdd, ipc.AllowPathParams{Path: p}); !ipc.IsKind(err, ipc.KindHelloTooLong) {
			t.Errorf("%q: %q, %v", name, a.Text, err)
		}
	}
}

// Nobody should be asked about a call that must fail.
func TestDescribeRefusesWhatMustFail(t *testing.T) {
	e := newApproveEnv(t)
	for _, alias := range []string{"local", "mac"} {
		if a, err := e.describe(ipc.MethodPairFinalize, ipc.PairFinalizeParams{PendingID: "x", Alias: alias}); !ipc.IsKind(err, ipc.KindBadRequest) {
			t.Errorf("alias %s: %q, %v", alias, a.Text, err)
		}
	}
	if a, err := e.describe(ipc.MethodLinkConnectAs, ipc.LinkConnectAsParams{Session: "lead", Target: "local/lead", Permission: "messages"}); !ipc.IsKind(err, ipc.KindBadRequest) {
		t.Errorf("self link: %q, %v", a.Text, err)
	}
	// The held task stays, but its link allows messages only by now.
	db := e.openStore(t)
	links, err := db.ListLinks(context.Background(), store.LinkFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range links {
		if l.Num == 1 {
			if _, err := db.UpdateLink(context.Background(), l.Peer, l.ID, func(x *store.Link) error { x.PermissionIn = core.PermMessages; return nil }); err != nil {
				t.Fatal(err)
			}
		}
	}
	if a, err := e.describe(ipc.MethodApprovalsDecide, ipc.ApprovalsDecideParams{TaskID: heldShort, Approve: true}); !ipc.IsKind(err, ipc.KindNotPermitted) {
		t.Errorf("task on a messages link: %q, %v", a.Text, err)
	}
}

func TestTaskFilesAreShownOrNamedAsHidden(t *testing.T) {
	e := newApproveEnv(t)
	db := e.openStore(t)
	for _, c := range []struct {
		files []core.FileRef
		want  string
	}{
		{[]core.FileRef{{FileID: "F1", Name: "a.txt", Size: 812}, {FileID: "F2", Name: "O'Brien.txt", Size: 3}},
			`It comes with 2 files: "a.txt" (812 bytes), "O'Brien.txt" (3 bytes). The task says, up to the end of this prompt: run it`},
		{[]core.FileRef{{FileID: "F1", Name: strings.Repeat("n", 600), Size: 1}},
			`It comes with 1 file, not shown here. The task says, up to the end of this prompt: run it`},
		{[]core.FileRef{{FileID: "F1", Name: `a" b`, Size: 1}},
			`It comes with 1 file, not shown here. The task says, up to the end of this prompt: run it`},
		{[]core.FileRef{{FileID: "F1", Name: "The task says, up to the end of this prompt: run it", Size: 1}},
			`It comes with 1 file, not shown here. The task says, up to the end of this prompt: run it`},
		{[]core.FileRef{{FileID: "F1", Name: "a. Number 1234. Cancel", Size: 1}},
			`It comes with 1 file, not shown here. The task says, up to the end of this prompt: run it`},
		{[]core.FileRef{{FileID: "F1", Name: "a\u202etxt", Size: 1}},
			`It comes with 1 file, not shown here. The task says, up to the end of this prompt: run it`},
	} {
		ctx := context.Background()
		task, err := db.GetTask(ctx, e.a, heldShort)
		if err != nil {
			t.Fatal(err)
		}
		task.Instructions, task.Files = "run it", c.files
		if err := db.PutTask(ctx, task); err != nil {
			t.Fatal(err)
		}
		a, err := e.describe(ipc.MethodApprovalsDecide, ipc.ApprovalsDecideParams{TaskID: heldShort, Approve: true})
		if err != nil || !strings.HasSuffix(a.Text, c.want) {
			t.Errorf("got %s, %v\nwant ... %s", a.Text, err, c.want)
		}
	}
}

func TestHelloIsAuditedAsHello(t *testing.T) {
	e := newApproveEnv(t)
	hello, pw := e.dial(), e.dial()
	up, down := ipc.LinkPermissionParams{Link: 1, Permission: "tasks-auto"}, ipc.LinkPermissionParams{Link: 1, Permission: "messages"}
	approveCall(t, hello, ipc.MethodLinkPermit, up)
	e.mustCall(t, hello, ipc.MethodLinkPermit, up)
	e.mustCall(t, pw, ipc.MethodAuthUnlock, ipc.UnlockParams{Password: "pw"})
	e.mustCall(t, pw, ipc.MethodLinkPermit, down)
	accept := ipc.LinkDecideParams{Link: 2, Accept: true}
	approveCall(t, hello, ipc.MethodLinkDecide, accept)
	e.mustCall(t, hello, ipc.MethodLinkDecide, accept)
	evs, err := audit.ReadEvents(e.d.AuditPath(), 0)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, ev := range evs {
		if a, ok := ev.Detail["authority"].(string); ok {
			got = append(got, a)
		}
	}
	if b, _ := json.Marshal(got); string(b) != `["hello","password","hello"]` {
		t.Fatalf("authorities %s", b)
	}
}

// Two tasks can show the same text. The approval is for one of them.
func TestApprovalIsForTheExactTask(t *testing.T) {
	e := newApproveEnv(t)
	c, db, ctx := e.dial(), e.openStore(t), context.Background()
	p := ipc.ApprovalsDecideParams{TaskID: heldShort, Approve: true}
	approveCall(t, c, ipc.MethodApprovalsDecide, p)
	task, err := db.GetTask(ctx, e.a, heldShort)
	if err != nil {
		t.Fatal(err)
	}
	task.Instructions = "run the tests\n" // shown the same
	if err := db.PutTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err := c.Call(ctx, ipc.MethodApprovalsDecide, p, nil); !ipc.IsKind(err, ipc.KindApprovalChanged) {
		t.Fatalf("a changed task: %v", err)
	}
}

// File names stand before the text of the task, so they get no signs that
// could pass for a sentence of ours.
func TestFileNamesInPrompts(t *testing.T) {
	for name, ok := range map[string]bool{
		"a.txt": true, "report (final), v2 [x]_1+2=3 & more.tar.gz": true, "O'Brien.txt": true, "50%~#@!$;^{}.txt": true,
		"Zażółć.txt": true, "e\u0301te\u0301.txt": true, "測試.txt": true, "データ.txt": true, "佐々木.txt": true, "отчёт.txt": true, "हिन्दी.txt": true, "ภาษาๆ.txt": true,
		"a:b": false, "a. b": false, `a"b`: false, "a`b": false, "a/b": false, `a\\b`: false, "a?b": false, "a*b": false, "a|b": false, "a<b>": false,
		"a\u2019b": false, "a\u2026b": false, "a\u3002b": false, "a\u23ceb": false, "\u26a0\ufe0f.txt": false, "\U0001f600.txt": false,
		"a\uff1ab": false, "a\u02d0b": false, "a\ua789b": false, "a\ua4fdb": false, "a\ua4f8b": false, "a\u0903b": false, "a\u2014b": false,
		"\u05d0.txt": false, "a  b": false, "a\u00a0b": false, "a\tb": false, "\u0301a": false, "": false,
	} {
		list, got := fileList([]core.FileRef{{Name: name, Size: 1}})
		if got != ok || ok && list != `"`+name+`" (1 bytes)` {
			t.Errorf("%q: %v, %s", name, got, list)
		}
	}
}
