package consumer_test

import (
	"context"
	"errors"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/consumer"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

var errDown = errors.New("down")

// world is a registry of one module, terraform-aws-vpc of the account
// acme, with the ACTIVE version 1.0.0, and the domains the service reads.
// Each method named in fail fails with errDown.
type world struct {
	consumer.Store
	accessapi.Authorizer

	module  port.Module
	version version.Version
	shares  []port.ModuleShare
	fail    map[string]bool

	recorded [][]version.Version
	uses     []consumer.Use
	applied  []consumer.Use
	held     int
	deleted  []kernel.ULID
	purges   int
	used     map[kernel.ULID][]consumer.Used
	reads    int
	unread   bool
	stacks   map[kernel.ULID]stacksapi.Stack
	all      int
	spaces   []kernel.ULID
}

func newWorld() *world {
	acme := kernel.NewAccountID()
	m := port.Module{Account: acme, ID: kernel.NewULID(), Slug: "terraform-aws-vpc"}
	return &world{
		module: m, version: version.Version{Account: acme, Module: m.ID, ID: kernel.NewULID()},
		fail: map[string]bool{},
	}
}

func (w *world) service() *consumer.Service {
	return consumer.New(consumer.Deps{
		Store: w, Rule: rule{w}, Accounts: owners{w}, Authz: w, Stacks: stackRows{w: w}, Host: "registry.example",
	})
}

func (w *world) err(name string) error {
	if w.fail[name] {
		return errDown
	}
	return nil
}

type owners struct{ w *world }

func (o owners) Find(_ context.Context, slug string) (accessapi.OwnerAccount, error) {
	if slug != "acme" {
		return accessapi.OwnerAccount{}, accessapi.ErrNoAccount
	}
	return accessapi.OwnerAccount{ID: o.w.module.Account}, o.w.err("Find")
}

// stackRows are the stacks the service holds and names.
type stackRows struct {
	stacksapi.Stacks
	w *world
}

type rule struct{ w *world }

func (r rule) Reads(context.Context, kernel.Principal, port.Module) (bool, error) {
	r.w.reads++
	return !r.w.unread, r.w.err("Reads")
}

func (w *world) BySlug(_ context.Context, _ kernel.AccountID, slug string, _ port.Lock) (port.Module, error) {
	if slug != w.module.Slug {
		return port.Module{}, port.ErrNotFound
	}
	return w.module, w.err("BySlug")
}

func (w *world) ModuleShares(context.Context, kernel.AccountID, kernel.ULID) ([]port.ModuleShare, error) {
	return w.shares, w.err("ModuleShares")
}

func (w *world) ActiveVersion(_ context.Context, _ kernel.AccountID, _ kernel.ULID, number string) (version.Version, error) {
	if number != "1.0.0" {
		return version.Version{}, version.ErrNotFound
	}
	return w.version, w.err("ActiveVersion")
}

func (w *world) ReplaceUsed(_ context.Context, u consumer.Use, vs []version.Version) error {
	w.uses, w.recorded = append(w.uses, u), append(w.recorded, vs)
	return w.err("ReplaceUsed")
}

func (w *world) SetApplied(_ context.Context, u consumer.Use) error {
	w.applied = append(w.applied, u)
	return w.err("SetApplied")
}

func (w *world) DeleteStackUse(_ context.Context, _ kernel.AccountID, stack kernel.ULID) error {
	w.deleted = append(w.deleted, stack)
	return w.err("DeleteStackUse")
}

func (w *world) PurgeUse(context.Context, kernel.AccountID, int) (bool, error) {
	w.purges++
	return w.purges == 2, w.err("PurgeUse")
}

func (w *world) UsedBy(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID][]consumer.Used, error) {
	return w.used, w.err("UsedBy")
}

func (w *world) ConsumingStacks(context.Context, kernel.AccountID, version.Version) ([]kernel.ULID, int, error) {
	ids := make([]kernel.ULID, 0, len(w.stacks))
	for id := range w.stacks {
		ids = append(ids, id)
	}
	return ids, w.all, w.err("ConsumingStacks")
}

func (r stackRows) ByIDs(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID]stacksapi.Stack, error) {
	return r.w.stacks, r.w.err("ByIDs")
}

func (r stackRows) Hold(context.Context, kernel.AccountID, kernel.ULID) error {
	r.w.held++
	return r.w.err("Hold")
}

