package sharing

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	featuresapi "github.com/weaveplatform/infraweave/internal/features/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/module"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// Store is what the service reads and writes: the shares, and the
// modules they share.
type Store interface {
	port.Shares
	// BySlug reads acct's module slug, locked as lock says; port.ErrNotFound
	// when acct lacks it.
	BySlug(ctx context.Context, acct kernel.AccountID, slug string, lock port.Lock) (port.Module, error)
}

// Deps are what the service is constructed over: the store, the database
// a share's transaction begins on, the access domain's spaces, which a
// share holds while it is written, its authorizer, its accounts, which
// resolve a target account's subdomain, the features domain,
// which decides whether a consumer's organization has Feature, every one
// while it is nil, and the clock, time.Now when nil.
type Deps struct {
	Store    Store
	DB       tx.Beginner
	Spaces   accessapi.Spaces
	Authz    accessapi.Authorizer
	Accounts accessapi.AccountsBySlug
	Features featuresapi.Options
	Now      func() time.Time
}

// Service is the registry's module sharing.
type Service struct {
	store    Store
	db       tx.Beginner
	spaces   accessapi.Spaces
	authz    accessapi.Authorizer
	accounts accessapi.AccountsBySlug
	features featuresapi.Options
	now      func() time.Time
}

// New returns the service over d.
func New(d Deps) *Service {
	now := d.Now
	if now == nil {
		now = time.Now
	}
	return &Service{store: d.Store, db: d.DB, spaces: d.Spaces, authz: d.Authz, accounts: d.Accounts, features: d.Features, now: now}
}

// Input is a module's whole share set: the slugs of spaces of its
// account, and the subdomains of accounts of its organization.
type Input struct {
	Spaces   []string
	Accounts []string
}

// Share replaces the whole share set of p's module slug with in's, in
// one transaction that holds each target space, and answers the module
// and its shares. The route has decided SPACE_ADMIN on the module's
// space; each target space needs SPACE_WRITE or SPACE_SHARE_MODULE. A
// space p cannot read, or that the account lacks, is refused as an entry
// that names no space.
//
// ref: decision 0014 § "Sharing"
func (s *Service) Share(ctx context.Context, p kernel.Principal, slug string, in Input) (port.Module, []port.ModuleShare, error) {
	var (
		m      port.Module
		shares []port.ModuleShare
	)
	err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		var err error
		if m, err = s.store.BySlug(ctx, p.AccountID, slug, port.NoLock); errors.Is(err, port.ErrNotFound) {
			return &module.Missing{Kind: "module", ID: slug}
		} else if err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		shares = make([]port.ModuleShare, 0, len(in.Spaces)+len(in.Accounts))
		seen := map[kernel.ULID]bool{}
		for i, sl := range in.Spaces {
			space, err := s.target(ctx, p, sl, fmt.Sprintf("/spaces/%d", i))
			if err != nil {
				return err
			}
			if seen[space] {
				continue
			}
			seen[space] = true
			shares = append(shares, s.share(m, space, kernel.AccountID{}))
		}
		accounts, err := s.targetAccounts(ctx, p, in.Accounts, "/accounts")
		if err != nil {
			return err
		}
		for _, acct := range accounts {
			shares = append(shares, s.share(m, kernel.ULID{}, acct))
		}
		if err := s.store.ReplaceShares(ctx, m.Account, m.ID, shares); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		if shares, err = s.store.ModuleShares(ctx, m.Account, m.ID); err != nil {
			return err //nolint:wrapcheck // as above
		}
		//nolint:wrapcheck // the trail names the write
		return audit.Change(ctx, p, audit.ModuleShare, audit.Resource("", m.ID, m.Slug, m.Name))
	})
	return m, shares, err //nolint:wrapcheck // each step in the transaction names itself
}

// ShareAccounts makes the accounts subdomains name the account side of
// m's shares, in the caller's transaction, and leaves its spaces alone;
// pointer locates subdomains in the request. A non-empty list needs
// Feature in p's organization, and each entry is refused as Share refuses
// it.
//
// ref: decision 0014 § "Sharing"; capture C367
func (s *Service) ShareAccounts(ctx context.Context, p kernel.Principal, m port.Module, subdomains []string, pointer string) error {
	if len(subdomains) > 0 && s.features != nil {
		if err := s.features.AllowAccount(ctx, p.OrganizationID, p.AccountID, Feature); err != nil {
			return err //nolint:wrapcheck // a *featuresapi.Refusal is the answer
		}
	}
	accounts, err := s.targetAccounts(ctx, p, subdomains, pointer)
	if err != nil {
		return err
	}
	shares := make([]port.ModuleShare, 0, len(accounts))
	for _, acct := range accounts {
		shares = append(shares, s.share(m, kernel.ULID{}, acct))
	}
	return s.store.ReplaceAccountShares(ctx, m.Account, m.ID, shares) //nolint:wrapcheck // the store names the write
}

