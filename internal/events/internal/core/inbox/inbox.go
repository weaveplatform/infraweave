package inbox

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	eventsapi "github.com/weaveplatform/infraweave/internal/events/api"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/routing"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// Type is what kind of entity an entry concerns, the API's
// NotificationType.
type Type string

// The types. Account is also that of an entity the API has no type for.
const (
	Account        Type = "ACCOUNT"
	AWSIntegration Type = "AWS_INTEGRATION"
	Module         Type = "MODULE"
	Policy         Type = "POLICY"
	Stack          Type = "STACK"
	WorkerPool     Type = "WORKER_POOL"
)

// Entry is one entry of an account's inbox. Target names what it concerns
// for people and Component by its identity, zero when the event has none.
type Entry struct {
	Account          kernel.AccountID
	ID               kernel.ULID
	Type             Type
	Target           string
	Component        kernel.ULID
	Severity         internalerror.Severity
	Title, Body      string
	GroupingKey      string
	Occurrences      int64
	CreatedAt        time.Time
	LastOccurrenceAt time.Time
	Dismissed        bool
}

// Text is a hash of e's title and body, which the store tells entries of
// one group apart by: a unique index cannot hold a long body.
func (e Entry) Text() []byte { return digest(e.Title, e.Body) }

func digest(parts ...string) []byte {
	// An array's encoding keeps ("ab", "c") apart from ("a", "bc").
	raw, _ := json.Marshal(parts) //nolint:errchkjson // strings always encode
	sum := sha256.Sum256(raw)
	return sum[:]
}

// Fields are the fields a search of the inbox filters and orders by.
var Fields = []search.Field{
	{Name: "title", Type: search.String, Orderable: true},
	{Name: "body", Type: search.String},
	{Name: "target", Type: search.String, Orderable: true},
	{Name: "groupingKey", Type: search.String},
	{Name: "severity", Type: search.Enum, Values: []string{string(internalerror.Error), string(internalerror.Info), string(internalerror.Warning)}},
	{Name: "type", Type: search.Enum, Values: []string{
		string(Account), string(AWSIntegration), string(Module), string(Policy), string(Stack), string(WorkerPool),
	}},
	{Name: "dismissed", Type: search.Boolean},
	{Name: "timestamp", Type: search.Time, Orderable: true},
	{Name: "lastOccurrenceAt", Type: search.Time, Orderable: true},
}

// Which names open entries to dismiss: those of IDs, or those of Group
// when IDs is nil.
type Which struct {
	IDs   []kernel.ULID
	Group string
}

// Store keeps entries. Its writes join the caller's transaction.
type Store interface {
	// Record adds an occurrence to the open entry with e's target, grouping
	// key and text, or inserts e, and answers the entry as it then is.
	Record(ctx context.Context, e Entry) (Entry, error)
	SearchInbox(ctx context.Context, account kernel.AccountID, in search.Input) (search.Result[Entry], error)
	SuggestInbox(ctx context.Context, account kernel.AccountID, in search.SuggestionsInput) (search.Suggestions, error)
	CountOpen(ctx context.Context, account kernel.AccountID) (int64, error)
	// CountOf counts the open entries that concern each of components.
	CountOf(ctx context.Context, account kernel.AccountID, components []kernel.ULID) (map[kernel.ULID]int64, error)
	Dismiss(ctx context.Context, account kernel.AccountID, which Which) ([]Entry, error)
	DismissAll(ctx context.Context, account kernel.AccountID) (int64, error)
	Audit(ctx context.Context, e kernel.AuditEntry) error
	PruneInbox(ctx context.Context, before time.Time, limit int) (int64, error)
}

// Deps are the inbox's. Admin reports whether a principal administers its
// account.
type Deps struct {
	Store     Store
	Events    internalerror.Outbox
	Accounts  accessapi.Accounts
	Stacks    stacksapi.Stacks
	Modules   registryapi.Modules
	Admin     func(context.Context, kernel.Principal) (bool, error)
	Atomic    func(context.Context, func(context.Context) error) error
	Retention time.Duration
	Now       func() time.Time
}

// Service is the inbox.
type Service struct{ d Deps }

// New constructs the inbox on d. Its clock defaults to the process clock.
func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Service{d: d}
}

// Name is the sink an inbox rule names.
func (*Service) Name() string { return routing.Inbox }

// Deliver describes m as an entry, which the function it answers records.
func (s *Service) Deliver(ctx context.Context, m port.Message) (func(context.Context) error, error) {
	e, err := s.entry(ctx, m)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) error { return s.record(ctx, e, m.Event.Space) }, nil
}

func (s *Service) record(ctx context.Context, e Entry, space string) error {
	e, err := s.d.Store.Record(ctx, e)
	if err != nil {
		return err //nolint:wrapcheck // the store names the write
	}
	document, err := json.Marshal(eventsapi.NotificationCreated{
		ID: e.ID.String(), Type: string(e.Type), Target: e.Target, Severity: string(e.Severity), Title: e.Title,
		GroupingKey: e.GroupingKey, OccurrencesCount: e.Occurrences, LastOccurrenceAt: e.LastOccurrenceAt.UnixNano(),
	})
	if err != nil {
		return fmt.Errorf("encode a notification's event: %w", err)
	}
	if _, err := s.d.Events.Append(ctx, outbox.Event{
		Account: e.Account.ULID, Kind: eventsapi.NotificationCreatedKind, SchemaVersion: eventsapi.NotificationCreatedVersion,
		Space: space, Subject: outbox.Subject{Kind: "notification", ID: e.ID.String()}, Sequence: e.Occurrences, Document: document,
	}); err != nil {
		return fmt.Errorf("raise a notification's event: %w", err)
	}
	return nil
}

