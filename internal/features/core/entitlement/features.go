package entitlement

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	featuresapi "github.com/weaveplatform/infraweave/internal/features/api"
	"github.com/weaveplatform/infraweave/internal/features/core/catalogue"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// Store is what the service needs of storage; pg.Store is one. Every
// method joins the transaction ctx carries. A write of what the replica's
// snapshot holds, an entitlement, an account's opt-in, the switch or a
// tier, notifies its payload on infraweave_invalidate and hands it to
// OnCommit's drop once it commits; a write of what no snapshot holds, an
// account's limits or a member's setting, does neither.
type Store interface {
	OperatorStore
	// OnCommit makes drop take the payload of each write's notification
	// once the write commits, so the replica that wrote drops its
	// snapshot without waiting for the notification to come back.
	OnCommit(drop func(payload string))
	// CreateOrganization gives org its entitlement on the default tier.
	CreateOrganization(ctx context.Context, org kernel.OrganizationID) error
	// DeleteOrganization deletes org's rows and notifies
	// InvalidateKey(org).
	DeleteOrganization(ctx context.Context, org kernel.OrganizationID) error
	SetAccountLimit(ctx context.Context, org kernel.OrganizationID, acct kernel.AccountID, limit string, value int64) error
	// DeleteAccount deletes acct's rows and notifies AccountKey(acct).
	DeleteAccount(ctx context.Context, acct kernel.AccountID) error
	// Entitlement reads org's tier, grants and limits, locking its row
	// until ctx's transaction ends when lock is set.
	Entitlement(ctx context.Context, org kernel.OrganizationID, lock bool) (featuresapi.Entitlement, error)
	AccountLimit(ctx context.Context, acct kernel.AccountID, limit string) (int64, bool, error)
	ClearAccountLimit(ctx context.Context, acct kernel.AccountID, limit string) error
	AccountLimits(ctx context.Context, acct kernel.AccountID) (map[string]int64, error)
	Billing(ctx context.Context) (bool, error)
	// Tiers reads every tier's content.
	Tiers(ctx context.Context) ([]catalogue.Tier, error)
	// Seed installs the seeded tiers, or brings forward those the operator
	// has not changed, and notifies TiersKey when it changed one.
	Seed(ctx context.Context, seeds []catalogue.Tier) error
	PreviewStore
}

// Transactor runs fn in a transaction that ctx carries to the store,
// joining one ctx already carries.
type Transactor func(ctx context.Context, fn func(ctx context.Context) error) error

// invalidatePrefix starts every payload on infraweave_invalidate that
// concerns this domain: InvalidateKey(org) for one organization's tier or
// grants, anything else for the billing switch or a tier, which reaches
// every organization.
const invalidatePrefix = "features:"

// InvalidateKey is the payload that makes every replica drop org's
// entitlement snapshot.
func InvalidateKey(org kernel.OrganizationID) string { return invalidatePrefix + org.String() }

// accountPrefix follows invalidatePrefix in AccountKey's payloads.
const accountPrefix = "account:"

// AccountKey is the payload that makes every replica drop its snapshot of
// acct's opt-in to feature previews.
func AccountKey(acct kernel.AccountID) string {
	return invalidatePrefix + accountPrefix + acct.String()
}

// TiersKey is the payload that makes every replica drop every snapshot
// after a tier is created, changed or deleted: a change reaches every
// organization on the tier, and each refusal names the tiers that hold
// the feature.
const TiersKey = invalidatePrefix + "tiers"

// BillingKey is the payload that makes every replica drop every snapshot
// after the billing switch changes, which turns every check on or off.
const BillingKey = invalidatePrefix + "billing"

// Service is featuresapi.Entitlements over a Store, with the replica's
// snapshot of each organization's entitlement, each account's opt-in to
// feature previews, the billing switch and the tiers, which Invalidate
// drops.
type Service struct {
	store    Store
	inTx     Transactor
	disabled []string
	previews func() []catalogue.Feature

	mu       sync.Mutex
	orgs     map[kernel.OrganizationID]featuresapi.Entitlement
	accounts map[kernel.AccountID]bool
	billing  *bool
	tiers    []catalogue.Tier
	// gen counts invalidations, so a read that began before one does not
	// store what it read after it.
	gen uint64
}

var _ featuresapi.Entitlements = (*Service)(nil)

