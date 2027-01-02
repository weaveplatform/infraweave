package contexts

import (
	"context"
	"errors"
	"slices"
	"testing"

	configapi "github.com/weaveplatform/infraweave/internal/configuration/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// detailStore answers the stack attachments of every context.
type detailStore struct {
	Store
	attached map[kernel.ULID][]Attachment
}

func (s detailStore) Elements(context.Context, kernel.AccountID, []Owner) (map[kernel.ULID][]Element, error) {
	return map[kernel.ULID][]Element{}, nil
}

func (s detailStore) Attachments(context.Context, kernel.AccountID, []kernel.ULID, bool) (map[kernel.ULID][]Attachment, error) {
	return s.attached, nil
}

// detailStacks answers every stack asked for, its slug "stack".
type detailStacks struct{ stacksapi.Stacks }

func (detailStacks) ByIDs(_ context.Context, _ kernel.AccountID, ids []kernel.ULID) (map[kernel.ULID]stacksapi.Stack, error) {
	out := map[kernel.ULID]stacksapi.Stack{}
	for _, id := range ids {
		out[id] = stacksapi.Stack{ID: id, Slug: "stack"}
	}
	return out, nil
}

// detailModules keeps modules by ID and the attachments of contexts to
// them; listErr and targetErr fail the reads.
type detailModules struct {
	configapi.ModuleAttachments
	modules            map[kernel.ULID]configapi.ModuleTarget
	rows               []configapi.ModuleContextAttachment
	listErr, targetErr error
}

func (m detailModules) ContextAttachments(_ context.Context, _ kernel.AccountID, ids ...kernel.ULID) ([]configapi.ModuleContextAttachment, error) {
	var out []configapi.ModuleContextAttachment
	for _, r := range m.rows {
		if slices.Contains(ids, r.Context) {
			out = append(out, r)
		}
	}
	return out, m.listErr
}

func (m detailModules) TargetByID(_ context.Context, _ kernel.AccountID, id kernel.ULID) (configapi.ModuleTarget, error) {
	if m.targetErr != nil {
		return configapi.ModuleTarget{}, m.targetErr
	}
	t, ok := m.modules[id]
	if !ok {
		return t, configapi.ErrNoModule
	}
	return t, nil
}

// TestUnitDetailsModules checks that a context's attachments list its
// modules among its stacks by priority, that one whose module is gone is
// left out, that a context no module attaches lists its stacks alone, and
// that a failed registry read fails the view.
func TestUnitDetailsModules(t *testing.T) {
	acct, stack, module, gone := kernel.NewAccountID(), kernel.NewULID(), kernel.NewULID(), kernel.NewULID()
	space := kernel.NewULID()
	both, only := Context{ID: kernel.NewULID()}, Context{ID: kernel.NewULID()}
	down := errors.New("registry down")
	registry := detailModules{
		modules: map[kernel.ULID]configapi.ModuleTarget{module: {ID: module, Slug: "vpc", Name: "VPC", Space: space}},
		rows: []configapi.ModuleContextAttachment{
			{ID: kernel.NewULID(), Context: both.ID, Module: module, Priority: 1, Auto: true},
			{ID: kernel.NewULID(), Context: both.ID, Module: gone},
		},
	}
	details := func(m configapi.ModuleAttachments) (Details, error) {
		s := New(Deps{Stacks: detailStacks{}, Store: detailStore{attached: map[kernel.ULID][]Attachment{
			both.ID: {{Context: both.ID, Stack: stack}, {Context: both.ID, Stack: stack, Priority: 2}},
			only.ID: {{Context: only.ID, Stack: stack}},
		}}})
		s.BindModules(m)
		return s.Details(t.Context(), acct, both, only)
	}
	slugs := func(d Details, c Context) []string {
		out := make([]string, 0, len(d.Attachments[c.ID]))
		for _, a := range d.Attachments[c.ID] {
			out = append(out, d.Stacks[a.Target()].Slug)
		}
		return out
	}

	d, err := details(registry)
	if err != nil {
		t.Fatal(err)
	}
	if got := slugs(d, both); !slices.Equal(got, []string{"stack", "vpc", "stack"}) {
		t.Fatalf("attached = %v", got)
	}
	if a := d.Attachments[both.ID][1]; a.Module != module || !a.Autoattached || d.Stacks[module].Space != space {
		t.Errorf("module attachment = %+v to %+v", a, d.Stacks[module])
	}
	if got := slugs(d, only); !slices.Equal(got, []string{"stack"}) {
		t.Errorf("attached to no module = %v", got)
	}

	if d, err = details(nil); err != nil || len(d.Attachments[both.ID]) != 2 {
		t.Errorf("no registry bound = %v, %v", d.Attachments, err)
	}
	for name, fail := range map[string]func(*detailModules){
		"attachments": func(m *detailModules) { m.listErr = down },
		"module":      func(m *detailModules) { m.targetErr = down },
	} {
		m := registry
		fail(&m)
		if _, err := details(m); !errors.Is(err, down) {
			t.Errorf("failed %s read = %v", name, err)
		}
	}
}