// share is a new share of m to space or to acct.
func (s *Service) share(m port.Module, space kernel.ULID, acct kernel.AccountID) port.ModuleShare {
	return port.ModuleShare{
		Account: m.Account, ID: kernel.NewULID(), Module: m.ID, TargetSpace: space, TargetAccount: acct,
		CreatedAt: s.now(),
	}
}

// target is the space slug of p's account, held in the share's
// transaction, when p may share a module to it; a space the account
// lacks or p cannot read is refused at pointer, and one p reads but may
// not share to is a *module.Denied.
func (s *Service) target(ctx context.Context, p kernel.Principal, slug, pointer string) (kernel.ULID, error) {
	id, err := s.spaces.Find(ctx, p.AccountID, slug)
	if errors.Is(err, accessapi.ErrNoSpace) {
		return kernel.ULID{}, refused(pointer, "space", slug)
	} else if err != nil {
		return kernel.ULID{}, err //nolint:wrapcheck // the access domain names the read
	}
	for _, a := range []accessapi.Action{accessapi.ActionSpaceWrite, accessapi.ActionSpaceShareModule} {
		ok, err := s.authz.Authorize(ctx, p, a, id)
		if err != nil {
			return kernel.ULID{}, err //nolint:wrapcheck // the snapshot's read names itself
		}
		if ok {
			if err := s.spaces.Hold(ctx, p.AccountID, id); errors.Is(err, accessapi.ErrNoSpace) {
				return kernel.ULID{}, refused(pointer, "space", slug)
			} else if err != nil {
				return kernel.ULID{}, err //nolint:wrapcheck // the access domain names the lock
			}
			return id, nil
		}
	}
	read, err := s.authz.Authorize(ctx, p, accessapi.ActionSpaceRead, id)
	switch {
	case err != nil:
		return kernel.ULID{}, err //nolint:wrapcheck // the snapshot's read names itself
	case !read:
		return kernel.ULID{}, refused(pointer, "space", slug)
	}
	return kernel.ULID{}, &module.Denied{Action: accessapi.ActionSpaceShareModule}
}

// targetAccounts are the accounts subdomains name, each once, in the
// order named; an entry that names no account of p's organization, or p's
// own account, is refused at pointer and its index. The account is
// resolved in the share's transaction and holds no hold: an account is
// deleted by no request this transaction races, and the registry's purge
// of a deleted account deletes the shares to it.
//
// ref: decision 0014 § "Sharing"; DV-112
func (s *Service) targetAccounts(ctx context.Context, p kernel.Principal, subdomains []string, pointer string) ([]kernel.AccountID, error) {
	out := make([]kernel.AccountID, 0, len(subdomains))
	for i, sub := range subdomains {
		at := fmt.Sprintf("%s/%d", pointer, i)
		if s.accounts == nil {
			return nil, refused(at, "account", sub)
		}
		o, err := s.accounts.Find(ctx, sub)
		switch {
		case errors.Is(err, accessapi.ErrNoAccount):
			return nil, refused(at, "account", sub)
		case err != nil:
			return nil, err //nolint:wrapcheck // the access domain names the read
		case o.Organization != p.OrganizationID || o.ID == p.AccountID:
			return nil, refused(at, "account", sub)
		}
		if !slices.Contains(out, o.ID) {
			out = append(out, o.ID)
		}
	}
	return out, nil
}

// refused is the one refusal of an entry of a share set that names no
// space or account it may be shared to, at pointer: the same words
// whether the entry names nothing or something the caller may not see.
//
// ref: decision 0014 § "Sharing"; capture C365
func refused(pointer, kind, entry string) error {
	msg := fmt.Sprintf("Cannot share with the %s %q.", kind, entry)
	return &kernel.Invalid{Detail: msg, Errors: []kernel.FieldError{{
		Pointer: pointer, Reason: kernel.ReasonNotFound, Message: msg,
	}}}
}

// ModuleShares lists the shares of m, spaces first.
func (s *Service) ModuleShares(ctx context.Context, m port.Module) ([]port.ModuleShare, error) {
	return s.store.ModuleShares(ctx, m.Account, m.ID) //nolint:wrapcheck // the store names the read
}

// SpaceInUse reports whether a module of acct is shared to space, which
// refuses the space's deletion.
//
// ref: capture C364
func (s *Service) SpaceInUse(ctx context.Context, acct kernel.AccountID, space kernel.ULID) (bool, error) {
	return s.store.SharedToSpace(ctx, acct, space) //nolint:wrapcheck // the store names the read
}

// Purge deletes the shares to the deleted account acct, batch rows at a
// time; the shares of its own modules go with them.
func (s *Service) Purge(ctx context.Context, acct kernel.AccountID, batch int) error {
	for {
		done, err := s.store.PurgeSharesTo(ctx, acct, batch)
		if err != nil || done {
			return err //nolint:wrapcheck // the store names the purge
		}
	}
}
