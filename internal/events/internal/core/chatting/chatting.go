package chatting

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/posting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/runmessage"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// Verb is what a request asks for.
type Verb string

// The verbs. Those of a command take a stack's slug, and those of a button
// a run's ID.
const (
	Help        Verb = "help"
	Subscribe   Verb = "subscribe"
	Unsubscribe Verb = "unsubscribe"
	Trigger     Verb = "trigger"
	Confirm     Verb = "confirm"
	Discard     Verb = "discard"
	Show        Verb = "show"
	Hide        Verb = "hide"
)

// Buttons are what the buttons of a run's message ask for.
var Buttons = map[string]Verb{
	runmessage.Confirm: Confirm, runmessage.Discard: Discard, runmessage.ShowChanges: Show, runmessage.HideChanges: Hide,
}

// Command is the verb and the stack that text asks for, Help for any text
// that is no command.
func Command(text string) (Verb, string) {
	words := strings.Fields(text)
	if len(words) != 2 {
		return Help, ""
	}
	switch v := Verb(strings.ToLower(words[0])); v {
	case Subscribe, Unsubscribe, Trigger:
		return v, words[1]
	case Help, Confirm, Discard, Show, Hide:
	}
	return Help, ""
}

// Request is one command or button. Subject is the stack's slug or the run's
// ID, Proof what the button holds to show that it was made for that run, Message
// the message a button is on, and Address where the chat system takes the
// answer, as Answer gets it. Chat says who asks and where; its account is set
// when the request is kept.
type Request struct {
	Verb             Verb
	Subject, Message string
	Proof            string
	Address          string
	Chat             accessapi.ChatRequest
}

// Answer is what is said to the person, or with Public to the channel. The
// zero value says nothing.
type Answer struct {
	Text   string
	Public bool
}

// Key names a kept request, by the digest of what the chat system sent.
type Key struct {
	Account kernel.AccountID `json:"account"`
	Digest  string           `json:"digest"`
}

// Store keeps the requests of one chat system and its subscriptions.
type Store interface {
	// Account is the one whose workspace team is connected with app, false
	// without one.
	Account(ctx context.Context, app, team string) (kernel.AccountID, bool, error)
	// KeepRequest keeps r in the caller's transaction, and answers false when key
	// is kept already.
	KeepRequest(ctx context.Context, key Key, r Request, now time.Time) (bool, error)
	// Request reads a request with its answer, nil until it is done, and
	// false for one that is gone.
	Request(ctx context.Context, key Key) (Request, *Answer, bool, error)
	// HoldRequest reads the answer for the caller's transaction, which no other can
	// then hold.
	HoldRequest(ctx context.Context, key Key) (*Answer, error)
	AnswerRequest(ctx context.Context, key Key, a Answer) error
	PruneRequests(ctx context.Context, before time.Time) error
	Subscribe(ctx context.Context, account kernel.AccountID, owner webhooks.Owner, channel posting.Channel, now time.Time) error
	Unsubscribe(ctx context.Context, account kernel.AccountID, owner webhooks.Owner, channel string) error
	Audit(ctx context.Context, e kernel.AuditEntry) error
}

// ErrNoChannel is a channel the app can't see.
var ErrNoChannel = errors.New("the channel is not visible to the app")

// System is the chat system. Its refusals are *port.ChatError.
type System interface {
	// Person describes who sent r, and Channel where it was sent. Either
	// answers ErrNoChannel for a channel the app is not in.
	Person(ctx context.Context, r accessapi.ChatRequest) (accessapi.ChatUser, error)
	Channel(ctx context.Context, r accessapi.ChatRequest) (posting.Channel, error)
	Answer(ctx context.Context, account kernel.AccountID, address string, a Answer) error
}

// Messages change what a run's message shows; *posting.Service is one.
type Messages interface {
	Show(ctx context.Context, account kernel.AccountID, channel, message string, run kernel.ULID, shown bool) error
}

// Deps are the service's. Name is what people call the chat system, Docs the
// address of its documentation, and Enqueue has Act handle key once the
// caller's transaction commits. Genuine reports whether proof was made for the
// button of account's run; it is nil for a chat system in which only the app
// writes buttons.
type Deps struct {
	Name, Docs string
	Store      Store
	System     System
	Messages   Messages
	Access     accessapi.ChatAuthorizer
	Runs       runsapi.Actions
	Cards      runsapi.RunCards
	Stacks     stacksapi.Stacks
	Modules    registryapi.Modules
	Genuine    func(account kernel.AccountID, run kernel.ULID, proof string) bool
	Allowed    func(context.Context, kernel.AccountID) (bool, error)
	Atomic     func(context.Context, func(context.Context) error) error
	Enqueue    func(context.Context, Key) error
	Now        func() time.Time
	Log        *slog.Logger
}

