package routing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	eventsapi "github.com/weaveplatform/infraweave/internal/events/api"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/expr"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	vcsapi "github.com/weaveplatform/infraweave/internal/vcs/api"
)

// Consumer is the router's stable outbox name. It is not the commit
// checks' consumer, so that neither retries because the other failed.
const Consumer = "events.notifications"

// The sinks a notification policy's rules name.
const (
	Inbox       = "inbox"
	Slack       = "slack"
	Teams       = "teams"
	Webhook     = "webhook"
	PullRequest = "pull_request"
)

// NoPullRequest is the reason of a delivery to a pull request nobody finds.
const NoPullRequest = "The run's repository has no open pull request that the rule names."

// NoSink is the reason of a delivery whose sink is not running.
const NoSink = "This installation does not send notifications to this destination."

// Kinds are the kinds a notification policy reads.
func Kinds() []string {
	return []string{runsapi.UpdatedKind, registryapi.VersionUpdatedKind, internalerror.Kind, eventsapi.WorkerUsageKind}
}

// Deps are the router's. Allowed reports whether an account has
// notification policies and Hooked whether it has webhooks. Webhooks answers
// the named webhooks a policy in a space may send to, and Owned the enabled
// webhooks of a stack or module. PullRequests finds open pull requests in the
// repository of a stack or module. Enqueue enqueues a delivery's job in the
// transaction on its context. Chats answers, for each chat sink, the channels
// that show each change of a run.
type Deps struct {
	Store        port.Occurrences
	Evaluator    policyapi.Evaluator
	Inputs       policyapi.NotificationInputBuilder
	Runs         policyapi.EventRuns
	Accounts     accessapi.Accounts
	Webhooks     func(ctx context.Context, account kernel.AccountID, space kernel.ULID) ([]webhooks.Labelled, error)
	Allowed      func(context.Context, kernel.AccountID) (bool, error)
	Hooked       func(context.Context, kernel.AccountID) (bool, error)
	Owned        func(ctx context.Context, account kernel.AccountID, owner kernel.ULID) ([]kernel.ULID, error)
	Chats        map[string]Follow
	Modules      registryapi.Modules
	PullRequests func(ctx context.Context, account kernel.AccountID, match vcsapi.PullRequestMatch) ([]kernel.ULID, error)
	Sinks        []string
	Enqueue      func(context.Context, port.Key) error
	Atomic       func(context.Context, func(context.Context) error) error
	Complete     func(context.Context, queue.Job) error
	Metrics      port.Metrics
	Public       string
	Now          func() time.Time
}

// Follow answers the channels of account that show run, or that are subscribed
// to owner, the stack or module it belongs to.
type Follow func(ctx context.Context, account kernel.AccountID, owner, run kernel.ULID) ([]string, error)

// Service routes events.
type Service struct{ d Deps }

// New constructs the router on d. Its clock defaults to the process clock.
func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Service{d: d}
}

// Consume routes one event. A second fan-out of it finds it routed and
// evaluates nothing, so its policies leave one receipt each.
func (s *Service) Consume(ctx context.Context, event outbox.Event, job queue.Job) error {
	facts, err := s.facts(event)
	if err != nil {
		return queue.Permanent(fmt.Errorf("%s %s: %w", event.Kind, event.ID, err)) //nolint:wrapcheck // no retry can decode it
	}
	allowed := false
	if !facts.inboxOnly {
		if allowed, err = s.d.Allowed(ctx, kernel.AccountID{ULID: event.Account}); err != nil {
			return fmt.Errorf("read the notification policies' entitlement: %w", err)
		}
	}
	hooked := false
	if facts.changed() {
		if hooked, err = s.d.Hooked(ctx, kernel.AccountID{ULID: event.Account}); err != nil {
			return fmt.Errorf("read the webhooks' entitlement: %w", err)
		}
	}
	return s.d.Atomic(ctx, func(ctx context.Context) error {
		first, err := s.d.Store.Route(ctx, event, s.d.Now())
		if err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		if first {
			if err := s.route(ctx, event, facts, allowed, hooked); err != nil {
				return err
			}
		}
		if err := s.d.Complete(ctx, job); err != nil {
			return fmt.Errorf("complete the event's routing: %w", err)
		}
		return nil
	})
}

