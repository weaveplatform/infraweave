package postgres_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/rego"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/internal/policies/core/policy"
)

var (
	stackPolicyTypes    = []rego.Type{rego.Push, rego.Approval, rego.Initialization, rego.Plan, rego.Task, rego.Trigger}
	reservedPolicyTypes = []rego.Type{rego.Login, rego.Notification, rego.Intent}
)

const emptyBody = "package infraweave\n"

func deniedAction(err error) accessapi.Action {
	var denied *policy.Denied
	if errors.As(err, &denied) {
		return denied.Action
	}
	return ""
}

func TestAccPolicyActionsManageStackPoliciesOnly(t *testing.T) {
	f := newFixture(t)
	root := f.principal.AccountID.ULID
	manage := []accessapi.Action{accessapi.ActionPolicyCreate, accessapi.ActionPolicyUpdate, accessapi.ActionPolicyDelete}
	for _, admin := range []bool{false, true} {
		for _, kind := range slices.Concat(stackPolicyTypes, reservedPolicyTypes) {
			allowed := admin || slices.Contains(stackPolicyTypes, kind)
			name := string(kind) + " with the policy actions"
			held := manage
			if admin {
				name, held = string(kind)+" with space admin", []accessapi.Action{accessapi.ActionSpaceAdmin}
			}
			t.Run(name, func(t *testing.T) {
				f.authz.grants = nil
				existing, err := f.svc.Create(t.Context(), f.principal, policy.Input{Name: "Existing", Type: kind, Body: emptyBody})
				if err != nil {
					t.Fatal(err)
				}
				f.authz.grants = map[kernel.ULID][]accessapi.Action{root: held}
				created, createErr := f.svc.Create(t.Context(), f.principal, policy.Input{Name: "New", Type: kind, Body: emptyBody})
				_, updateErr := f.svc.Update(t.Context(), f.principal, existing.ID.String(), kernel.Expect{}, policy.Input{Name: "Changed", Body: emptyBody})
				_, deleteErr := f.svc.Delete(t.Context(), f.principal, existing.ID.String(), kernel.Expect{}, false)
				for operation, err := range map[string]error{"create": createErr, "update": updateErr, "delete": deleteErr} {
					if allowed && err != nil || !allowed && deniedAction(err) != accessapi.ActionSpaceAdmin {
						t.Errorf("%s: %v, allowed %t", operation, err, allowed)
					}
				}
				if allowed && created.Type != kind {
					t.Errorf("created %q", created.Type)
				}
			})
		}
	}
}

func TestAccPolicyActionsAreHeldOneByOne(t *testing.T) {
	f := newFixture(t)
	root := f.principal.AccountID.ULID
	p := f.create(t, "Guard")
	calls := map[accessapi.Action]func() error{
		accessapi.ActionPolicyCreate: func() error {
			_, err := f.svc.Create(t.Context(), f.principal, policy.Input{Name: "New", Type: rego.Plan, Body: emptyBody})
			return err
		},
		accessapi.ActionPolicyUpdate: func() error {
			_, err := f.svc.Update(t.Context(), f.principal, p.ID.String(), kernel.Expect{}, policy.Input{Name: "Changed", Body: emptyBody})
			return err
		},
		accessapi.ActionPolicyDelete: func() error {
			_, err := f.svc.Delete(t.Context(), f.principal, p.ID.String(), kernel.Expect{}, false)
			return err
		},
	}
	for needed, call := range calls {
		var others []accessapi.Action
		for other := range calls {
			if other != needed {
				others = append(others, other)
			}
		}
		f.authz.grants = map[kernel.ULID][]accessapi.Action{root: append(others, accessapi.ActionPolicySimulate, accessapi.ActionSpaceWrite)}
		if err := call(); deniedAction(err) != needed {
			t.Errorf("%s was not refused without it: %v", needed, err)
		}
	}
}