// Service acts on requests.
type Service struct{ d Deps }

// New constructs the service on d. Its clock defaults to the process clock
// and its log to none.
func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	return &Service{d: d}
}

// The jobs that act on one request, of Slack and of Teams.
var (
	Kind      = queue.Kind{Name: "events.chat.act", Queue: queue.Deliveries, Policy: queue.Ignore}
	TeamsKind = queue.Kind{Name: "events.teams.act", Queue: queue.Deliveries, Policy: queue.Ignore}
)

// answerable is how long after a request it can be answered, and so acted
// on: nobody expects a run to be confirmed by a button pressed long ago.
//
// ref: https://docs.slack.dev/interactivity/handling-user-interaction
const answerable = 30 * time.Minute

// Kept is how long a request is remembered. A copy of it is refused by its
// age long before.
const Kept = 24 * time.Hour

// The answers.
const (
	unknown = "Sorry, we could not find the stack or %s integration"
	refused = "You are not allowed to %s this Stack, please adjust %s permissions in your login policy or user management"
	hidden  = "Could not find channel ID %q. Have you forgotten to add the infraweave app to a private channel?"
	failed  = "Something went wrong in infraweave. Please try again."
)

func (s *Service) unknown() *Answer { return &Answer{Text: fmt.Sprintf(unknown, s.d.Name)} }

func (s *Service) help(command string) string {
	var b strings.Builder
	for _, line := range [][2]string{
		{"subscribe <stack>", "show the stack's runs in this channel"},
		{"unsubscribe <stack>", "stop showing them"},
		{"trigger <stack>", "trigger a tracked run of the stack"},
		{"help", "show this help"},
	} {
		fmt.Fprintf(&b, "%s %s: %s\n", command, line[0], line[1])
	}
	return b.String() + "Documentation: " + s.d.Docs
}

// Receive keeps a request of the workspace team, which came through app with
// the digest, and answers what can be said at once, "" for nothing.
func (s *Service) Receive(ctx context.Context, app, digest string, r Request) (string, error) {
	if r.Verb == Help {
		return s.help(r.Chat.Command), nil
	}
	account, ok, err := s.d.Store.Account(ctx, app, r.Chat.Team.ID)
	if err != nil {
		return "", err //nolint:wrapcheck // the store names the read
	}
	if !ok {
		return s.unknown().Text, nil
	}
	r.Chat.Account, r.Chat.At = account, s.d.Now()
	key := Key{Account: account, Digest: digest}
	return "", s.d.Atomic(ctx, func(ctx context.Context) error {
		fresh, err := s.d.Store.KeepRequest(ctx, key, r, s.d.Now())
		if err != nil || !fresh {
			return err //nolint:wrapcheck // as above
		}
		return s.d.Enqueue(ctx, key)
	})
}

// Prune forgets the requests that are older than Kept.
func (s *Service) Prune(ctx context.Context) error {
	return s.d.Store.PruneRequests(ctx, s.d.Now().Add(-Kept)) //nolint:wrapcheck // the store names the write
}

var errPayload = errors.New("the job names no request")

// Act does what the request job names asks for, unless it is done, and
// answers it.
func (s *Service) Act(ctx context.Context, job queue.Job) error {
	var key Key
	if err := json.Unmarshal(job.Payload, &key); err != nil || key.Account.IsZero() || key.Account.ULID != job.Account {
		return queue.Permanent(errPayload) //nolint:wrapcheck // queue control classification
	}
	r, answer, found, err := s.d.Store.Request(ctx, key)
	if err != nil || !found {
		return err //nolint:wrapcheck // the store names the read
	}
	if s.d.Now().Sub(r.Chat.At) > answerable {
		s.d.Log.WarnContext(ctx, "a chat request was too old to act on", "account", key.Account, "verb", r.Verb)
		return nil
	}
	if answer == nil {
		if answer, err = s.act(ctx, key, r); err != nil {
			if ctx.Err() != nil || !job.Ends(err) {
				return err
			}
			// The queue records err. The person learns only that it failed.
			return errors.Join(err, s.d.System.Answer(ctx, key.Account, r.Address, Answer{Text: failed}))
		}
	}
	if answer.Text == "" {
		return nil
	}
	return later(s.d.System.Answer(ctx, key.Account, r.Address, *answer))
}

