package posting

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/rendering"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/runmessage"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// Key names a message that later ones change or reply to: that of a run, or
// the first of a policy's thread.
type Key struct {
	Account kernel.AccountID
	Channel string
	Run     kernel.ULID
	Thread  string
}

// Mentions are the people and groups a message calls, by the chat system's
// IDs.
type Mentions struct{ Users, Groups []string }

// Posted is what is known of a message: its ID in the chat system, "" until
// it is posted, the last transition of the run it shows, whether it shows
// the planned changes, and whom it mentions.
type Posted struct {
	ID       string
	Sequence int64
	Shown    bool
	Mentions Mentions
}

// Content is what a message says: Run, or Text. Written is set for a Text
// that a policy's author wrote for the chat system, which is sent as it is: the
// values its templates inserted are escaped already.
type Content struct {
	Text     string
	Written  bool
	Run      *runmessage.Message
	Mentions Mentions
}

// Channel is a channel by its ID in the chat system, and its name.
type Channel struct{ ID, Name string }

// Destination is where a message goes. Thread is the ID of the message it
// replies to, "" for none.
type Destination struct {
	Account         kernel.AccountID
	Channel, Thread string
}

// Chat is a chat system. Edit answers ErrDeleted for a message that is gone,
// and both ErrNotConnected for an account that is connected to none. Escape is
// text that the chat system shows as it is, within a Text that is Written.
type Chat interface {
	Post(ctx context.Context, to Destination, c Content) (string, error)
	Edit(ctx context.Context, to Destination, id string, c Content) error
	Escape(text string) string
}

// Store keeps what was posted.
type Store interface {
	// OpenMessage makes the message key names known, unless it is.
	// ErrNotConnected is an account without a chat system, and ErrNoChannel a
	// channel in no team of the account's, where it can have several.
	OpenMessage(ctx context.Context, key Key, now time.Time) error
	// HoldMessage reads the message for the caller's transaction, which no
	// other can then hold. ErrBusy reports that another does.
	HoldMessage(ctx context.Context, key Key) (Posted, error)
	SaveMessage(ctx context.Context, key Key, p Posted, now time.Time) error
	// ForgetMessage forgets a message that was never posted.
	ForgetMessage(ctx context.Context, key Key) error
	// Channels are those that show run or are subscribed to owner, a stack
	// or module.
	Channels(ctx context.Context, account kernel.AccountID, owner, run kernel.ULID) ([]string, error)
	// Subscribed are the names of the channels subscribed to each of owners.
	Subscribed(ctx context.Context, account kernel.AccountID, owners []kernel.ULID) (map[kernel.ULID][]string, error)
	// PruneMessages forgets the messages that last changed before.
	PruneMessages(ctx context.Context, before time.Time) error
}

// The errors of the store and the chat system.
var (
	ErrNotConnected = errors.New("the account is not connected to a workspace")
	ErrNoChannel    = errors.New("no team connected to the account has the channel")
	ErrBusy         = errors.New("another delivery holds the message")
	ErrDeleted      = errors.New("the message was deleted")
)

// Deps are the sink's. Name is the sink's in a notification policy, and
// System what people call the chat system. Allowed reports whether an
// account may use it. Atomic runs its function once in a transaction.
type Deps struct {
	Name, System string
	Store        Store
	Chat         Chat
	Runs         runsapi.RunCards
	Stacks       stacksapi.Stacks
	Modules      registryapi.Modules
	Allowed      func(context.Context, kernel.AccountID) (bool, error)
	Atomic       func(context.Context, func(context.Context) error) error
	Public       string
	Now          func() time.Time
}

// Service is the sink.
type Service struct{ d Deps }

// New constructs the sink on d. Its clock defaults to the process clock.
func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Service{d: d}
}

// Name is the sink's in a notification policy.
func (s *Service) Name() string { return s.d.Name }

// Escape implements port.Escaper: only a rule's message is markup. People,
// groups, the channel and the thread are IDs, and escaped where they are laid
// out.
func (s *Service) Escape(member, value string) string {
	if member == "message" {
		return s.d.Chat.Escape(value)
	}
	return value
}

// Resources is how many changed resources a message lists.
const Resources = 30

// busy is how long a delivery waits for another that holds its message.
const busy = time.Second

// longestWait bounds what a chat system may ask for.
const longestWait = time.Hour

// Kept is how long a message that no longer changes is remembered. It is
// longer than any run takes, so that no run gets a second message.
//
// ref: report 08 § "Timers"
const Kept = 90 * 24 * time.Hour