// Search reads a page of account's entries.
func (s *Service) Search(ctx context.Context, account kernel.AccountID, in search.Input) (search.Result[Entry], error) {
	return s.d.Store.SearchInbox(ctx, account, in) //nolint:wrapcheck // the store names the read
}

// Suggest lists the values account's entries hold.
func (s *Service) Suggest(ctx context.Context, account kernel.AccountID, in search.SuggestionsInput) (search.Suggestions, error) {
	return s.d.Store.SuggestInbox(ctx, account, in) //nolint:wrapcheck // as above
}

// Count is how many of account's entries are open.
func (s *Service) Count(ctx context.Context, account kernel.AccountID) (int32, error) {
	n, err := s.d.Store.CountOpen(ctx, account)
	return count(n), err //nolint:wrapcheck // as above
}

// Counts is how many open entries concern each of components, none for a
// principal that may not read the inbox.
//
// ref: decision 0007
func (s *Service) Counts(ctx context.Context, p kernel.Principal, components []kernel.ULID) (map[kernel.ULID]int32, error) {
	if len(components) == 0 {
		return map[kernel.ULID]int32{}, nil
	}
	admin, err := s.d.Admin(ctx, p)
	if err != nil || !admin {
		return nil, err
	}
	counted, err := s.d.Store.CountOf(ctx, p.AccountID, components)
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	out := make(map[kernel.ULID]int32, len(counted))
	for id, n := range counted {
		out[id] = count(n)
	}
	return out, nil
}

// count is n as the API's int32 carries it.
func count(n int64) int32 { return int32(min(n, math.MaxInt32)) } //nolint:gosec // bounded here

// Dismiss closes the entries ids name for p and answers those it closed. An
// ID that names no open entry of p's account is left out.
func (s *Service) Dismiss(ctx context.Context, p kernel.Principal, ids []string) ([]Entry, error) {
	which := Which{IDs: []kernel.ULID{}}
	for _, text := range ids {
		if id, err := kernel.ParseULID(text); err == nil {
			which.IDs = append(which.IDs, id)
		}
	}
	if len(which.IDs) == 0 {
		return nil, nil
	}
	return s.dismiss(ctx, p, which, func(ctx context.Context, closed []Entry) error {
		for _, e := range closed {
			if err := s.audit(ctx, p, "dismiss", e.ID.String()); err != nil {
				return err
			}
		}
		return nil
	})
}

// DismissGroup closes the open entries of the group key for p and answers
// them.
func (s *Service) DismissGroup(ctx context.Context, p kernel.Principal, key string) ([]Entry, error) {
	return s.dismiss(ctx, p, Which{Group: key}, func(ctx context.Context, closed []Entry) error {
		if len(closed) == 0 {
			return nil
		}
		return s.audit(ctx, p, "dismiss_group", key)
	})
}

func (s *Service) dismiss(ctx context.Context, p kernel.Principal, which Which, audit func(context.Context, []Entry) error) ([]Entry, error) {
	var closed []Entry
	err := s.d.Atomic(ctx, func(ctx context.Context) error {
		var err error
		if closed, err = s.d.Store.Dismiss(ctx, p.AccountID, which); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		return audit(ctx, closed)
	})
	return closed, err
}

// DismissAll closes every open entry of p's account and answers how many
// there were.
func (s *Service) DismissAll(ctx context.Context, p kernel.Principal) (int32, error) {
	var closed int64
	err := s.d.Atomic(ctx, func(ctx context.Context) error {
		var err error
		if closed, err = s.d.Store.DismissAll(ctx, p.AccountID); err != nil || closed == 0 {
			return err //nolint:wrapcheck // as above
		}
		return s.audit(ctx, p, "dismiss_all", p.AccountID.String())
	})
	return count(closed), err
}

// audit records that p dismissed what resource names.
//
// ref: decision 0015 § "Audit trail"
func (s *Service) audit(ctx context.Context, p kernel.Principal, verb, resource string) error {
	//nolint:wrapcheck // the store names the write
	return s.d.Store.Audit(ctx, kernel.AuditEntry{
		AccountID: p.AccountID.ULID, Actor: actorOf(p), Action: "notification." + verb, EventType: "UPDATE",
		AffectedResource: kernel.AuditResource{Type: "NOTIFICATION", ID: resource},
	})
}

func actorOf(p kernel.Principal) kernel.AuditActor {
	switch {
	case p.Kind == kernel.PrincipalRun:
		return kernel.AuditActor{Username: "infraweave", Run: p.ActorID}
	case p.Login != "":
		return kernel.AuditActor{Username: p.Login}
	}
	return kernel.AuditActor{Username: p.ActorID.String()}
}

// Batch bounds one statement of Prune.
const Batch = 1000

// Prune removes the entries of every account whose last occurrence is
// older than the retention, dismissed or not.
func (s *Service) Prune(ctx context.Context) error {
	before := s.d.Now().Add(-s.d.Retention)
	for {
		n, err := s.d.Store.PruneInbox(ctx, before, Batch)
		if err != nil || n < Batch {
			return err //nolint:wrapcheck // the store names the cleanup
		}
	}
}

var _ port.Sink = (*Service)(nil)
