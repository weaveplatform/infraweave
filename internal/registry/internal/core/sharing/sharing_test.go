package sharing_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	featuresapi "github.com/weaveplatform/infraweave/internal/features/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/module"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/sharing"
)

var errDown = errors.New("down")

type noTx struct{ pgx.Tx }

func (noTx) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}
func (noTx) Commit(context.Context) error   { return nil }
func (noTx) Rollback(context.Context) error { return nil }

type db struct{}

func (db) BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error) { return noTx{}, nil }

// store keeps one module and its shares in memory; each method named in
// fail fails with errDown.
type store struct {
	module  port.Module
	missing bool
	shares  []port.ModuleShare
	shared  []port.SharedModule
	inUse   bool
	purges  int
	fail    map[string]bool
}

func (s *store) err(name string) error {
	if s.fail[name] {
		return errDown
	}
	return nil
}

func (s *store) BySlug(context.Context, kernel.AccountID, string, port.Lock) (port.Module, error) {
	if s.missing {
		return port.Module{}, port.ErrNotFound
	}
	return s.module, s.err("BySlug")
}

func (s *store) ReplaceShares(_ context.Context, _ kernel.AccountID, _ kernel.ULID, shares []port.ModuleShare) error {
	if err := s.err("ReplaceShares"); err != nil {
		return err
	}
	s.shares = shares
	return nil
}

func (s *store) ReplaceAccountShares(_ context.Context, _ kernel.AccountID, _ kernel.ULID, shares []port.ModuleShare) error {
	if err := s.err("ReplaceAccountShares"); err != nil {
		return err
	}
	kept := make([]port.ModuleShare, 0, len(s.shares)+len(shares))
	for _, sh := range s.shares {
		if sh.TargetAccount.IsZero() {
			kept = append(kept, sh)
		}
	}
	kept = append(kept, shares...)
	s.shares = kept
	return nil
}

func (s *store) ModuleShares(context.Context, kernel.AccountID, kernel.ULID) ([]port.ModuleShare, error) {
	return s.shares, s.err("ModuleShares")
}

func (s *store) SharedWith(context.Context, kernel.AccountID) ([]port.SharedModule, error) {
	return s.shared, s.err("SharedWith")
}

func (s *store) SharedToSpace(context.Context, kernel.AccountID, kernel.ULID) (bool, error) {
	return s.inUse, s.err("SharedToSpace")
}

func (s *store) PurgeSharesTo(context.Context, kernel.AccountID, int) (bool, error) {
	s.purges++
	return s.purges == 2, s.err("PurgeSharesTo")
}

// access is the spaces by slug and what the principal holds on each.
type access struct {
	accessapi.Spaces
	accessapi.Authorizer
	ids     map[string]kernel.ULID
	held    map[kernel.ULID][]accessapi.Action
	gone    bool
	findErr error
	holdErr error
	authErr error
}

func (a *access) Find(_ context.Context, _ kernel.AccountID, slug string) (kernel.ULID, error) {
	if a.findErr != nil {
		return kernel.ULID{}, a.findErr
	}
	id, ok := a.ids[slug]
	if !ok {
		return kernel.ULID{}, accessapi.ErrNoSpace
	}
	return id, nil
}

func (a *access) Hold(context.Context, kernel.AccountID, kernel.ULID) error {
	if a.gone {
		return accessapi.ErrNoSpace
	}
	return a.holdErr
}

func (a *access) Authorize(_ context.Context, _ kernel.Principal, action accessapi.Action, space kernel.ULID) (bool, error) {
	if a.authErr != nil {
		return false, a.authErr
	}
	for _, h := range a.held[space] {
		if h == action {
			return true, nil
		}
	}
	return false, nil
}

// accounts are the accounts by slug.
type accounts struct {
	by  map[string]accessapi.OwnerAccount
	err error
}