func TestAccPolicyMoveNeedsUpdateHereAndCreateThere(t *testing.T) {
	f := newFixture(t)
	root, team := f.principal.AccountID.ULID, f.spaces.nodes[1].ID
	move := policy.Input{Name: "Moved", Body: emptyBody, Space: "team"}
	for _, test := range []struct {
		name        string
		here, there []accessapi.Action
		denied      accessapi.Action
	}{
		{"update in both", []accessapi.Action{accessapi.ActionPolicyUpdate}, []accessapi.Action{accessapi.ActionPolicyUpdate}, accessapi.ActionPolicyCreate},
		{"create in both", []accessapi.Action{accessapi.ActionPolicyCreate}, []accessapi.Action{accessapi.ActionPolicyCreate}, accessapi.ActionPolicyUpdate},
		{"nothing in the new space", []accessapi.Action{accessapi.ActionSpaceAdmin}, nil, accessapi.ActionPolicyCreate},
		{"update here and create there", []accessapi.Action{accessapi.ActionPolicyUpdate}, []accessapi.Action{accessapi.ActionPolicyCreate}, ""},
		{"space admin of both", []accessapi.Action{accessapi.ActionSpaceAdmin}, []accessapi.Action{accessapi.ActionSpaceAdmin}, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			f.authz.grants = nil
			p := f.create(t, "Guard")
			f.authz.grants = map[kernel.ULID][]accessapi.Action{root: test.here, team: test.there}
			_, err := f.svc.Update(t.Context(), f.principal, p.ID.String(), kernel.Expect{}, move)
			if deniedAction(err) != test.denied || test.denied == "" && err != nil {
				t.Fatalf("move = %v, want denial of %q", err, test.denied)
			}
		})
	}
}

func TestAccPolicyViewListsAllowedActionsAndIdentity(t *testing.T) {
	f := newFixture(t)
	ctx := kernel.WithPrincipal(t.Context(), f.principal)
	root, team := f.principal.AccountID.ULID, f.spaces.nodes[1].ID
	policies := map[rego.Type]policy.Policy{}
	for _, kind := range []rego.Type{rego.Plan, rego.Notification} {
		p, err := f.svc.Create(t.Context(), f.principal, policy.Input{Name: "Guard", Type: kind, Body: emptyBody, Space: "team"})
		if err != nil {
			t.Fatal(err)
		}
		policies[kind] = p
	}
	every := []api.Action{api.POLICYSIMULATE, api.POLICYUPDATE, api.POLICYDELETE}
	admin := []accessapi.Action{accessapi.ActionSpaceAdmin}
	for _, test := range []struct {
		name       string
		kind       rego.Type
		root, team []accessapi.Action
		want       []api.Action
	}{
		{"a reader", rego.Plan, nil, []accessapi.Action{accessapi.ActionSpaceRead}, []api.Action{}},
		{"a role with two policy actions", rego.Plan, nil, []accessapi.Action{accessapi.ActionPolicyDelete, accessapi.ActionPolicySimulate}, []api.Action{api.POLICYSIMULATE, api.POLICYDELETE}},
		{"the space's admin", rego.Plan, nil, admin, every},
		{"policy actions on a reserved type", rego.Notification, nil, []accessapi.Action{accessapi.ActionPolicyUpdate, accessapi.ActionPolicySimulate}, []api.Action{}},
		{"the space's admin on a reserved type", rego.Notification, nil, admin, every[1:]},
		{"the root space's admin on a reserved type", rego.Notification, admin, admin, every},
	} {
		t.Run(test.name, func(t *testing.T) {
			f.authz.grants = map[kernel.ULID][]accessapi.Action{root: test.root, team: test.team}
			id := policies[test.kind].ID.String()
			got, err := f.http.Policy(ctx, api.PolicyRequestObject{PolicyId: id})
			if err != nil {
				t.Fatal(err)
			}
			body := got.(api.Policy200JSONResponse).Body
			if !slices.Equal(body.AllowedActions, test.want) || body.AllowedActions == nil {
				t.Errorf("allowed actions %v, want %v", body.AllowedActions, test.want)
			}
			if body.Ulid != id || body.Template != nil {
				t.Errorf("identity %q, template %v", body.Ulid, body.Template)
			}
		})
	}
	guard := policies[rego.Plan].ID
	var away error
	f.http.BindNotificationCounts(func(context.Context, kernel.Principal, []kernel.ULID) (map[kernel.ULID]int32, error) {
		return map[kernel.ULID]int32{guard: 2}, away
	})
	if got, err := f.http.Policy(ctx, api.PolicyRequestObject{PolicyId: guard.String()}); err != nil || got.(api.Policy200JSONResponse).Body.NotificationCount != 2 {
		t.Errorf("view with open notifications = %+v, %v", got, err)
	}
	away = errors.New("inbox down")
	if _, err := f.http.Policy(ctx, api.PolicyRequestObject{PolicyId: guard.String()}); !errors.Is(err, away) {
		t.Errorf("view with no inbox = %v", err)
	}
	f.authz.err = errors.New("authorizer down")
	if _, err := f.http.Policy(ctx, api.PolicyRequestObject{PolicyId: policies[rego.Plan].ID.String()}); !errors.Is(err, f.authz.err) {
		t.Errorf("view with no authorizer = %v", err)
	}
}

