package consumer

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// Use is a stack's run, of the stack's account, that resolved module
// versions, and when it did.
type Use struct {
	Account kernel.AccountID
	Stack   kernel.ULID
	Run     kernel.ULID
	At      time.Time
}

// Used is a module version a stack uses, with its module.
type Used struct {
	Module  port.Module
	Version version.Version
}

// Store is what the service reads and writes. Every method joins the
// transaction its context carries.
type Store interface {
	// BySlug reads acct's module slug, locked as lock says;
	// port.ErrNotFound when acct lacks it.
	BySlug(ctx context.Context, acct kernel.AccountID, slug string, lock port.Lock) (port.Module, error)
	// ModuleShares lists the shares of acct's module.
	ModuleShares(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]port.ModuleShare, error)
	// ActiveVersion reads the ACTIVE version of acct's module numbered
	// number, yanked or not; version.ErrNotFound when it has none.
	ActiveVersion(ctx context.Context, acct kernel.AccountID, module kernel.ULID, number string) (version.Version, error)
	// ReplaceUsed makes versions what u's stack uses and consumes, by u's
	// run.
	ReplaceUsed(ctx context.Context, u Use, versions []version.Version) error
	// SetEnded makes the versions u's run resolved those u's stack
	// returns to when finished, and otherwise returns the stack to those
	// of its last finished run. A run whose versions the stack does not
	// consume changes nothing.
	SetEnded(ctx context.Context, u Use, finished bool) error
	// DeleteStackUse deletes what acct's stack uses and consumes.
	DeleteStackUse(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) error
	// PurgeUse deletes up to batch of the records of the deleted account
	// acct's stacks; done when none was left.
	PurgeUse(ctx context.Context, acct kernel.AccountID, batch int) (done bool, err error)
	// ConsumingStacks reads the IDs of acct's stacks that consume v, and
	// how many stacks of any account do.
	ConsumingStacks(ctx context.Context, acct kernel.AccountID, v version.Version) (stacks []kernel.ULID, all int, err error)
	// UsedBy reads the versions each of acct's stacks uses, keyed by
	// stack ID, by module ID and then the highest number first.
	UsedBy(ctx context.Context, acct kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID][]Used, error)
}

// Rule is the registry's read rule; sharing.Service is one.
type Rule interface {
	Reads(ctx context.Context, p kernel.Principal, m port.Module) (bool, error)
}

// Deps are what the service is constructed over: the store, the read
// rule, the access domain's accounts by slug, which a source address's
// namespace names, and its authorizer, the stacks domain, whose stacks a
// record holds, Host, the registry's own host, and the clock, time.Now
// when nil.
type Deps struct {
	Store    Store
	Rule     Rule
	Accounts accessapi.AccountsBySlug
	Authz    accessapi.Authorizer
	Stacks   stacksapi.Stacks
	Host     string
	Now      func() time.Time
}

// Service records and reads the versions stacks use and consume.
type Service struct{ d Deps }

// New returns the service over d.
func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Service{d: d}
}

var (
	_ runsapi.RunModules   = (*Service)(nil)
	_ stacksapi.StackGuard = (*Service)(nil)
)

// LostOnMove is empty: what a stack uses and consumes follows the stack.
func (s *Service) LostOnMove(context.Context, stacksapi.StackMove) ([]string, error) { return nil, nil }

// Deleting deletes what st uses and consumes.
func (s *Service) Deleting(ctx context.Context, st stacksapi.Stack) error {
	return s.d.Store.DeleteStackUse(ctx, st.Account, st.ID) //nolint:wrapcheck // the store names the delete
}

// Purge deletes the records of the deleted account acct's stacks, batch
// rows a statement.
func (s *Service) Purge(ctx context.Context, acct kernel.AccountID, batch int) error {
	for {
		done, err := s.d.Store.PurgeUse(ctx, acct, batch)
		if err != nil || done {
			return err //nolint:wrapcheck // the store names the purge
		}
	}
}

// Resolved makes the versions of this registry among modules what acct's
// stack uses and consumes, in the transaction of the report that says so.
//
// ref: decision 0014 § "Module versions"; capture C381
func (s *Service) Resolved(ctx context.Context, acct kernel.AccountID, stack, run kernel.ULID, modules []runsapi.ResolvedModule) error {
	versions := make([]version.Version, 0, len(modules))
	for _, m := range modules {
		v, ok, err := s.own(ctx, acct, m)
		if err != nil {
			return err
		}
		if ok && !slices.ContainsFunc(versions, func(h version.Version) bool { return h.ID == v.ID }) {
			versions = append(versions, v)
		}
	}
	if err := s.d.Stacks.Hold(ctx, acct, stack); err != nil {
		return err //nolint:wrapcheck // the stacks domain names the stack
	}
	//nolint:wrapcheck // the store names the write
	return s.d.Store.ReplaceUsed(ctx, Use{Account: acct, Stack: stack, Run: run, At: s.d.Now()}, versions)
}

