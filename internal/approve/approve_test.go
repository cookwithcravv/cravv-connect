package approve

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cookwithcravv/cravv-connect/internal/audit"
	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/hello"
)

// fakeAsker shows nothing: a test answers its prompts.
type fakeAsker struct {
	mu      sync.Mutex
	off     bool
	deaf    bool // approves even when its context has ended
	checks  int  // calls of Available
	shown   chan string
	answers chan error
}

func newAsker() *fakeAsker {
	return &fakeAsker{shown: make(chan string, 16), answers: make(chan error, 16)}
}

func (f *fakeAsker) set(off, deaf bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.off, f.deaf = off, deaf
}

func (f *fakeAsker) Available() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.checks++
	return !f.off
}

func (f *fakeAsker) Ask(ctx context.Context, text string) error {
	f.shown <- text
	select {
	case err := <-f.answers:
		return err
	case <-ctx.Done():
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.deaf {
			return nil
		}
		return hello.ErrCancelled
	}
}

type memState struct {
	mu  sync.Mutex
	m   map[string]string
	err error
}

func (s *memState) GetSetting(_ context.Context, k string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.m[k]
	return v, ok, s.err
}
func (s *memState) SetSetting(_ context.Context, k, v string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[k] = v
	return nil
}

type memLog struct {
	mu  sync.Mutex
	evs []audit.Event
	// refusals: outcomes includes refused prompts too.
	refusals bool
}

func (l *memLog) Record(e audit.Event) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.evs = append(l.evs, e)
	return nil
}
func (l *memLog) outcomes() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, e := range l.evs {
		o, _ := e.Detail["outcome"].(string)
		if o == "refused" && !l.refusals {
			continue
		}
		out = append(out, o)
	}
	return strings.Join(out, " ")
}

type env struct {
	t     *testing.T
	ask   *fakeAsker
	clock *core.FakeClock
	log   *memLog
	state *memState
	s     *Service
	kills atomic.Uint64
}

func newEnv(t *testing.T) *env {
	e := &env{t: t, clock: core.NewFakeClock(time.Unix(1_700_000_000, 0)), log: &memLog{}, state: &memState{m: map[string]string{}}}
	e.restart()
	return e
}

// restart replaces the service and what shows its prompts, as a killed and
// started daemon does. Nothing closes the old one, which must not write to
// the state any more.
func (e *env) restart() {
	if e.s != nil {
		e.state = &memState{m: map[string]string{stateKey: e.state.m[stateKey]}, err: e.state.err}
	}
	e.ask = newAsker()
	e.s = New(e.ask, e.clock, e.log, e.state, e.kills.Load)
	e.t.Cleanup(e.s.Close)
}

func (e *env) start(conn uint64, onApprove func() error) (id, number string) {
	e.t.Helper()
	if onApprove == nil {
		onApprove = func() error { return nil }
	}
	id, number, err := e.s.Start(conn, "pair.start", "Pair this PC with another machine.", onApprove)
	if err != nil {
		e.t.Fatalf("Start: %v", err)
	}
	return id, number
}

func (e *env) startErr(want error) {
	e.t.Helper()
	_, _, err := e.s.Start(1, "pair.start", "x", func() error { return nil })
	if !errors.Is(err, want) {
		e.t.Fatalf("Start = %v, want %v", err, want)
	}
}

// round shows one prompt, answers it and returns what Wait says.
func (e *env) round(answer error) error {
	e.t.Helper()
	id, _ := e.start(1, nil)
	<-e.ask.shown
	e.ask.answers <- answer
	return e.s.Wait(context.Background(), 1, id)
}

func (e *env) waitIdle() {
	e.t.Helper()
	for range 5000 {
		e.s.mu.Lock()
		idle := e.s.active == nil
		e.s.mu.Unlock()
		if idle {
			return
		}
		time.Sleep(time.Millisecond)
	}
	e.t.Fatal("the prompt did not end")
}