func (s *Service) route(ctx context.Context, event outbox.Event, facts facts, allowed, hooked bool) error {
	input := &lazyInput{service: s, event: event, facts: facts}
	var deliveries []port.Delivery
	if event.Kind == internalerror.Kind {
		deliveries = append(deliveries, port.Delivery{Key: port.Key{Sink: Inbox, Target: port.ErrorTarget}})
	}
	if allowed {
		rules, err := s.evaluate(ctx, event, facts, input)
		if err != nil {
			return err
		}
		deliveries = change(deliveries, rules)
	}
	if hooked {
		own, err := s.owned(ctx, event, facts)
		if err != nil {
			return err
		}
		deliveries = append(deliveries, own...)
	}
	if facts.changed() {
		shown, err := s.followed(ctx, event, facts, deliveries)
		if err != nil {
			return err
		}
		deliveries = append(deliveries, shown...)
	}
	if len(deliveries) == 0 {
		return nil
	}
	document, err := input.build(ctx)
	if errors.Is(err, policyapi.ErrNoEventRun) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("build the event's policy input: %w", err)
	}
	if err := s.d.Store.Keep(ctx, port.Occurrence{Event: event, Input: document}, deliveries); err != nil {
		return err //nolint:wrapcheck // the store names the write
	}
	for _, d := range deliveries {
		d.Account, d.EventID, d.CreatedAt, d.State = event.Account, event.ID, s.d.Now(), port.Enqueued
		if !slices.Contains(s.d.Sinks, d.Sink) {
			d.Reason = NoSink
		}
		if d.Reason != "" {
			d.State = port.Skipped
		}
		inserted, err := s.d.Store.Insert(ctx, d)
		if err != nil {
			return fmt.Errorf("record a notification: %w", err)
		}
		switch {
		case !inserted:
		case d.State == port.Skipped:
			tx.AfterCommit(ctx, func(ctx context.Context) { s.d.Metrics.Add(ctx, d.Sink, string(port.Skipped), 1) })
		default:
			if err := s.d.Enqueue(ctx, d.Key); err != nil {
				return fmt.Errorf("enqueue a notification: %w", err)
			}
		}
	}
	return nil
}

// owned is one delivery to each enabled webhook of the stack or module whose
// run changed.
func (s *Service) owned(ctx context.Context, event outbox.Event, facts facts) ([]port.Delivery, error) {
	ids, err := s.d.Owned(ctx, kernel.AccountID{ULID: event.Account}, facts.updated.Stack.ULID)
	if err != nil {
		return nil, fmt.Errorf("list the webhooks of the run's stack: %w", err)
	}
	out := make([]port.Delivery, 0, len(ids))
	for _, id := range ids {
		out = append(out, port.Delivery{Key: port.Key{Sink: Webhook, Target: id.String()}})
	}
	return out, nil
}

// followed is one delivery to each channel that shows the run or is subscribed
// to its stack, except a channel a policy in rules shows the run in: that
// policy's mentions must be in the first message, since a later edit calls
// nobody.
func (s *Service) followed(ctx context.Context, event outbox.Event, facts facts, rules []port.Delivery) ([]port.Delivery, error) {
	var out []port.Delivery
	for _, sink := range slices.Sorted(maps.Keys(s.d.Chats)) {
		channels, err := s.d.Chats[sink](ctx, kernel.AccountID{ULID: event.Account}, facts.updated.Stack.ULID, facts.updated.Run.ID)
		if err != nil {
			return nil, fmt.Errorf("list the channels that follow the run: %w", err)
		}
		for _, channel := range channels {
			if !slices.ContainsFunc(rules, func(d port.Delivery) bool { return d.Sink == sink && shows(d, channel) }) {
				out = append(out, port.Delivery{Key: port.Key{Sink: sink, Target: "run/" + channel}})
			}
		}
	}
	return out, nil
}

// shows reports whether d, a policy's, puts the run's own message in channel.
func shows(d port.Delivery, channel string) bool {
	var rule struct {
		Message string `json:"message"`
	}
	_, target, _ := strings.Cut(d.Target, "/")
	return target == channel && json.Unmarshal(d.Rule, &rule) == nil && strings.TrimSpace(rule.Message) == ""
}

// change is own, an internal error's own entry when there is one, and rules.
// The first inbox rule changes the entry's words and adds no entry. Each
// other rule is a delivery of its own.
//
// ref: decision 0015 § "Inbox"
func change(own, rules []port.Delivery) []port.Delivery {
	first := slices.IndexFunc(rules, func(d port.Delivery) bool { return d.Sink == Inbox })
	if len(own) == 1 && first >= 0 {
		own[0].Policy, own[0].Rule = rules[first].Policy, rules[first].Rule
		rules = slices.Delete(rules, first, first+1)
	}
	return append(own, rules...)
}