// Ended keeps what run resolved as what acct's stack consumes when the
// run finished, and returns the stack to what its last finished run
// resolved when it ended otherwise, in the transaction that ends the run.
// What the stack uses stays what run resolved. It holds no stack, since it
// changes the stack's record and never creates one.
//
// ref: decision 0014 § "Module versions"; capture C381
func (s *Service) Ended(ctx context.Context, acct kernel.AccountID, stack, run kernel.ULID, finished bool) error {
	return s.d.Store.SetEnded(ctx, Use{Account: acct, Stack: stack, Run: run}, finished) //nolint:wrapcheck // the store names the write
}

// Consumers are the stacks of p's account that consume v and that p reads,
// by slug, and how many stacks of any account consume it, whether or not p
// reads them.
func (s *Service) Consumers(ctx context.Context, p kernel.Principal, v version.Version) ([]stacksapi.Stack, int, error) {
	ids, all, err := s.d.Store.ConsumingStacks(ctx, p.AccountID, v)
	if err != nil || len(ids) == 0 {
		return nil, all, err //nolint:wrapcheck // the store names the read
	}
	stacks, err := s.d.Stacks.ByIDs(ctx, p.AccountID, ids)
	if err != nil {
		return nil, 0, err //nolint:wrapcheck // the stacks domain names the read
	}
	spaces, err := s.d.Authz.Reachable(ctx, p, accessapi.ActionSpaceRead)
	if err != nil {
		return nil, 0, err //nolint:wrapcheck // the snapshot's read names itself
	}
	out := make([]stacksapi.Stack, 0, len(stacks))
	for _, st := range stacks {
		if slices.Contains(spaces, st.Space) {
			out = append(out, st)
		}
	}
	slices.SortFunc(out, func(a, b stacksapi.Stack) int { return strings.Compare(a.Slug, b.Slug) })
	return out, all, nil
}

// own is the version of this registry that m names: false for a module of
// another registry, one that names no ACTIVE version, and one acct may not
// consume. The last keeps a worker, whose report names any address it
// likes, from listing its stack at another account's private module.
func (s *Service) own(ctx context.Context, acct kernel.AccountID, m runsapi.ResolvedModule) (version.Version, bool, error) {
	parts := strings.Split(m.Source, "/")
	if len(parts) != 4 || !strings.EqualFold(parts[0], s.d.Host) {
		return version.Version{}, false, nil
	}
	owner, err := s.d.Accounts.Find(ctx, parts[1])
	if errors.Is(err, accessapi.ErrNoAccount) {
		return version.Version{}, false, nil
	} else if err != nil {
		return version.Version{}, false, err //nolint:wrapcheck // the access domain names the read
	}
	mod, err := s.d.Store.BySlug(ctx, owner.ID, "terraform-"+parts[3]+"-"+parts[2], port.NoLock)
	if errors.Is(err, port.ErrNotFound) {
		return version.Version{}, false, nil
	} else if err != nil {
		return version.Version{}, false, err //nolint:wrapcheck // the store names the read
	}
	if ok, err := s.consumable(ctx, acct, mod); err != nil || !ok {
		return version.Version{}, false, err
	}
	v, err := s.d.Store.ActiveVersion(ctx, mod.Account, mod.ID, m.Version)
	if errors.Is(err, version.ErrNotFound) {
		return version.Version{}, false, nil
	}
	return v, err == nil, err //nolint:wrapcheck // as above
}

// consumable reports whether acct's stacks may consume m: its own module,
// a published one, or one shared to it.
func (s *Service) consumable(ctx context.Context, acct kernel.AccountID, m port.Module) (bool, error) {
	if m.Account == acct || m.Public {
		return true, nil
	}
	shares, err := s.d.Store.ModuleShares(ctx, m.Account, m.ID)
	if err != nil {
		return false, err //nolint:wrapcheck // the store names the read
	}
	return slices.ContainsFunc(shares, func(sh port.ModuleShare) bool { return sh.TargetAccount == acct }), nil
}

// Used is the versions each of p's account's stacks uses, of the modules
// p reads, keyed by stack ID.
func (s *Service) Used(ctx context.Context, p kernel.Principal, stacks []kernel.ULID) (map[kernel.ULID][]Used, error) {
	all, err := s.d.Store.UsedBy(ctx, p.AccountID, stacks)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	reads := map[kernel.ULID]bool{}
	for stack, used := range all {
		kept := make([]Used, 0, len(used))
		for _, u := range used {
			read, known := reads[u.Module.ID]
			if !known {
				if read, err = s.d.Rule.Reads(ctx, p, u.Module); err != nil {
					return nil, err //nolint:wrapcheck // the rule names its read
				}
				reads[u.Module.ID] = read
			}
			if read {
				kept = append(kept, u)
			}
		}
		all[stack] = kept
	}
	return all, nil
}