func (a accounts) Find(_ context.Context, slug string) (accessapi.OwnerAccount, error) {
	if a.err != nil {
		return accessapi.OwnerAccount{}, a.err
	}
	o, ok := a.by[slug]
	if !ok {
		return accessapi.OwnerAccount{}, accessapi.ErrNoAccount
	}
	return o, nil
}

// features refuses every feature with refusal, or fails with err.
type features struct {
	refusal *featuresapi.Refusal
	err     error
}

func (f features) AllowAccount(context.Context, kernel.OrganizationID, kernel.AccountID, string) error {
	if f.refusal != nil {
		return f.refusal
	}
	return f.err
}

// world is one organization with the owner's account acme, its sibling
// account dev, and another organization's account globex; the module
// lives in the space src of acme.
type world struct {
	p                   kernel.Principal
	org                 kernel.OrganizationID
	dev, globex         kernel.AccountID
	src, team, readable kernel.ULID
	store               *store
	access              *access
	accounts            accounts
}

func newWorld() *world {
	w := &world{
		org: kernel.OrganizationID{ULID: kernel.NewULID()},
		dev: kernel.NewAccountID(), globex: kernel.NewAccountID(),
		src: kernel.NewULID(), team: kernel.NewULID(), readable: kernel.NewULID(),
	}
	acme := kernel.NewAccountID()
	w.p = kernel.Principal{Kind: kernel.PrincipalUser, AccountID: acme, OrganizationID: w.org, Source: "okta", Identity: "admin"}
	w.store = &store{module: port.Module{Account: acme, ID: kernel.NewULID(), Slug: "terraform-aws-vpc", Space: w.src}}
	w.access = &access{
		ids: map[string]kernel.ULID{"src": w.src, "team": w.team, "readable": w.readable},
		held: map[kernel.ULID][]accessapi.Action{
			w.src:      {accessapi.ActionSpaceRead},
			w.team:     {accessapi.ActionSpaceRead, accessapi.ActionSpaceShareModule},
			w.readable: {accessapi.ActionSpaceRead},
		},
	}
	w.accounts = accounts{by: map[string]accessapi.OwnerAccount{
		"acme":   {ID: acme, Organization: w.org},
		"dev":    {ID: w.dev, Organization: w.org},
		"globex": {ID: w.globex, Organization: kernel.OrganizationID{ULID: kernel.NewULID()}},
	}}
	return w
}

func (w *world) service(f featuresapi.Options) *sharing.Service {
	return sharing.New(sharing.Deps{
		Store: w.store, DB: db{}, Spaces: w.access, Authz: w.access, Accounts: w.accounts, Features: f,
	})
}

func pointerOf(t *testing.T, err error) string {
	t.Helper()
	inv, ok := errors.AsType[*kernel.Invalid](err)
	if !ok || len(inv.Errors) != 1 {
		t.Fatalf("got %v, want one refused entry", err)
	}
	return inv.Errors[0].Pointer
}