func TestAccPolicySimulateOpensStackPolicyEvidence(t *testing.T) {
	w := newSampleWorld(t)
	receipt := w.evaluate(t).Receipts[0]
	w.uploadAll(t)
	root, team := w.f.principal.AccountID.ULID, w.f.spaces.nodes[1].ID
	read := []accessapi.Action{accessapi.ActionSpaceRead}
	simulate := []accessapi.Action{accessapi.ActionSpaceRead, accessapi.ActionPolicySimulate}
	admin := []accessapi.Action{accessapi.ActionSpaceRead, accessapi.ActionSpaceAdmin}
	sample := func(grants map[kernel.ULID][]accessapi.Action) error {
		svc := evidenceService(w, &authz{grants: grants})
		_, err := svc.ReadSample(t.Context(), w.f.principal, receipt.Policy, receipt.ID)
		return err
	}
	refused := func(name string, err error, action accessapi.Action) {
		t.Helper()
		var denied *policyapi.SampleDenied
		if !errors.As(err, &denied) || denied.Action != string(action) {
			t.Errorf("%s = %v, want a denial of %s", name, err, action)
		}
	}
	if err := sample(map[kernel.ULID][]accessapi.Action{root: simulate}); err != nil {
		t.Errorf("sample with POLICY_SIMULATE: %v", err)
	}
	refused("sample for a reader", sample(map[kernel.ULID][]accessapi.Action{root: read}), accessapi.ActionPolicySimulate)

	// The sample describes a stack of the root space, which the policy's
	// move hides from none of its readers and opens to no other.
	move := func(space kernel.ULID) {
		t.Helper()
		if _, err := w.f.db.Exec(t.Context(), `UPDATE policies SET space_id=$3 WHERE account_id=$1 AND id=$2`, w.f.principal.AccountID, receipt.Policy, space); err != nil {
			t.Fatal(err)
		}
	}
	move(team)
	refused("sample after a move", sample(map[kernel.ULID][]accessapi.Action{team: simulate, root: read}), accessapi.ActionPolicySimulate)
	refused("sample for the new space's admin", sample(map[kernel.ULID][]accessapi.Action{team: admin}), accessapi.ActionPolicySimulate)
	for name, grants := range map[string]map[kernel.ULID][]accessapi.Action{
		"both spaces": {team: simulate, root: simulate}, "the root space's admin": {team: read, root: admin},
	} {
		if err := sample(grants); err != nil {
			t.Errorf("sample for %s: %v", name, err)
		}
	}
	move(root)
	if _, err := w.f.db.Exec(t.Context(), `UPDATE policies SET type='NOTIFICATION' WHERE account_id=$1 AND id=$2`, w.f.principal.AccountID, receipt.Policy); err != nil {
		t.Fatal(err)
	}
	refused("notification sample", sample(map[kernel.ULID][]accessapi.Action{root: simulate}), accessapi.ActionSpaceAdmin)
	if err := sample(map[kernel.ULID][]accessapi.Action{root: admin}); err != nil {
		t.Errorf("notification sample for the root space's admin: %v", err)
	}
}

