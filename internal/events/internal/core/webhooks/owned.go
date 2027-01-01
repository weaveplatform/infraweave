package webhooks

import (
	"context"
	"encoding/json"
	"errors"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// Owner is the stack or module whose runs call a webhook. Slug is empty on
// a webhook that was read by its owner's ID.
type Owner struct {
	ID     kernel.ULID
	Slug   string
	Module bool
}

// OwnedInput is what a caller sets on a stack's or module's webhook. A
// Secret that is nil or empty keeps the one stored, as Input's does.
type OwnedInput struct {
	Endpoint string  `json:"endpoint"`
	Enabled  bool    `json:"enabled"`
	Retry    bool    `json:"retryOnFailure"`
	Secret   *string `json:"-"`
}

// EndpointTaken refuses an endpoint the stack or module already calls.
const EndpointTaken = "webhook integration with this endpoint already exists for this stack/module"

// owner is account's stack or module slug, which share their slugs.
func (s *Service) owner(ctx context.Context, account kernel.AccountID, slug string) (Owner, error) {
	stack, err := s.d.Stacks.BySlug(ctx, account, slug)
	if err == nil {
		return Owner{ID: stack.ID, Slug: slug}, nil
	}
	if !errors.Is(err, stacksapi.ErrNotFound) {
		return Owner{}, err //nolint:wrapcheck // the stacks domain names the read
	}
	module, err := s.d.Modules.BySlug(ctx, account, slug)
	if errors.Is(err, registryapi.ErrNotFound) {
		return Owner{}, accessapi.ErrNoSubject
	}
	return Owner{ID: module.ID, Slug: slug, Module: true}, err //nolint:wrapcheck // the registry names the read
}

// hold keeps o until the transaction ends, so that a delete of it sees the
// webhook about to be written.
func (s *Service) hold(ctx context.Context, account kernel.AccountID, o Owner) error {
	hold, missing := s.d.Stacks.Hold, stacksapi.ErrNotFound
	if o.Module {
		hold, missing = s.d.Modules.Hold, registryapi.ErrNotFound
	}
	err := hold(ctx, account, o.ID)
	if errors.Is(err, missing) {
		return accessapi.ErrNoSubject
	}
	return err //nolint:wrapcheck // the owner's domain names the lock
}

// GetOwned reads the webhook id of account's stack or module slug.
func (s *Service) GetOwned(ctx context.Context, account kernel.AccountID, slug, id string) (Webhook, error) {
	o, err := s.owner(ctx, account, slug)
	if err != nil {
		return Webhook{}, err
	}
	return s.owned(ctx, account, o, id, NoLock)
}

func (s *Service) owned(ctx context.Context, account kernel.AccountID, o Owner, id string, lock Lock) (Webhook, error) {
	parsed, err := kernel.ParseULID(id)
	if err != nil {
		return Webhook{}, ErrNotFound
	}
	w, err := s.d.Store.OwnedWebhook(ctx, account, o.ID, parsed, lock)
	w.Owner = o
	return w, err //nolint:wrapcheck // the store names the read
}

// Owned are the webhooks of owners, stacks and modules of account, by their
// owner and then by age.
func (s *Service) Owned(ctx context.Context, account kernel.AccountID, owners []kernel.ULID) (map[kernel.ULID][]Webhook, error) {
	all, err := s.d.Store.OwnedWebhooks(ctx, account, owners)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	out := make(map[kernel.ULID][]Webhook, len(owners))
	for _, w := range all {
		out[w.Owner.ID] = append(out[w.Owner.ID], w)
	}
	return out, nil
}

// CreateOwned adds a webhook to p's account's stack or module slug, which
// the route has decided p administers.
func (s *Service) CreateOwned(ctx context.Context, p kernel.Principal, slug string, in OwnedInput) (Webhook, error) {
	if err := refuse(checkSending(in.Endpoint, in.Secret)); err != nil {
		return Webhook{}, err
	}
	o, err := s.owner(ctx, p.AccountID, slug)
	if err != nil {
		return Webhook{}, err
	}
	now := s.d.Now()
	w := Webhook{
		ID: kernel.NewULID(), Account: p.AccountID, Owner: o, Endpoint: in.Endpoint, Enabled: in.Enabled, Retry: in.Retry,
		Labels: []string{}, Headers: []string{}, CreatedAt: now, UpdatedAt: now, Version: 1,
	}
	err = s.d.Atomic(ctx, func(ctx context.Context) error {
		if err := s.hold(ctx, p.AccountID, o); err != nil {
			return err
		}
		if err := s.d.Store.CreateWebhook(ctx, w, secret(in.Secret)); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		return s.auditOwned(ctx, p, audit.WebhookCreate, "CREATE", w, in)
	})
	return w, err
}

// UpdateOwned replaces the settings of the webhook id of p's account's
// stack or module slug when expect accepts its version.
func (s *Service) UpdateOwned(ctx context.Context, p kernel.Principal, slug, id string, expect kernel.Expect, in OwnedInput) (Webhook, error) {
	if err := refuse(checkSending(in.Endpoint, in.Secret)); err != nil {
		return Webhook{}, err
	}
	return s.changeOwned(ctx, p, slug, id, expect, func(ctx context.Context, w *Webhook) error {
		w.Endpoint, w.Enabled, w.Retry = in.Endpoint, in.Enabled, in.Retry
		if err := s.d.Store.WriteWebhook(ctx, *w, secret(in.Secret)); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		return s.auditOwned(ctx, p, audit.WebhookUpdate, "UPDATE", *w, in)
	})
}

// DeleteOwned deletes the webhook id of p's account's stack or module slug
// and answers it as it was.
func (s *Service) DeleteOwned(ctx context.Context, p kernel.Principal, slug, id string, expect kernel.Expect) (Webhook, error) {
	return s.changeOwned(ctx, p, slug, id, expect, func(ctx context.Context, w *Webhook) error {
		if err := s.d.Store.DeleteWebhook(ctx, w.Account, w.ID); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		return s.auditOwned(ctx, p, audit.WebhookDelete, "DELETE", *w, nil)
	})
}

func (s *Service) changeOwned(ctx context.Context, p kernel.Principal, slug, id string, expect kernel.Expect, write func(context.Context, *Webhook) error) (Webhook, error) {
	o, err := s.owner(ctx, p.AccountID, slug)
	if err != nil {
		return Webhook{}, err
	}
	return s.change(ctx, expect, func(ctx context.Context) (Webhook, error) { return s.owned(ctx, p.AccountID, o, id, Update) }, write)
}

// OwnedResourceType is the audit trail's type of a stack's or module's
// webhook.
const OwnedResourceType = "WEBHOOK"

func (s *Service) auditOwned(ctx context.Context, p kernel.Principal, action, event string, w Webhook, body any) error {
	owner := "stackId"
	if w.Owner.Module {
		owner = "moduleId"
	}
	return s.append(ctx, p, action, event, body, kernel.AuditResource{
		Type: OwnedResourceType, ID: w.ID.String(), Metadata: metadata(map[string]string{"id": w.ID.String(), owner: w.Owner.Slug}),
	})
}

// Reader answers other domains the webhooks of their stacks and modules, for
// the stacksapi.EventIntegrations assembly makes of it.
type Reader struct{ s *Service }

// Reader is the service as a Reader.
func (s *Service) Reader() Reader { return Reader{s} }

// Webhooks are those of each of owners.
func (r Reader) Webhooks(ctx context.Context, account kernel.AccountID, owners []kernel.ULID) (map[kernel.ULID][]stacksapi.Webhook, error) {
	all, err := r.s.Owned(ctx, account, owners)
	if err != nil {
		return nil, err
	}
	out := make(map[kernel.ULID][]stacksapi.Webhook, len(all))
	for owner, hooks := range all {
		for _, w := range hooks {
			out[owner] = append(out[owner], stacksapi.Webhook{ID: w.ID, Endpoint: w.Endpoint, Enabled: w.Enabled, Retry: w.Retry})
		}
	}
	return out, nil
}

// OwnerGuard deletes the webhooks of a stack or module with it.
type OwnerGuard struct{ s *Service }

// OwnerGuard is the service as a stacksapi.StackGuard and a
// registryapi.ModuleDeletes.
func (s *Service) OwnerGuard() OwnerGuard { return OwnerGuard{s} }

// LostOnMove answers none: a webhook goes with its stack to every space.
func (OwnerGuard) LostOnMove(context.Context, stacksapi.StackMove) ([]string, error) { return nil, nil }

// Deleting deletes st's webhooks.
func (g OwnerGuard) Deleting(ctx context.Context, st stacksapi.Stack) error {
	return g.s.d.Store.DeleteOwned(ctx, st.Account, st.ID) //nolint:wrapcheck // the store names the write
}

// DeletingModule deletes the webhooks of account's module.
func (g OwnerGuard) DeletingModule(ctx context.Context, account kernel.AccountID, module kernel.ULID) error {
	return g.s.d.Store.DeleteOwned(ctx, account, module) //nolint:wrapcheck // the store names the write
}

var (
	_ stacksapi.StackGuard      = OwnerGuard{}
	_ registryapi.ModuleDeletes = OwnerGuard{}
)

func secret(text *string) *crypt.Value {
	if text == nil || *text == "" {
		return nil
	}
	v := crypt.NewValue([]byte(*text))
	return &v
}

// metadata is an audited resource's.
func metadata(facts map[string]string) json.RawMessage {
	raw, _ := json.Marshal(facts) //nolint:errchkjson // a map of text always encodes
	return raw
}

// Called are the IDs of the enabled webhooks of account's stack or module
// owner.
func (s *Service) Called(ctx context.Context, account kernel.AccountID, owner kernel.ULID) ([]kernel.ULID, error) {
	all, err := s.d.Store.OwnedWebhooks(ctx, account, []kernel.ULID{owner})
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	var out []kernel.ULID
	for _, w := range all {
		if w.Enabled {
			out = append(out, w.ID)
		}
	}
	return out, nil
}
