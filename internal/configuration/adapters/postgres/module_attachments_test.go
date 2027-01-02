package postgres_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	configapi "github.com/weaveplatform/infraweave/internal/configuration/api"
	"github.com/weaveplatform/infraweave/internal/configuration/core/contexts"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
)

var errRegistry = errors.New("registry down")

// registry keeps an account's modules by slug and their context
// attachments in memory, as the registry domain keeps them; the method
// fail names fails with errRegistry.
type registry struct {
	mu      sync.Mutex
	modules map[string]configapi.ModuleTarget
	rows    []configapi.ModuleContextAttachment
	fail    string
}

func (r *registry) err(method string) error {
	if r.fail == method {
		return errRegistry
	}
	return nil
}

func (r *registry) Target(_ context.Context, _ kernel.AccountID, slug string) (configapi.ModuleTarget, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.err("Target"); err != nil {
		return configapi.ModuleTarget{}, err
	}
	m, ok := r.modules[slug]
	if !ok {
		return configapi.ModuleTarget{}, configapi.ErrNoModule
	}
	return m, nil
}

func (r *registry) TargetByID(_ context.Context, _ kernel.AccountID, id kernel.ULID) (configapi.ModuleTarget, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.err("TargetByID"); err != nil {
		return configapi.ModuleTarget{}, err
	}
	for _, m := range r.modules {
		if m.ID == id {
			return m, nil
		}
	}
	return configapi.ModuleTarget{}, configapi.ErrNoModule
}

func (r *registry) AttachContext(_ context.Context, a configapi.ModuleContextAttachment) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.err("AttachContext"); err != nil {
		return err
	}
	for i, row := range r.rows {
		if row.Module == a.Module && row.Context == a.Context {
			if !a.Auto {
				r.rows[i].Priority = a.Priority
			}
			r.rows[i].Auto = row.Auto && a.Auto
			return nil
		}
	}
	r.rows = append(r.rows, a)
	return nil
}

func (r *registry) DetachContext(_ context.Context, _ kernel.AccountID, id kernel.ULID) (configapi.ModuleContextAttachment, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.err("DetachContext"); err != nil {
		return configapi.ModuleContextAttachment{}, false, err
	}
	for i, row := range r.rows {
		if row.ID == id {
			r.rows = slices.Delete(r.rows, i, i+1)
			return row, true, nil
		}
	}
	return configapi.ModuleContextAttachment{}, false, nil
}

func (r *registry) ContextAttachment(_ context.Context, _ kernel.AccountID, id kernel.ULID) (configapi.ModuleContextAttachment, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, row := range r.rows {
		if row.ID == id {
			return row, true, r.err("ContextAttachment")
		}
	}
	return configapi.ModuleContextAttachment{}, false, r.err("ContextAttachment")
}

// where lists the attachments keep keeps, for method.
func (r *registry) where(method string, keep func(configapi.ModuleContextAttachment) bool) ([]configapi.ModuleContextAttachment, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.err(method); err != nil {
		return nil, err
	}
	var out []configapi.ModuleContextAttachment
	for _, row := range r.rows {
		if keep(row) {
			out = append(out, row)
		}
	}
	return out, nil
}

func (r *registry) ContextAttachments(_ context.Context, _ kernel.AccountID, cs ...kernel.ULID) ([]configapi.ModuleContextAttachment, error) {
	return r.where("ContextAttachments", func(a configapi.ModuleContextAttachment) bool { return slices.Contains(cs, a.Context) })
}

func (r *registry) ModuleContexts(_ context.Context, _ kernel.AccountID, m kernel.ULID) ([]configapi.ModuleContextAttachment, error) {
	return r.where("ModuleContexts", func(a configapi.ModuleContextAttachment) bool { return a.Module == m })
}

func (r *registry) ContextDeleted(_ context.Context, _ kernel.AccountID, c kernel.ULID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rows = slices.DeleteFunc(r.rows, func(a configapi.ModuleContextAttachment) bool { return a.Context == c })
	return nil
}

