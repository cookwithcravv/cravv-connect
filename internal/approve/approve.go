// Package approve shows Windows Hello prompts one at a time and limits how
// often they can appear, so nobody can be worn down into approving one.
package approve

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/cookwithcravv/cravv-connect/internal/audit"
	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/hello"
)

const (
	// PromptTimeout: a prompt left open this long counts as cancelled.
	PromptTimeout = 2 * time.Minute
	// MaxCancelled prompts of one kind in a row that the person did not approve
	// block prompts of that kind (see state) for BlockTime. The password still
	// works.
	MaxCancelled = 3
	BlockTime    = 15 * time.Minute

	// A prompt whose connection closed says nothing about the person, so it
	// is not one of the MaxCancelled. But a program could show a prompt, hang
	// up and start over without end. So the next prompt waits WithdrawnGap,
	// and MaxWithdrawn of one kind within BlockTime block that kind too. A prompt that
	// Windows ended by itself counts the same, and so does one that was open
	// when the daemon stopped.
	WithdrawnGap = 5 * time.Second
	MaxWithdrawn = 5

	// MaxPrompt is the longest text a prompt may have, in characters, with the
	// number and all. Anything longer is refused, never cut: a person cannot
	// approve what Windows does not show them. (To be measured on real PCs.)
	MaxPrompt = 600

	// refusedEvery is how often one reason for refusing a prompt is audited.
	refusedEvery = time.Minute

	// availableFor is how long an answer to "is Hello set up" is kept: asking
	// Windows takes a while, and status asks each time.
	availableFor = 30 * time.Second
	// closeWait bounds how long Close waits for an open prompt to end.
	closeWait = 2 * time.Second

	stateKey = "hello_state"
)

// ErrBlocked: too many prompts were not approved.
var ErrBlocked = errors.New("too many Windows Hello prompts were not approved: use the password, or try again in 15 minutes")

// ErrTooLong refuses a prompt that could not show everything.
var ErrTooLong = errors.New("Windows Hello cannot show all of this: use the password")

// ErrNotExact refuses a prompt that would show something else than what it
// is about.
var ErrNotExact = errors.New("Windows Hello cannot show this text exactly as it is: use the password")

// ErrKilled ends a prompt that was open when the kill switch was turned on.
var ErrKilled = errors.New("the kill switch was turned on while the prompt was open: start again")

// withNumber puts the number first, so that no text can push it out of sight
// or show one of its own before it.
func withNumber(number, text string) string {
	return "Number " + number + ". Cancel if this number is not on your screen. " + text
}

// Fits reports whether Start can show text in full.
func Fits(text string) bool { return utf8.RuneCountInString(withNumber("0000", text)) <= MaxPrompt }

// errGap is hello.ErrBusy to callers: trying again a little later works.
var errGap = fmt.Errorf("%w: the last prompt was abandoned; wait a few seconds", hello.ErrBusy)

// StateStore persists the limits (store.SettingsStore satisfies it).
type StateStore interface {
	GetSetting(ctx context.Context, key string) (string, bool, error)
	SetSetting(ctx context.Context, key, value string) error
}

// state is what a restart must not reset. Times are unix milliseconds.
//
// Prompts that chats ask for and prompts with a number have limits of their
// own. A paired machine can start and end the first kind from afar, by taking
// back what the prompt is about, and that must not take Windows Hello away
// from the CLI and the web UI.
type state struct {
	Numbered limits `json:"numbered"`
	Chat     limits `json:"chat"`
	// LastWithdrawn is when a prompt of either kind was last withdrawn: the
	// gap after it is for both.
	LastWithdrawn int64 `json:"last_withdrawn,omitempty"`
	// Open is the kind of the prompt on the screen, "" for none.
	Open string `json:"open,omitempty"`
}

// The kinds of prompts.
const (
	kindNumbered = "numbered" // Start
	kindChat     = "chat"     // AskNow
)

type limits struct {
	Cancelled    int     `json:"cancelled,omitempty"` // in a row
	BlockedUntil int64   `json:"blocked_until,omitempty"`
	Withdrawn    []int64 `json:"withdrawn,omitempty"` // when prompts were withdrawn
}

func (st *state) of(kind string) *limits {
	if kind == kindChat {
		return &st.Chat
	}
	return &st.Numbered
}

