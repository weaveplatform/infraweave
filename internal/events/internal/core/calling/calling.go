package calling

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math/rand/v2"
	"net/http"
	"slices"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/routing"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// Endpoint is a webhook with what a request to it needs. A stack's or
// module's has an Owner in the place of a Slug. Runs is whether an audit
// webhook is sent run state changes.
type Endpoint struct {
	ID             kernel.ULID
	Account        kernel.AccountID
	Space          kernel.ULID
	Slug           string
	Owner          *Owner
	URL            string
	Enabled, Retry bool
	Runs           bool
	Secret         *crypt.Value
	Headers        []webhooks.Header
}

// Owner is the stack or module whose runs call a webhook, as the event names
// it.
type Owner struct {
	internalerror.Component
	Slug string
}

// Header is one header of a request or an answer.
type Header struct {
	Name   string   `json:"name"`
	Values []string `json:"values"`
}

// Exchange is what a request and its answer held besides their bodies.
// Error says why there is no answer.
type Exchange struct {
	Request  []Header `json:"request"`
	Response []Header `json:"response"`
	Error    string   `json:"error,omitempty"`
}

// Attempt is one request to a webhook. Delivery is the ID its receiver was
// given, which every attempt of a delivery shares. Status is 0 without an
// answer. RequestKept and ResponseKept say which bodies are in the object
// store.
type Attempt struct {
	ID, Webhook, Delivery     kernel.ULID
	Account                   kernel.AccountID
	At                        time.Time
	Status                    int
	Exchange                  Exchange
	RequestKept, ResponseKept bool
}

// Store keeps webhooks' endpoints, attempts and failures. Its writes join
// the caller's transaction.
type Store interface {
	// NamedEndpoint is account's named webhook slug, webhooks.ErrNotFound
	// without one.
	NamedEndpoint(ctx context.Context, account kernel.AccountID, slug string) (Endpoint, error)
	// OwnedEndpoint is the webhook id of a stack or module of account,
	// webhooks.ErrNotFound without one.
	OwnedEndpoint(ctx context.Context, account kernel.AccountID, id kernel.ULID) (Endpoint, error)
	// Attempts is how many attempts of delivery were recorded.
	Attempts(ctx context.Context, account kernel.AccountID, delivery kernel.ULID) (int, error)
	RecordAttempt(ctx context.Context, a Attempt) error
	// CountFailure adds a failed delivery to webhook's and answers how many
	// have failed since the last success, 0 when webhook is gone.
	CountFailure(ctx context.Context, account kernel.AccountID, webhook kernel.ULID) (int, error)
	ClearFailures(ctx context.Context, account kernel.AccountID, webhook kernel.ULID) error
	// SwitchOff answers false when webhook is off already.
	SwitchOff(ctx context.Context, account kernel.AccountID, webhook kernel.ULID, at time.Time) (bool, error)
}

// Bodies keeps request and answer bodies; blobs.Objects is one.
type Bodies interface {
	PutSealed(ctx context.Context, store objectstore.Name, key string, r io.Reader, size int64) (objectstore.Object, error)
	Commit(ctx context.Context, store objectstore.Name, key string) error
	Open(ctx context.Context, store objectstore.Name, key string) (io.ReadCloser, error)
	Delete(ctx context.Context, store objectstore.Name, key string) error
}

// Deps are the sink's. Allowed reports whether an account has webhooks.
// SHA1 adds the signature FIPS 140-3 does not allow.
type Deps struct {
	Store     Store
	Bodies    Bodies
	Transport http.RoundTripper
	Policies  policyapi.PolicyIdentities
	Spaces    accessapi.Spaces
	Accounts  accessapi.Accounts
	Stacks    stacksapi.Stacks
	Modules   registryapi.Modules
	Runs      runsapi.CheckFacts
	Events    internalerror.Outbox
	Allowed   func(context.Context, kernel.AccountID) (bool, error)
	Atomic    func(context.Context, func(context.Context) error) error
	SHA1      bool
	Timeout   time.Duration
	MaxBody   int64
	Version   string
	Now       func() time.Time
	Log       *slog.Logger
}

// Service is the webhook sink.
type Service struct{ d Deps }

// New constructs the sink on d. Its clock defaults to the process clock and
// its log to none.
func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	return &Service{d: d}
}

// Name is the sink a webhook rule names.
func (*Service) Name() string { return routing.Webhook }

// The limits of what is kept and tried.
//
// ref: decision 0015 § "HTTP delivery"
const (
	// maxKept is how much of a body is kept, in bytes.
	maxKept = 64 << 10
	// limit is how many failed deliveries in a row switch a webhook off.
	limit = 10
)

