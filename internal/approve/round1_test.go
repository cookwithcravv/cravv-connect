package approve

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/hello"
)

// While a prompt is open Windows may answer that Hello is busy or off. That
// must not turn "another prompt is open" into "unavailable", or outlive it.
func TestAvailabilityIsNotAskedWhileAPromptIsOpen(t *testing.T) {
	e := newEnv(t)
	e.start(1, nil)
	<-e.ask.shown
	before := e.ask.checks
	e.ask.set(true, false)
	e.clock.Advance(availableFor)
	e.startErr(hello.ErrBusy)
	if !e.s.Available() {
		t.Error("unavailable while its own prompt is open")
	}
	e.ask.mu.Lock()
	defer e.ask.mu.Unlock()
	if e.ask.checks != before {
		t.Errorf("Windows was asked %d more times", e.ask.checks-before)
	}
}

func TestRefusedStartsAreAuditedNowAndThen(t *testing.T) {
	e := newEnv(t)
	e.log.refusals = true
	e.start(1, nil)
	<-e.ask.shown
	for range 50 {
		e.startErr(hello.ErrBusy)
	}
	if got := e.log.outcomes(); got != "refused" {
		t.Fatalf("audited %q", got)
	}
	e.clock.Advance(time.Minute)
	e.startErr(hello.ErrBusy)
	if got := e.log.outcomes(); got != "refused refused" {
		t.Fatalf("a minute later: %q", got)
	}
	last := e.log.evs[1].Detail
	if last["reason"] != "busy" || last["not_logged"] != 49 || last["method"] != "pair.start" {
		t.Fatalf("detail %v", last)
	}
}

func TestCancelWithdrawsByID(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id, _ := e.start(1, func() error { t.Error("a cancelled prompt approved something"); return nil })
	<-e.ask.shown
	if err := e.s.Cancel(ctx, 2, id); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("another connection: %v", err)
	}
	e.ask.set(false, true)
	if err := e.s.Cancel(ctx, 1, id); err != nil {
		t.Fatal(err)
	}
	if e.s.isOpen() || e.log.outcomes() != "withdrawn" {
		t.Fatalf("open %v, audited %q", e.s.isOpen(), e.log.outcomes())
	}
	if err := e.s.Wait(ctx, 1, id); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("Wait = %v", err)
	}
}

func TestLongPromptsAreRefused(t *testing.T) {
	e := newEnv(t)
	n := 0
	for Fits(strings.Repeat("\u00e9", n+1)) {
		n++
	}
	if _, _, err := e.s.Start(1, "x", strings.Repeat("\u00e9", n+1), nil); !errors.Is(err, ErrTooLong) {
		t.Fatalf("Start = %v", err)
	}
	if err := e.s.AskNow(context.Background(), "x", strings.Repeat("a", MaxPrompt+1)); !errors.Is(err, ErrTooLong) {
		t.Fatalf("AskNow = %v", err)
	}
	if _, _, err := e.s.Start(1, "x", strings.Repeat("\u00e9", n), nil); err != nil {
		t.Fatal(err)
	}
	if got := utf8.RuneCountInString(<-e.ask.shown); got != MaxPrompt {
		t.Fatalf("the longest prompt has %d characters", got)
	}
}

// A kill while a prompt is open wins over the answer, whoever asked.
func TestKillWithdrawsThePrompt(t *testing.T) {
	e := newEnv(t)
	e.ask.set(false, true) // approved in the same moment
	id, _ := e.start(1, func() error { t.Error("approved after a kill"); return nil })
	<-e.ask.shown
	e.kills.Add(1)
	e.s.Killed()
	if err := e.s.Wait(context.Background(), 1, id); !errors.Is(err, ErrKilled) {
		t.Fatalf("Wait = %v", err)
	}
	e.clock.Advance(WithdrawnGap)
	go func() {
		<-e.ask.shown
		e.kills.Add(1)
		e.ask.answers <- nil // before the kill switch gets to withdraw it
	}()
	if err := e.s.AskNow(context.Background(), "review", "x"); !errors.Is(err, ErrKilled) {
		t.Fatalf("AskNow = %v", err)
	}
	if got := e.log.outcomes(); got != "killed killed" {
		t.Fatalf("audited %q", got)
	}
	e.clock.Advance(WithdrawnGap)
	if err := e.round(nil); err != nil {
		t.Fatal(err)
	}
}