// Service shows the prompts.
type Service struct {
	asker   hello.Asker
	clock   core.Clock
	lg      audit.Logger
	store   StateStore
	kills   func() uint64 // see New
	timeout time.Duration // PromptTimeout; tests shorten it

	availMu   sync.Mutex // held while Windows is asked, so it is asked once
	avail     bool
	availFrom time.Time

	mu      sync.Mutex
	st      state
	closed  bool
	active  *prompt
	prompts map[string]*prompt // started with Start, until waited for
	refused map[string]refusal // by kind and reason
}

// refusal is when a refused prompt was last audited, and how many were not
// since.
type refusal struct {
	at      time.Time
	skipped int
}

type prompt struct {
	id     string
	conn   uint64
	method string
	kind   string
	kills  uint64 // when it opened
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	// Guarded by Service.mu.
	withdrawn bool
	ended     time.Time // zero while it is open
	err       error
}

// New returns the service. State that cannot be read starts it blocked. kills
// counts how often the kill switch was turned on: an answer to a prompt from
// before that does not count.
func New(a hello.Asker, clock core.Clock, lg audit.Logger, store StateStore, kills func() uint64) *Service {
	s := &Service{asker: a, clock: clock, lg: lg, store: store, kills: kills, timeout: PromptTimeout, prompts: map[string]*prompt{}, refused: map[string]refusal{}}
	now := clock.Now()
	if err := s.load(); err != nil {
		blocked := limits{BlockedUntil: now.Add(BlockTime).UnixMilli()}
		s.st = state{Numbered: blocked, Chat: blocked}
		s.record("", "state_error", map[string]any{"error": err.Error()})
	}
	for _, l := range []*limits{&s.st.Numbered, &s.st.Chat} {
		l.BlockedUntil = min(l.BlockedUntil, now.Add(BlockTime).UnixMilli())
	}
	if kind := s.st.Open; kind != "" { // the daemon stopped in the middle of it
		s.st.Open = ""
		s.withdrawnLocked(kind, now)
		s.saveLocked()
	}
	return s
}

func (s *Service) load() error {
	v, ok, err := s.store.GetSetting(context.Background(), stateKey)
	if err != nil || !ok {
		return err
	}
	if err := json.Unmarshal([]byte(v), &s.st); err != nil {
		return err
	}
	for _, l := range []limits{s.st.Numbered, s.st.Chat} {
		if l.Cancelled < 0 || l.BlockedUntil < 0 {
			return fmt.Errorf("bad %s", stateKey)
		}
	}
	if s.st.Open != "" && s.st.Open != kindNumbered && s.st.Open != kindChat {
		return fmt.Errorf("bad %s", stateKey)
	}
	return nil
}

// saveLocked persists the limits. When that fails they still hold in memory.
func (s *Service) saveLocked() {
	b, err := json.Marshal(s.st)
	if err == nil {
		err = s.store.SetSetting(context.Background(), stateKey, string(b))
	}
	if err != nil {
		s.record("", "state_error", map[string]any{"error": err.Error()})
	}
}

func (s *Service) record(method, outcome string, extra map[string]any) {
	d := map[string]any{"outcome": outcome}
	if method != "" {
		d["method"] = method
	}
	for k, v := range extra {
		d[k] = v
	}
	_ = s.lg.Record(audit.Event{Type: audit.EvHello, Detail: d})
}

// Available reports whether Hello can be used on this machine. A block does
// not change the answer. While a prompt is open the last answer stands:
// Windows would be answering about a device that our own prompt uses.
func (s *Service) Available() bool {
	s.availMu.Lock()
	defer s.availMu.Unlock()
	now := s.clock.Now()
	if s.availFrom.IsZero() || now.Sub(s.availFrom) >= availableFor && !s.isOpen() {
		s.avail, s.availFrom = s.asker.Available(), now
	}
	return s.avail
}

func (s *Service) isOpen() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active != nil
}

func (s *Service) setUnavailable() {
	s.availMu.Lock()
	defer s.availMu.Unlock()
	s.avail, s.availFrom = false, s.clock.Now()
}