// New returns the service on store, running a limit check in a
// transaction through inTx, with disabled the installation's
// features.disabled, which no entitlement holds. The features in preview
// are the compiled catalogue's until WithPreviews replaces them. It makes
// each of store's committed writes drop what it changed from the
// service's snapshot, so a read on this replica after a write here
// answers the write.
func New(store Store, inTx Transactor, disabled []string) *Service {
	s := &Service{
		store: store, inTx: inTx, disabled: disabled, previews: catalogue.Previews,
		orgs:     map[kernel.OrganizationID]featuresapi.Entitlement{},
		accounts: map[kernel.AccountID]bool{},
	}
	store.OnCommit(s.Invalidate)
	return s
}

// WithPreviews makes previews, in catalogue order, the features the
// service holds in preview, so a test marks features the compiled
// catalogue does not; it returns s.
func (s *Service) WithPreviews(previews func() []catalogue.Feature) *Service {
	s.previews = previews
	return s
}

// Seed installs the seeded tiers from the catalogue.
func (s *Service) Seed(ctx context.Context) error {
	seeds := make([]catalogue.Tier, 0, len(catalogue.SeededTiers))
	for _, name := range catalogue.SeededTiers {
		t, _ := catalogue.Seed(name) // a seeded tier's name, so always found
		seeds = append(seeds, t)
	}
	return s.store.Seed(ctx, seeds) //nolint:wrapcheck // the store names itself
}

// Invalidate drops what the payload of an infraweave_invalidate message
// concerns: one organization's snapshot, one account's opt-in, or every
// snapshot for another payload of this domain. It ignores other domains'
// payloads.
func (s *Service) Invalidate(payload string) {
	rest, ok := strings.CutPrefix(payload, invalidatePrefix)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gen++
	if acct, ok := strings.CutPrefix(rest, accountPrefix); ok {
		if id, err := kernel.ParseULID(acct); err == nil {
			delete(s.accounts, kernel.AccountID{ULID: id})
			return
		}
	}
	if id, err := kernel.ParseULID(rest); err == nil {
		delete(s.orgs, kernel.OrganizationID{ULID: id})
		return
	}
	s.flush()
}

// Flush drops every snapshot, as after a missed notification.
func (s *Service) Flush() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.flush()
}

func (s *Service) flush() {
	s.gen++
	clear(s.orgs)
	clear(s.accounts)
	s.billing, s.tiers = nil, nil
}

// CreateOrganization gives org its entitlement on the default tier.
func (s *Service) CreateOrganization(ctx context.Context, org kernel.OrganizationID) error {
	return s.store.CreateOrganization(ctx, org) //nolint:wrapcheck // the store names itself
}

// DeleteOrganization deletes org's entitlement, grants and account limits.
func (s *Service) DeleteOrganization(ctx context.Context, org kernel.OrganizationID) error {
	return s.store.DeleteOrganization(ctx, org) //nolint:wrapcheck // as above
}

// SetAccountLimit sets acct's limit on limit, which must be a limit of
// the catalogue, zero or more, and no more than org's pool as it applies
// now; with billing off no pool applies.
func (s *Service) SetAccountLimit(ctx context.Context, org kernel.OrganizationID, acct kernel.AccountID, limit string, value int64) error {
	if f, ok := catalogue.Lookup(limit); !ok || f.Kind != catalogue.Limit {
		return &featuresapi.AccountLimitError{Limit: limit, Value: value, Unknown: true}
	}
	if value < 0 {
		return &featuresapi.AccountLimitError{Limit: limit, Value: value}
	}
	e, err := s.Entitlement(ctx, org)
	if err != nil {
		return err
	}
	if pool, ok := e.Limits[limit]; ok && value > pool {
		return &featuresapi.AccountLimitError{Limit: limit, Value: value, Pool: pool}
	}
	return s.store.SetAccountLimit(ctx, org, acct, limit, value) //nolint:wrapcheck // as above
}

// ClearAccountLimit removes acct's limit on limit.
func (s *Service) ClearAccountLimit(ctx context.Context, acct kernel.AccountID, limit string) error {
	if f, ok := catalogue.Lookup(limit); !ok || f.Kind != catalogue.Limit {
		return &featuresapi.AccountLimitError{Limit: limit, Unknown: true}
	}
	return s.store.ClearAccountLimit(ctx, acct, limit) //nolint:wrapcheck // as above
}