func TestApprovalShowsTheNumber(t *testing.T) {
	e := newEnv(t)
	approved := false
	id, number := e.start(1, func() error { approved = true; return nil })
	if !regexp.MustCompile(`^[0-9]{4}$`).MatchString(number) {
		t.Fatalf("number %q", number)
	}
	if got, want := <-e.ask.shown, "Number "+number+". Cancel if this number is not on your screen. Pair this PC with another machine."; got != want {
		t.Fatalf("prompt %q, want %q", got, want)
	}
	e.ask.answers <- nil
	if err := e.s.Wait(context.Background(), 1, id); err != nil || !approved {
		t.Fatalf("Wait = %v, approved %v", err, approved)
	}
	if err := e.s.Wait(context.Background(), 1, id); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("second Wait = %v, want not found", err)
	}
}

func TestOnePromptAtATime(t *testing.T) {
	e := newEnv(t)
	id, _ := e.start(1, nil)
	e.startErr(hello.ErrBusy)
	if err := e.s.AskNow(context.Background(), "review", "x"); !errors.Is(err, hello.ErrBusy) {
		t.Fatalf("AskNow = %v, want busy", err)
	}
	<-e.ask.shown
	e.ask.answers <- nil
	if err := e.s.Wait(context.Background(), 1, id); err != nil {
		t.Fatal(err)
	}
	if err := e.round(nil); err != nil { // right after an approval
		t.Fatal(err)
	}
}

