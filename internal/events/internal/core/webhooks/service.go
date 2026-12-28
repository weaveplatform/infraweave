package webhooks

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// Deps are the service's.
type Deps struct {
	Store   Store
	Spaces  accessapi.Spaces
	Authz   accessapi.Authorizer
	Stacks  stacksapi.Stacks
	Modules registryapi.Modules
	Atomic  func(context.Context, func(context.Context) error) error
	Now     func() time.Time
}

// Service manages webhooks.
type Service struct{ d Deps }

// New constructs the service on d. Its clock defaults to the process clock.
func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Service{d: d}
}

// Get reads account's named webhook slug.
func (s *Service) Get(ctx context.Context, account kernel.AccountID, slug string) (Webhook, error) {
	return s.d.Store.NamedWebhook(ctx, account, slug, NoLock) //nolint:wrapcheck // the store names the read
}

// SpaceOf is the space of account's named webhook slug, which its
// operations are decided on.
func (s *Service) SpaceOf(ctx context.Context, account kernel.AccountID, slug string) (kernel.ULID, error) {
	w, err := s.Get(ctx, account, slug)
	if errors.Is(err, ErrNotFound) {
		return kernel.ULID{}, accessapi.ErrNoSubject
	}
	return w.Space, err
}

// Search reads a page of the named webhooks in the spaces p may read.
func (s *Service) Search(ctx context.Context, p kernel.Principal, in search.Input) (search.Result[Webhook], error) {
	scope, err := s.scope(ctx, p)
	if err != nil {
		return search.Result[Webhook]{}, err
	}
	return s.d.Store.SearchWebhooks(ctx, p.AccountID, in, scope) //nolint:wrapcheck // the store names the read
}

// Suggest lists the values those webhooks hold.
func (s *Service) Suggest(ctx context.Context, p kernel.Principal, in search.SuggestionsInput) (search.Suggestions, error) {
	scope, err := s.scope(ctx, p)
	if err != nil {
		return search.Suggestions{}, err
	}
	return s.d.Store.SuggestWebhooks(ctx, p.AccountID, in, scope) //nolint:wrapcheck // as above
}

func (s *Service) scope(ctx context.Context, p kernel.Principal) (Scope, error) {
	reach, err := s.d.Authz.Reachable(ctx, p, accessapi.ActionSpaceRead)
	if err != nil {
		return Scope{}, err //nolint:wrapcheck // the snapshot's read names itself
	}
	tree, err := s.d.Spaces.Tree(ctx, p.AccountID)
	return Scope{Reachable: reach, Tree: tree}, err //nolint:wrapcheck // the access domain names the read
}

// Count is how many named webhooks account has.
func (s *Service) Count(ctx context.Context, account kernel.AccountID) (int32, error) {
	n, err := s.d.Store.CountNamedWebhooks(ctx, account)
	return int32(min(n, math.MaxInt32)), err //nolint:gosec,wrapcheck // bounded here; the store names the read
}

// ReachableFrom are the named webhooks a policy in space may send to.
func (s *Service) ReachableFrom(ctx context.Context, account kernel.AccountID, space kernel.ULID) ([]Labelled, error) {
	tree, err := s.d.Spaces.Tree(ctx, account)
	if err != nil {
		return nil, err //nolint:wrapcheck // the access domain names the read
	}
	return s.d.Store.WebhooksIn(ctx, account, Reach(tree, space)) //nolint:wrapcheck // the store names the read
}

// Create creates a named webhook for p, whose route has decided that p
// administers the space in names.
func (s *Service) Create(ctx context.Context, p kernel.Principal, in Input) (Webhook, error) {
	if err := check(in); err != nil {
		return Webhook{}, err
	}
	now := s.d.Now()
	w := Webhook{ID: kernel.NewULID(), Account: p.AccountID, Slug: slug(in.Name), Headers: []string{}, CreatedAt: now, UpdatedAt: now, Version: 1}
	err := s.d.Atomic(ctx, func(ctx context.Context) error {
		space, err := s.space(ctx, p, in.Space)
		if err != nil {
			return err
		}
		apply(&w, space, in)
		if err := s.d.Store.CreateWebhook(ctx, w, secret(in.Secret)); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		return s.audit(ctx, p, "create", "CREATE", w, in)
	})
	return w, err
}