// LimitNames are the catalogue's limits, in name order.
func (*Service) LimitNames() []string {
	var out []string
	for _, f := range catalogue.Catalogue() {
		if f.Kind == catalogue.Limit {
			out = append(out, f.Name)
		}
	}
	slices.Sort(out)
	return out
}

// AccountLimits are acct's limits by limit name.
func (s *Service) AccountLimits(ctx context.Context, acct kernel.AccountID) (map[string]int64, error) {
	return s.store.AccountLimits(ctx, acct) //nolint:wrapcheck // as above
}

// DeleteAccount deletes acct's limits and feature preview settings.
func (s *Service) DeleteAccount(ctx context.Context, acct kernel.AccountID) error {
	return s.store.DeleteAccount(ctx, acct) //nolint:wrapcheck // as above
}

// Entitlement is org's entitlement: its tier's features and its grants,
// less the switched-off features, less every feature whose requirements
// that leaves out. With billing off it reads as Enterprise, every gated
// feature and no limit, under the organization's own tier and version.
func (s *Service) Entitlement(ctx context.Context, org kernel.OrganizationID) (featuresapi.Entitlement, error) {
	s.mu.Lock()
	e, ok := s.orgs[org]
	gen := s.gen
	s.mu.Unlock()
	if ok {
		return e, nil
	}
	on, err := s.Billing(ctx)
	if err != nil {
		return e, err
	}
	e, err = s.store.Entitlement(ctx, org, false)
	if err != nil {
		return e, err //nolint:wrapcheck // as above
	}
	if !on {
		e.Features, e.Limits = catalogue.Gated(), map[string]int64{}
	}
	e.Features = catalogue.Closed(slices.DeleteFunc(e.Features, s.switchedOff))
	s.keep(gen, func() { s.orgs[org] = e })
	return e, nil
}

// keep runs set, which stores a read, unless an invalidation came after
// gen, when the read began.
func (s *Service) keep(gen uint64, set func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gen == gen {
		set()
	}
}

func (s *Service) switchedOff(name string) bool { return slices.Contains(s.disabled, name) }

// Billing reads the billing switch.
func (s *Service) Billing(ctx context.Context) (bool, error) {
	s.mu.Lock()
	b, gen := s.billing, s.gen
	s.mu.Unlock()
	if b != nil {
		return *b, nil
	}
	on, err := s.store.Billing(ctx)
	if err != nil {
		return false, err //nolint:wrapcheck // as above
	}
	s.keep(gen, func() { s.billing = &on })
	return on, nil
}

// Refusal is why a request for a feature is refused: Disabled for the
// operator's switch-off, which no caller can change; Preview for a feature
// in preview the account has not opted in to; else the caller's
// organization lacks it, and Tiers are the tiers that hold it.
type Refusal = featuresapi.Refusal

// Allow refuses feature to the request ctx carries with a *Refusal, as
// AllowAccount does for the principal's organization and account. A
// principal of no organization, an operator's or none, is refused only a
// switched-off feature.
func (s *Service) Allow(ctx context.Context, feature string) error {
	p, _ := kernel.PrincipalFrom(ctx) // none is the zero principal, of no organization
	return s.AllowAccount(ctx, p.OrganizationID, p.AccountID, feature)
}

// AllowAccount refuses feature to acct of org with a *Refusal, checking in
// order: the installation switched it off; with billing on, org's
// entitlement lacks it; it is in preview and acct has not opted in to
// feature previews, whether billing is on or off. A zero org is refused
// only a switched-off feature; an organization the operator has not given
// an entitlement meets no tier; a zero acct of an organization has not
// opted in. It serves a request's option check and org's work outside a
// request, such as a job.
//
// ref: decision 0021
func (s *Service) AllowAccount(ctx context.Context, org kernel.OrganizationID, acct kernel.AccountID, feature string) error {
	if s.switchedOff(feature) {
		return &Refusal{Disabled: true, Feature: feature}
	}
	if org.IsZero() {
		return nil
	}
	if err := s.inTier(ctx, org, feature); err != nil {
		return err
	}
	if !s.preview(feature) {
		return nil
	}
	in, err := s.optedIn(ctx, acct)
	if err != nil || in {
		return err
	}
	return &Refusal{Preview: true, Feature: feature}
}

