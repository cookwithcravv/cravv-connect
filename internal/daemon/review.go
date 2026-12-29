package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/hello"
	"github.com/cookwithcravv/cravv-connect/internal/store"
)

// Review limits (v2 spec 7.2).
const (
	ReviewPerMinute = 6
	reviewPreview   = 280 // characters of a held task shown in a code notification
)

// Item ID prefixes: "link-<number>" for a link request, "task-<task id>"
// for a tasks-ask task.
const (
	reviewLinkPrefix = "link-"
	reviewTaskPrefix = "task-"
)

// Errors of the chat review path (the API maps them to busy and not_found).
var ErrReviewRateLimited = fmt.Errorf("review_pending is limited to %d calls a minute: wait a minute and call it again", ReviewPerMinute)

// ReviewItem is one decision waiting for a session's human: a link request
// (Task nil) or a task on a tasks-ask link. Alias is the local alias of the
// peer; the link's remote name is validated; purpose, note and the task's
// instructions are peer text.
type ReviewItem struct {
	ID    string
	Link  store.Link
	Alias string
	Task  *store.Task
}

// ReviewLinks is what ReviewService needs from LinkService.
type ReviewLinks interface {
	DecideVia(ctx context.Context, d Decider, num int64) (store.Link, error)
}

// ReviewTasks is what ReviewService needs from TaskService.
type ReviewTasks interface {
	DecideVia(ctx context.Context, d Decider, id string) (store.Task, error)
}

// ReviewDeps are the ReviewService collaborators.
type ReviewDeps struct {
	Links     store.LinkStore
	Tasks     store.TaskStore
	Peers     store.PeerStore
	LinkSvc   ReviewLinks
	TaskSvc   ReviewTasks
	Codes     *ConfirmCodes
	Clock     core.Clock
	RateLimit *RateLimiter // default ReviewPerMinute per session per minute
}

// ReviewService serves review_pending: the decisions waiting for one
// session's human, applied with AuthChat through a Decider (an elicitation
// answer, or an answer carrying a confirmation code), so the chat can never
// grant tasks-auto or raise a permission.
type ReviewService struct {
	d ReviewDeps

	mu    sync.Mutex
	hello map[string]helloTurn // by session
	// cancelled is when the person last did not approve an item in a Windows
	// Hello prompt, by session and item.
	cancelled map[string]map[string]time.Time
}

// helloTurn is a session's open Windows Hello prompt, or its last one that
// the person did not approve.
type helloTurn struct {
	open      bool
	cancelled time.Time
}

// NewReviewService builds the service.
func NewReviewService(d ReviewDeps) *ReviewService {
	if d.RateLimit == nil {
		d.RateLimit = NewRateLimiter(d.Clock, ReviewPerMinute, time.Minute)
	}
	return &ReviewService{d: d, hello: map[string]helloTurn{}, cancelled: map[string]map[string]time.Time{}}
}

// Pending lists the session's pending decisions, oldest first; those that the
// person did not approve in a Windows Hello prompt come last. Each call
// counts toward ReviewPerMinute for the session.
func (s *ReviewService) Pending(ctx context.Context, session string) ([]ReviewItem, error) {
	if !s.d.RateLimit.Allow(session) {
		return nil, ErrReviewRateLimited
	}
	return s.pending(ctx, session)
}

func (s *ReviewService) pending(ctx context.Context, session string) ([]ReviewItem, error) {
	reqs, err := s.d.Links.ListLinks(ctx, store.LinkFilter{Session: session, Direction: store.LinkInbound, States: []store.LinkState{store.LinkPending}})
	if err != nil {
		return nil, err
	}
	out := make([]ReviewItem, 0, len(reqs))
	for _, l := range reqs {
		out = append(out, ReviewItem{ID: reviewLinkPrefix + strconv.FormatInt(l.Num, 10), Link: l, Alias: s.alias(ctx, l.Peer)})
	}
	held, err := s.d.Tasks.ListTasks(ctx, store.TaskFilter{Direction: store.TaskInbound, States: []core.TaskState{core.TaskAwaitingApproval}})
	if err != nil {
		return nil, err
	}
	for _, t := range held {
		if t.ToSession != session {
			continue
		}
		l, err := s.d.Links.GetLink(ctx, t.Peer, t.LinkID)
		if err != nil {
			continue
		}
		task := t
		out = append(out, ReviewItem{ID: reviewTaskPrefix + t.ID, Link: l, Alias: s.alias(ctx, t.Peer), Task: &task})
	}
	s.cancelledLast(session, out)
	return out, nil
}