// Deliver sends m's request. A failure that may pass is recorded and sent
// again after a wait of its own, which the job's attempts don't count. A
// failure on this side, such as a lost database, is answered as it is, for
// the queue to try again.
func (s *Service) Deliver(ctx context.Context, m port.Message) (func(context.Context) error, error) {
	account := kernel.AccountID{ULID: m.Account}
	allowed, err := s.d.Allowed(ctx, account)
	if err != nil {
		return nil, fmt.Errorf("read the webhooks' entitlement: %w", err)
	}
	if !allowed {
		return nil, &port.Skip{Reason: "The account does not have webhooks."}
	}
	var rule policyapi.WebhookMessage
	var ep Endpoint
	if m.Policy.IsZero() {
		ep, err = s.owned(ctx, account, m)
	} else if rule, err = ruleOf(m); err == nil {
		ep, err = s.endpoint(ctx, account, m, rule)
	}
	if err != nil {
		return nil, err
	}
	if !ep.Enabled {
		return nil, &port.Skip{Reason: "The webhook is switched off."}
	}
	body, err := s.body(ctx, account, m, rule)
	if err != nil {
		return nil, err
	}
	r, err := s.compose(ep, m.DeliveryID(), m.Event.Kind, rule, body)
	if err != nil {
		return nil, err
	}
	made, err := s.d.Store.Attempts(ctx, account, m.DeliveryID())
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	started := s.d.Now()
	out := s.send(ctx, ep, r)
	if out.failure != nil && ctx.Err() != nil {
		return nil, fmt.Errorf("the request was interrupted: %w", ctx.Err())
	}
	attempt := s.keep(ctx, ep, m.DeliveryID(), r, out)
	attempt.At = started
	record := func(ctx context.Context) error { return s.Record(ctx, attempt) }
	switch {
	case out.failure == nil:
		return func(ctx context.Context) error {
			if err := record(ctx); err != nil {
				return err
			}
			return s.d.Store.ClearFailures(ctx, ep.Account, ep.ID) //nolint:wrapcheck // the store names the write
		}, nil
	case ep.Retry && out.retryable && made < len(waits):
		if err := s.d.Atomic(ctx, record); err != nil {
			return nil, err //nolint:wrapcheck // each step names itself
		}
		return nil, queue.Snooze(delay(made+1, out.after, rand.Float64())) //nolint:gosec,wrapcheck // jitter needs no secrecy; queue control classification
	default:
		return func(ctx context.Context) error {
			if err := record(ctx); err != nil {
				return err
			}
			return s.failed(ctx, ep, out.failure)
		}, queue.Permanent(out.failure) //nolint:wrapcheck // queue control classification
	}
}

// failure is why a delivery failed, as its record tells it.
type failure string

func (f failure) Error() string { return string(f) }

// unsent is a delivery that can never be sent, which is no failure of the
// endpoint's.
func unsent(format string, args ...any) error {
	return queue.Permanent(failure(fmt.Sprintf(format, args...))) //nolint:wrapcheck // queue control classification
}

func ruleOf(m port.Message) (policyapi.WebhookMessage, error) {
	var rule policyapi.WebhookMessage
	if err := json.Unmarshal(m.Rule, &rule); err != nil {
		return rule, unsent("decode the webhook rule: %s", err)
	}
	return rule, nil
}

// endpoint is the webhook rule names, which its policy may use when it is
// in the policy's space or one that space inherits from. Another answers as
// one that does not exist.
func (s *Service) endpoint(ctx context.Context, account kernel.AccountID, m port.Message, rule policyapi.WebhookMessage) (Endpoint, error) {
	policies, err := s.d.Policies.Identities(ctx, account, []kernel.ULID{m.Policy})
	if err != nil {
		return Endpoint{}, fmt.Errorf("read the rule's policy: %w", err)
	}
	policy, ok := policies[m.Policy]
	if !ok {
		return Endpoint{}, &port.Skip{Reason: "The notification policy was deleted."}
	}
	tree, err := s.d.Spaces.Tree(ctx, account)
	if err != nil {
		return Endpoint{}, fmt.Errorf("read the policy's space: %w", err)
	}
	ep, err := s.d.Store.NamedEndpoint(ctx, account, rule.EndpointID)
	if err != nil && !errors.Is(err, webhooks.ErrNotFound) {
		return Endpoint{}, err //nolint:wrapcheck // the store names the read
	}
	if err != nil || !slices.Contains(webhooks.Reach(tree, policy.Space), ep.Space) {
		return Endpoint{}, unsent("there is no webhook %q in the policy's space or a space it inherits from", rule.EndpointID)
	}
	return ep, nil
}

// owned is the webhook of the event's stack or module that m targets by its
// ID.
func (s *Service) owned(ctx context.Context, account kernel.AccountID, m port.Message) (Endpoint, error) {
	id, err := kernel.ParseULID(m.Target)
	if err != nil {
		return Endpoint{}, unsent("%q is not the ID of a webhook", m.Target)
	}
	var doc runsapi.Updated
	if err := json.Unmarshal(m.Event.Document, &doc); err != nil {
		return Endpoint{}, unsent("decode the run's change of state: %s", err)
	}
	ep, err := s.d.Store.OwnedEndpoint(ctx, account, id)
	if errors.Is(err, webhooks.ErrNotFound) {
		return Endpoint{}, &port.Skip{Reason: "The webhook was deleted."}
	}
	kind := internalerror.Stack
	if doc.IsModule {
		kind = internalerror.Module
	}
	ep.Space, ep.Owner = routing.Space(m.Event), &Owner{Component: internalerror.Component{Kind: kind, ID: doc.Stack.ULID}, Slug: doc.Stack.ID}
	return ep, err //nolint:wrapcheck // the store names the read
}