// inTier refuses feature with a *Refusal naming the tiers that hold it
// when billing is on and org's entitlement lacks it.
func (s *Service) inTier(ctx context.Context, org kernel.OrganizationID, feature string) error {
	on, err := s.Billing(ctx)
	if err != nil || !on {
		return err
	}
	e, err := s.Entitlement(ctx, org)
	switch {
	case errors.Is(err, featuresapi.ErrNotFound):
		return nil
	case err != nil:
		return err
	case slices.Contains(e.Features, feature):
		return nil
	}
	holding, err := s.holding(ctx, feature)
	if err != nil {
		return err
	}
	return &Refusal{Feature: feature, Tiers: holding}
}

// holding names the tiers that hold feature, smallest first: fewest
// features, then name.
func (s *Service) holding(ctx context.Context, feature string) ([]string, error) {
	ts, err := s.contents(ctx)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(ts, func(a, b catalogue.Tier) int {
		return cmp.Or(
			cmp.Compare(len(a.Features), len(b.Features)),
			strings.Compare(a.Name, b.Name),
		)
	})
	out := []string{}
	for _, t := range ts {
		if slices.Contains(t.Features, feature) {
			out = append(out, t.Name)
		}
	}
	return out, nil
}

// contents is the replica's snapshot of every tier's content, a copy the
// caller may reorder.
func (s *Service) contents(ctx context.Context) ([]catalogue.Tier, error) {
	s.mu.Lock()
	ts, gen := s.tiers, s.gen
	s.mu.Unlock()
	if ts == nil {
		var err error
		if ts, err = s.store.Tiers(ctx); err != nil {
			return nil, err //nolint:wrapcheck // as above
		}
		s.keep(gen, func() { s.tiers = ts })
	}
	return slices.Clone(ts), nil
}

// Quota is acct's effective value of limit, the one CheckLimit applies:
// none while billing is off or for an organization without an
// entitlement, otherwise the lower of org's pool and acct's ceiling, the
// pool when they are equal.
func (s *Service) Quota(ctx context.Context, org kernel.OrganizationID, acct kernel.AccountID, limit string) (featuresapi.Quota, error) {
	on, err := s.Billing(ctx)
	if err != nil || !on {
		return featuresapi.Quota{}, err
	}
	e, err := s.Entitlement(ctx, org)
	if errors.Is(err, featuresapi.ErrNotFound) {
		return featuresapi.Quota{}, nil
	}
	if err != nil {
		return featuresapi.Quota{}, err
	}
	pool, pooled := e.Limits[limit]
	ceiling, capped, err := s.store.AccountLimit(ctx, acct, limit)
	switch {
	case err != nil:
		return featuresapi.Quota{}, err //nolint:wrapcheck // as above
	case pooled && (!capped || pool <= ceiling):
		return featuresapi.Quota{Value: &pool, Pooled: true}, nil
	case capped:
		return featuresapi.Quota{Value: &ceiling}, nil
	}
	return featuresapi.Quota{}, nil
}

// CheckLimit admits one more limit in acct, or refuses it with a
// *featuresapi.LimitError; with billing off it admits everything. The pool
// is checked first, so a creation that passes both names the
// organization, which no account admin can raise.
func (s *Service) CheckLimit(ctx context.Context, org kernel.OrganizationID, acct kernel.AccountID, limit string, count func(context.Context) (featuresapi.Usage, error)) error {
	return s.inTx(ctx, func(ctx context.Context) error {
		// Read in the creating transaction rather than from the snapshot,
		// so a switch turned on a moment ago already counts.
		on, err := s.store.Billing(ctx)
		if err != nil || !on {
			return err //nolint:wrapcheck // as above
		}
		e, err := s.store.Entitlement(ctx, org, true)
		if errors.Is(err, featuresapi.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err //nolint:wrapcheck // as above
		}
		pool, pooled := e.Limits[limit]
		ceiling, capped, err := s.store.AccountLimit(ctx, acct, limit)
		if err != nil || !pooled && !capped {
			return err //nolint:wrapcheck // as above
		}
		used, err := count(ctx)
		if err != nil {
			return fmt.Errorf("count %s: %w", limit, err)
		}
		if pooled && used.Organization >= pool {
			return &featuresapi.LimitError{
				Limit: limit, Scope: featuresapi.ScopeOrganization, Value: pool,
			}
		}
		if capped && used.Account >= ceiling {
			return &featuresapi.LimitError{
				Limit: limit, Scope: featuresapi.ScopeAccount, Value: ceiling,
			}
		}
		return nil
	})
}