// cancelledLast moves the items that the person did not approve to the end,
// the one asked about longest ago first, and forgets those that are gone. A
// chat shows one prompt after the other and stops at the first no: an item
// that nobody wants would keep the others from ever being asked about.
func (s *ReviewService) cancelledLast(session string, items []ReviewItem) {
	s.mu.Lock()
	defer s.mu.Unlock()
	at := s.cancelled[session]
	if len(at) == 0 {
		return
	}
	left := map[string]time.Time{}
	for _, it := range items {
		if t, ok := at[it.ID]; ok {
			left[it.ID] = t
		}
	}
	if len(left) == 0 {
		delete(s.cancelled, session)
		return
	}
	s.cancelled[session] = left
	// The zero time, for the others, is before every other.
	slices.SortStableFunc(items, func(a, b ReviewItem) int { return left[a.ID].Compare(left[b.ID]) })
}

// item returns the session's pending item id; any other looks missing.
func (s *ReviewService) item(ctx context.Context, session, id string) (ReviewItem, error) {
	items, err := s.pending(ctx, session)
	if err != nil {
		return ReviewItem{}, err
	}
	for _, it := range items {
		if it.ID == id {
			return it, nil
		}
	}
	return ReviewItem{}, fmt.Errorf("%s is not waiting for a decision in this session: %w", id, core.ErrNotFound)
}

// Decide applies the human's answer to the session's item through d with
// AuthChat. It returns the decided link (and task, for a task item). A
// confirmation code is checked by d, and used up only once the decision
// is applied: a decision that fails leaves it valid for a retry.
func (s *ReviewService) Decide(ctx context.Context, session, id string, d Decider) (store.Link, *store.Task, error) {
	it, err := s.item(ctx, session, id)
	if err != nil {
		return store.Link{}, nil, err
	}
	if cd, ok := d.(CodeDecider); ok { // wrong codes count against this session
		cd.Session = session
		d = cd
	}
	if hd, ok := d.(HelloDecider); ok {
		hd.item = it
		hd.Ask = s.ask(session, it, hd.Ask)
		d = hd
	}
	if it.Task == nil {
		l, err := s.d.LinkSvc.DecideVia(ctx, d, it.Link.Num)
		if err == nil {
			s.d.Codes.Forget(id)
		}
		return l, nil, err
	}
	t, err := s.d.TaskSvc.DecideVia(ctx, d, it.Task.ID)
	if err != nil {
		return it.Link, nil, err
	}
	s.d.Codes.Forget(id)
	return it.Link, &t, nil
}

// ask wraps show, which shows a Windows Hello prompt for the session's item.
// After a cancel the session gets no other prompt for HelloPause: its chat
// should ask the person first. And a prompt with nothing left to decide, or
// about an item that changed, is withdrawn.
func (s *ReviewService) ask(session string, it ReviewItem, show func(ctx context.Context, method, text string) error) func(ctx context.Context, method, text string) error {
	return func(ctx context.Context, method, text string) error {
		if err := s.beginHello(session); err != nil {
			return err
		}
		watched, withdraw := context.WithCancelCause(ctx)
		watching := make(chan struct{})
		go func() {
			defer close(watching)
			s.watch(watched, session, it, withdraw)
		}()
		err := show(watched, method, text)
		gone := errors.Is(context.Cause(watched), ErrItemChanged)
		s.endHello(session, it.ID, errors.Is(err, hello.ErrCancelled) && watched.Err() == nil)
		withdraw(nil)
		<-watching
		if err != nil && gone {
			return ErrItemChanged
		}
		return err
	}
}

// watch withdraws the prompt once the item is no longer the pending one that
// it shows. An item can end in many ways (decided in the CLI, the link closed
// or lowered, the peer cut off, the time over), so it looks at the item
// itself.
func (s *ReviewService) watch(ctx context.Context, session string, it ReviewItem, withdraw context.CancelCauseFunc) {
	tick := time.NewTicker(helloWatchEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		now, err := s.item(ctx, session, it.ID)
		if errors.Is(err, core.ErrNotFound) || err == nil && itemPrint(now.Link, now.Task) != itemPrint(it.Link, it.Task) {
			withdraw(ErrItemChanged)
			return
		}
	}
}

