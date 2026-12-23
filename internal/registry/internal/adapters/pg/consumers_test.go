package pg_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/consumer"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
)

// consumerFixture is a fixture with the versions 1.0.0 and 1.1.0 of its
// module, and a stack of another account, which uses and consumes them.
type consumerFixture struct {
	fixture
	s        *pg.Store
	v10, v11 version.Version
	acct     kernel.AccountID
	stack    kernel.ULID
}

func newConsumerFixture(t *testing.T) consumerFixture {
	t.Helper()
	f := newFixture(t)
	c := consumerFixture{
		fixture: f, s: pg.New(f.db, keys{}), acct: kernel.NewAccountID(), stack: kernel.NewULID(),
		v10: newVersion(t, f, "1.0.0", "c1"), v11: newVersion(t, f, "1.1.0", "c2"),
	}
	for _, v := range []version.Version{c.v10, c.v11} {
		if err := c.s.CreateVersion(t.Context(), v); err != nil {
			t.Fatal(err)
		}
	}
	return c
}

// use is the fixture's stack's new run.
func (c consumerFixture) use() consumer.Use {
	return consumer.Use{Account: c.acct, Stack: c.stack, Run: kernel.NewULID(), At: time.Now()}
}

// resolves records a new run of the fixture's stack resolving vs, and
// finished when finish says so.
func (c consumerFixture) resolves(t *testing.T, finish bool, vs ...version.Version) consumer.Use {
	t.Helper()
	u := c.use()
	if err := c.s.ReplaceUsed(t.Context(), u, vs); err != nil {
		t.Fatal(err)
	}
	if finish {
		c.ends(t, u, true)
	}
	return u
}

// ends records the end of u's run.
func (c consumerFixture) ends(t *testing.T, u consumer.Use, finished bool) {
	t.Helper()
	if err := c.s.SetEnded(t.Context(), u, finished); err != nil {
		t.Fatal(err)
	}
}

// check compares what the fixture's stack uses, highest first, and the
// versions it consumes.
func (c consumerFixture) check(t *testing.T, when string, used, consumed []string) {
	t.Helper()
	all, err := c.s.UsedBy(t.Context(), c.acct, []kernel.ULID{c.stack})
	if err != nil {
		t.Fatal(err)
	}
	gotUsed, gotConsumed := make([]string, 0, len(all[c.stack])), make([]string, 0, 2)
	for _, u := range all[c.stack] {
		if u.Module.Slug != "terraform-aws-vpc" || u.Module.Account != c.fixture.acct {
			t.Errorf("%s: the stack uses a version of %+v", when, u.Module)
		}
		gotUsed = append(gotUsed, u.Version.Number.String())
	}
	for _, v := range []version.Version{c.v11, c.v10} {
		stacks, n, err := c.s.ConsumingStacks(t.Context(), c.acct, v)
		if err != nil {
			t.Fatal(err)
		}
		if n != len(stacks) || (n == 1 && stacks[0] != c.stack) {
			t.Errorf("%s: %s counts %d consumers and lists %v", when, v.Number, n, stacks)
		}
		if n > 0 {
			gotConsumed = append(gotConsumed, v.Number.String())
		}
	}
	if !slices.Equal(gotUsed, used) || !slices.Equal(gotConsumed, consumed) {
		t.Errorf("%s: uses %v and consumes %v, want %v and %v", when, gotUsed, gotConsumed, used, consumed)
	}
}

// TestAccModuleConsumersStore checks what a stack uses, its latest
// initialized run's versions, and what it consumes, the same until that
// run ends unfinished and its last finished run's from then on.
func TestAccModuleConsumersStore(t *testing.T) {
	c := newConsumerFixture(t)
	first := c.resolves(t, false, c.v11, c.v10)
	c.check(t, "a run that initialized", []string{"1.1.0", "1.0.0"}, []string{"1.1.0", "1.0.0"})
	c.ends(t, first, false)
	c.check(t, "a first run that did not finish", []string{"1.1.0", "1.0.0"}, nil)
	c.resolves(t, true, c.v10)
	c.check(t, "a finished run", []string{"1.0.0"}, []string{"1.0.0"})
	waiting := c.resolves(t, false, c.v11)
	c.check(t, "a waiting run on a newer version", []string{"1.1.0"}, []string{"1.1.0"})
	c.ends(t, c.use(), false)
	c.check(t, "a run that ended before it initialized", []string{"1.1.0"}, []string{"1.1.0"})
	c.ends(t, waiting, false)
	c.check(t, "the waiting run that did not finish", []string{"1.1.0"}, []string{"1.0.0"})
	c.ends(t, c.use(), true)
	c.check(t, "a finished run that reported no resolution", []string{"1.1.0"}, []string{"1.0.0"})
	bare := c.resolves(t, false)
	c.check(t, "a waiting run that uses no module", nil, nil)
	c.ends(t, c.use(), false)
	c.check(t, "a queued run that ended while it waits", nil, nil)
	c.ends(t, bare, false)
	c.check(t, "the run that uses no module, not finished", nil, []string{"1.0.0"})
	c.resolves(t, true, c.v11)
	c.check(t, "the newer version finished", []string{"1.1.0"}, []string{"1.1.0"})
	c.resolves(t, true)
	c.check(t, "a finished run that uses no module", nil, nil)
}