func (r *registry) Labelled(_ context.Context, _ kernel.AccountID, spaces []kernel.ULID) ([]configapi.ModuleTarget, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.err("Labelled"); err != nil {
		return nil, err
	}
	var out []configapi.ModuleTarget
	for _, m := range r.modules {
		if slices.Contains(spaces, m.Space) {
			out = append(out, m)
		}
	}
	return out, nil
}

func (r *registry) HandAttached(context.Context, kernel.AccountID) ([]configapi.ModuleHandAttachment, error) {
	hand, err := r.where("HandAttached", func(a configapi.ModuleContextAttachment) bool { return !a.Auto })
	out := make([]configapi.ModuleHandAttachment, 0, len(hand))
	for _, a := range hand {
		for _, m := range r.modules {
			if m.ID == a.Module {
				out = append(out, configapi.ModuleHandAttachment{Module: m, Entity: a.Context})
			}
		}
	}
	return out, err
}

func (r *registry) SetElement(context.Context, kernel.AccountID, kernel.ULID, configapi.Element) error {
	return r.err("SetElement")
}

func (r *registry) DeleteElement(context.Context, kernel.AccountID, kernel.ULID, string) (bool, error) {
	return false, r.err("DeleteElement")
}

func (r *registry) Element(context.Context, kernel.AccountID, kernel.ULID, string) (configapi.Element, bool, error) {
	return configapi.Element{}, false, r.err("Element")
}

func (r *registry) Elements(context.Context, kernel.AccountID, kernel.ULID) ([]configapi.Element, error) {
	return nil, r.err("Elements")
}

// setLabels gives the module slug labels.
func (r *registry) setLabels(slug string, labels ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m := r.modules[slug]
	m.Labels = labels
	r.modules[slug] = m
}

// attachedTo lists the slugs of the contexts attached to module, an
// automatic one marked "auto:", sorted.
func (r *registry) attachedTo(t *testing.T, f *fixture, module string) []string {
	t.Helper()
	as, err := r.ModuleContexts(t.Context(), f.acct, r.modules[module].ID)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]kernel.ULID, len(as))
	for i, a := range as {
		ids[i] = a.Context
	}
	cs, err := f.store.ByIDs(t.Context(), f.acct, ids)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(as))
	for _, a := range as {
		slug := cs[a.Context].Slug
		if a.Auto {
			slug = "auto:" + slug
		}
		out = append(out, slug)
	}
	slices.Sort(out)
	return out
}

// moduleFixture is the fixture with the registry bound and its module
// terraform-aws-vpc in app, labelled infra.
func moduleFixture(t *testing.T) (*fixture, *registry) {
	t.Helper()
	f := newFixture(t)
	r := &registry{modules: map[string]configapi.ModuleTarget{
		"terraform-aws-vpc": {ID: kernel.NewULID(), Slug: "terraform-aws-vpc", Name: "vpc", Space: f.sp["app"], Labels: []string{"infra"}},
	}}
	f.svc.BindModules(r)
	return f, r
}