// Start shows a prompt for connection conn that says a random number and
// text, and returns at once. method names the action in the audit log.
// When the person approves, onApprove runs once, before Wait returns.
func (s *Service) Start(conn uint64, method, text string, onApprove func() error) (id, number string, err error) {
	if !Fits(text) {
		return "", "", ErrTooLong
	}
	n, err := rand.Int(rand.Reader, big.NewInt(10000))
	if err != nil {
		return "", "", err
	}
	number = fmt.Sprintf("%04d", n.Int64())
	p, err := s.open(conn, method, kindNumbered)
	if err != nil {
		return "", "", err
	}
	go s.run(p, withNumber(number, text), onApprove)
	return p.id, number, nil
}

// Wait waits for the answer to a prompt of connection conn. It returns nil
// only when the person approved. An answer is forgotten once it was read.
func (s *Service) Wait(ctx context.Context, conn uint64, id string) error {
	p, err := s.find(conn, id)
	if err != nil {
		return err
	}
	select {
	case <-p.done:
	case <-ctx.Done():
		return ctx.Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.prompts, id)
	return p.err
}

// Cancel withdraws the prompt called id of connection conn and forgets its
// answer. When it returns nil, onApprove has run or never will.
func (s *Service) Cancel(ctx context.Context, conn uint64, id string) error {
	p, err := s.find(conn, id)
	if err != nil {
		return err
	}
	s.withdraw(p)
	select {
	case <-p.done:
	case <-ctx.Done():
		return ctx.Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.prompts, id)
	return nil
}

func (s *Service) find(conn uint64, id string) (*prompt, error) {
	s.mu.Lock()
	p := s.prompts[id]
	s.mu.Unlock()
	if p != nil && p.conn == conn {
		return p, nil
	}
	if !s.Available() {
		return nil, hello.ErrUnavailable
	}
	return nil, fmt.Errorf("approval %q: %w", id, core.ErrNotFound)
}

// AskNow shows a prompt without a number and waits for the answer. It is in
// the same queue, and has limits of its own. The end of ctx withdraws it, and
// so does the kill switch (ErrKilled).
func (s *Service) AskNow(ctx context.Context, method, text string) error {
	if ctx.Err() != nil {
		return fmt.Errorf("%w: %w", hello.ErrCancelled, ctx.Err())
	}
	if utf8.RuneCountInString(text) > MaxPrompt {
		return ErrTooLong
	}
	p, err := s.open(0, method, kindChat)
	if err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { s.withdraw(p) })
	defer stop()
	s.run(p, text, func() error { return nil })
	s.mu.Lock()
	defer s.mu.Unlock()
	return p.err
}

// ConnClosed withdraws the open prompt of a connection that ended and
// forgets its answers.
func (s *Service) ConnClosed(conn uint64) {
	s.mu.Lock()
	var open *prompt
	if s.active != nil && s.active.conn == conn {
		open = s.active
	}
	for id, p := range s.prompts {
		if p.conn == conn {
			delete(s.prompts, id)
		}
	}
	s.mu.Unlock()
	if open != nil {
		s.withdraw(open)
	}
}

// Killed withdraws the open prompt, whoever asked. The kill switch calls it
// each time it is turned on.
func (s *Service) Killed() {
	s.mu.Lock()
	p := s.active
	s.mu.Unlock()
	if p != nil {
		s.withdraw(p)
	}
}

// Close withdraws the open prompt and refuses new ones.
func (s *Service) Close() {
	s.mu.Lock()
	s.closed = true
	p := s.active
	s.mu.Unlock()
	if p == nil {
		return
	}
	s.withdraw(p)
	select {
	case <-p.done:
	case <-time.After(closeWait):
	}
}

func (s *Service) withdraw(p *prompt) {
	s.mu.Lock()
	p.withdrawn = true
	s.mu.Unlock()
	p.cancel()
}