func (w *world) Reachable(context.Context, kernel.Principal, accessapi.Action) ([]kernel.ULID, error) {
	return w.spaces, w.err("Reachable")
}

// TestUnitResolvedKeepsThisRegistrysVersions checks which of the modules
// a run resolved are recorded: an ACTIVE version of a module of this
// registry that the stack's account owns, or that is published or shared
// to it, once however often it was named; everything else is dropped and
// refuses nothing.
func TestUnitResolvedKeepsThisRegistrysVersions(t *testing.T) {
	t.Parallel()
	other := kernel.NewAccountID()
	vpc := runsapi.ResolvedModule{Source: "Registry.Example/acme/vpc/aws", Version: "1.0.0"}
	for name, c := range map[string]struct {
		account func(w *world) kernel.AccountID
		modules []runsapi.ResolvedModule
		change  func(w *world)
		want    int
	}{
		"its own, twice": {modules: []runsapi.ResolvedModule{vpc, vpc}, want: 1},
		"none":           {},
		"another host":   {modules: []runsapi.ResolvedModule{{Source: "registry.opentofu.org/acme/vpc/aws", Version: "1.0.0"}}},
		"a short source": {modules: []runsapi.ResolvedModule{{Source: "acme/vpc/aws", Version: "1.0.0"}}},
		"no account":     {modules: []runsapi.ResolvedModule{{Source: "registry.example/nobody/vpc/aws", Version: "1.0.0"}}},
		"no module":      {modules: []runsapi.ResolvedModule{{Source: "registry.example/acme/dns/aws", Version: "1.0.0"}}},
		"no version":     {modules: []runsapi.ResolvedModule{{Source: vpc.Source, Version: "9.9.9"}}},
		"another account's private module": {
			account: func(*world) kernel.AccountID { return other }, modules: []runsapi.ResolvedModule{vpc},
			change: func(w *world) { w.shares = []port.ModuleShare{{TargetAccount: kernel.NewAccountID()}} },
		},
		"a module shared to its account": {
			account: func(*world) kernel.AccountID { return other }, modules: []runsapi.ResolvedModule{vpc},
			change: func(w *world) { w.shares = []port.ModuleShare{{TargetAccount: other}} }, want: 1,
		},
		"a published module": {
			account: func(*world) kernel.AccountID { return other }, modules: []runsapi.ResolvedModule{vpc},
			change: func(w *world) { w.module.Public = true }, want: 1,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld()
			acct := w.module.Account
			if c.account != nil {
				acct = c.account(w)
			}
			if c.change != nil {
				c.change(w)
			}
			stack, run := kernel.NewULID(), kernel.NewULID()
			if err := w.service().Resolved(t.Context(), acct, stack, run, c.modules); err != nil {
				t.Fatal(err)
			}
			if len(w.recorded) != 1 || len(w.recorded[0]) != c.want || w.held != 1 {
				t.Fatalf("recorded %+v under %d holds, want %d versions under one", w.recorded, w.held, c.want)
			}
			if u := w.uses[0]; u.Account != acct || u.Stack != stack || u.Run != run || u.At.IsZero() {
				t.Errorf("recorded for %+v", u)
			}
		})
	}
}