// TestAccModuleContextAutoattach attaches a context automatically to the
// modules in its reach that its autoattach label names, follows label
// changes on the context's side and on the module's, and leaves an
// attachment made by hand alone.
func TestAccModuleContextAutoattach(t *testing.T) {
	ctx := t.Context()
	f, r := moduleFixture(t)
	f.labelled(t, "Auto", "team", "autoattach:infra")
	f.create(t, "Hand", "team")
	if _, _, err := f.svc.Attach(ctx, f.admin, "hand", "terraform-aws-vpc", 3); err != nil {
		t.Fatal(err)
	}
	if got := r.attachedTo(t, f, "terraform-aws-vpc"); !reflect.DeepEqual(got, []string{"auto:auto", "hand"}) {
		t.Fatalf("vpc, labelled infra, attaches %v", got)
	}
	f.relabel(t, "hand", "Hand", "team", "autoattach:infra")
	f.relabel(t, "auto", "Auto", "team")
	if got := r.attachedTo(t, f, "terraform-aws-vpc"); !reflect.DeepEqual(got, []string{"hand"}) {
		t.Errorf("vpc, auto's label removed, attaches %v", got)
	}

	f.relabel(t, "auto", "Auto", "team", "autoattach:infra")
	r.setLabels("terraform-aws-vpc")
	vpc := r.modules["terraform-aws-vpc"].ID
	if err := f.svc.ModuleChanged(ctx, f.acct, vpc); err != nil {
		t.Fatal(err)
	}
	if got := r.attachedTo(t, f, "terraform-aws-vpc"); !reflect.DeepEqual(got, []string{"hand"}) {
		t.Errorf("vpc, unlabelled, attaches %v", got)
	}
	r.setLabels("terraform-aws-vpc", "infra")
	if err := f.svc.ModuleChanged(ctx, f.acct, vpc); err != nil {
		t.Fatal(err)
	}
	if got := r.attachedTo(t, f, "terraform-aws-vpc"); !reflect.DeepEqual(got, []string{"auto:auto", "hand"}) {
		t.Errorf("vpc, labelled again, attaches %v", got)
	}
	if err := f.svc.ModuleChanged(ctx, f.acct, kernel.NewULID()); err != nil {
		t.Errorf("ModuleChanged of a deleted module = %v", err)
	}
}

// TestAccModuleContextMoves names the contexts attached to a module by
// hand that a move of the module would cut off, leaving out an automatic
// one, and refuses moving a context out of the reach of a module attached
// to it by hand.
func TestAccModuleContextMoves(t *testing.T) {
	ctx := t.Context()
	f, r := moduleFixture(t)
	f.labelled(t, "Auto", "team", "autoattach:infra")
	f.create(t, "Hand", "team")
	if _, _, err := f.svc.Attach(ctx, f.admin, "hand", "terraform-aws-vpc", 3); err != nil {
		t.Fatal(err)
	}
	vpc := r.modules["terraform-aws-vpc"].ID
	guard := f.svc.ModuleGuard()
	if lost, err := guard.LostOnMove(ctx, f.acct, vpc, f.sp["hidden"]); err != nil || !reflect.DeepEqual(lost, []string{"context hand"}) {
		t.Errorf("moving vpc to hidden loses %v, %v", lost, err)
	}
	if lost, err := guard.LostOnMove(ctx, f.acct, kernel.NewULID(), f.sp["hidden"]); err != nil || lost != nil {
		t.Errorf("moving a module attached to nothing loses %v, %v", lost, err)
	}
	_, err := f.svc.Update(ctx, f.admin, "hand", kernel.Expect{}, contexts.Input{Space: "hidden", Name: "Hand"}, false)
	if inv, ok := errors.AsType[*kernel.Invalid](err); !ok || !strings.Contains(inv.Detail, "module terraform-aws-vpc would no longer reach context hand") {
		t.Errorf("moving hand out of vpc's reach = %v", err)
	}
	if _, err := f.svc.Update(ctx, f.admin, "auto", kernel.Expect{}, contexts.Input{
		Space: "hidden", Name: "Auto", Labels: []string{"autoattach:infra"},
	}, false); err != nil {
		t.Errorf("moving auto, attached automatically alone = %v", err)
	}
	if _, err := f.svc.ModuleAttachable(ctx, f.admin, "absent", search.Input{}); !isMissing(err, "module") {
		t.Errorf("ModuleAttachable of an absent module = %v", err)
	}
	f.svc.BindModules(nil)
	if _, err := f.svc.ModuleAttachable(ctx, f.admin, "terraform-aws-vpc", search.Input{}); !isMissing(err, "module") {
		t.Errorf("ModuleAttachable with no registry bound = %v", err)
	}
}