// waits are the waits before each further attempt.
//
// ref: decision 0015 § "HTTP delivery"
var waits = []time.Duration{10 * time.Second, time.Minute, 5 * time.Minute}

// delay is the wait after made attempts: after, what the endpoint asked
// for, or its place in the schedule, from 20% less to 20% more as jitter
// goes from 0 to 1.
func delay(made int, after time.Duration, jitter float64) time.Duration {
	if after > 0 {
		return min(after, waits[len(waits)-1])
	}
	return time.Duration(float64(waits[made-1]) * (0.8 + 0.4*jitter))
}

// failed counts a failed delivery and switches the webhook off after the
// last of a row. The report concerns a delivery, so no policy sends it to
// a webhook again.
func (s *Service) failed(ctx context.Context, ep Endpoint, failure error) error {
	n, err := s.d.Store.CountFailure(ctx, ep.Account, ep.ID)
	if err != nil || n < limit {
		return err //nolint:wrapcheck // the store names the write
	}
	off, err := s.d.Store.SwitchOff(ctx, ep.Account, ep.ID, s.d.Now())
	if err != nil || !off {
		return err //nolint:wrapcheck // the store names the write
	}
	doc := internalerror.Document{
		Error: fmt.Sprintf("The webhook %q was switched off.", ep.Slug), Code: "webhook.switched_off", Cause: internalerror.Delivery,
		Message: fmt.Sprintf("Its last %d deliveries failed. The last failure: %s.", limit, failure),
	}
	if o := ep.Owner; o != nil {
		doc.Component, doc.Error = o.Component, fmt.Sprintf("A webhook of the %s %q was switched off.", o.Kind, o.Slug)
	}
	return internalerror.Append(ctx, s.d.Events, internalerror.Report{Account: ep.Account, Space: ep.Space, Document: doc}) //nolint:wrapcheck // names the failure
}

// keep stores the bodies of an attempt, without any of ep's secrets. A body
// that can't be stored is left out: sending again to keep a record would
// repeat a delivery that has been made.
func (s *Service) keep(ctx context.Context, ep Endpoint, delivery kernel.ULID, r request, out outcome) Attempt {
	hide := redactorOf(ep)
	a := Attempt{
		ID: kernel.NewULID(), Webhook: ep.ID, Delivery: delivery, Account: ep.Account, Status: out.status,
		Exchange: Exchange{Request: []Header{}, Response: []Header{}},
	}
	for _, f := range r.fields {
		value := redacted
		if !f.secret {
			value = hide.text(f.value)
		}
		a.Exchange.Request = append(a.Exchange.Request, Header{Name: f.name, Values: []string{value}})
	}
	for _, name := range slices.Sorted(maps.Keys(out.header)) {
		h := Header{Name: hide.text(name)}
		for _, v := range out.header[name] {
			h.Values = append(h.Values, hide.text(v))
		}
		a.Exchange.Response = append(a.Exchange.Response, h)
	}
	if out.status == 0 {
		a.Exchange.Error = out.failure.Error()
	}
	request, response := BodyKeys(a)
	a.RequestKept = s.store(ctx, request, hide.cut(r.body))
	a.ResponseKept = s.store(ctx, response, hide.cut(out.body))
	return a
}

func (s *Service) store(ctx context.Context, key string, body []byte) bool {
	if len(body) == 0 {
		return false
	}
	if _, err := s.d.Bodies.PutSealed(ctx, objectstore.Deliveries, key, bytes.NewReader(body), int64(len(body))); err != nil {
		s.d.Log.WarnContext(ctx, "a webhook delivery's body was not kept", "key", key, "error", err)
		return false
	}
	return true
}

// BodyKeys are the keys of a's request and answer bodies.
//
// ref: decision 0015 § "HTTP delivery"
func BodyKeys(a Attempt) (request, response string) {
	base := a.Account.String() + "/" + a.Webhook.String() + "/" + a.ID.String()
	return base + "/request", base + "/response"
}

// Record keeps a in the log, in the transaction on ctx.
func (s *Service) Record(ctx context.Context, a Attempt) error {
	if err := s.d.Store.RecordAttempt(ctx, a); err != nil {
		return err //nolint:wrapcheck // the store names the write
	}
	request, response := BodyKeys(a)
	for key, kept := range map[string]bool{request: a.RequestKept, response: a.ResponseKept} {
		if !kept {
			continue
		}
		if err := s.d.Bodies.Commit(ctx, objectstore.Deliveries, key); err != nil {
			return fmt.Errorf("keep a webhook delivery's body: %w", err)
		}
	}
	return nil
}
