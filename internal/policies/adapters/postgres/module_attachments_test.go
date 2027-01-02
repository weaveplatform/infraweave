package postgres_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/rego"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/internal/policies/core/policy"
)

var errRegistry = errors.New("registry down")

// registry keeps an account's modules by slug and their policy
// attachments in memory, as the registry domain keeps them; every call
// fails with errRegistry while down is set, and the method fail names
// fails alone.
type registry struct {
	mu      sync.Mutex
	acct    kernel.AccountID
	modules map[string]policyapi.Module
	rows    []policyapi.ModulePolicyAttachment
	down    bool
	fail    string
}

// broken reports whether method fails; the caller holds mu.
func (r *registry) broken(method string) bool { return r.down || r.fail == method }

func (r *registry) Target(_ context.Context, acct kernel.AccountID, slug string) (policyapi.Module, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.broken("Target") {
		return policyapi.Module{}, errRegistry
	}
	m, ok := r.modules[slug]
	if !ok || acct != r.acct {
		return policyapi.Module{}, policyapi.ErrNoModule
	}
	return m, nil
}

func (r *registry) TargetByID(_ context.Context, acct kernel.AccountID, id kernel.ULID) (policyapi.Module, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.broken("TargetByID") {
		return policyapi.Module{}, errRegistry
	}
	for _, m := range r.modules {
		if m.ID == id && acct == r.acct {
			return m, nil
		}
	}
	return policyapi.Module{}, policyapi.ErrNoModule
}

func (r *registry) AttachPolicy(_ context.Context, a policyapi.ModulePolicyAttachment) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.broken("AttachPolicy") {
		return errRegistry
	}
	for i, row := range r.rows {
		if row.Module == a.Module && row.Policy == a.Policy {
			r.rows[i].Auto = row.Auto && a.Auto
			return nil
		}
	}
	r.rows = append(r.rows, a)
	return nil
}

func (r *registry) DetachPolicy(_ context.Context, _ kernel.AccountID, id kernel.ULID) (policyapi.ModulePolicyAttachment, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.broken("DetachPolicy") {
		return policyapi.ModulePolicyAttachment{}, false, errRegistry
	}
	for i, row := range r.rows {
		if row.ID == id {
			r.rows = slices.Delete(r.rows, i, i+1)
			return row, true, nil
		}
	}
	return policyapi.ModulePolicyAttachment{}, false, nil
}

func (r *registry) PolicyAttachment(_ context.Context, _ kernel.AccountID, id kernel.ULID) (policyapi.ModulePolicyAttachment, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.broken("PolicyAttachment") {
		return policyapi.ModulePolicyAttachment{}, false, errRegistry
	}
	for _, row := range r.rows {
		if row.ID == id {
			return row, true, nil
		}
	}
	return policyapi.ModulePolicyAttachment{}, false, nil
}

// where lists the attachments keep keeps, for method.
func (r *registry) where(method string, keep func(policyapi.ModulePolicyAttachment) bool) ([]policyapi.ModulePolicyAttachment, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.broken(method) {
		return nil, errRegistry
	}
	var out []policyapi.ModulePolicyAttachment
	for _, row := range r.rows {
		if keep(row) {
			out = append(out, row)
		}
	}
	return out, nil
}

func (r *registry) PolicyAttachments(_ context.Context, _ kernel.AccountID, policies ...kernel.ULID) ([]policyapi.ModulePolicyAttachment, error) {
	return r.where("PolicyAttachments", func(a policyapi.ModulePolicyAttachment) bool { return slices.Contains(policies, a.Policy) })
}

func (r *registry) ModulePolicies(_ context.Context, _ kernel.AccountID, module kernel.ULID) ([]policyapi.ModulePolicyAttachment, error) {
	return r.where("ModulePolicies", func(a policyapi.ModulePolicyAttachment) bool { return a.Module == module })
}

func (r *registry) PolicyDeleted(_ context.Context, _ kernel.AccountID, policy kernel.ULID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rows = slices.DeleteFunc(r.rows, func(a policyapi.ModulePolicyAttachment) bool { return a.Policy == policy })
	return nil
}

func (r *registry) Labelled(_ context.Context, _ kernel.AccountID, spaces []kernel.ULID) ([]policyapi.Module, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.broken("Labelled") {
		return nil, errRegistry
	}
	var out []policyapi.Module
	for _, m := range r.modules {
		if slices.Contains(spaces, m.Space) {
			out = append(out, m)
		}
	}
	return out, nil
}

