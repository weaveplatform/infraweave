package trigger

import (
	"context"
	"errors"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// noStacks is an account with no stack.
type noStacks struct{ stacksapi.Stacks }

func (noStacks) BySlug(context.Context, kernel.AccountID, string) (stacksapi.Stack, error) {
	return stacksapi.Stack{}, stacksapi.ErrNotFound
}

// owners answers the module m, or the errors bySlug and request.
type owners struct {
	m                runsapi.Module
	bySlug, request  error
	asked, requested []string
}

func (o *owners) BySlug(_ context.Context, _ kernel.AccountID, slug string) (runsapi.ModuleRef, error) {
	o.asked = append(o.asked, slug)
	return runsapi.ModuleRef{ID: o.m.ID, Space: o.m.Space}, o.bySlug
}

func (o *owners) Request(_ context.Context, _ kernel.AccountID, id kernel.ULID) (runsapi.Module, []runsapi.ConfigElement, error) {
	o.requested = append(o.requested, id.String())
	return o.m, nil, o.request
}

// heldSpaces records the space a creation holds, and refuses it.
type heldSpaces struct {
	accessapi.Spaces

	held []kernel.ULID
}

var errHeld = errors.New("held")

func (h *heldSpaces) Hold(_ context.Context, _ kernel.AccountID, space kernel.ULID) error {
	h.held = append(h.held, space)
	return errHeld
}

// TestUnitTaskOnModule checks that a task whose ID no stack has answers
// as no stack while nothing reads modules, then asks the bound module
// owners: a module they lack and one that tracks no commit answer their
// errors, and a module they read is created as a run in the module's
// space, by a caller with no login named by its kind and ID.
func TestUnitTaskOnModule(t *testing.T) {
	t.Parallel()
	ctx, task := t.Context(), kernel.Task{Command: "echo hi"}
	spaces := &heldSpaces{}
	s := New(Deps{DB: creationDB{}, Stacks: noStacks{}, Spaces: spaces})
	p := kernel.Principal{AccountID: kernel.NewAccountID(), Kind: kernel.PrincipalAPIKey, ActorID: kernel.NewULID()}
	if _, err := s.Task(ctx, p, "terraform-aws-vpc", task); !errors.Is(err, stacksapi.ErrNotFound) {
		t.Errorf("a task with no stack and no module owners = %v", err)
	}
	m := runsapi.Module{
		ID: kernel.NewULID(), Slug: "terraform-aws-vpc", Space: kernel.NewULID(), Branch: "main",
		TrackedCommit: runsapi.Commit{Hash: "c1"},
	}
	o := &owners{m: m, bySlug: runsapi.ErrNoModule}
	s.BindModuleOwners(o)
	if _, err := s.Task(ctx, p, "terraform-aws-vpc", task); !errors.Is(err, runsapi.ErrNoModule) || len(o.requested) != 0 {
		t.Errorf("a task on no module = %v, requested %v", err, o.requested)
	}
	o.bySlug, o.request = nil, runsapi.ErrModuleNoCommit
	if _, err := s.Task(ctx, p, "terraform-aws-vpc", task); !errors.Is(err, runsapi.ErrModuleNoCommit) {
		t.Errorf("a task on a module that tracks no commit = %v", err)
	}
	o.request = nil
	if _, err := s.Task(ctx, p, "terraform-aws-vpc", task); !errors.Is(err, errHeld) {
		t.Errorf("a task on a module = %v, want the creation's hold of its space", err)
	}
	if len(spaces.held) != 1 || spaces.held[0] != m.Space {
		t.Errorf("the creation held %v, want the module's space %s", spaces.held, m.Space)
	}
}