// TestUnitShareReplacesTheSet checks that a share writes each target
// space and account once, in the order named, and answers the stored set.
func TestUnitShareReplacesTheSet(t *testing.T) {
	t.Parallel()
	w := newWorld()
	_, shares, err := w.service(nil).Share(t.Context(), w.p, "terraform-aws-vpc", sharing.Input{
		Spaces: []string{"team", "team"}, Accounts: []string{"dev", "dev"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(shares) != 2 || shares[0].TargetSpace != w.team || shares[1].TargetAccount != w.dev {
		t.Fatalf("shares = %+v, want team then dev", shares)
	}
}

// TestUnitShareRefusals checks each refusal of a share: an unknown
// module, an entry that names no space or account it may be shared to,
// a space read but not shared to, and each dependency that fails.
func TestUnitShareRefusals(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		change  func(*world)
		in      sharing.Input
		pointer string
		denied  bool
		missing bool
		down    bool
	}{
		{name: "an unknown module", change: func(w *world) { w.store.missing = true }, missing: true},
		{name: "an unreadable module", change: func(w *world) { w.store.fail = map[string]bool{"BySlug": true} }, down: true},
		{name: "an unknown space", in: sharing.Input{Spaces: []string{"team", "nope"}}, pointer: "/spaces/1"},
		{name: "a space read alone", in: sharing.Input{Spaces: []string{"readable"}}, denied: true},
		{
			name: "a space not read", change: func(w *world) { delete(w.access.held, w.readable) },
			in: sharing.Input{Spaces: []string{"readable"}}, pointer: "/spaces/0",
		},
		{
			name: "a space deleted under the share", change: func(w *world) { w.access.gone = true },
			in: sharing.Input{Spaces: []string{"team"}}, pointer: "/spaces/0",
		},
		{
			name: "an unreadable space", change: func(w *world) { w.access.findErr = errDown },
			in: sharing.Input{Spaces: []string{"team"}}, down: true,
		},
		{
			name: "an unheld space", change: func(w *world) { w.access.holdErr = errDown },
			in: sharing.Input{Spaces: []string{"team"}}, down: true,
		},
		{
			name: "an unreadable authorization", change: func(w *world) { w.access.authErr = errDown },
			in: sharing.Input{Spaces: []string{"team"}}, down: true,
		},
		{name: "an unknown account", in: sharing.Input{Accounts: []string{"dev", "nope"}}, pointer: "/accounts/1"},
		{name: "another organization's account", in: sharing.Input{Accounts: []string{"globex"}}, pointer: "/accounts/0"},
		{name: "the module's own account", in: sharing.Input{Accounts: []string{"acme"}}, pointer: "/accounts/0"},
		{
			name: "unreadable accounts", change: func(w *world) { w.accounts.err = errDown },
			in: sharing.Input{Accounts: []string{"dev"}}, down: true,
		},
		{name: "an unwritten set", change: func(w *world) { w.store.fail = map[string]bool{"ReplaceShares": true} }, down: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld()
			if c.change != nil {
				c.change(w)
			}
			_, _, err := w.service(nil).Share(t.Context(), w.p, "terraform-aws-vpc", c.in)
			switch {
			case c.missing:
				if _, ok := errors.AsType[*module.Missing](err); !ok {
					t.Errorf("got %v, want *module.Missing", err)
				}
			case c.denied:
				if d, ok := errors.AsType[*module.Denied](err); !ok || d.Action != accessapi.ActionSpaceShareModule {
					t.Errorf("got %v, want SPACE_SHARE_MODULE denied", err)
				}
			case c.down:
				if !errors.Is(err, errDown) {
					t.Errorf("got %v, want errDown", err)
				}
			default:
				if got := pointerOf(t, err); got != c.pointer {
					t.Errorf("refused at %s, want %s", got, c.pointer)
				}
			}
		})
	}
}

// TestUnitShareNamesNoAccountWithoutAccounts checks that a service bound
// to no accounts refuses every account entry.
func TestUnitShareNamesNoAccountWithoutAccounts(t *testing.T) {
	t.Parallel()
	w := newWorld()
	svc := sharing.New(sharing.Deps{Store: w.store, DB: db{}, Spaces: w.access, Authz: w.access})
	_, _, err := svc.Share(t.Context(), w.p, "terraform-aws-vpc", sharing.Input{Accounts: []string{"dev"}})
	if got := pointerOf(t, err); got != "/accounts/0" {
		t.Errorf("refused at %s", got)
	}
}

// TestUnitShareAccountsWritesTheAccountSide checks that sharedAccounts
// replaces the account shares and keeps the space shares, needs the
// feature for a non-empty list alone, and refuses an entry at its pointer.
func TestUnitShareAccountsWritesTheAccountSide(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	w := newWorld()
	space := port.ModuleShare{TargetSpace: w.team}
	w.store.shares = []port.ModuleShare{space, {TargetAccount: w.globex}}
	if err := w.service(nil).ShareAccounts(ctx, w.p, w.store.module, []string{"dev"}, "/sharedAccounts"); err != nil {
		t.Fatal(err)
	}
	if len(w.store.shares) != 2 || w.store.shares[0] != space || w.store.shares[1].TargetAccount != w.dev {
		t.Fatalf("shares = %+v, want the space then dev", w.store.shares)
	}
	off := features{refusal: &featuresapi.Refusal{Feature: sharing.Feature, Disabled: true}}
	if err := w.service(off).ShareAccounts(ctx, w.p, w.store.module, []string{"dev"}, "/sharedAccounts"); err == nil {
		t.Error("a non-empty list was written with the feature off")
	}
	if err := w.service(off).ShareAccounts(ctx, w.p, w.store.module, nil, "/sharedAccounts"); err != nil {
		t.Errorf("an empty list with the feature off = %v", err)
	}
	err := w.service(nil).ShareAccounts(ctx, w.p, w.store.module, []string{"globex"}, "/updateInput/sharedAccounts")
	if got := pointerOf(t, err); got != "/updateInput/sharedAccounts/0" {
		t.Errorf("refused at %s", got)
	}
}

// TestUnitReads checks the read rule's three admissions, the module's own
// space, a share and publication, and every caller it admits nothing.
func TestUnitReads(t *testing.T) {
	t.Parallel()
	w := newWorld()
	dev := kernel.Principal{Kind: kernel.PrincipalUser, AccountID: w.dev, OrganizationID: w.org, Source: "api", Identity: "admin"}
	globex := kernel.Principal{Kind: kernel.PrincipalUser, AccountID: w.globex, Source: "api", Identity: "admin"}
	reader := w.p
	w.access.held = map[kernel.ULID][]accessapi.Action{w.team: {accessapi.ActionSpaceRead}}
	m := w.store.module
	for _, c := range []struct {
		name   string
		p      kernel.Principal
		m      port.Module
		shares []port.ModuleShare
		f      featuresapi.Options
		want   bool
	}{
		{name: "anyone, a published module", m: port.Module{Public: true}, want: true},
		{name: "no credential", m: m},
		{name: "a reader of no space of it", p: reader, m: m},
		{
			name: "a reader of a space it is shared to", p: reader, m: m,
			shares: []port.ModuleShare{{Account: m.Account, TargetSpace: w.team}}, want: true,
		},
		{
			name: "a reader of a space it is shared to, without the feature", p: reader, m: m,
			shares: []port.ModuleShare{{Account: m.Account, TargetSpace: w.team}},
			f:      features{refusal: &featuresapi.Refusal{Feature: sharing.Feature}},
		},
		{
			name: "a principal of an account it is shared to", p: dev, m: m,
			shares: []port.ModuleShare{{Account: m.Account, TargetAccount: w.dev}}, want: true,
		},
		{
			name: "a principal of another account", p: globex, m: m,
			shares: []port.ModuleShare{{Account: m.Account, TargetAccount: w.dev}, {Account: m.Account, TargetSpace: w.team}},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := *w.store
			s.shares = c.shares
			svc := sharing.New(sharing.Deps{Store: &s, DB: db{}, Spaces: w.access, Authz: w.access, Features: c.f})
			got, err := svc.Reads(t.Context(), c.p, c.m)
			if err != nil || got != c.want {
				t.Errorf("Reads = %v, %v, want %v", got, err, c.want)
			}
		})
	}
}