// beginHello takes the session's turn for a prompt.
func (s *ReviewService) beginHello(session string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.d.Clock.Now()
	maps.DeleteFunc(s.hello, func(_ string, t helloTurn) bool {
		since := now.Sub(t.cancelled) // a clock set back must not stretch it
		return !t.open && (since < 0 || since >= HelloPause)
	})
	if t, ok := s.hello[session]; ok {
		if t.open {
			return hello.ErrBusy
		}
		return errHelloPause
	}
	s.hello[session] = helloTurn{open: true}
	return nil
}

func (s *ReviewService) endHello(session, item string, cancelled bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cancelled {
		now := s.d.Clock.Now()
		s.hello[session] = helloTurn{cancelled: now}
		// Sessions that closed would stay in it. Losing an old entry only
		// costs its item the last place.
		maps.DeleteFunc(s.cancelled, func(_ string, at map[string]time.Time) bool {
			for _, t := range at {
				if now.Sub(t) < 24*time.Hour {
					return false
				}
			}
			return true
		})
		if s.cancelled[session] == nil {
			s.cancelled[session] = map[string]time.Time{}
		}
		s.cancelled[session][item] = now
	} else {
		delete(s.hello, session)
	}
}

// ShowCode shows the item's confirmation code in a desktop notification
// that says what is being decided. The code itself never leaves the daemon
// except to the desktop.
func (s *ReviewService) ShowCode(ctx context.Context, session, id string) error {
	it, err := s.item(ctx, session, id)
	if err != nil {
		return err
	}
	return s.d.Codes.Show(session, id, codeText(it))
}

// codeText describes an item for its code notification, which puts the
// code first. What the peer wrote comes last, after "From
// <alias>/<session>:" and cut short, so it can never stand before the
// code or pass for the daemon's own words.
func codeText(it ReviewItem) string {
	from := fmt.Sprintf("From %s/%s", it.Alias, it.Link.RemoteName)
	if it.Task == nil {
		return fmt.Sprintf("Link request asking %s. Type accept and the code, or reject, in the chat. %s.", it.Link.Proposed, from)
	}
	preview := strings.Join(strings.Fields(it.Task.Instructions), " ")
	if cut := previewText(preview, reviewPreview); cut != preview {
		preview = cut + "..."
	}
	return fmt.Sprintf("Task on link %d waits for approval. Type accept and the code, or reject, in the chat. %s: %s", it.Link.Num, from, preview)
}

func (s *ReviewService) alias(ctx context.Context, id core.MachineID) string {
	if p, err := s.d.Peers.GetPeer(ctx, id); err == nil {
		return p.Alias
	}
	return id.Short()
}

// AnswerDecider is a human's answer the MCP server got from an
// elicitation form. It is applied with AuthChat.
type AnswerDecider struct{ Answer DecisionAnswer }

// Decide returns the answer.
func (a AnswerDecider) Decide(context.Context, DecisionRequest) (DecisionAnswer, error) {
	return a.Answer, nil
}

// CodeDecider is an answer the human typed in the chat with a
// confirmation code. Accepting needs the item's right code; rejecting
// needs none (lowering never needs a gate). A code accepts a link at most
// at tasks-ask: the chat tier cannot grant tasks-auto.
type CodeDecider struct {
	Codes   *ConfirmCodes
	Session string // set by ReviewService.Decide
	Item    string
	Code    string
	Answer  DecisionAnswer
}

// Decide checks the code and returns the answer.
func (c CodeDecider) Decide(_ context.Context, req DecisionRequest) (DecisionAnswer, error) {
	if !c.Answer.Accept {
		return c.Answer, nil
	}
	if c.Code == "" {
		return DecisionAnswer{}, ErrNoDecision
	}
	if err := c.Codes.Check(c.Session, c.Item, c.Code); err != nil {
		return DecisionAnswer{}, err
	}
	ans := c.Answer
	if req.Task == nil && ans.Permission == "" {
		ans.Permission = core.MinPermission(req.Link.Proposed, core.PermTasksAsk)
	}
	return ans, nil
}

