package workspace

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/state/statetest"
)

// calls records the holds and opens of a fake Stacks and Store in order,
// each with whether its context carried a transaction; held is the stack
// the hold knows, and err fails the open. The lock methods are mem's.
type calls struct {
	*statetest.Store
	log  []string
	held kernel.ULID
	err  error
}

func (c *calls) Hold(ctx context.Context, _ kernel.AccountID, id kernel.ULID) error {
	c.log = append(c.log, "hold "+id.String()+statetest.InTx(ctx))
	if id != c.held {
		return stacksapi.ErrNotFound
	}
	return nil
}

func (c *calls) OpenWorkspace(ctx context.Context, _ kernel.AccountID, stack kernel.ULID, name string) error {
	c.log = append(c.log, "open "+stack.String()+"/"+name+statetest.InTx(ctx))
	return c.err
}

// TestUnitWorkspace checks that a workspace is opened after its stack is
// held, both in the caller's transaction, and that nothing is written
// outside a transaction, for a name the table refuses, or for a stack the
// account lacks.
func TestUnitWorkspace(t *testing.T) {
	acct, stack := kernel.NewAccountID(), kernel.NewULID()
	c := &calls{held: stack}
	s := New(Deps{Store: c, Stacks: c})
	err := statetest.InTransaction(t, func(ctx context.Context) error {
		return s.Open(ctx, acct, stack, "")
	})
	want := []string{"hold " + stack.String() + " in tx", "open " + stack.String() + "/ in tx"}
	if err != nil || strings.Join(c.log, "; ") != strings.Join(want, "; ") {
		t.Errorf("Workspace = %v after %v, want %v", err, c.log, want)
	}

	c.log = nil
	if err := s.Open(t.Context(), acct, stack, ""); !errors.Is(err, ErrNoTransaction) ||
		len(c.log) != 0 {
		t.Errorf("outside a transaction = %v after %v", err, c.log)
	}
	for _, name := range []string{strings.Repeat("a", MaxWorkspaceName+1), "\xff", "a\x00b"} {
		err := statetest.InTransaction(t, func(ctx context.Context) error {
			return s.Open(ctx, acct, stack, name)
		})
		if !errors.Is(err, ErrWorkspaceName) || len(c.log) != 0 {
			t.Errorf("name %q = %v after %v", name, err, c.log)
		}
	}
	if err := statetest.InTransaction(t, func(ctx context.Context) error {
		return s.Open(ctx, acct, stack, strings.Repeat("a", MaxWorkspaceName))
	}); err != nil {
		t.Errorf("the longest name = %v", err)
	}

	c.log = nil
	other := kernel.NewULID()
	err = statetest.InTransaction(t, func(ctx context.Context) error {
		return s.Open(ctx, acct, other, "")
	})
	if !errors.Is(err, stacksapi.ErrNotFound) || len(c.log) != 1 {
		t.Errorf("a stack the account lacks = %v after %v", err, c.log)
	}
	c.err = errors.New("down")
	if err := statetest.InTransaction(t, func(ctx context.Context) error {
		return s.Open(ctx, acct, stack, "")
	}); !errors.Is(err, c.err) {
		t.Errorf("a failing store = %v", err)
	}
}