var (
	errTarget = errors.New("the delivery names no channel")
	errRule   = errors.New("the delivery's rule can't be read")
)

// Deliver writes m to its channel.
func (s *Service) Deliver(ctx context.Context, m port.Message) (func(context.Context) error, error) {
	account := kernel.AccountID{ULID: m.Account}
	allowed, err := s.d.Allowed(ctx, account)
	if err != nil {
		return nil, fmt.Errorf("read the entitlement of %s: %w", s.d.System, err)
	}
	if !allowed {
		return nil, &port.Skip{Reason: "The account does not have " + s.d.System + "."}
	}
	_, channel, _ := strings.Cut(m.Target, "/")
	if channel == "" {
		return nil, permanent(errTarget)
	}
	// A rule of any chat system: the others' have some of Slack's members.
	var rule policyapi.SlackMessage
	if m.Rule != nil && json.Unmarshal(m.Rule, &rule) != nil {
		return nil, permanent(errRule)
	}
	thread := Key{Account: account, Channel: channel, Thread: value(rule.ThreadKey)}
	if text := value(rule.Message); strings.TrimSpace(text) != "" {
		return nil, s.outcome(s.say(ctx, thread, Content{Text: text, Written: true}))
	}
	mentions := Mentions{Users: rule.MentionUsers, Groups: rule.MentionGroups}
	if m.Event.Kind != runsapi.UpdatedKind {
		text, err := m.Text(ctx, rendering.Words(m.Event.Kind))
		if err != nil {
			return nil, err //nolint:wrapcheck // names what can't be rendered
		}
		return nil, s.outcome(s.say(ctx, thread, Content{Text: text, Mentions: mentions}))
	}
	var doc runsapi.Updated
	if err := json.Unmarshal(m.Event.Document, &doc); err != nil {
		return nil, permanent(fmt.Errorf("decode the event's run: %w", err))
	}
	return nil, s.outcome(s.show(ctx, thread, doc.Run.ID, func(p *Posted) bool {
		if len(mentions.Users)+len(mentions.Groups) > 0 {
			p.Mentions = mentions
		}
		return false
	}))
}

// Follow are the channels whose message of run, or whose subscription to
// owner, asks for each change of the run; none for an account without the
// chat system.
func (s *Service) Follow(ctx context.Context, account kernel.AccountID, owner, run kernel.ULID) ([]string, error) {
	allowed, err := s.d.Allowed(ctx, account)
	if err != nil {
		return nil, fmt.Errorf("read the entitlement of %s: %w", s.d.System, err)
	}
	if !allowed {
		return nil, nil
	}
	return s.d.Store.Channels(ctx, account, owner, run) //nolint:wrapcheck // the store names the read
}

// Subscribed are the names of the channels subscribed to each of account's
// stacks and modules owners.
func (s *Service) Subscribed(ctx context.Context, account kernel.AccountID, owners []kernel.ULID) (map[kernel.ULID][]string, error) {
	return s.d.Store.Subscribed(ctx, account, owners) //nolint:wrapcheck // the store names the read
}

// Prune forgets the messages that have not changed for longer than Kept.
func (s *Service) Prune(ctx context.Context) error {
	return s.d.Store.PruneMessages(ctx, s.d.Now().Add(-Kept)) //nolint:wrapcheck // the store names the write
}

// say posts c, in the thread key names when it names one.
func (s *Service) say(ctx context.Context, key Key, c Content) error {
	return s.threaded(ctx, key, func(ctx context.Context, to Destination) (string, error) {
		return s.d.Chat.Post(ctx, to, c) //nolint:wrapcheck // classified by outcome
	})
}

// threaded has post answer to the first message of the thread key names, and
// remembers what it posts when it is the first itself.
func (s *Service) threaded(ctx context.Context, key Key, post func(context.Context, Destination) (string, error)) error {
	to := Destination{Account: key.Account, Channel: key.Channel}
	if key.Thread == "" {
		_, err := post(ctx, to)
		return err
	}
	return s.hold(ctx, key, func(ctx context.Context, first *Posted) error {
		to.Thread = first.ID
		id, err := post(ctx, to)
		first.ID = cmp.Or(first.ID, id)
		return err
	})
}