// open takes the one prompt slot, unless a limit says no.
func (s *Service) open(conn uint64, method, kind string) (*prompt, error) {
	if !s.isOpen() && !s.Available() { // an open prompt is the better answer
		return nil, hello.ErrUnavailable
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clock.Now()
	switch {
	case s.closed:
		return nil, hello.ErrUnavailable
	case now.UnixMilli() < s.st.of(kind).BlockedUntil:
		s.refuseLocked(now, method, kind, "blocked")
		return nil, ErrBlocked
	case s.active != nil:
		s.refuseLocked(now, method, kind, "busy")
		return nil, hello.ErrBusy
	}
	// A clock set back must not stretch the gap.
	if since := now.UnixMilli() - s.st.LastWithdrawn; since >= 0 && since < WithdrawnGap.Milliseconds() {
		s.refuseLocked(now, method, kind, "too_soon")
		return nil, errGap
	}
	for id, old := range s.prompts { // answers nobody asked for
		if now.Sub(old.ended) >= PromptTimeout {
			delete(s.prompts, id)
		}
	}
	p := &prompt{id: core.NewID(), conn: conn, method: method, kind: kind, kills: s.kills(), done: make(chan struct{})}
	p.ctx, p.cancel = context.WithTimeout(context.Background(), s.timeout)
	s.active = p
	if kind == kindNumbered {
		s.prompts[p.id] = p
	}
	// Written before the prompt shows, so stopping the daemon cannot hide it.
	s.st.Open = kind
	s.saveLocked()
	return p, nil
}

// refuseLocked audits a refused prompt. A program can ask without end, so
// each reason is written, for each kind, at most once per refusedEvery, with the number of
// those left out.
func (s *Service) refuseLocked(now time.Time, method, kind, reason string) {
	key := kind + " " + reason
	r := s.refused[key]
	if !r.at.IsZero() && now.Sub(r.at) < refusedEvery {
		r.skipped++
		s.refused[key] = r
		return
	}
	extra := map[string]any{"reason": reason}
	if r.skipped > 0 {
		extra["not_logged"] = r.skipped
	}
	s.refused[key] = refusal{at: now}
	s.record(method, "refused", extra)
}

// run shows p and settles it.
func (s *Service) run(p *prompt, text string, onApprove func() error) {
	defer p.cancel()
	err := s.asker.Ask(p.ctx, text)
	late := p.ctx.Err() != nil

	s.mu.Lock()
	now := s.clock.Now()
	var outcome string
	switch {
	case s.kills() != p.kills:
		outcome, err = "killed", ErrKilled
		s.withdrawnLocked(p.kind, now)
	case p.withdrawn:
		// Also when the person approved in the same moment.
		outcome, err = "withdrawn", hello.ErrCancelled
		s.withdrawnLocked(p.kind, now)
	case late:
		outcome, err = "timeout", fmt.Errorf("%w in time", hello.ErrCancelled)
		s.cancelledLocked(p.kind, now)
	case err == nil:
		outcome = "approved"
		s.st.of(p.kind).Cancelled = 0
	case errors.Is(err, hello.ErrUnavailable):
		outcome = "unavailable"
		s.withdrawnLocked(p.kind, now)
	case errors.Is(err, hello.ErrBusy):
		outcome = "busy"
		s.withdrawnLocked(p.kind, now)
	default:
		outcome = "cancelled"
		if !errors.Is(err, hello.ErrCancelled) {
			err = fmt.Errorf("%w: %w", hello.ErrCancelled, err)
		}
		s.cancelledLocked(p.kind, now)
	}
	s.st.Open = ""
	s.saveLocked()
	extra := map[string]any{}
	if until := s.st.of(p.kind).BlockedUntil; until > now.UnixMilli() {
		extra["blocked_until"] = time.UnixMilli(until).UTC()
	}
	s.mu.Unlock()

	s.record(p.method, outcome, extra)
	switch outcome {
	case "unavailable":
		s.setUnavailable()
	case "approved":
		err = onApprove()
	}

	s.mu.Lock()
	p.err, p.ended = err, now
	s.active = nil
	s.mu.Unlock()
	close(p.done)
}

// cancelledLocked counts a prompt the person did not approve.
func (s *Service) cancelledLocked(kind string, now time.Time) {
	l := s.st.of(kind)
	l.Cancelled++
	if l.Cancelled >= MaxCancelled {
		l.block(now)
	}
}

// withdrawnLocked counts a prompt that ended without the person.
func (s *Service) withdrawnLocked(kind string, now time.Time) {
	ms := now.UnixMilli()
	s.st.LastWithdrawn = ms
	l := s.st.of(kind)
	l.Withdrawn = slices.DeleteFunc(l.Withdrawn, func(at int64) bool { return ms-at >= BlockTime.Milliseconds() })
	l.Withdrawn = append(l.Withdrawn, ms)
	if len(l.Withdrawn) >= MaxWithdrawn {
		l.block(now)
	}
}

func (l *limits) block(now time.Time) {
	*l = limits{BlockedUntil: now.Add(BlockTime).UnixMilli()}
}
