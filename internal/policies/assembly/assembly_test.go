package assembly

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/go-chi/chi/v5"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/sql/schema"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
)

// TestMain migrates the platform's and the policies domain's streams for
// the tests that read a database.
func TestMain(m *testing.M) { os.Exit(sqltest.Main(m, schema.Stream(), Stream())) }

func TestUnitPublisherRoutes(t *testing.T) {
	for _, tc := range []struct {
		domain *Domain
		status int
	}{{nil, http.StatusNotFound}, {New(Deps{}), http.StatusOK}} {
		r := chi.NewRouter()
		tc.domain.Routes(r)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, ContractPattern, nil))
		if rec.Code != tc.status {
			t.Fatalf("%d, want %d: %s", rec.Code, tc.status, rec.Body)
		}
	}
}

func TestUnitDomainAPIPartial(t *testing.T) {
	for _, domain := range []*Domain{nil, New(Deps{})} {
		out, err := domain.API().PolicyRuntime(t.Context(), api.PolicyRuntimeRequestObject{})
		if out == nil && err == nil {
			t.Fatal("runtime metadata produced no response or error")
		}
	}
}

func TestUnitPolicyCheckSurface(t *testing.T) {
	surfaces := New(Deps{}).Surfaces()
	if len(surfaces) != 1 || surfaces[0].Name != "policy" || surfaces[0].CheckPolicy == nil || surfaces[0].Env != nil {
		t.Fatalf("invalid compiler contribution: %+v", surfaces)
	}
}

// moduleSpaces is one space, the module's and its policies'.
type moduleSpaces struct {
	accessapi.Spaces
	space kernel.ULID
}

func (s moduleSpaces) Hold(context.Context, kernel.AccountID, kernel.ULID) error { return nil }

func (s moduleSpaces) Tree(context.Context, kernel.AccountID) ([]accessapi.SpaceNode, error) {
	return []accessapi.SpaceNode{{ID: s.space, Slug: "top"}}, nil
}

// modules is a registry holding one module and the policies listed as
// attached to it.
type modules struct {
	policyapi.ModuleAttachments
	module   policyapi.Module
	attached []kernel.ULID
}

func (m *modules) TargetByID(_ context.Context, _ kernel.AccountID, id kernel.ULID) (policyapi.Module, error) {
	if id != m.module.ID {
		return policyapi.Module{}, policyapi.ErrNoModule
	}
	return m.module, nil
}

func (m *modules) ModulePolicies(_ context.Context, acct kernel.AccountID, id kernel.ULID) ([]policyapi.ModulePolicyAttachment, error) {
	var out []policyapi.ModulePolicyAttachment
	if id != m.module.ID {
		return out, nil
	}
	for _, p := range m.attached {
		out = append(out, policyapi.ModulePolicyAttachment{
			Account: acct, ID: kernel.NewULID(), Module: id, Policy: p,
		})
	}
	return out, nil
}

// TestAccSelectionForModuleTarget checks that the policy engine selects
// the policies the registry lists as attached to a module, for each type
// that attaches to one, and refuses every other type on a module, and
// that evaluation refuses a module target for every type but GIT_PUSH.
func TestAccSelectionForModuleTarget(t *testing.T) {
	ctx := t.Context()
	db := sqltest.Open(t).Primary()
	acct, space := kernel.AccountID{ULID: kernel.NewULID()}, kernel.NewULID()
	policy := func(kind policyapi.Type) kernel.ULID {
		t.Helper()
		id := kernel.NewULID()
		if _, err := db.Exec(ctx, `INSERT INTO policies (account_id, id, space_id, name, body, type,
			engine_type, created_at, updated_at)
			VALUES ($1, $2, $3, $4, 'package infraweave', $4, 'REGO', now(), now())`,
			acct, id, space, string(kind)); err != nil {
			t.Fatal(err)
		}
		return id
	}
	push, plan, initialization := policy(policyapi.Push), policy(policyapi.Plan), policy(policyapi.Initialization)
	registry := &modules{module: policyapi.Module{ID: kernel.NewULID(), Slug: "terraform-aws-vpc", Space: space}}
	d := New(Deps{DB: db, Spaces: moduleSpaces{space: space}})
	d.BindModules(registry)
	target := policyapi.Target{Kind: policyapi.ModuleTarget, ID: registry.module.ID}
	has := func(kind policyapi.Type) (bool, error) {
		return d.Selection().HasPolicies(ctx, policyapi.SelectionRequest{Account: acct, Type: kind, Target: target})
	}

	registry.attached = []kernel.ULID{push}
	if ok, err := has(policyapi.Push); err != nil || !ok {
		t.Errorf("an attached GIT_PUSH policy: %t, %v; want true", ok, err)
	}
	registry.attached = []kernel.ULID{plan}
	if ok, err := has(policyapi.Push); err != nil || ok {
		t.Errorf("only a PLAN policy attached, GIT_PUSH: %t, %v; want false", ok, err)
	}
	registry.attached = []kernel.ULID{initialization}
	if ok, err := has(policyapi.Initialization); err != nil || !ok {
		t.Errorf("an attached INITIALIZATION policy: %t, %v; want true", ok, err)
	}
	for _, kind := range []policyapi.Type{policyapi.Task, policyapi.Login, policyapi.Notification, policyapi.Intent} {
		if _, err := has(kind); !errors.Is(err, policyapi.ErrTarget) {
			t.Errorf("%s on a module: %v, want policyapi.ErrTarget", kind, err)
		}
	}
	for _, kind := range []policyapi.Type{
		policyapi.Approval, policyapi.Initialization, policyapi.Plan, policyapi.Trigger,
	} {
		if _, err := d.svc.Evaluate(ctx, policyapi.EvaluationRequest{
			Account: acct, Type: kind, Target: target,
		}); !errors.Is(err, policyapi.ErrTarget) {
			t.Errorf("evaluating %s on a module: %v, want policyapi.ErrTarget", kind, err)
		}
	}
}