func TestAccPolicySimulateOpensStackPolicyCaptures(t *testing.T) {
	w := newSampleWorld(t)
	w.capturePolicy(t, "REGO_V1")
	w.captureEvaluate(t, "capture-for-simulation")
	w.uploadAll(t)
	current, _ := w.captureHead(t)
	root := w.f.principal.AccountID.ULID
	capture := func(actions ...accessapi.Action) error {
		svc := evidenceService(w, &authz{grants: map[kernel.ULID][]accessapi.Action{root: append(actions, accessapi.ActionSpaceRead)}})
		_, err := svc.ReadCapture(t.Context(), w.f.principal, current.String())
		return err
	}
	if err := capture(accessapi.ActionPolicySimulate); err != nil {
		t.Errorf("capture with POLICY_SIMULATE: %v", err)
	}
	var denied *policyapi.SampleDenied
	if err := capture(accessapi.ActionPolicyUpdate); !errors.As(err, &denied) || denied.Action != string(accessapi.ActionPolicySimulate) {
		t.Errorf("capture without POLICY_SIMULATE: %v", err)
	}
	for _, statement := range []string{
		`UPDATE policy_input_objects SET capture_kind='LOGIN' WHERE account_id=$1 AND id=$2`,
		`UPDATE policy_input_capture_heads SET capture_kind='LOGIN' WHERE account_id=$1 AND current_input_id=$2`,
	} {
		if _, err := w.f.db.Exec(t.Context(), statement, w.f.principal.AccountID, current); err != nil {
			t.Fatal(err)
		}
	}
	if err := capture(accessapi.ActionPolicySimulate); !errors.As(err, &denied) || denied.Action != string(accessapi.ActionSpaceAdmin) {
		t.Errorf("login capture with POLICY_SIMULATE: %v", err)
	}
}