// TestUnitConsumerFailures checks that a read or write that fails fails
// the call it is part of, so the run's report, the stack's delete or the
// view answers the failure rather than a record that is not there.
func TestUnitConsumerFailures(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	stack, space := kernel.NewULID(), kernel.NewULID()
	resolved := func(s *consumer.Service, _ *world) error {
		return s.Resolved(ctx, kernel.NewAccountID(), stack, stack,
			[]runsapi.ResolvedModule{{Source: "registry.example/acme/vpc/aws", Version: "1.0.0"}})
	}
	applied := func(s *consumer.Service, w *world) error { return s.Applied(ctx, w.module.Account, stack, stack) }
	used := func(s *consumer.Service, _ *world) error {
		_, err := s.Used(ctx, kernel.Principal{}, []kernel.ULID{stack})
		return err
	}
	consumers := func(s *consumer.Service, w *world) error {
		_, _, err := s.Consumers(ctx, kernel.Principal{}, w.version)
		return err
	}
	for _, c := range []struct {
		name   string
		method string
		call   func(*consumer.Service, *world) error
		public bool
	}{
		{"Resolved", "Find", resolved, true},
		{"Resolved", "BySlug", resolved, true},
		{"Resolved", "ModuleShares", resolved, false},
		{"Resolved", "ActiveVersion", resolved, true},
		{"Resolved", "Hold", resolved, true},
		{"Resolved", "ReplaceUsed", resolved, true},
		{"Applied", "Hold", applied, false},
		{"Applied", "SetApplied", applied, false},
		{"Used", "UsedBy", used, false},
		{"Used", "Reads", used, false},
		{"Consumers", "ConsumingStacks", consumers, false},
		{"Consumers", "ByIDs", consumers, false},
		{"Consumers", "Reachable", consumers, false},
		{"Deleting", "DeleteStackUse", func(s *consumer.Service, _ *world) error { return s.Deleting(ctx, stacksapi.Stack{}) }, false},
		{"Purge", "PurgeUse", func(s *consumer.Service, w *world) error { return s.Purge(ctx, w.module.Account, 1) }, false},
	} {
		w := newWorld()
		w.module.Public = c.public
		w.used = map[kernel.ULID][]consumer.Used{stack: {{Module: w.module, Version: w.version}}}
		w.stacks = map[kernel.ULID]stacksapi.Stack{stack: {ID: stack, Space: space}}
		w.fail[c.method] = true
		if err := c.call(w.service(), w); !errors.Is(err, errDown) {
			t.Errorf("%s while %s fails = %v, want the failure", c.name, c.method, err)
		}
	}
}

// TestUnitUsedAndConsumersShowWhatTheCallerReads checks that a stack's
// versions are those of modules the caller reads, asked once a module,
// and that a version's consumers are the stacks in spaces the caller
// reads, by slug, under a count of every account's.
func TestUnitUsedAndConsumersShowWhatTheCallerReads(t *testing.T) {
	t.Parallel()
	w := newWorld()
	a, b := kernel.NewULID(), kernel.NewULID()
	u := consumer.Used{Module: w.module, Version: w.version}
	w.used = map[kernel.ULID][]consumer.Used{a: {u}, b: {u}}
	used, err := w.service().Used(t.Context(), kernel.Principal{}, []kernel.ULID{a, b})
	if err != nil || len(used[a]) != 1 || len(used[b]) != 1 || w.reads != 1 {
		t.Errorf("Used = %+v, %v after %d reads of the rule", used, err, w.reads)
	}
	w.unread = true
	if used, err = w.service().Used(t.Context(), kernel.Principal{}, []kernel.ULID{a}); err != nil || len(used[a]) != 0 {
		t.Errorf("Used of a module the caller may not read = %+v, %v", used, err)
	}

	team, hidden, c := kernel.NewULID(), kernel.NewULID(), kernel.NewULID()
	w.stacks = map[kernel.ULID]stacksapi.Stack{
		a: {ID: a, Slug: "web", Space: team}, b: {ID: b, Slug: "api", Space: team}, c: {ID: c, Slug: "db", Space: hidden},
	}
	w.all, w.spaces = 7, []kernel.ULID{team}
	stacks, n, err := w.service().Consumers(t.Context(), kernel.Principal{}, w.version)
	if err != nil || n != 7 || len(stacks) != 2 || stacks[0].Slug != "api" || stacks[1].Slug != "web" {
		t.Errorf("Consumers = %+v, %d, %v", stacks, n, err)
	}
	w.stacks = nil
	if stacks, n, err = w.service().Consumers(t.Context(), kernel.Principal{}, w.version); err != nil || n != 7 || len(stacks) != 0 {
		t.Errorf("Consumers in other accounts only = %+v, %d, %v", stacks, n, err)
	}
}

// TestUnitStackGuardAndPurge checks that a move keeps what a stack uses,
// a delete removes it, and a purge repeats until nothing is left.
func TestUnitStackGuardAndPurge(t *testing.T) {
	t.Parallel()
	w := newWorld()
	s, stack := w.service(), kernel.NewULID()
	if lost, err := s.LostOnMove(t.Context(), stacksapi.StackMove{}); err != nil || len(lost) != 0 {
		t.Errorf("LostOnMove = %v, %v", lost, err)
	}
	if err := s.Deleting(t.Context(), stacksapi.Stack{ID: stack}); err != nil || len(w.deleted) != 1 || w.deleted[0] != stack {
		t.Errorf("Deleting = %v, deleted %v", err, w.deleted)
	}
	if err := s.Purge(t.Context(), w.module.Account, 1); err != nil || w.purges != 2 {
		t.Errorf("Purge = %v after %d batches", err, w.purges)
	}
}