// later classifies what the chat system answers for the queue.
func later(err error) error {
	r, ok := errors.AsType[*port.ChatError](err)
	switch {
	case errors.Is(err, posting.ErrNotConnected):
		return queue.Permanent(err) //nolint:wrapcheck // queue control classification
	case !ok:
		return err
	case !r.Later:
		return queue.Permanent(err) //nolint:wrapcheck // queue control classification
	case r.After > 0:
		return queue.Snooze(min(r.After, answerable)) //nolint:wrapcheck // as above
	}
	return err
}

// target is what a request is about: a stack, or with run a run of a stack
// or module.
type target struct {
	owner webhooks.Owner
	slug  string
	space kernel.ULID
	run   kernel.ULID
}

// target finds what r names in r's account, nil when it has no such stack or
// run.
func (s *Service) target(ctx context.Context, r Request) (*target, error) {
	t, err := s.find(ctx, r)
	if errors.Is(err, stacksapi.ErrNotFound) || errors.Is(err, registryapi.ErrNotFound) || errors.Is(err, runsapi.ErrCheckRunNotFound) {
		return nil, nil //nolint:nilnil // documented
	}
	return t, err
}

func (s *Service) find(ctx context.Context, r Request) (*target, error) {
	account := r.Chat.Account
	if r.Verb == Subscribe || r.Verb == Unsubscribe || r.Verb == Trigger {
		st, err := s.d.Stacks.BySlug(ctx, account, r.Subject)
		return &target{owner: webhooks.Owner{ID: st.ID}, slug: st.Slug, space: st.Space}, err //nolint:wrapcheck // the stacks domain names the read
	}
	id, err := kernel.ParseULID(r.Subject)
	if err != nil || s.d.Genuine != nil && !s.d.Genuine(account, id, r.Proof) {
		return nil, runsapi.ErrCheckRunNotFound
	}
	card, err := s.d.Cards.Card(ctx, account, id)
	if err != nil {
		return nil, err //nolint:wrapcheck // the runs domain names the read
	}
	t := &target{owner: webhooks.Owner{ID: card.Stack, Module: card.IsModule}, run: id}
	if card.IsModule {
		m, err := s.d.Modules.Get(ctx, account, card.Stack)
		t.slug, t.space = m.Slug, m.Space
		return t, err //nolint:wrapcheck // the registry names the read
	}
	st, err := s.d.Stacks.Get(ctx, account, card.Stack)
	t.slug, t.space = st.Slug, st.Space
	return t, err //nolint:wrapcheck // as above
}

// needs is the action each verb needs in the space, and how a refusal calls
// it.
var needs = map[Verb]struct {
	action accessapi.Action
	word   string
}{
	Subscribe: {accessapi.ActionSpaceRead, "read"}, Unsubscribe: {accessapi.ActionSpaceRead, "read"},
	Show: {accessapi.ActionSpaceRead, "read"}, Hide: {accessapi.ActionSpaceRead, "read"},
	Trigger: {accessapi.ActionRunTrigger, "write to"},
	Confirm: {accessapi.ActionRunConfirm, "write to"}, Discard: {accessapi.ActionRunDiscard, "write to"},
}

// act does what r asks for and keeps the answer.
func (s *Service) act(ctx context.Context, key Key, r Request) (*Answer, error) {
	a, t, access, err := s.admit(ctx, &r)
	if err != nil {
		return nil, err
	}
	if a != nil {
		return s.settle(ctx, key, *a)
	}
	switch r.Verb {
	case Show, Hide:
		return s.show(ctx, key, r, t)
	case Subscribe, Unsubscribe, Trigger:
		channel, err := s.d.System.Channel(ctx, r.Chat)
		if a, err := said(err, r); a != nil || err != nil {
			return s.answered(ctx, key, a, err)
		}
		r.Chat.Channel.Name = cmp.Or(channel.Name, r.Chat.Channel.Name)
	case Confirm, Discard, Help:
	}
	return s.change(ctx, key, r, t, access)
}