func TestAccPolicyNamesItsTemplate(t *testing.T) {
	const id, slug = "01HRPFBHZHYTGEKNS5W4VCE2RP", "enforce-tags-on-resources"
	f, _ := moduleFixture(t)
	ctx := kernel.WithPrincipal(t.Context(), f.principal)
	created, err := f.http.PolicyCreatev2(ctx, api.PolicyCreatev2RequestObject{Body: &api.PolicyCreateInput{
		Name: "From the library", Body: emptyBody, Type: api.PolicyType("PLAN"), PolicyTemplateULID: new(id),
	}})
	if err != nil {
		t.Fatal(err)
	}
	policy := created.(api.PolicyCreatev2201JSONResponse).Body
	if policy.Template == nil || policy.Template.Id != id {
		t.Errorf("template %+v, want %s", policy.Template, id)
	}
	slugOf := func(name string, attachment *string) {
		t.Helper()
		if attachment == nil || *attachment != slug {
			t.Errorf("%s names the template %v, want %s", name, attachment, slug)
		}
	}
	onStack, _, err := f.svc.Attach(t.Context(), f.principal, policy.Id, f.stacks.stack.Slug)
	if err != nil {
		t.Fatal(err)
	}
	onModule, _, err := f.svc.Attach(t.Context(), f.principal, policy.Id, "terraform-aws-vpc")
	if err != nil {
		t.Fatal(err)
	}
	stackView, err := f.http.StackPolicyAttachment(ctx, api.StackPolicyAttachmentRequestObject{
		StackId: f.stacks.stack.Slug, Params: api.StackPolicyAttachmentParams{Id: onStack.ID.String()},
	})
	if err != nil {
		t.Fatal(err)
	}
	slugOf("the stack's attachment", stackView.(api.StackPolicyAttachment200JSONResponse).Body.PolicyTemplateSlug)
	moduleView, err := f.http.ModulePolicyAttachment(ctx, api.ModulePolicyAttachmentRequestObject{
		ModuleId: "terraform-aws-vpc", Params: api.ModulePolicyAttachmentParams{Id: onModule.ID.String()},
	})
	if err != nil {
		t.Fatal(err)
	}
	slugOf("the module's attachment", moduleView.(api.ModulePolicyAttachment200JSONResponse).Body.PolicyTemplateSlug)
	stacks, err := f.svc.AttachedPolicies(t.Context(), f.principal, []kernel.ULID{f.stacks.stack.ID})
	if err != nil || len(stacks[f.stacks.stack.ID]) != 1 {
		t.Fatalf("the stack's policies = %+v, %v", stacks, err)
	}
	slugOf("the stack", stacks[f.stacks.stack.ID][0].TemplateSlug)

	if _, err := f.db.Exec(t.Context(), `UPDATE policies SET template_origin='01HRPFBHZHYTGEKNS5W4VCE2RQ'`); err != nil {
		t.Fatal(err)
	}
	stackView, err = f.http.StackPolicyAttachment(ctx, api.StackPolicyAttachmentRequestObject{
		StackId: f.stacks.stack.Slug, Params: api.StackPolicyAttachmentParams{Id: onStack.ID.String()},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := stackView.(api.StackPolicyAttachment200JSONResponse).Body.PolicyTemplateSlug; got != nil {
		t.Errorf("a template the catalogue dropped is named %q", *got)
	}
}

// TestAccModuleEvaluationsReachEveryView records one evaluation of a module
// and one of a stack, and reads the module's alone from the module's
// attachment, from the module's policies and from the policy's attachments.
func TestAccModuleEvaluationsReachEveryView(t *testing.T) {
	f, r := moduleFixture(t)
	ctx := kernel.WithPrincipal(t.Context(), f.principal)
	policy := f.policy(t, "Plan", "", rego.Plan, "autoattach:prod")
	module := r.modules["terraform-aws-vpc"]
	evaluation, other := kernel.NewULID(), kernel.NewULID()
	for id, target := range map[kernel.ULID][2]any{evaluation: {"module", module.ID}, other: {"stack", f.stacks.stack.ID}} {
		if _, err := f.db.Exec(t.Context(), `INSERT INTO policy_evaluations
			(account_id,id,policy_id,policy_name,policy_version,space_id,type,engine_type,outcome,target_kind,target_id,sample_requested,created_at)
			VALUES($1,$2,$3,'Plan',1,$4,'PLAN','REGO_V1','WARN',$5,$6,false,$7)`,
			policy.Account, id, policy.ID, policy.Space, target[0], target[1], f.now); err != nil {
			t.Fatal(err)
		}
	}
	as, err := r.ModulePolicies(t.Context(), policy.Account, module.ID)
	if err != nil || len(as) != 1 {
		t.Fatalf("attachments %+v, %v", as, err)
	}
	attached, err := f.svc.ModuleView().AttachedPolicies(t.Context(), f.principal, module, as)
	if err != nil || len(attached) != 1 || len(attached[0].Evaluations) != 1 || attached[0].Evaluations[0].ID != evaluation {
		t.Errorf("the module's policies = %+v, %v", attached, err)
	}
	got, err := f.http.ModulePolicyAttachment(ctx, api.ModulePolicyAttachmentRequestObject{
		ModuleId: module.Slug, Params: api.ModulePolicyAttachmentParams{Id: as[0].ID.String()},
	})
	if err != nil {
		t.Fatal(err)
	}
	if records := got.(api.ModulePolicyAttachment200JSONResponse).Body.EvaluationRecords; len(records) != 1 || records[0].Key != evaluation.String() ||
		records[0].Outcome != "warn" {
		t.Errorf("the attachment's evaluations = %+v", records)
	}
	view := func() api.Policy {
		t.Helper()
		read, err := f.http.Policy(ctx, api.PolicyRequestObject{PolicyId: policy.ID.String()})
		if err != nil {
			t.Fatal(err)
		}
		return read.(api.Policy200JSONResponse).Body
	}
	modules := slices.DeleteFunc(view().AttachedStacks, func(a api.PolicyStackAttachment) bool { return !a.IsModule })
	if len(modules) != 1 || modules[0].StackId != module.Slug || modules[0].StackName != module.Name ||
		modules[0].StackSpaceDetails.Id != "team" || !modules[0].IsAutoattached {
		t.Errorf("the policy's modules = %+v", modules)
	}
	r.setLabels(module.Slug, "staging")
	if after := view(); slices.ContainsFunc(after.AttachedStacks, func(a api.PolicyStackAttachment) bool { return a.IsModule }) {
		t.Errorf("a module whose label no longer matches is attached: %+v", after.AttachedStacks)
	}
	for _, method := range []string{"PolicyAttachments", "Labelled"} {
		r.fail = method
		if _, err := f.http.Policy(ctx, api.PolicyRequestObject{PolicyId: policy.ID.String()}); !errors.Is(err, errRegistry) {
			t.Errorf("a view with %s failing = %v", method, err)
		}
	}
}

func TestAccAutoattachLabelNeedsTheAttachAction(t *testing.T) {
	f := newFixture(t)
	root := f.principal.AccountID.ULID
	auto, plain := []string{"autoattach:prod", "team:core"}, []string{"team:core"}
	attach := accessapi.ActionStackPolicyAttach
	manage := []accessapi.Action{accessapi.ActionPolicyCreate, accessapi.ActionPolicyUpdate}
	for _, test := range []struct {
		name          string
		before, after []string
		space         string
		held          []accessapi.Action
		denied        accessapi.Action
	}{
		{"new label without it", plain, auto, "", manage, attach},
		{"new label with it", plain, auto, "", append(slices.Clone(manage), attach), ""},
		{"new label by a space admin", plain, auto, "", []accessapi.Action{accessapi.ActionSpaceAdmin}, ""},
		{"kept label", auto, auto, "", manage, ""},
		{"dropped label", auto, plain, "", manage, ""},
		{"kept label in a new space", auto, auto, "team", manage, attach},
		{"every stack", auto, []string{"autoattach:*", "autoattach:prod"}, "", manage, attach},
	} {
		t.Run(test.name, func(t *testing.T) {
			f.authz.grants = nil
			p, err := f.svc.Create(t.Context(), f.principal, policy.Input{Name: "Guard", Type: rego.Plan, Body: emptyBody, Labels: test.before})
			if err != nil {
				t.Fatal(err)
			}
			f.authz.grants = map[kernel.ULID][]accessapi.Action{root: test.held, f.spaces.nodes[1].ID: test.held}
			_, err = f.svc.Update(t.Context(), f.principal, p.ID.String(), kernel.Expect{}, policy.Input{Name: "Guard", Body: emptyBody, Labels: test.after, Space: test.space})
			if deniedAction(err) != test.denied || test.denied == "" && err != nil {
				t.Errorf("update = %v, want denial of %q", err, test.denied)
			}
		})
	}
	f.authz.grants = map[kernel.ULID][]accessapi.Action{root: manage}
	if _, err := f.svc.Create(t.Context(), f.principal, policy.Input{Name: "Guard", Type: rego.Plan, Body: emptyBody, Labels: auto}); deniedAction(err) != attach {
		t.Errorf("create with the label = %v", err)
	}
	if _, err := f.svc.Create(t.Context(), f.principal, policy.Input{Name: "Guard", Type: rego.Plan, Body: emptyBody, Labels: plain}); err != nil {
		t.Errorf("create without the label = %v", err)
	}
}