// TestUnitReadsFails checks that the read rule fails with the read it
// cannot make, and admits nothing.
func TestUnitReadsFails(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	w := newWorld()
	delete(w.access.held, w.src)
	m := w.store.module
	w.store.shares = []port.ModuleShare{{Account: m.Account, TargetSpace: w.team}}
	w.store.fail = map[string]bool{"ModuleShares": true}
	if ok, err := w.service(nil).Reads(ctx, w.p, m); ok || !errors.Is(err, errDown) {
		t.Errorf("with unreadable shares = %v, %v", ok, err)
	}
	w.store.fail = nil
	if ok, err := w.service(features{err: errDown}).Reads(ctx, w.p, m); ok || !errors.Is(err, errDown) {
		t.Errorf("with unreadable features = %v, %v", ok, err)
	}
	w.access.authErr = errDown
	if ok, err := w.service(nil).Reads(ctx, w.p, m); ok || !errors.Is(err, errDown) {
		t.Errorf("with an unreadable authorization = %v, %v", ok, err)
	}
}

// TestUnitSharedWith checks that a consumer is listed the shares the read
// rule admits it through, and nothing when the list cannot be read.
func TestUnitSharedWith(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	w := newWorld()
	dev := kernel.Principal{Kind: kernel.PrincipalUser, AccountID: w.dev, OrganizationID: w.org, Source: "api", Identity: "admin"}
	m := w.store.module
	w.store.shared = []port.SharedModule{
		{Share: port.ModuleShare{Account: m.Account, TargetAccount: w.dev}, Module: m},
		{Share: port.ModuleShare{Account: m.Account, TargetAccount: w.globex}, Module: m},
	}
	got, err := w.service(nil).SharedWith(ctx, dev)
	if err != nil || len(got) != 1 || got[0].Share.TargetAccount != w.dev {
		t.Errorf("SharedWith = %+v, %v, want the share to dev", got, err)
	}
	if _, err := w.service(features{err: errDown}).SharedWith(ctx, dev); !errors.Is(err, errDown) {
		t.Errorf("with unreadable features = %v", err)
	}
	w.store.fail = map[string]bool{"SharedWith": true}
	if _, err := w.service(nil).SharedWith(ctx, dev); !errors.Is(err, errDown) {
		t.Errorf("with an unreadable list = %v", err)
	}
}

