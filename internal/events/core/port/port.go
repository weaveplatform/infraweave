package port

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
)

// Key names one sink target of an event. An event reaches a key once,
// however often it is processed.
//
// ref: decision 0015 § "Delivery guarantees"
type Key struct {
	Account   kernel.ULID `json:"account"`
	EventID   kernel.ULID `json:"event"`
	Sink      string      `json:"sink"`
	Target    string      `json:"target"`
	RuleIndex int         `json:"rule"`
}

// DeliveryID identifies the delivery k names to whoever receives it. It is
// made from k alone, so a delivery that is sent again has the same one.
func (k Key) DeliveryID() kernel.ULID {
	raw, _ := json.Marshal(k) //nolint:errchkjson // two ULIDs, two strings and a number always encode
	sum := sha256.Sum256(raw)
	id := k.EventID
	copy(id[6:], sum[:])
	return id
}

// ErrorTarget is the target of an internal error's own entry in the inbox.
// The entry is made whether or not a policy asks for it; the delivery's rule,
// when it has one, changes the entry's words.
const ErrorTarget = "internal_error"

// State is how far a delivery got.
type State string

// The delivery states. Enqueued is the only one that changes.
const (
	Enqueued  State = "enqueued"
	Delivered State = "delivered"
	Failed    State = "failed"
	Skipped   State = "skipped"
)

// Delivery is one sink target of an event. Policy is the notification
// policy that asked for it and Rule what the policy asked, both absent for
// a delivery no policy caused. State is Enqueued unless Reason says why
// nothing will be sent.
type Delivery struct {
	Key
	Policy    kernel.ULID
	Rule      json.RawMessage
	State     State
	Reason    string
	CreatedAt time.Time
}

// Occurrence is a routed event with the notification policy input built
// from it, which is what the text of its notifications is rendered from.
type Occurrence struct {
	Event outbox.Event
	Input json.RawMessage
}

// Message is one delivery as its sink receives it: Rule is rendered, and
// Text renders the text the sink itself writes when the rule has none,
// with the same templates. Escape, unless nil, is the sink's, for the values
// that templates insert into Rule.
type Message struct {
	Delivery
	Occurrence
	Text   func(ctx context.Context, template string) (string, error)
	Escape func(member, value string) string
}

// Escaper is a Sink some of whose rule is markup, where a value from an event
// must not become any. Escape is value as plain text where the member of the
// rule is markup, such as message or payload.items[0], and value itself
// elsewhere. The markup a policy wrote around a template stays.
type Escaper interface {
	Escape(member, value string) string
}

// Sink sends one kind of delivery. Deliver sends m. When it answers no
// error, the delivery is recorded as delivered. A *Skip records why nothing
// was sent, a queue.Permanent error fails the delivery at once, and any
// other error is retried until the job's last attempt. Its text becomes the
// delivery's reason, so it names the provider's code and message and never
// a credential. The function it answers, unless nil, runs in the transaction
// that records the delivery as delivered or failed, for what the sink must
// remember exactly once.
type Sink interface {
	Name() string
	Deliver(ctx context.Context, m Message) (func(context.Context) error, error)
}

// Skip is a delivery that nothing is wrong with and that has nowhere to go.
type Skip struct{ Reason string }

func (s *Skip) Error() string { return "delivery skipped: " + s.Reason }

// Store records fan-out in the caller's transaction and bounds cleanup.
type Store interface {
	Insert(ctx context.Context, delivery Delivery) (bool, error)
	Prune(ctx context.Context, before time.Time, limit int) (int64, error)
	Purge(ctx context.Context, account kernel.ULID, limit int) (int64, error)
}

// Occurrences keeps the events whose deliveries wait. Its writes join the
// caller's transaction.
type Occurrences interface {
	Store
	// Route records that event is being routed, and answers false when it
	// has been.
	Route(ctx context.Context, event outbox.Event, at time.Time) (bool, error)
	// Keep keeps o and the rules of its deliveries until they are sent.
	Keep(ctx context.Context, o Occurrence, deliveries []Delivery) error
	// Message reads the delivery key names, false when it is gone.
	Message(ctx context.Context, key Key) (Message, bool, error)
	// Settle moves an enqueued delivery to state, and answers false when
	// another worker has.
	Settle(ctx context.Context, key Key, state State, reason string, at time.Time) (bool, error)
}

// Assessment is an account's last worker usage assessment: the day it was
// made on, the concurrency it found and whether that reached the
// threshold.
type Assessment struct {
	Day         time.Time
	Concurrency int64
	Over        bool
}

// Assessments keeps each account's last assessment.
type Assessments interface {
	// Hold locks account's row for the caller's transaction and reads it;
	// the zero Assessment when it has none.
	Hold(ctx context.Context, account kernel.AccountID) (Assessment, error)
	Save(ctx context.Context, account kernel.AccountID, a Assessment) error
}

// Metrics records committed delivery outcomes with bounded attributes.
type Metrics interface {
	Add(ctx context.Context, sink, outcome string, count int64)
	// Took records how long sink took to send one delivery.
	Took(ctx context.Context, sink string, took time.Duration)
}

// ChatError is a refusal by a chat system. Code and Detail are its own
// words, Call what it was asked. Later is set for one that may pass, and
// After is how long the system asked to wait, zero when it did not say.
type ChatError struct {
	System, Call, Code, Detail string
	Later                      bool
	After                      time.Duration
}

func (e *ChatError) Error() string {
	out := e.System + " answered " + e.Code + " to " + e.Call
	if e.Detail != "" {
		out += ": " + e.Detail
	}
	return out
}
