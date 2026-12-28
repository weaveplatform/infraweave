package routing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	eventsapi "github.com/weaveplatform/infraweave/internal/events/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	vcsapi "github.com/weaveplatform/infraweave/internal/vcs/api"
)

var errKind = errors.New("no notification policy reads this kind")

// facts is what an event's own document says.
type facts struct {
	updated   *runsapi.Updated
	failure   *internalerror.Document
	document  json.RawMessage
	run       *kernel.ULID
	inboxOnly bool
	// module is the slug of the module whose version the event is about.
	module string
}

// changed reports whether a run entered another state, which a timer that ran
// out does not mean.
func (f facts) changed() bool { return f.updated != nil && f.updated.Timer == "" }

func (*Service) facts(event outbox.Event) (facts, error) {
	out := facts{document: event.Document}
	switch event.Kind {
	case runsapi.UpdatedKind:
		if err := json.Unmarshal(event.Document, &out.updated); err != nil {
			return facts{}, fmt.Errorf("decode: %w", err)
		}
		out.run = &out.updated.Run.ID
	case internalerror.Kind:
		if err := json.Unmarshal(event.Document, &out.failure); err != nil {
			return facts{}, fmt.Errorf("decode: %w", err)
		}
		out.inboxOnly, out.run = out.failure.Cause.InboxOnly(), out.failure.Run
	case registryapi.VersionUpdatedKind:
		var version registryapi.VersionUpdated
		if err := json.Unmarshal(event.Document, &version); err != nil {
			return facts{}, fmt.Errorf("decode: %w", err)
		}
		out.module = version.Module.ID
	case eventsapi.WorkerUsageKind:
	default:
		return facts{}, errKind
	}
	return out, nil
}

// repository names the stack or module whose repository the event is about,
// none for one that concerns neither.
func (s *Service) repository(ctx context.Context, account kernel.AccountID, f facts) (vcsapi.PullRequestMatch, error) {
	switch {
	case f.module != "":
		m, err := s.d.Modules.BySlug(ctx, account, f.module)
		if errors.Is(err, registryapi.ErrNotFound) {
			return vcsapi.PullRequestMatch{}, nil
		}
		return vcsapi.PullRequestMatch{Owner: m.ID, Module: true}, err //nolint:wrapcheck // the caller names what it is for
	case f.updated != nil:
		return vcsapi.PullRequestMatch{Owner: f.updated.Stack.ULID, Module: f.updated.IsModule}, nil
	case f.failure != nil && (f.failure.Component.Kind == internalerror.Stack || f.failure.Component.Kind == internalerror.Module):
		return vcsapi.PullRequestMatch{Owner: f.failure.Component.ID, Module: f.failure.Component.Kind == internalerror.Module}, nil
	}
	return vcsapi.PullRequestMatch{}, nil
}

// lazyInput builds an event's policy input at most once: the evaluator
// asks for it only when a policy applies, and the deliveries keep the same
// one. Evaluate asks again when it runs again.
type lazyInput struct {
	service  *Service
	event    outbox.Event
	facts    facts
	document json.RawMessage
}

func (l *lazyInput) build(ctx context.Context) (json.RawMessage, error) {
	if l.document != nil {
		return l.document, nil
	}
	in, err := l.service.input(ctx, l.event, l.facts)
	if err != nil {
		return nil, err
	}
	l.document, err = l.service.d.Inputs.BuildNotificationInput(ctx, in)
	return l.document, err //nolint:wrapcheck // the contract's owner names the refusal
}

// input adds to the event's own facts what other domains own.
func (s *Service) input(ctx context.Context, event outbox.Event, f facts) (policyapi.NotificationFacts, error) {
	account := kernel.AccountID{ULID: event.Account}
	name, err := s.d.Accounts.Slug(ctx, account)
	if err != nil {
		return policyapi.NotificationFacts{}, fmt.Errorf("name the account: %w", err)
	}
	hooks, err := s.d.Webhooks(ctx, account, Space(event))
	if err != nil {
		return policyapi.NotificationFacts{}, fmt.Errorf("list the webhooks the event reaches: %w", err)
	}
	out := policyapi.NotificationFacts{AccountName: name}
	for _, h := range hooks {
		out.Webhooks = append(out.Webhooks, policyapi.WebhookFacts{ID: h.Slug, Labels: h.Labels})
	}
	switch event.Kind {
	case runsapi.UpdatedKind:
		out.Run, err = s.runUpdated(ctx, account, event.Sequence, *f.updated)
	case internalerror.Kind:
		out.InternalError = &policyapi.InternalErrorFacts{Error: f.failure.Error, Message: f.failure.Message, Severity: string(f.failure.Severity)}
	case registryapi.VersionUpdatedKind:
		out.ModuleVersion = f.document
	default:
		out.WorkerUsage = f.document
	}
	return out, err
}

// runUpdated is the run as the event's document has it, completed by the
// runs domain. The document's flags and receipts are those of the moment it
// was written; the runs domain only has today's.
func (s *Service) runUpdated(ctx context.Context, account kernel.AccountID, sequence int64, doc runsapi.Updated) (*policyapi.RunUpdatedFacts, error) {
	out, err := s.d.Runs.RunAt(ctx, account, doc.Run.ID, sequence)
	if err != nil {
		return nil, fmt.Errorf("read the event's run: %w", err)
	}
	out.Subject.Run.State = doc.State
	out.Subject.Run.UpdatedAt = time.Unix(0, doc.Run.UpdatedAt).UTC()
	flags := append([]string{}, doc.Run.Flags...)
	out.Subject.Run.Flags = policyapi.Fact[[]string]{Known: true, Value: &flags}
	if doc.Note != nil {
		out.Note = *doc.Note
	}
	if doc.Username != nil {
		out.Username = *doc.Username
	}
	for _, r := range doc.PolicyReceipts {
		out.Receipts = append(out.Receipts, policyapi.ReceiptFacts(r))
	}
	if p := doc.PlanPolicyDecision; p != nil {
		out.Plan = &policyapi.PlanDecision{Deny: p.Deny, Warn: p.Warn, Info: p.Info}
	}
	out.URL = RunURL(s.d.Public, doc)
	return &out, nil
}

// RunURL is the console's page of the run doc is about.
func RunURL(public string, doc runsapi.Updated) string {
	owner := "stack"
	if doc.IsModule {
		owner = "module"
	}
	return strings.TrimSuffix(public, "/") + "/" + owner + "/" + url.PathEscape(doc.Stack.ID) + "/run/" + doc.Run.ID.String()
}