// Update replaces the settings of p's account's webhook slug when expect
// accepts its version. The route has decided that p administers its space;
// a move needs that of the other space as well.
func (s *Service) Update(ctx context.Context, p kernel.Principal, slug string, expect kernel.Expect, in Input) (Webhook, error) {
	if err := check(in); err != nil {
		return Webhook{}, err
	}
	return s.changeNamed(ctx, p, slug, expect, func(ctx context.Context, w *Webhook) error {
		space, err := s.space(ctx, p, in.Space)
		if err != nil {
			return err
		}
		if space != w.Space {
			may, err := s.d.Authz.Authorize(ctx, p, accessapi.ActionSpaceAdmin, space)
			if err != nil {
				return err //nolint:wrapcheck // the snapshot's read names itself
			}
			if !may {
				return &Denied{Action: accessapi.ActionSpaceAdmin}
			}
		}
		apply(w, space, in)
		if err := s.d.Store.WriteWebhook(ctx, *w, secret(in.Secret)); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		return s.audit(ctx, p, "update", "UPDATE", *w, in)
	})
}

func (s *Service) changeNamed(ctx context.Context, p kernel.Principal, slug string, expect kernel.Expect, write func(context.Context, *Webhook) error) (Webhook, error) {
	return s.change(ctx, expect, func(ctx context.Context) (Webhook, error) {
		return s.d.Store.NamedWebhook(ctx, p.AccountID, slug, Update) //nolint:wrapcheck // the store names the read
	}, write)
}

// change runs write on the webhook read answers locked, with its next
// version.
func (s *Service) change(ctx context.Context, expect kernel.Expect, read func(context.Context) (Webhook, error), write func(context.Context, *Webhook) error) (Webhook, error) {
	var w Webhook
	err := s.d.Atomic(ctx, func(ctx context.Context) error {
		var err error
		if w, err = read(ctx); err != nil {
			return err
		}
		if err := expect.Check(w.Version); err != nil {
			return err //nolint:wrapcheck // kernel.ErrStale is the answer
		}
		w.Version++
		w.UpdatedAt = s.d.Now()
		return write(ctx, &w)
	})
	return w, err
}

// Delete deletes p's account's webhook slug and answers it as it was.
func (s *Service) Delete(ctx context.Context, p kernel.Principal, slug string, expect kernel.Expect) (Webhook, error) {
	return s.changeNamed(ctx, p, slug, expect, func(ctx context.Context, w *Webhook) error {
		if err := s.d.Store.DeleteWebhook(ctx, w.Account, w.ID); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		return s.audit(ctx, p, "delete", "DELETE", *w, nil)
	})
}

// headerNames is the audit entry's body of a change to secret headers.
type headerNames struct {
	Headers []string `json:"headers"`
}

// SetHeaders adds headers to p's account's webhook slug, or replaces the
// values of those it has.
func (s *Service) SetHeaders(ctx context.Context, p kernel.Principal, slug string, headers []Header) (Webhook, error) {
	if err := checkHeaders(headers); err != nil {
		return Webhook{}, err
	}
	if len(headers) == 0 {
		return s.Get(ctx, p.AccountID, slug)
	}
	return s.changeNamed(ctx, p, slug, kernel.Expect{}, func(ctx context.Context, w *Webhook) error {
		if err := s.d.Store.SetWebhookHeaders(ctx, *w, headers); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		var set headerNames
		for _, h := range headers {
			set.Headers = append(set.Headers, h.Name)
		}
		set.Headers = Labels(set.Headers)
		w.Headers = Labels(append(w.Headers, set.Headers...))
		return s.audit(ctx, p, "set_headers", "UPDATE", *w, set)
	})
}

// DeleteHeaders removes the headers names from p's account's webhook slug.
// When it has none of them nothing changes.
func (s *Service) DeleteHeaders(ctx context.Context, p kernel.Principal, slug string, names []string) (Webhook, error) {
	w, err := s.changeNamed(ctx, p, slug, kernel.Expect{}, func(ctx context.Context, w *Webhook) error {
		removed, err := s.d.Store.DeleteWebhookHeaders(ctx, *w, names)
		if err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		if len(removed) == 0 {
			return errUnchanged
		}
		w.Headers = slices.DeleteFunc(slices.Clone(w.Headers), func(name string) bool { return slices.Contains(removed, name) })
		return s.audit(ctx, p, "delete_headers", "UPDATE", *w, headerNames{Headers: Labels(removed)})
	})
	if errors.Is(err, errUnchanged) {
		return s.Get(ctx, p.AccountID, slug)
	}
	return w, err
}