// evaluate answers the rules of the policies in the event's space and the
// spaces it inherits from. A space that is gone has no policies, except
// that an internal error then concerns the account.
func (s *Service) evaluate(ctx context.Context, event outbox.Event, facts facts, input *lazyInput) ([]port.Delivery, error) {
	account := kernel.AccountID{ULID: event.Account}
	request := policyapi.EvaluationRequest{
		Account: account, Type: policyapi.Notification, Run: facts.run, BuildInput: input.build,
		Target: policyapi.Target{Kind: policyapi.SpaceTarget, ID: Space(event)},
	}
	out, err := s.d.Evaluator.Evaluate(ctx, request)
	if errors.Is(err, accessapi.ErrNoSpace) && event.Kind == internalerror.Kind && request.Target.ID != event.Account {
		request.Target.ID = event.Account
		out, err = s.d.Evaluator.Evaluate(ctx, request)
	}
	if errors.Is(err, accessapi.ErrNoSpace) || errors.Is(err, policyapi.ErrNoEventRun) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("evaluate the notification policies: %w", err)
	}
	if out.Notification == nil {
		return nil, nil
	}
	document, err := input.build(ctx)
	if err != nil {
		return nil, fmt.Errorf("build the event's policy input: %w", err)
	}
	_, literals, err := expr.Literal(document)
	if err != nil {
		return nil, nil //nolint:nilerr // every policy has failed on this input
	}
	own, err := rules(*out.Notification, literals)
	if err != nil {
		return nil, err
	}
	comments, err := s.pullRequests(ctx, account, facts, out.Notification.PullRequest, literals)
	return append(own, comments...), err
}

// pullRequests is one delivery for each pull request a rule names. They are
// looked for only in the repository of the event's own stack or module, so a
// policy can't comment anywhere else.
func (s *Service) pullRequests(ctx context.Context, account kernel.AccountID, facts facts, rules []policyapi.PullRequestMessage, literals expr.Literals) ([]port.Delivery, error) {
	if len(rules) == 0 {
		return nil, nil
	}
	match, err := s.repository(ctx, account, facts)
	if err != nil {
		return nil, fmt.Errorf("find the repository of an event: %w", err)
	}
	var out []port.Delivery
	for _, r := range rules {
		d, err := delivery(PullRequest, r.RuleOf, "", r)
		if err != nil {
			return nil, err
		}
		match.ID, match.Commit, match.Branch = r.ID, text(literals, r.Commit), text(literals, r.Branch)
		var found []kernel.ULID
		if !match.Owner.IsZero() {
			if found, err = s.d.PullRequests(ctx, account, match); err != nil {
				return nil, fmt.Errorf("find the pull requests of a rule: %w", err)
			}
		}
		if len(found) == 0 {
			d.Reason = NoPullRequest
			out = append(out, d)
		}
		for _, id := range found {
			one := d
			one.Target += "/" + id.String()
			out = append(out, one)
		}
	}
	return out, nil
}

// text is what p's text says, without the marks of the event's own.
func text(literals expr.Literals, p *string) string {
	if p == nil {
		return ""
	}
	return literals.Restore(*p)
}

// Space is where the policies that read event are looked for: its own
// space, or the account's top space when it names none.
//
// ref: decision 0015 § "One event model"
func Space(event outbox.Event) kernel.ULID {
	if event.Kind == eventsapi.WorkerUsageKind {
		return event.Account
	}
	space, err := kernel.ParseULID(event.Space)
	if err != nil || space.IsZero() {
		return event.Account
	}
	return space
}

// delivery is one route's. Its target names the policy, because two policies
// may ask for the same destination, and the destination. The rule keeps the
// marks of the event's text for the rendering.
func delivery(sink string, of policyapi.RuleOf, destination string, rule any) (port.Delivery, error) {
	raw, err := json.Marshal(rule)
	if err != nil {
		return port.Delivery{}, fmt.Errorf("encode a %s rule: %w", sink, err)
	}
	target := of.Policy.String()
	if destination != "" {
		target += "/" + destination
	}
	return port.Delivery{Key: port.Key{Sink: sink, Target: target, RuleIndex: of.Index}, Policy: of.Policy, Rule: raw}, nil
}

// rules is one delivery for each route that names its own destination.
func rules(n policyapi.NotificationDecision, literals expr.Literals) ([]port.Delivery, error) {
	var out []port.Delivery
	add := func(sink string, of policyapi.RuleOf, destination string, rule any) error {
		d, err := delivery(sink, of, literals.Restore(destination), rule)
		out = append(out, d)
		return err
	}
	for _, r := range n.Inbox {
		if err := add(Inbox, r.RuleOf, "", r); err != nil {
			return nil, err
		}
	}
	for _, r := range n.Slack {
		if err := add(Slack, r.RuleOf, r.ChannelID, r); err != nil {
			return nil, err
		}
	}
	for _, r := range n.Teams {
		if err := add(Teams, r.RuleOf, r.ChannelID, r); err != nil {
			return nil, err
		}
	}
	for _, r := range n.Webhook {
		if err := add(Webhook, r.RuleOf, r.EndpointID, r); err != nil {
			return nil, err
		}
	}
	return out, nil
}