// show makes the message of run in thread's channel show the run as it is
// now. It leaves one that does alone, unless change, which may alter the
// message, answers true.
func (s *Service) show(ctx context.Context, thread Key, run kernel.ULID, change func(*Posted) bool) error {
	key := Key{Account: thread.Account, Channel: thread.Channel, Run: run}
	return s.hold(ctx, key, func(ctx context.Context, p *Posted) error {
		card, err := s.d.Runs.Card(ctx, key.Account, run)
		if err != nil {
			return fmt.Errorf("read the run to show: %w", err)
		}
		if changed := change(p); p.ID != "" && p.Sequence >= card.Sequence && !changed {
			return nil
		}
		message, err := s.message(ctx, key.Account, card, p.Shown)
		if err != nil {
			return err
		}
		p.Sequence = card.Sequence
		c := Content{Run: &message, Mentions: p.Mentions}
		if p.ID != "" {
			return s.d.Chat.Edit(ctx, Destination{Account: key.Account, Channel: key.Channel}, p.ID, c) //nolint:wrapcheck // classified by outcome
		}
		return s.threaded(ctx, thread, func(ctx context.Context, to Destination) (string, error) {
			p.ID, err = s.d.Chat.Post(ctx, to, c)
			return p.ID, err //nolint:wrapcheck // as above
		})
	})
}

// hold runs do with the message key names, which no other delivery can
// change meanwhile, and saves what do made of it. A message that was never
// posted from here is forgotten when do fails for good, so that its channel
// does not follow the run.
func (s *Service) hold(ctx context.Context, key Key, do func(context.Context, *Posted) error) error {
	if err := s.d.Store.OpenMessage(ctx, key, s.d.Now()); err != nil {
		return err //nolint:wrapcheck // the store names the write
	}
	err := s.d.Atomic(ctx, func(ctx context.Context) error {
		p, err := s.d.Store.HoldMessage(ctx, key)
		if err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		before := p
		if err := do(ctx, &p); err != nil {
			return err
		}
		if same(before, p) {
			return nil
		}
		return s.d.Store.SaveMessage(ctx, key, p, s.d.Now()) //nolint:wrapcheck // the store names the write
	})
	if refusal, ok := errors.AsType[*port.ChatError](err); ok && !refusal.Later || errors.Is(err, ErrDeleted) {
		return errors.Join(err, s.d.Store.ForgetMessage(ctx, key))
	}
	return err
}

func same(a, b Posted) bool {
	return a.ID == b.ID && a.Sequence == b.Sequence && a.Shown == b.Shown &&
		slices.Equal(a.Mentions.Users, b.Mentions.Users) && slices.Equal(a.Mentions.Groups, b.Mentions.Groups)
}

func (s *Service) message(ctx context.Context, account kernel.AccountID, card runsapi.RunCard, shown bool) (runmessage.Message, error) {
	run := runmessage.Run{Card: card, Public: s.d.Public}
	if card.IsModule {
		m, err := s.d.Modules.Get(ctx, account, card.Stack)
		if err != nil {
			return runmessage.Message{}, fmt.Errorf("read the run's module: %w", err)
		}
		run.Slug, run.Name = m.Slug, m.Name
	} else {
		st, err := s.d.Stacks.Get(ctx, account, card.Stack)
		if err != nil {
			return runmessage.Message{}, fmt.Errorf("read the run's stack: %w", err)
		}
		run.Slug, run.Name = st.Slug, st.Name
	}
	if !shown {
		return runmessage.Of(run, nil), nil
	}
	changed, err := s.d.Runs.ChangedResources(ctx, account, card.ID, Resources)
	if err != nil {
		return runmessage.Message{}, fmt.Errorf("read what the run changes: %w", err)
	}
	return runmessage.Of(run, &changed), nil
}

// outcome is what err means for a delivery.
func (s *Service) outcome(err error) error {
	refusal, refused := errors.AsType[*port.ChatError](err)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrBusy):
		return queue.Snooze(busy) //nolint:wrapcheck // queue control classification
	case errors.Is(err, ErrDeleted):
		return &port.Skip{Reason: "The message was deleted in " + s.d.System + "."}
	case errors.Is(err, runsapi.ErrCheckRunNotFound), errors.Is(err, stacksapi.ErrNotFound), errors.Is(err, registryapi.ErrNotFound):
		return &port.Skip{Reason: "The run is gone."}
	case errors.Is(err, ErrNotConnected), errors.Is(err, ErrNoChannel), refused && !refusal.Later:
		return permanent(err)
	case refused && refusal.After > 0:
		return queue.Snooze(min(refusal.After, longestWait)) //nolint:wrapcheck // queue control classification
	}
	return err
}

func value(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func permanent(err error) error {
	return queue.Permanent(err) //nolint:wrapcheck // queue control classification
}

var (
	_ port.Sink    = (*Service)(nil)
	_ port.Escaper = (*Service)(nil)
)