func (r *registry) HandAttached(context.Context, kernel.AccountID) ([]policyapi.ModuleHandAttachment, error) {
	hand, err := r.where("HandAttached", func(a policyapi.ModulePolicyAttachment) bool { return !a.Auto })
	out := make([]policyapi.ModuleHandAttachment, 0, len(hand))
	for _, a := range hand {
		for _, m := range r.modules {
			if m.ID == a.Module {
				out = append(out, policyapi.ModuleHandAttachment{Module: m, Entity: a.Policy})
			}
		}
	}
	return out, err
}

// setLabels gives the module slug labels.
func (r *registry) setLabels(slug string, labels ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m := r.modules[slug]
	m.Labels = labels
	r.modules[slug] = m
}

// attachedTo lists the policies attached to module, an automatic one
// marked "auto:", by name.
func (r *registry) attachedTo(t *testing.T, f *fixture, module string) []string {
	t.Helper()
	as, err := r.ModulePolicies(t.Context(), f.principal.AccountID, r.modules[module].ID)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(as))
	for _, a := range as {
		row, err := f.svc.Get(t.Context(), f.principal.AccountID, a.Policy.String())
		if err != nil {
			t.Fatal(err)
		}
		name := row.Name
		if a.Auto {
			name = "auto:" + name
		}
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

// moduleFixture is the fixture with a space hidden, below the top space
// and inheriting nothing, and the registry bound with terraform-aws-vpc in
// team, labelled prod, and terraform-aws-net in hidden.
func moduleFixture(t *testing.T) (*fixture, *registry) {
	t.Helper()
	f := newFixture(t)
	acct := f.principal.AccountID
	hidden := kernel.NewULID()
	f.spaces.nodes = append(f.spaces.nodes, accessapi.SpaceNode{ID: hidden, Slug: "hidden", Name: "Hidden", Parent: acct.ULID})
	f.authz.readable = append(f.authz.readable, hidden)
	r := &registry{acct: acct, modules: map[string]policyapi.Module{
		"terraform-aws-vpc": {ID: kernel.NewULID(), Slug: "terraform-aws-vpc", Name: "vpc", Space: f.spaces.nodes[1].ID, Labels: []string{"prod"}},
		"terraform-aws-net": {ID: kernel.NewULID(), Slug: "terraform-aws-net", Name: "net", Space: hidden},
	}}
	f.svc.BindModules(r)
	return f, r
}

func (f *fixture) policy(t *testing.T, name, space string, kind rego.Type, labels ...string) policy.Policy {
	t.Helper()
	p, err := f.svc.Create(t.Context(), f.principal, policy.Input{
		Name: name, Space: space, Type: kind, Body: "package infraweave\n", Labels: labels,
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func isMissing(err error, kind string) bool {
	m, ok := errors.AsType[*policy.Missing](err)
	return ok && m.Kind == kind
}

func isInvalid(err error, detail string) bool {
	inv, ok := errors.AsType[*kernel.Invalid](err)
	return ok && strings.Contains(inv.Detail, detail)
}

// TestAccModulePolicyAttach attaches a policy to a module by hand, and
// refuses a task policy, a policy outside the module's reach and a module
// the account lacks; reads the attachment under its module alone; and
// lists as candidates the module's reach but task policies.
func TestAccModulePolicyAttach(t *testing.T) {
	ctx := t.Context()
	f, r := moduleFixture(t)
	p := f.principal
	plan := f.policy(t, "Plan", "", rego.Plan)
	task := f.policy(t, "Task", "", rego.Task)
	hidden := f.policy(t, "Hidden", "hidden", rego.Plan)

	a, st, err := f.svc.Attach(ctx, p, plan.ID.String(), "terraform-aws-vpc")
	if err != nil || a.Module != r.modules["terraform-aws-vpc"].ID || a.Autoattached || st.Slug != "terraform-aws-vpc" {
		t.Fatalf("Attach to the module = %+v, %+v, %v", a, st, err)
	}
	if _, _, err := f.svc.Attach(ctx, p, task.ID.String(), "terraform-aws-vpc"); !isInvalid(err, "task run policies") {
		t.Errorf("Attach of a task policy = %v", err)
	}
	if _, _, err := f.svc.Attach(ctx, p, hidden.ID.String(), "terraform-aws-vpc"); !isInvalid(err, "cannot reach") {
		t.Errorf("Attach of a policy out of reach = %v", err)
	}
	if _, _, err := f.svc.Attach(ctx, p, plan.ID.String(), "absent"); !isMissing(err, "stack") {
		t.Errorf("Attach to an absent module = %v", err)
	}

	got, row, err := f.svc.ModuleAttachment(ctx, p, "terraform-aws-vpc", a.ID.String())
	if err != nil || got.ID != a.ID || row.ID != plan.ID {
		t.Errorf("ModuleAttachment = %+v, %+v, %v", got, row, err)
	}
	if _, _, err := f.svc.ModuleAttachment(ctx, p, "terraform-aws-net", a.ID.String()); !isMissing(err, "policy attachment") {
		t.Errorf("ModuleAttachment under another module = %v", err)
	}
	if _, _, err := f.svc.ModuleAttachment(ctx, p, "absent", a.ID.String()); !isMissing(err, "module") {
		t.Errorf("ModuleAttachment under an absent module = %v", err)
	}

	res, err := f.svc.ModuleCandidates(ctx, p, "terraform-aws-vpc", search.Input{})
	names := make([]string, 0, len(res.Edges))
	for _, e := range res.Edges {
		names = append(names, e.Node.Name)
	}
	slices.Sort(names)
	if err != nil || !reflect.DeepEqual(names, []string{"Plan"}) {
		t.Errorf("ModuleCandidates = %v, %v; want the plan policy alone", names, err)
	}
	if _, err := f.svc.ModuleCandidates(ctx, p, "absent", search.Input{}); !isMissing(err, "module") {
		t.Errorf("ModuleCandidates of an absent module = %v", err)
	}
	r.mu.Lock()
	net := r.modules["terraform-aws-net"]
	net.Space = kernel.NewULID()
	r.modules["terraform-aws-net"] = net
	r.mu.Unlock()
	if _, err := f.svc.ModuleCandidates(ctx, p, "terraform-aws-net", search.Input{}); !isMissing(err, "module") {
		t.Errorf("ModuleCandidates of a module in an unknown space = %v", err)
	}

	unbound := f.service(f.events)
	if _, err := unbound.ModuleCandidates(ctx, p, "terraform-aws-vpc", search.Input{}); !isMissing(err, "module") {
		t.Errorf("ModuleCandidates with no registry bound = %v", err)
	}
}

// TestAccModulePolicyAutoattach attaches a policy automatically to the
// modules in its reach that its autoattach label names, follows label
// changes on the policy's side and on the module's, leaves an attachment
// made by hand alone, and previews the modules a label reaches.
func TestAccModulePolicyAutoattach(t *testing.T) {
	ctx := t.Context()
	f, r := moduleFixture(t)
	p := f.principal
	acct := p.AccountID
	auto := f.policy(t, "Auto", "", rego.Plan, "autoattach:prod")
	if got := r.attachedTo(t, f, "terraform-aws-vpc"); !reflect.DeepEqual(got, []string{"auto:Auto"}) {
		t.Fatalf("vpc, labelled prod, attaches %v", got)
	}
	if got := r.attachedTo(t, f, "terraform-aws-net"); len(got) != 0 {
		t.Errorf("net, in a space that inherits nothing, attaches %v", got)
	}

	if _, err := f.svc.Update(ctx, p, auto.ID.String(), kernel.Expect{}, policy.Input{
		Name: "Auto", Type: rego.Plan, Body: "package infraweave\n",
	}); err != nil {
		t.Fatal(err)
	}
	if got := r.attachedTo(t, f, "terraform-aws-vpc"); len(got) != 0 {
		t.Errorf("vpc, the policy's label removed, attaches %v", got)
	}

	hand := f.policy(t, "Hand", "", rego.Plan)
	if _, _, err := f.svc.Attach(ctx, p, hand.ID.String(), "terraform-aws-vpc"); err != nil {
		t.Fatal(err)
	}
	f.policy(t, "Every", "", rego.Plan, "autoattach:*")
	f.policy(t, "Infra", "", rego.Plan, "autoattach:infra")
	r.setLabels("terraform-aws-vpc", "infra")
	vpc := r.modules["terraform-aws-vpc"].ID
	if err := f.svc.ModuleChanged(ctx, acct, vpc); err != nil {
		t.Fatal(err)
	}
	if got := r.attachedTo(t, f, "terraform-aws-vpc"); !reflect.DeepEqual(got, []string{"Hand", "auto:Every", "auto:Infra"}) {
		t.Errorf("vpc, labelled infra, attaches %v", got)
	}
	r.setLabels("terraform-aws-vpc")
	if err := f.svc.ModuleChanged(ctx, acct, vpc); err != nil {
		t.Fatal(err)
	}
	if got := r.attachedTo(t, f, "terraform-aws-vpc"); !reflect.DeepEqual(got, []string{"Hand", "auto:Every"}) {
		t.Errorf("vpc, unlabelled, attaches %v", got)
	}
	if err := f.svc.ModuleChanged(ctx, acct, kernel.NewULID()); err != nil {
		t.Errorf("ModuleChanged of a deleted module = %v", err)
	}

	r.setLabels("terraform-aws-vpc", "prod")
	preview, err := f.svc.Preview(ctx, p, "root", []string{"autoattach:prod"})
	var modules []string
	for _, s := range preview.Sample {
		if s.Module {
			modules = append(modules, s.Slug)
		}
	}
	if err != nil || !reflect.DeepEqual(modules, []string{"terraform-aws-vpc"}) {
		t.Errorf("Preview of autoattach:prod reaches the modules %v, %v", modules, err)
	}
}

// TestAccModulePolicyMoves names the policies attached to a module by
// hand that a move of the module would cut off, leaving out an automatic
// one, which follows the move, and refuses moving a
// policy out of the reach of a module attached to it by hand.
func TestAccModulePolicyMoves(t *testing.T) {
	ctx := t.Context()
	f, r := moduleFixture(t)
	p := f.principal
	acct := p.AccountID
	team := f.spaces.nodes[1].ID
	hidden := f.spaces.nodes[2].ID
	local := f.policy(t, "Local", "team", rego.Plan)
	top := f.policy(t, "Top", "", rego.Plan)
	f.policy(t, "Auto", "team", rego.Plan, "autoattach:prod")
	for _, row := range []policy.Policy{local, top} {
		if _, _, err := f.svc.Attach(ctx, p, row.ID.String(), "terraform-aws-vpc"); err != nil {
			t.Fatal(err)
		}
	}
	vpc := r.modules["terraform-aws-vpc"].ID
	guard := f.svc.ModuleGuard()
	if lost, err := guard.LostOnMove(ctx, acct, vpc, hidden); err != nil || !reflect.DeepEqual(lost, []string{"policy Local", "policy Top"}) {
		t.Errorf("moving vpc to hidden loses %v, %v", lost, err)
	}
	if lost, err := guard.LostOnMove(ctx, acct, vpc, team); err != nil || len(lost) != 0 {
		t.Errorf("moving vpc within team loses %v, %v", lost, err)
	}
	if lost, err := guard.LostOnMove(ctx, acct, r.modules["terraform-aws-net"].ID, team); err != nil || lost != nil {
		t.Errorf("moving net, attached to nothing, loses %v, %v", lost, err)
	}
	_, err := f.svc.Update(ctx, p, top.ID.String(), kernel.Expect{}, policy.Input{
		Name: "Top", Space: "hidden", Type: rego.Plan, Body: "package infraweave\n",
	})
	if !isInvalid(err, "module terraform-aws-vpc would no longer reach policy Top") {
		t.Errorf("moving Top out of vpc's reach = %v", err)
	}
}

// TestAccModulePolicyView answers the policies a module's view shows by
// name: those attached by hand and those whose automatic match still
// holds, leaving out an automatic attachment whose label no longer
// matches.
func TestAccModulePolicyView(t *testing.T) {
	ctx := t.Context()
	f, r := moduleFixture(t)
	p := f.principal
	beta := f.policy(t, "Beta", "", rego.Plan)
	alpha := f.policy(t, "Alpha", "", rego.Plan)
	stale := f.policy(t, "Stale", "", rego.Plan, "autoattach:dev")
	vpc := r.modules["terraform-aws-vpc"]
	as := []policyapi.ModulePolicyAttachment{
		{ID: kernel.NewULID(), Module: vpc.ID, Policy: beta.ID},
		{ID: kernel.NewULID(), Module: vpc.ID, Policy: alpha.ID},
		{ID: kernel.NewULID(), Module: vpc.ID, Policy: stale.ID, Auto: true},
	}
	got, err := f.svc.ModuleView().AttachedPolicies(ctx, p, vpc, as)
	names := make([]string, 0, len(got))
	for _, a := range got {
		names = append(names, a.Name)
	}
	if err != nil || !reflect.DeepEqual(names, []string{"Alpha", "Beta"}) {
		t.Errorf("AttachedPolicies = %v, %v", names, err)
	}
	if got, err := f.svc.ModuleView().AttachedPolicies(ctx, p, vpc, nil); err != nil || got == nil || len(got) != 0 {
		t.Errorf("AttachedPolicies of none = %v, %v; want an empty list", got, err)
	}
	f.spaces.treeErr = errRegistry
	if _, err := f.svc.ModuleView().AttachedPolicies(ctx, p, vpc, as); !errors.Is(err, errRegistry) {
		t.Errorf("AttachedPolicies with the space tree down = %v", err)
	}
	f.spaces.treeErr = nil
	f.authz.reachErr = errRegistry
	if _, err := f.svc.ModuleView().AttachedPolicies(ctx, p, vpc, as); !errors.Is(err, errRegistry) {
		t.Errorf("AttachedPolicies with the authorizer down = %v", err)
	}
}

// TestAccModulePolicyRegistryDown checks that every module path fails,
// rather than answering a missing module or an empty list, while the
// registry cannot be read.
func TestAccModulePolicyRegistryDown(t *testing.T) {
	ctx := t.Context()
	f, r := moduleFixture(t)
	p := f.principal
	acct := p.AccountID
	plan := f.policy(t, "Plan", "", rego.Plan)
	a, _, err := f.svc.Attach(ctx, p, plan.ID.String(), "terraform-aws-vpc")
	if err != nil {
		t.Fatal(err)
	}
	vpc := r.modules["terraform-aws-vpc"].ID
	r.down = true
	result := func(_ any, err error) error { return err }
	for name, call := range map[string]func() error{
		"Create": func() error {
			return result(f.svc.Create(ctx, p, policy.Input{
				Name: "Auto", Type: rego.Plan, Body: "package infraweave\n", Labels: []string{"autoattach:prod"},
			}))
		},
		"Attach": func() error {
			_, _, err := f.svc.Attach(ctx, p, plan.ID.String(), "terraform-aws-vpc")
			return err
		},
		"ModuleAttachment": func() error {
			_, _, err := f.svc.ModuleAttachment(ctx, p, "terraform-aws-vpc", a.ID.String())
			return err
		},
		"ModuleCandidates": func() error {
			return result(f.svc.ModuleCandidates(ctx, p, "terraform-aws-vpc", search.Input{}))
		},
		"ModuleChanged": func() error { return f.svc.ModuleChanged(ctx, acct, vpc) },
		"LostOnMove":    func() error { return result(f.svc.ModuleGuard().LostOnMove(ctx, acct, vpc, acct.ULID)) },
		"Preview":       func() error { return result(f.svc.Preview(ctx, p, "root", []string{"autoattach:prod"})) },
		"Update": func() error {
			return result(f.svc.Update(ctx, p, plan.ID.String(), kernel.Expect{}, policy.Input{
				Name: "Plan", Space: "team", Type: rego.Plan, Body: "package infraweave\n",
			}))
		},
	} {
		if err := call(); !errors.Is(err, errRegistry) {
			t.Errorf("%s with the registry down = %v", name, err)
		}
	}
}

// TestAccModulePolicyGoneOrStale reads an automatic attachment whose
// module's labels no longer match it as missing, and detaches an
// attachment whose module is gone as missing.
func TestAccModulePolicyGoneOrStale(t *testing.T) {
	ctx := t.Context()
	f, r := moduleFixture(t)
	p := f.principal
	auto := f.policy(t, "Auto", "", rego.Plan, "autoattach:prod")
	hand := f.policy(t, "Hand", "", rego.Plan)
	a, _, err := f.svc.Attach(ctx, p, hand.ID.String(), "terraform-aws-vpc")
	if err != nil {
		t.Fatal(err)
	}
	as, err := r.PolicyAttachments(ctx, p.AccountID, auto.ID)
	if err != nil || len(as) != 1 {
		t.Fatalf("Auto's module attachments = %+v, %v", as, err)
	}
	r.setLabels("terraform-aws-vpc", "dev")
	if _, _, err := f.svc.ModuleAttachment(ctx, p, "terraform-aws-vpc", as[0].ID.String()); !isMissing(err, "policy attachment") {
		t.Errorf("ModuleAttachment of a stale automatic attachment = %v", err)
	}
	r.mu.Lock()
	delete(r.modules, "terraform-aws-vpc")
	r.mu.Unlock()
	if _, _, err := f.svc.Detach(ctx, p, a.ID.String()); !isMissing(err, "policy attachment") {
		t.Errorf("Detach of an attachment whose module is gone = %v", err)
	}
}

// TestAccModulePolicyStepFailures checks that each module path fails,
// rather than passes or refuses, when one registry call or one read of
// the space tree it makes fails.
func TestAccModulePolicyStepFailures(t *testing.T) {
	type state struct {
		f            *fixture
		r            *registry
		plan, auto   policy.Policy
		spare        policy.Policy
		handAttached kernel.ULID
	}
	setUp := func(t *testing.T) *state {
		t.Helper()
		f, r := moduleFixture(t)
		s := &state{f: f, r: r}
		s.plan = f.policy(t, "Plan", "", rego.Plan)
		s.auto = f.policy(t, "Auto", "", rego.Plan, "autoattach:prod")
		s.spare = f.policy(t, "Spare", "", rego.Plan)
		a, _, err := f.svc.Attach(t.Context(), f.principal, s.plan.ID.String(), "terraform-aws-vpc")
		if err != nil {
			t.Fatal(err)
		}
		s.handAttached = a.ID
		return s
	}
	result := func(_ any, err error) error { return err }
	body := "package infraweave\n"
	calls := map[string]func(ctx context.Context, s *state) error{
		"create labelled": func(ctx context.Context, s *state) error {
			return result(s.f.svc.Create(ctx, s.f.principal, policy.Input{
				Name: "New", Type: rego.Plan, Body: body, Labels: []string{"autoattach:prod"},
			}))
		},
		"relabel auto": func(ctx context.Context, s *state) error {
			return result(s.f.svc.Update(ctx, s.f.principal, s.auto.ID.String(), kernel.Expect{}, policy.Input{
				Name: "Auto", Type: rego.Plan, Body: body,
			}))
		},
		"move policy": func(ctx context.Context, s *state) error {
			return result(s.f.svc.Update(ctx, s.f.principal, s.plan.ID.String(), kernel.Expect{}, policy.Input{
				Name: "Plan", Space: "team", Type: rego.Plan, Body: body,
			}))
		},
		"attach": func(ctx context.Context, s *state) error {
			_, _, err := s.f.svc.Attach(ctx, s.f.principal, s.spare.ID.String(), "terraform-aws-vpc")
			return err
		},
		"detach": func(ctx context.Context, s *state) error {
			_, _, err := s.f.svc.Detach(ctx, s.f.principal, s.handAttached.String())
			return err
		},
		"module changed": func(ctx context.Context, s *state) error {
			return s.f.svc.ModuleChanged(ctx, s.f.principal.AccountID, s.r.modules["terraform-aws-vpc"].ID)
		},
		"module move": func(ctx context.Context, s *state) error {
			return result(s.f.svc.ModuleGuard().LostOnMove(ctx, s.f.principal.AccountID,
				s.r.modules["terraform-aws-vpc"].ID, s.f.spaces.nodes[2].ID))
		},
		"candidates": func(ctx context.Context, s *state) error {
			return result(s.f.svc.ModuleCandidates(ctx, s.f.principal, "terraform-aws-vpc", search.Input{}))
		},
	}
	registryCall := func(method string) func(*state) { return func(s *state) { s.r.fail = method } }
	for name, c := range map[string]struct {
		fail  func(*state)
		calls []string
	}{
		"TargetByID":        {registryCall("TargetByID"), []string{"move policy", "detach"}},
		"PolicyAttachments": {registryCall("PolicyAttachments"), []string{"create labelled", "relabel auto", "move policy"}},
		"DetachPolicy":      {registryCall("DetachPolicy"), []string{"relabel auto", "detach"}},
		"AttachPolicy":      {registryCall("AttachPolicy"), []string{"create labelled", "attach"}},
		"ModulePolicies":    {registryCall("ModulePolicies"), []string{"attach", "module changed", "module move"}},
		"Labelled":          {registryCall("Labelled"), []string{"create labelled"}},
		"space tree": {
			func(s *state) { s.f.spaces.treeErr = errRegistry },
			[]string{"create labelled", "move policy", "attach", "module changed", "module move"},
		},
		"space hold":  {func(s *state) { s.f.spaces.holdErr = errRegistry }, []string{"attach"}},
		"space slugs": {func(s *state) { s.f.spaces.slugsErr = errRegistry }, []string{"candidates"}},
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