func TestOnlyOneOfManyStartsWins(t *testing.T) {
	e := newEnv(t)
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	for i := range 20 {
		wg.Go(func() {
			if _, _, err := e.s.Start(uint64(i), "x", "x", func() error { return nil }); err == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if ok != 1 {
		t.Fatalf("%d prompts opened at once", ok)
	}
}

func TestWaitFromAnotherConnectionIsNotFound(t *testing.T) {
	e := newEnv(t)
	id, _ := e.start(1, nil)
	if err := e.s.Wait(context.Background(), 2, id); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("Wait = %v, want not found", err)
	}
}

func TestClosedConnectionCancelsItsPrompt(t *testing.T) {
	e := newEnv(t)
	e.ask.set(false, true) // the person approved just as the connection closed
	e.start(1, func() error { t.Error("a withdrawn prompt approved something"); return nil })
	<-e.ask.shown
	e.s.ConnClosed(2)
	e.startErr(hello.ErrBusy) // another connection's end changes nothing
	e.s.ConnClosed(1)
	e.waitIdle()
	if got := e.log.outcomes(); got != "withdrawn" {
		t.Fatalf("audited %q", got)
	}
	e.startErr(hello.ErrBusy) // the gap
	e.clock.Advance(WithdrawnGap)
	if err := e.round(nil); err != nil {
		t.Fatal(err)
	}
}

func TestThreeCancelledBlockHello(t *testing.T) {
	e := newEnv(t)
	for range 3 {
		if err := e.round(hello.ErrCancelled); !errors.Is(err, hello.ErrCancelled) {
			t.Fatalf("cancelled round = %v", err)
		}
	}
	e.startErr(ErrBlocked)
	e.restart()
	e.startErr(ErrBlocked)
	e.clock.Advance(15*time.Minute - time.Second)
	e.startErr(ErrBlocked)
	e.clock.Advance(time.Second)
	if err := e.round(hello.ErrCancelled); !errors.Is(err, hello.ErrCancelled) { // a new count
		t.Fatal(err)
	}
	if err := e.round(nil); err != nil {
		t.Fatal(err)
	}
}

func TestCancelCountSurvivesRestartAndApprovalResetsIt(t *testing.T) {
	e := newEnv(t)
	e.round(hello.ErrCancelled)
	e.round(hello.ErrCancelled)
	if err := e.round(nil); err != nil {
		t.Fatal(err)
	}
	e.round(hello.ErrCancelled)
	e.round(hello.ErrCancelled)
	e.restart()
	e.round(hello.ErrCancelled)
	e.startErr(ErrBlocked)
}

func TestUnreadableStateStartsBlocked(t *testing.T) {
	for name, st := range map[string]*memState{
		"error":         {m: map[string]string{}, err: errors.New("disk")},
		"garbage":       {m: map[string]string{stateKey: "{"}},
		"negative":      {m: map[string]string{stateKey: `{"numbered":{"cancelled":-9}}`}},
		"negative chat": {m: map[string]string{stateKey: `{"chat":{"blocked_until":-9}}`}},
		"odd open":      {m: map[string]string{stateKey: `{"open":"x"}`}},
	} {
		e := newEnv(t)
		e.state = st
		e.restart()
		e.startErr(ErrBlocked)
		if err := e.askNow(nil); !errors.Is(err, ErrBlocked) {
			t.Errorf("%s: AskNow = %v, want blocked", name, err)
		}
		e.clock.Advance(BlockTime)
		if err := e.round(nil); err != nil {
			t.Errorf("%s: after the block: %v", name, err)
		}
	}
}

// A stored block never lasts longer than BlockTime from the start.
func TestStoredBlockIsCapped(t *testing.T) {
	e := newEnv(t)
	e.state.m[stateKey] = `{"numbered":{"blocked_until":99999999999999}}`
	e.restart()
	e.startErr(ErrBlocked)
	e.clock.Advance(BlockTime)
	if err := e.round(nil); err != nil {
		t.Fatal(err)
	}
}

func TestPromptLeftOpenCountsAsCancelled(t *testing.T) {
	if PromptTimeout != 2*time.Minute {
		t.Fatalf("PromptTimeout = %v", PromptTimeout)
	}
	e := newEnv(t)
	e.s.timeout = 10 * time.Millisecond
	for _, deaf := range []bool{false, true, false} { // also when Windows says yes too late
		e.ask.set(false, deaf)
		id, _ := e.start(1, func() error { t.Error("approved after the timeout"); return nil })
		if err := e.s.Wait(context.Background(), 1, id); !errors.Is(err, hello.ErrCancelled) {
			t.Fatalf("Wait = %v, want cancelled", err)
		}
	}
	e.startErr(ErrBlocked)
	if got := e.log.outcomes(); got != "timeout timeout timeout" {
		t.Fatalf("audited %q", got)
	}
}

// Closing the connection does not count as a cancel, so it must not be a
// way to show prompts without end either.
func TestWithdrawnPromptsAreLimited(t *testing.T) {
	e := newEnv(t)
	for i := range MaxWithdrawn {
		e.start(1, nil)
		<-e.ask.shown
		e.s.ConnClosed(1)
		e.waitIdle()
		e.restart()
		if i < MaxWithdrawn-1 {
			e.startErr(hello.ErrBusy) // the gap survives a restart
		}
		e.clock.Advance(WithdrawnGap)
	}
	e.startErr(ErrBlocked)
	e.clock.Advance(BlockTime)
	if err := e.round(nil); err != nil {
		t.Fatal(err)
	}
}

// Any local program can stop the daemon, also while a prompt is open.
func TestPromptsCutOffByARestartAreLimited(t *testing.T) {
	e := newEnv(t)
	for range MaxWithdrawn {
		e.start(1, nil)
		<-e.ask.shown
		e.restart()
		e.clock.Advance(WithdrawnGap)
	}
	e.startErr(ErrBlocked)
}

func TestUnavailable(t *testing.T) {
	e := newEnv(t)
	e.ask.set(true, false)
	if e.s.Available() {
		t.Fatal("available")
	}
	e.startErr(hello.ErrUnavailable)
	if err := e.s.AskNow(context.Background(), "review", "x"); !errors.Is(err, hello.ErrUnavailable) {
		t.Fatalf("AskNow = %v", err)
	}
	if err := e.s.Wait(context.Background(), 1, "x"); !errors.Is(err, hello.ErrUnavailable) {
		t.Fatalf("Wait = %v", err)
	}

	// Windows says no only once asked: Hello is off for a while.
	e = newEnv(t)
	if err := e.round(hello.ErrUnavailable); !errors.Is(err, hello.ErrUnavailable) {
		t.Fatalf("Wait = %v", err)
	}
	if e.s.Available() {
		t.Fatal("still available after Windows said it is not")
	}
	e.clock.Advance(availableFor)
	if !e.s.Available() {
		t.Fatal("not checked again")
	}
}

func TestAskNow(t *testing.T) {
	e := newEnv(t)
	e.ask.answers <- nil
	if err := e.s.AskNow(context.Background(), "review", "Accept it."); err != nil {
		t.Fatal(err)
	}
	if got := <-e.ask.shown; got != "Accept it." {
		t.Fatalf("prompt %q", got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-e.ask.shown; cancel() }()
	if err := e.s.AskNow(ctx, "review", "x"); !errors.Is(err, hello.ErrCancelled) {
		t.Fatalf("AskNow with an ended context = %v", err)
	}
	if got := e.log.outcomes(); got != "approved withdrawn" {
		t.Fatalf("audited %q", got)
	}
}

func TestAuditCarriesNoPromptText(t *testing.T) {
	e := newEnv(t)
	id, _, err := e.s.Start(1, "approvals.decide", `The task says: "PEERTEXT"`, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	e.ask.answers <- nil
	if err := e.s.Wait(context.Background(), 1, id); err != nil {
		t.Fatal(err)
	}
	ev := e.log.evs[0]
	if len(e.log.evs) != 1 || ev.Type != audit.EvHello || ev.Detail["method"] != "approvals.decide" || len(ev.Detail) != 2 {
		t.Fatalf("events %+v", e.log.evs)
	}
}

func TestCloseEndsThePrompt(t *testing.T) {
	e := newEnv(t)
	id, _ := e.start(1, func() error { t.Error("approved while closing"); return nil })
	e.s.Close()
	if err := e.s.Wait(context.Background(), 1, id); !errors.Is(err, hello.ErrCancelled) {
		t.Fatalf("Wait = %v", err)
	}
	e.startErr(hello.ErrUnavailable)
}

// askNow shows a chat prompt that gets this answer, if it opens.
func (e *env) askNow(answer error) error {
	e.t.Helper()
	e.ask.answers <- answer
	err := e.s.AskNow(context.Background(), "review.hello", "x")
	select {
	case <-e.ask.shown:
	default:
		<-e.ask.answers // no prompt took it
	}
	return err
}

// Chat prompts and prompts with a number have limits of their own.
func TestLimitsAreSeparate(t *testing.T) {
	e := newEnv(t)
	for range MaxCancelled {
		if err := e.askNow(hello.ErrCancelled); !errors.Is(err, hello.ErrCancelled) {
			t.Fatal(err)
		}
	}
	for range 2 { // also after a restart
		if err := e.askNow(nil); !errors.Is(err, ErrBlocked) {
			t.Fatalf("AskNow = %v, want blocked", err)
		}
		if err := e.round(nil); err != nil {
			t.Fatalf("a prompt with a number: %v", err)
		}
		e.restart()
	}

	e = newEnv(t)
	for range MaxCancelled {
		e.round(hello.ErrCancelled)
	}
	e.startErr(ErrBlocked)
	if err := e.askNow(nil); err != nil {
		t.Fatalf("a chat prompt: %v", err)
	}
	e.startErr(ErrBlocked) // approving a chat prompt lifts nothing here
}

// The gap after a withdrawn prompt is for both kinds, also when that prompt
// was the one that blocked its kind.
func TestGapIsShared(t *testing.T) {
	e := newEnv(t)
	for i := range MaxWithdrawn {
		ctx, cancel := context.WithCancel(context.Background())
		go func() { <-e.ask.shown; cancel() }()
		if err := e.s.AskNow(ctx, "review.hello", "x"); !errors.Is(err, hello.ErrCancelled) {
			t.Fatalf("%d: %v", i, err)
		}
		e.startErr(errGap)
		e.restart()
		e.startErr(errGap)
		e.clock.Advance(WithdrawnGap)
	}
	if err := e.askNow(nil); !errors.Is(err, ErrBlocked) {
		t.Fatalf("AskNow = %v, want blocked", err)
	}
	if err := e.round(nil); err != nil {
		t.Fatal(err)
	}
}

// A prompt that a restart cut off counts for its own kind.
func TestRestartCountsForTheRightKind(t *testing.T) {
	e := newEnv(t)
	for range MaxWithdrawn {
		go func() { _ = e.s.AskNow(context.Background(), "review.hello", "x") }()
		<-e.ask.shown
		e.restart()
		e.clock.Advance(WithdrawnGap)
	}
	if err := e.askNow(nil); !errors.Is(err, ErrBlocked) {
		t.Fatalf("AskNow = %v, want blocked", err)
	}
	if err := e.round(nil); err != nil {
		t.Fatal(err)
	}
}