// TestUnitSharesOfAModule checks the reads a module's view, a space's
// deletion and an account's purge make.
func TestUnitSharesOfAModule(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	w := newWorld()
	w.store.shares, w.store.inUse = []port.ModuleShare{{TargetSpace: w.team}}, true
	svc := w.service(nil)
	if got, err := svc.ModuleShares(ctx, w.store.module); err != nil || len(got) != 1 {
		t.Errorf("ModuleShares = %v, %v", got, err)
	}
	if used, err := svc.SpaceInUse(ctx, w.p.AccountID, w.team); err != nil || !used {
		t.Errorf("SpaceInUse = %v, %v", used, err)
	}
	if err := svc.Purge(ctx, w.dev, 10); err != nil || w.store.purges != 2 {
		t.Errorf("Purge = %v after %d batches, want two", err, w.store.purges)
	}
}

// TestUnitSearched checks which shared modules a module search keeps: each
// module once, none p reads in its own account's spaces, and only those
// the name, label and moduleProvider predicates and the full text keep.
func TestUnitSearched(t *testing.T) {
	t.Parallel()
	w := newWorld()
	dev := kernel.Principal{Kind: kernel.PrincipalUser, AccountID: w.dev, OrganizationID: w.org, Source: "api", Identity: "admin"}
	vpc := port.Module{
		Account: w.p.AccountID, ID: kernel.NewULID(), Slug: "terraform-aws-vpc", Name: "vpc",
		TerraformProvider: "aws", Labels: []string{"network"}, Space: w.src,
	}
	dns := port.Module{
		Account: w.p.AccountID, ID: kernel.NewULID(), Slug: "terraform-azurerm-dns", Name: "dns",
		TerraformProvider: "azurerm", Space: w.src,
	}
	to := func(m port.Module) port.SharedModule {
		return port.SharedModule{Share: port.ModuleShare{Account: m.Account, TargetAccount: w.dev}, Module: m}
	}
	w.store.shared = []port.SharedModule{to(vpc), to(vpc), to(dns)}
	str := func(field string, exclude bool, c search.Constraint) []search.Predicate {
		return []search.Predicate{{Field: field, Exclude: exclude, Constraint: c}}
	}
	for _, c := range []struct {
		name  string
		preds []search.Predicate
		text  string
		want  []string
	}{
		{name: "no predicate", want: []string{"vpc", "dns"}},
		{name: "a name pattern", preds: str("name", false, search.Constraint{StringMatches: []string{"V*"}}), want: []string{"vpc"}},
		{name: "an inner pattern", preds: str("name", false, search.Constraint{StringMatches: []string{"*p*"}}), want: []string{"vpc"}},
		{name: "a pattern that does not end", preds: str("name", false, search.Constraint{StringMatches: []string{"vp"}})},
		{name: "a pattern whose middle is absent", preds: str("name", false, search.Constraint{StringMatches: []string{"v*x*c"}})},
		{name: "a pattern of another start", preds: str("name", false, search.Constraint{StringMatches: []string{"x*"}})},
		{name: "a label", preds: str("label", false, search.Constraint{StringEquals: []string{"network"}}), want: []string{"vpc"}},
		{name: "a provider left out", preds: str("moduleProvider", true, search.Constraint{StringEquals: []string{"aws"}}), want: []string{"dns"}},
		{name: "a field a shared module lacks", preds: str("branch", false, search.Constraint{StringEquals: []string{"main"}})},
		{name: "a field a shared module lacks, left out", preds: str("branch", true, search.Constraint{StringEquals: []string{"main"}}), want: []string{"vpc", "dns"}},
		{name: "a full text phrase", text: "AZURERM", want: []string{"dns"}},
		{name: "a full text phrase in a label", text: "netw", want: []string{"vpc"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got, err := w.service(nil).Searched(t.Context(), dev, c.preds, c.text)
			names := make([]string, 0, len(got))
			for _, sm := range got {
				names = append(names, sm.Module.Name)
			}
			if err != nil || !slices.Equal(names, append([]string{}, c.want...)) {
				t.Errorf("Searched = %v, %v, want %v", names, err, c.want)
			}
		})
	}
}