// TestAccModuleConsumersOfEveryAccount checks that a version counts the
// stacks of every account and lists the asking account's only, and that
// an account's purge and a stack's delete remove their own records.
func TestAccModuleConsumersOfEveryAccount(t *testing.T) {
	ctx := t.Context()
	c := newConsumerFixture(t)
	c.resolves(t, true, c.v10)
	other := c
	other.acct, other.stack = c.fixture.acct, kernel.NewULID()
	other.resolves(t, true, c.v10)
	count := func(want int, stacks ...kernel.ULID) {
		t.Helper()
		got, n, err := c.s.ConsumingStacks(ctx, c.acct, c.v10)
		if err != nil || n != want || !slices.Equal(got, stacks) {
			t.Errorf("ConsumingStacks = %v, %d, %v, want %v, %d", got, n, err, stacks, want)
		}
	}
	count(2, c.stack)
	if err := c.s.DeleteStackUse(ctx, other.acct, other.stack); err != nil {
		t.Fatal(err)
	}
	count(1, c.stack)
	for i, want := range []bool{false, true} {
		if done, err := c.s.PurgeUse(ctx, c.acct, 1); err != nil || done != want {
			t.Errorf("purge %d = %v, %v, want %v", i, done, err, want)
		}
	}
	count(0)
}

// TestAccModuleConsumersFollowTheirVersion checks that a deleted version
// takes its records with it, and that one deleted between a report's read
// of it and its record is left out rather than failing the report.
func TestAccModuleConsumersFollowTheirVersion(t *testing.T) {
	ctx := t.Context()
	c := newConsumerFixture(t)
	c.resolves(t, true, c.v10, c.v11)
	if _, err := c.s.DeleteVersion(ctx, c.fixture.acct, c.module, c.v11.ID); err != nil {
		t.Fatal(err)
	}
	c.check(t, "a deleted version", []string{"1.0.0"}, []string{"1.0.0"})

	recorded := make(chan error, 1)
	record := func() { recorded <- c.s.ReplaceUsed(t.Context(), c.use(), []version.Version{c.v10}) }
	if err := tx.Do(ctx, c.db, tx.Options{}, func(ctx context.Context) error {
		if _, err := c.s.DeleteVersion(ctx, c.fixture.acct, c.module, c.v10.ID); err != nil {
			return err
		}
		// The report is a transaction of its own, so it takes no context of
		// the delete's.
		go record()
		waitForLock(ctx, t, c.fixture)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := <-recorded; err != nil {
		t.Errorf("recording a version being deleted = %v", err)
	}
	c.check(t, "a version deleted meanwhile", nil, nil)
}

// TestUnitConsumersUnavailable calls every read and write of what stacks
// use while PostgreSQL cannot be reached: each answers
// kernel.ErrUnavailable.
func TestUnitConsumersUnavailable(t *testing.T) {
	t.Parallel()
	s := pg.New(unreachable(t), keys{})
	acct, id := kernel.NewAccountID(), kernel.NewULID()
	v := version.Version{Account: acct, Module: id, ID: id, Commit: registryapi.Commit{Hash: "c"}}
	u := consumer.Use{Account: acct, Stack: id, Run: id}
	for name, call := range map[string]func(ctx context.Context) error{
		"ReplaceUsed":           func(ctx context.Context) error { return s.ReplaceUsed(ctx, u, []version.Version{v}) },
		"ReplaceUsed with none": func(ctx context.Context) error { return s.ReplaceUsed(ctx, u, nil) },
		"SetEnded":              func(ctx context.Context) error { return s.SetEnded(ctx, u, true) },
		"DeleteStackUse":        func(ctx context.Context) error { return s.DeleteStackUse(ctx, acct, id) },
		"PurgeUse": func(ctx context.Context) error {
			_, err := s.PurgeUse(ctx, acct, 1)
			return err
		},
		"ConsumingStacks": func(ctx context.Context) error {
			_, _, err := s.ConsumingStacks(ctx, acct, v)
			return err
		},
		"UsedBy": func(ctx context.Context) error {
			_, err := s.UsedBy(ctx, acct, []kernel.ULID{id})
			return err
		},
	} {
		if err := call(t.Context()); !errors.Is(err, kernel.ErrUnavailable) {
			t.Errorf("%s = %v, want kernel.ErrUnavailable", name, err)
		}
	}
}