// admit finds what r is about and what r may do, and answers why it may not
// do what it asks for, nil when it may.
func (s *Service) admit(ctx context.Context, r *Request) (*Answer, *target, accessapi.ChatAccess, error) {
	var access accessapi.ChatAccess
	account := r.Chat.Account
	allowed, err := s.d.Allowed(ctx, account)
	if err != nil {
		return nil, nil, access, fmt.Errorf("read the entitlement of %s: %w", s.d.Name, err)
	}
	if !allowed {
		return &Answer{Text: "The account does not have " + s.d.Name + "."}, nil, access, nil
	}
	need, ok := needs[r.Verb]
	if !ok {
		return s.unknown(), nil, access, nil
	}
	t, err := s.target(ctx, *r)
	if err != nil {
		return nil, nil, access, err
	}
	if t == nil {
		return s.unknown(), nil, access, nil
	}
	// A login policy may refuse on any of these facts, so a request whose
	// sender the chat system does not describe is not decided at all.
	person, err := s.d.System.Person(ctx, r.Chat)
	if a, err := said(err, *r); a != nil || err != nil {
		return a, nil, access, err
	}
	person.ID, person.DisplayName = r.Chat.User.ID, cmp.Or(person.DisplayName, r.Chat.User.DisplayName)
	r.Chat.User = person
	// A button comes with the connected workspace whoever pressed it. A policy is
	// asked about the person's own, and one that is not stated is refused. A team
	// of Microsoft's is no organization, so there it is always their tenant.
	if !person.InTeam || r.Chat.System == accessapi.MicrosoftTeams {
		r.Chat.Team = accessapi.ChatPlace{ID: person.Team}
	}
	access, err = s.d.Access.AuthorizeChat(ctx, r.Chat)
	if errors.Is(err, kernel.ErrUnavailable) || ctx.Err() != nil {
		return nil, nil, access, cmp.Or(err, ctx.Err()) //nolint:wrapcheck // the access domain names the read
	}
	if err != nil {
		s.d.Log.WarnContext(ctx, "a chat request was refused because its access could not be decided", "account", account, "error", err)
	}
	if err != nil || !access.May(need.action, t.space) {
		return &Answer{Text: fmt.Sprintf(refused, need.word, s.d.Name)}, nil, accessapi.ChatAccess{}, nil
	}
	return nil, t, access, nil
}

// said is a lasting refusal of the chat system's as an answer to r, and any
// other error for the queue.
func said(err error, r Request) (*Answer, error) {
	if errors.Is(err, ErrNoChannel) {
		return &Answer{Text: fmt.Sprintf(hidden, r.Chat.Channel.ID)}, nil
	}
	if r, ok := errors.AsType[*port.ChatError](err); ok && !r.Later {
		return &Answer{Text: r.Error()}, nil
	}
	return nil, later(err)
}

func (s *Service) answered(ctx context.Context, key Key, a *Answer, err error) (*Answer, error) {
	if err != nil {
		return nil, err
	}
	return s.settle(ctx, key, *a)
}

// settle keeps a as the answer, or answers what was kept before.
func (s *Service) settle(ctx context.Context, key Key, a Answer) (*Answer, error) {
	return s.once(ctx, key, func(context.Context) (Answer, error) { return a, nil })
}