// errUnchanged rolls back a change that turns out to change nothing.
var errUnchanged = errors.New("nothing changes")

func apply(w *Webhook, space kernel.ULID, in Input) {
	w.Space, w.Name, w.Endpoint = space, strings.TrimSpace(in.Name), in.Endpoint
	w.Enabled, w.Retry, w.Labels = in.Enabled, in.Retry, Labels(in.Labels)
}

// space is the space slug, held in the caller's transaction.
func (s *Service) space(ctx context.Context, p kernel.Principal, slug string) (kernel.ULID, error) {
	id, err := s.d.Spaces.Find(ctx, p.AccountID, slug)
	if errors.Is(err, accessapi.ErrNoSpace) {
		return id, &NoSpace{Slug: slug}
	}
	if err != nil {
		return id, err //nolint:wrapcheck // the access domain names the read
	}
	read, err := s.d.Authz.Authorize(ctx, p, accessapi.ActionSpaceRead, id)
	if err != nil {
		return id, err //nolint:wrapcheck // the snapshot's read names itself
	}
	if !read {
		return id, &NoSpace{Slug: slug}
	}
	if err = s.d.Spaces.Hold(ctx, p.AccountID, id); errors.Is(err, accessapi.ErrNoSpace) {
		return id, &NoSpace{Slug: slug}
	}
	return id, err //nolint:wrapcheck // the access domain names the lock
}

// ResourceType is the audit trail's type of a named webhook.
const ResourceType = "NAMED_WEBHOOKS_INTEGRATION"

// audit records p's change of w. No secret is part of w or body.
func (s *Service) audit(ctx context.Context, p kernel.Principal, verb, event string, w Webhook, body any) error {
	return s.append(ctx, p, "named_webhook."+verb, event, body, kernel.AuditResource{
		Type: ResourceType, ID: w.Slug, Metadata: metadata(map[string]string{"id": w.Slug, "name": w.Name}),
	})
}

func (s *Service) append(ctx context.Context, p kernel.Principal, action, event string, body any, affected kernel.AuditResource) error {
	e := kernel.AuditEntry{AccountID: p.AccountID.ULID, Actor: ActorOf(p), Action: action, EventType: event, AffectedResource: affected}
	if body != nil {
		// Every body is plain fields, so it always encodes.
		e.Body, _ = json.Marshal(body)
	}
	return s.d.Store.Audit(ctx, e) //nolint:wrapcheck // the store names the write
}

// ActorOf is p as the audit trail names who made a change.
func ActorOf(p kernel.Principal) kernel.AuditActor {
	switch {
	case p.Kind == kernel.PrincipalRun:
		return kernel.AuditActor{Username: "infraweave", Run: p.ActorID}
	case p.Login != "":
		return kernel.AuditActor{Username: p.Login}
	}
	return kernel.AuditActor{Username: p.ActorID.String()}
}

// SpaceGuard is the domain's say in deletes and moves of spaces.
type SpaceGuard struct{ s *Service }

// SpaceGuard is the service as an accessapi.SpaceGuard.
func (s *Service) SpaceGuard() SpaceGuard { return SpaceGuard{s} }

// SpaceEntities implements accessapi.SpaceEntities.
func (SpaceGuard) SpaceEntities() string { return "webhooks" }

// SpaceInUse reports whether a webhook lives in space.
func (g SpaceGuard) SpaceInUse(ctx context.Context, account kernel.AccountID, space kernel.ULID) (bool, error) {
	return g.s.d.Store.WebhookInSpace(ctx, account, space) //nolint:wrapcheck // the store names the read
}

// LostOnMove answers none: a policy names webhooks in the text of its
// source, so no stored reference can be cut off.
func (SpaceGuard) LostOnMove(context.Context, accessapi.SpaceMove) ([]accessapi.LostReach, error) {
	return nil, nil
}

var (
	_ accessapi.SpaceGuard    = SpaceGuard{}
	_ accessapi.SpaceEntities = SpaceGuard{}
)
