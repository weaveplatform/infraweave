package provider

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// Deps are what the service is constructed over: the store, the database
// a write's transaction begins on, the access domain's spaces, which a
// provider names and holds while it is written, and the clock, time.Now
// when nil.
type Deps struct {
	Store  port.Providers
	DB     tx.Beginner
	Spaces accessapi.Spaces
	Authz  accessapi.Authorizer
	Now    func() time.Time
}

// Service is the registry's Terraform provider logic.
type Service struct {
	store  port.Providers
	db     tx.Beginner
	spaces accessapi.Spaces
	authz  accessapi.Authorizer
	now    func() time.Time
	// versions deletes a provider's versions before it; nil while no
	// versions service is wired.
	versions *Versions
}

// WithVersions has s delete a provider's versions through v before the
// provider.
func (s *Service) WithVersions(v *Versions) *Service {
	s.versions = v
	return s
}

// New returns the service over d.
func New(d Deps) *Service {
	now := d.Now
	if now == nil {
		now = time.Now
	}
	return &Service{store: d.Store, db: d.DB, spaces: d.Spaces, authz: d.Authz, now: now}
}

// Missing is an entity a request names that the account lacks or the
// caller cannot read, which answers as one that does not exist: a space
// or a provider, by Kind.
type Missing struct{ Kind, ID string }

func (m *Missing) Error() string { return fmt.Sprintf("registry: no %s %q", m.Kind, m.ID) }

// Input is a provider's writable settings: the slug of its space, its
// description, if any, and its labels.
type Input struct {
	Space       string
	Description *string
	Labels      []string
}

// Create creates the provider typ of p's account from in. The route has
// decided TERRAFORM_PROVIDER_CREATE on the space in names.
func (s *Service) Create(ctx context.Context, p kernel.Principal, typ string, in Input) (port.Provider, error) {
	if !ValidType(typ) {
		return port.Provider{}, &kernel.Invalid{Detail: "The provider type is not valid.", Errors: []kernel.FieldError{{
			Pointer: "/type", Reason: kernel.ReasonRule, Message: typeRule,
		}}}
	}
	var out port.Provider
	err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		space, err := s.hold(ctx, p.AccountID, in.Space)
		if err != nil {
			return err
		}
		now := s.now()
		out = port.Provider{
			Account: p.AccountID, Type: typ, Space: space, Description: in.Description,
			Labels: sorted(in.Labels), Version: 1, CreatedAt: now, UpdatedAt: now,
		}
		if err := s.store.CreateProvider(ctx, out); err != nil {
			return err //nolint:wrapcheck
		}
		return audit.Change(ctx, p, audit.TerraformProviderCreate, resource(typ)) //nolint:wrapcheck // the trail names the write
	})
	return out, err //nolint:wrapcheck // each step in the transaction names itself
}

// resource is the provider typ as an audit entry names it: a provider has no
// other ID than its type.
func resource(typ string) kernel.AuditResource {
	return kernel.AuditResource{Type: "TERRAFORM_PROVIDER", ID: typ}
}

// SpaceOf is the space of acct's provider typ, for the access domain's
// subject resolution; accessapi.ErrNoSubject when the account lacks it.
func (s *Service) SpaceOf(ctx context.Context, acct kernel.AccountID, typ string) (kernel.ULID, error) {
	p, err := s.store.Provider(ctx, acct, typ, port.NoLock)
	if errors.Is(err, port.ErrNotFound) {
		return kernel.ULID{}, accessapi.ErrNoSubject
	}
	return p.Space, err //nolint:wrapcheck // the store names the read
}

// Get reads acct's provider typ.
func (s *Service) Get(ctx context.Context, acct kernel.AccountID, typ string) (port.Provider, error) {
	p, err := s.store.Provider(ctx, acct, typ, port.NoLock)
	if errors.Is(err, port.ErrNotFound) {
		return port.Provider{}, &Missing{Kind: "provider", ID: typ}
	}
	return p, err //nolint:wrapcheck // the store names the read
}

// Denied is an action the caller lacks in a space the provider service
// decides it on.
type Denied struct{ Action accessapi.Action }

func (d *Denied) Error() string { return "registry: denied " + string(d.Action) }

// Update replaces the description and the labels of p's provider typ,
// and moves it to the space in names, when expect accepts its version:
// an omitted description clears it and omitted labels empty the set. The
// route has decided TERRAFORM_PROVIDER_UPDATE on the provider's space; a
// move also needs TERRAFORM_PROVIDER_CREATE in the space it moves to,
// which only the core sees.
func (s *Service) Update(ctx context.Context, p kernel.Principal, typ string, expect kernel.Expect, in Input) (port.Provider, error) {
	var out port.Provider
	err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		cur, err := s.store.Provider(ctx, p.AccountID, typ, port.Update)
		if errors.Is(err, port.ErrNotFound) {
			return &Missing{Kind: "provider", ID: typ}
		} else if err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		if err := expect.Check(cur.Version); err != nil {
			return err //nolint:wrapcheck // kernel.ErrStale is the answer
		}
		space, err := s.hold(ctx, p.AccountID, in.Space)
		if err != nil {
			return err
		}
		if space != cur.Space {
			ok, err := s.authz.Authorize(ctx, p, accessapi.ActionTerraformProviderCreate, space)
			switch {
			case err != nil:
				return err //nolint:wrapcheck // the snapshot's read names itself
			case !ok:
				return &Denied{Action: accessapi.ActionTerraformProviderCreate}
			}
		}
		prior := cur.Version
		cur.Space, cur.Description, cur.Labels = space, in.Description, sorted(in.Labels)
		cur.Version++
		cur.UpdatedAt = s.now()
		out = cur
		if err := s.store.WriteProvider(ctx, cur, prior); err != nil {
			return err //nolint:wrapcheck
		}
		return audit.Change(ctx, p, audit.TerraformProviderUpdate, resource(typ)) //nolint:wrapcheck // the trail names the write
	})
	return out, err //nolint:wrapcheck // each step in the transaction names itself
}