// TestUnitSearchedLeavesOutOwnModules checks that a module of p's own
// account that p reads in its space is not listed again as shared, and
// that a failing read fails the search.
func TestUnitSearchedLeavesOutOwnModules(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	w := newWorld()
	m := w.store.module
	w.store.shared = []port.SharedModule{{Share: port.ModuleShare{Account: m.Account, TargetSpace: w.team}, Module: m}}
	if got, err := w.service(nil).Searched(ctx, w.p, nil, ""); err != nil || len(got) != 0 {
		t.Errorf("a reader of the module's own space = %v, %v", got, err)
	}
	delete(w.access.held, w.src)
	if got, err := w.service(nil).Searched(ctx, w.p, nil, ""); err != nil || len(got) != 1 {
		t.Errorf("a reader of the target space alone = %v, %v", got, err)
	}
	w.store.fail = map[string]bool{"SharedWith": true}
	if _, err := w.service(nil).Searched(ctx, w.p, nil, ""); !errors.Is(err, errDown) {
		t.Errorf("with an unreadable list = %v", err)
	}
	w.store.fail = nil
	w.access.held[w.team] = []accessapi.Action{accessapi.ActionSpaceRead}
	errAuthz := &failingAuthz{access: w.access, fail: w.src}
	svc := sharing.New(sharing.Deps{Store: w.store, DB: db{}, Spaces: w.access, Authz: errAuthz})
	if _, err := svc.Searched(ctx, w.p, nil, ""); !errors.Is(err, errDown) {
		t.Errorf("with an unreadable authorization = %v", err)
	}
}

// failingAuthz fails the read of the space fail alone.
type failingAuthz struct {
	accessapi.Authorizer
	access *access
	fail   kernel.ULID
}

func (f *failingAuthz) Authorize(ctx context.Context, p kernel.Principal, a accessapi.Action, space kernel.ULID) (bool, error) {
	if space == f.fail {
		return false, errDown
	}
	return f.access.Authorize(ctx, p, a, space)
}