// HelloDecider asks with a Windows Hello prompt that describes the item, for
// a chat that cannot show a form. Approving accepts at the chat tier: a link
// at most at tasks-ask. There is no other answer: rejecting needs no prompt.
//
// The chat's model can start the prompt whenever it likes and change things
// while it is open, so what is applied must be exactly what was shown.
type HelloDecider struct {
	// Ask shows text and returns nil only when the person approved.
	Ask func(ctx context.Context, method, text string) error
	// Kills counts the uses of the kill switch (KillSwitch.Kills).
	Kills func() uint64
	// Describe is the text for accepting req at perm, from what the daemon
	// knows now. It fails when a prompt cannot show all of it.
	Describe func(ctx context.Context, req DecisionRequest, perm core.Permission) (string, error)

	item ReviewItem // the session's item; set by ReviewService.Decide
}

// Decide shows the prompt and waits for the person.
func (h HelloDecider) Decide(ctx context.Context, req DecisionRequest) (DecisionAnswer, error) {
	kills, shown := h.Kills(), itemPrint(req.Link, req.Task)
	// Task IDs are the sender's choice, so two items can share one.
	if shown != itemPrint(h.item.Link, h.item.Task) {
		return DecisionAnswer{}, ErrItemChanged
	}
	ans := DecisionAnswer{Accept: true, Via: "hello"}
	if req.Task == nil {
		ans.Permission = core.MinPermission(req.Link.Proposed, core.PermTasksAsk)
	}
	text, err := h.Describe(ctx, req, ans.Permission)
	if err != nil {
		return DecisionAnswer{}, err
	}
	if err := h.Ask(ctx, "review.hello", text); err != nil {
		return DecisionAnswer{}, err
	}
	// The names in it belong to other records: a machine can be renamed.
	if now, err := h.Describe(ctx, req, ans.Permission); err != nil || now != text {
		return DecisionAnswer{}, errors.Join(ErrItemChanged, err)
	}
	ans.Check = func(now DecisionRequest) error {
		if h.Kills() != kills {
			return ErrKilledSince
		}
		if itemPrint(now.Link, now.Task) != shown {
			return ErrItemChanged
		}
		return nil
	}
	return ans, nil
}

const (
	// HelloPause is how long a session gets no prompt after one that the
	// person did not approve.
	HelloPause = time.Minute
	// helloWatchEvery is how often an open prompt's item is looked at.
	helloWatchEvery = 250 * time.Millisecond
)

// errHelloPause is hello.ErrBusy to callers: a little later it works again.
var errHelloPause = fmt.Errorf("%w: the last prompt for this chat was not approved; ask the human, and wait a minute", hello.ErrBusy)

// ErrItemChanged: the item is no longer what the prompt showed.
var ErrItemChanged = errors.New("this is no longer what the prompt showed, so nothing was accepted: call review_pending again")

// itemPrint is everything about an item that a decision is about. Two items
// with the same print are the same to the person who decides.
func itemPrint(l store.Link, t *store.Task) string {
	print := []any{l.Peer, l.ID, l.Num, l.Direction, l.Session, l.RemoteSession, l.RemoteName}
	if t == nil {
		print = append(print, l.Proposed, l.RemotePurpose, l.Note)
	} else {
		print = append(print, l.PermissionIn, t.Peer, t.ID, t.LinkID, t.Direction, t.FromSession, t.ToSession, t.Instructions, t.Files)
	}
	b, err := json.Marshal(print)
	if err != nil { // plain strings and numbers always encode
		panic(err)
	}
	return string(b)
}

// ErrBadReviewItem is returned for an item ID of the wrong form.
var ErrBadReviewItem = errors.New("invalid item: use link-<number> or task-<task id> from review_pending")

// ValidReviewItem reports whether id has the form of a review item ID.
func ValidReviewItem(id string) error {
	if strings.HasPrefix(id, reviewLinkPrefix) {
		if _, err := strconv.ParseInt(strings.TrimPrefix(id, reviewLinkPrefix), 10, 64); err == nil {
			return nil
		}
	}
	if strings.HasPrefix(id, reviewTaskPrefix) && core.ValidID(strings.TrimPrefix(id, reviewTaskPrefix)) {
		return nil
	}
	return ErrBadReviewItem
}