func isMissing(err error, kind string) bool {
	m, ok := errors.AsType[*contexts.Missing](err)
	return ok && m.Kind == kind
}

// TestAccModuleContextStepFailures checks that each module path fails,
// rather than passes or refuses, when one registry call or a read of the
// space tree it makes fails.
func TestAccModuleContextStepFailures(t *testing.T) {
	type state struct {
		f *fixture
		r *registry
	}
	setUp := func(t *testing.T) *state {
		t.Helper()
		f, r := moduleFixture(t)
		f.labelled(t, "Auto", "team", "autoattach:infra")
		f.create(t, "Hand", "team")
		f.create(t, "Spare", "team")
		if _, _, err := f.svc.Attach(t.Context(), f.admin, "hand", "terraform-aws-vpc", 3); err != nil {
			t.Fatal(err)
		}
		return &state{f: f, r: r}
	}
	result := func(_ any, err error) error { return err }
	calls := map[string]func(ctx context.Context, s *state) error{
		"create labelled": func(ctx context.Context, s *state) error {
			return result(s.f.svc.Create(ctx, s.f.admin, contexts.Input{Space: "team", Name: "New", Labels: []string{"autoattach:infra"}}))
		},
		"relabel auto": func(ctx context.Context, s *state) error {
			return result(s.f.svc.Update(ctx, s.f.admin, "auto", kernel.Expect{}, contexts.Input{Space: "team", Name: "Auto"}, false))
		},
		"move hand": func(ctx context.Context, s *state) error {
			return result(s.f.svc.Update(ctx, s.f.admin, "hand", kernel.Expect{}, contexts.Input{Space: "acme", Name: "Hand"}, false))
		},
		"attach": func(ctx context.Context, s *state) error {
			_, _, err := s.f.svc.Attach(ctx, s.f.admin, "spare", "terraform-aws-vpc", 1)
			return err
		},
		"module changed": func(ctx context.Context, s *state) error {
			return s.f.svc.ModuleChanged(ctx, s.f.acct, s.r.modules["terraform-aws-vpc"].ID)
		},
		"module move": func(ctx context.Context, s *state) error {
			return result(s.f.svc.ModuleGuard().LostOnMove(ctx, s.f.acct, s.r.modules["terraform-aws-vpc"].ID, s.f.sp["hidden"]))
		},
		"attachable": func(ctx context.Context, s *state) error {
			return result(s.f.svc.ModuleAttachable(ctx, s.f.admin, "terraform-aws-vpc", search.Input{}))
		},
	}
	registryCall := func(method string) func(*state) { return func(s *state) { s.r.fail = method } }
	for name, c := range map[string]struct {
		fail  func(*state)
		calls []string
	}{
		"Target":             {registryCall("Target"), []string{"attach", "attachable"}},
		"TargetByID":         {registryCall("TargetByID"), []string{"module changed", "move hand"}},
		"Labelled":           {registryCall("Labelled"), []string{"create labelled"}},
		"ContextAttachments": {registryCall("ContextAttachments"), []string{"create labelled", "relabel auto", "attach"}},
		"AttachContext":      {registryCall("AttachContext"), []string{"create labelled", "attach"}},
		"DetachContext":      {registryCall("DetachContext"), []string{"relabel auto"}},
		"ModuleContexts":     {registryCall("ModuleContexts"), []string{"module changed", "module move"}},
		"spaces": {
			func(s *state) { s.f.spaces.err = errRegistry },
			[]string{"create labelled", "attach", "module changed", "module move", "attachable"},
		},
	} {
		for _, call := range c.calls {
			s := setUp(t)
			c.fail(s)
			if err := calls[call](t.Context(), s); !errors.Is(err, errRegistry) {
				t.Errorf("%s with %s failing = %v", call, name, err)
			}
		}
	}
}