// once runs do and keeps its answer in one transaction, unless the request
// is done.
func (s *Service) once(ctx context.Context, key Key, do func(context.Context) (Answer, error)) (*Answer, error) {
	var out *Answer
	err := s.d.Atomic(ctx, func(ctx context.Context) error {
		done, err := s.d.Store.HoldRequest(ctx, key)
		if err != nil || done != nil {
			out = done
			return err //nolint:wrapcheck // the store names the read
		}
		a, err := do(ctx)
		if err != nil {
			return err
		}
		out = &a
		return s.d.Store.AnswerRequest(ctx, key, a) //nolint:wrapcheck // the store names the write
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Service) show(ctx context.Context, key Key, r Request, t *target) (*Answer, error) {
	err := s.d.Messages.Show(ctx, key.Account, r.Chat.Channel.ID, r.Message, t.run, r.Verb == Show)
	if skip, ok := errors.AsType[*port.Skip](err); ok {
		return s.settle(ctx, key, Answer{Text: skip.Reason})
	}
	a, err := said(err, r)
	if a == nil {
		a = &Answer{}
	}
	return s.answered(ctx, key, a, err)
}

// change does what r asks for with its audit entry.
func (s *Service) change(ctx context.Context, key Key, r Request, t *target, access accessapi.ChatAccess) (*Answer, error) {
	p := principal(s.d.Name, r.Chat, access)
	out, err := s.once(ctx, key, func(ctx context.Context) (Answer, error) {
		a, changed, err := s.do(ctx, p, r, t)
		if refusal, ok := errors.AsType[*runsapi.ActionRefused](err); ok && refusal.Keep {
			return Answer{Text: refusal.Detail}, nil
		}
		if err != nil {
			return a, err
		}
		return a, s.d.Store.Audit(ctx, s.entry(p, r, access, changed)) //nolint:wrapcheck // the trail names the write
	})
	if refusal, ok := errors.AsType[*runsapi.ActionRefused](err); ok {
		return s.settle(ctx, key, Answer{Text: refusal.Detail})
	}
	if errors.Is(err, posting.ErrNotConnected) || errors.Is(err, stacksapi.ErrNotFound) {
		return s.settle(ctx, key, *s.unknown())
	}
	return out, err
}

// do changes what r asks for and names what it changed for the audit trail.
func (s *Service) do(ctx context.Context, p kernel.Principal, r Request, t *target) (Answer, kernel.AuditEntry, error) {
	stack := kernel.AuditResource{Type: "STACK", ID: t.owner.ID.String()}
	run := kernel.AuditEntry{EventType: "UPDATE", AffectedResource: kernel.AuditResource{Type: "RUN", ID: t.run.String()}, RelatedResource: &stack}
	var a Answer
	var err error
	switch r.Verb {
	case Subscribe:
		a = Answer{Text: "Subscribed to " + t.slug, Public: true}
		// A stack being deleted takes its subscriptions with it.
		if err = s.d.Stacks.Hold(ctx, p.AccountID, t.owner.ID); err == nil {
			err = s.d.Store.Subscribe(ctx, p.AccountID, t.owner, posting.Channel(r.Chat.Channel), s.d.Now())
		}
		return a, kernel.AuditEntry{Action: audit.StackChatSubscribe, EventType: "UPDATE", AffectedResource: stack}, err //nolint:wrapcheck // the store names the write
	case Unsubscribe:
		a = Answer{Text: "Unsubscribed from " + t.slug, Public: true}
		err = s.d.Store.Unsubscribe(ctx, p.AccountID, t.owner, r.Chat.Channel.ID)
		return a, kernel.AuditEntry{Action: audit.StackChatUnsubscribe, EventType: "UPDATE", AffectedResource: stack}, err //nolint:wrapcheck // as above
	case Trigger:
		var id kernel.ULID
		id, err = s.d.Runs.Trigger(ctx, p, t.slug)
		run.Action, run.EventType, run.AffectedResource.ID = audit.RunTrigger, "CREATE", id.String()
	case Confirm:
		run.Action, err = audit.RunConfirm, s.d.Runs.Confirm(ctx, p, t.slug, t.run)
	case Discard:
		run.Action, err = audit.RunDiscard, s.d.Runs.Discard(ctx, p, t.slug, t.run)
	case Help, Show, Hide:
	}
	return a, run, err //nolint:wrapcheck // the runs domain names the action
}

func (s *Service) entry(p kernel.Principal, r Request, access accessapi.ChatAccess, e kernel.AuditEntry) kernel.AuditEntry {
	// A map of strings always marshals.
	body, _ := json.Marshal(map[string]string{
		"system": string(r.Chat.System), "channelID": r.Chat.Channel.ID, "userID": r.Chat.User.ID, "displayName": displayName(r.Chat.User), "managedUser": access.Login,
	})
	e.AccountID, e.Actor, e.Body, e.CreatedAt = p.AccountID.ULID, audit.ActorOf(p), body, s.d.Now()
	return e
}

// sources are where the audit trail says a chat person's identity comes from.
var sources = map[accessapi.ChatSystem]string{
	accessapi.Slack: kernel.SourceSlack, accessapi.MicrosoftTeams: kernel.SourceTeams,
}

func displayName(u accessapi.ChatUser) string { return printable(cmp.Or(u.DisplayName, u.RealName)) }

// principal is the person as the run's history and the audit trail name
// them: the trail by their chat system's ID, whether or not a managed user
// stands behind it, and the history with their name. The chat system's ID comes before the name, which people choose
// themselves and could make look like someone else's.
func principal(system string, r accessapi.ChatRequest, access accessapi.ChatAccess) kernel.Principal {
	login := system + " user " + r.User.ID
	if name := displayName(r.User); name != "" {
		login += " (" + name + ")"
	}
	p := kernel.Principal{Kind: kernel.PrincipalChat, AccountID: r.Account, Login: login, Name: displayName(r.User), Source: sources[r.System], Identity: r.User.ID}
	if !access.Member.IsZero() {
		p.Kind, p.ActorID, p.MemberID = kernel.PrincipalUser, access.Member.ULID, access.Member
		p.Login = access.Login + ", " + login
	}
	return p
}

// longestName bounds a person's name, in characters.
const longestName = 80

func printable(name string) string {
	kept := []rune(strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, name))
	return strings.TrimSpace(string(kept[:min(len(kept), longestName)]))
}