// Delete deletes p's account's provider typ when expect accepts its version, with
// its versions, and answers it as it was. Its type is free again at once.
// The route has decided TERRAFORM_PROVIDER_DELETE on the provider's space.
func (s *Service) Delete(ctx context.Context, p kernel.Principal, typ string, expect kernel.Expect) (port.Provider, error) {
	var out port.Provider
	err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		cur, err := s.store.Provider(ctx, p.AccountID, typ, port.Update)
		if errors.Is(err, port.ErrNotFound) {
			return &Missing{Kind: "provider", ID: typ}
		} else if err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		if err := expect.Check(cur.Version); err != nil {
			return err //nolint:wrapcheck // kernel.ErrStale is the answer
		}
		out = cur
		if s.versions != nil {
			if err := s.versions.deleteOf(ctx, p.AccountID, typ); err != nil {
				return err
			}
		}
		if err := s.store.DeleteProvider(ctx, p.AccountID, typ, cur.Version); err != nil {
			return err //nolint:wrapcheck
		}
		return audit.Change(ctx, p, audit.TerraformProviderDelete, resource(typ)) //nolint:wrapcheck // the trail names the write
	})
	return out, err //nolint:wrapcheck // each step in the transaction names itself
}

// ErrAlreadyPrivate refuses making a private provider private, as the
// reference refuses it.
var ErrAlreadyPrivate = errors.New("provider is already private")

// ErrAlreadyPublic refuses making a public provider public, in the same
// way as ErrAlreadyPrivate.
var ErrAlreadyPublic = errors.New("provider is already public")

// SetVisibility makes p's account's provider typ public or private. Setting the
// visibility it already has is refused with ErrAlreadyPrivate or
// ErrAlreadyPublic. The route has decided TERRAFORM_PROVIDER_SET_VISIBILITY
// on the provider's space.
func (s *Service) SetVisibility(ctx context.Context, p kernel.Principal, typ string, public bool) (port.Provider, error) {
	var out port.Provider
	err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		cur, err := s.store.Provider(ctx, p.AccountID, typ, port.Update)
		switch {
		case errors.Is(err, port.ErrNotFound):
			return &Missing{Kind: "provider", ID: typ}
		case err != nil:
			return err //nolint:wrapcheck // the store names the read
		case !public && !cur.Public:
			return ErrAlreadyPrivate
		case public && cur.Public:
			return ErrAlreadyPublic
		}
		out = cur
		prior := cur.Version
		out.Public, out.Version, out.UpdatedAt = public, cur.Version+1, s.now()
		if err := s.store.WriteProvider(ctx, out, prior); err != nil {
			return err //nolint:wrapcheck
		}
		return audit.Change(ctx, p, audit.TerraformProviderSetVisibility, resource(typ)) //nolint:wrapcheck // the trail names the write
	})
	return out, err //nolint:wrapcheck // each step in the transaction names itself
}

// List reads acct's providers by type.
func (s *Service) List(ctx context.Context, acct kernel.AccountID) ([]port.Provider, error) {
	return s.store.ListProviders(ctx, acct) //nolint:wrapcheck // the store names the read
}

// hold resolves acct's space slug and holds it until the transaction on
// ctx ends, so no delete or move of the space passes the write.
func (s *Service) hold(ctx context.Context, acct kernel.AccountID, slug string) (kernel.ULID, error) {
	id, err := s.spaces.Find(ctx, acct, slug)
	if errors.Is(err, accessapi.ErrNoSpace) {
		return kernel.ULID{}, &Missing{Kind: "space", ID: slug}
	} else if err != nil {
		return kernel.ULID{}, err //nolint:wrapcheck // the access domain names the read
	}
	if err := s.spaces.Hold(ctx, acct, id); errors.Is(err, accessapi.ErrNoSpace) {
		return kernel.ULID{}, &Missing{Kind: "space", ID: slug}
	} else if err != nil {
		return kernel.ULID{}, err //nolint:wrapcheck // the access domain names the lock
	}
	return id, nil
}

// typeRule is the refusal of a type that is not lowercase letters and
// digits, in the reference's words.
const typeRule = "Provider type must consist of lowercase letters and numbers only."

// ValidType reports whether typ is one or more lowercase ASCII letters
// and digits. A leading digit is accepted.
func ValidType(typ string) bool {
	if typ == "" {
		return false
	}
	for _, r := range typ {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

// Purge deletes the deleted account acct's providers, batch at a time.
func (s *Service) Purge(ctx context.Context, acct kernel.AccountID, batch int) error {
	for {
		done, err := s.store.PurgeProviders(ctx, acct, batch)
		if err != nil || done {
			return err //nolint:wrapcheck // the store names the purge
		}
	}
}

// sorted is labels de-duplicated and sorted, never nil.
func sorted(labels []string) []string {
	out := slices.Clone(labels)
	slices.Sort(out)
	return append([]string{}, slices.Compact(out)...)
}
