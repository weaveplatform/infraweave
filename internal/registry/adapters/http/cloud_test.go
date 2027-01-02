package registryhttp_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	registryhttp "github.com/weaveplatform/infraweave/internal/registry/adapters/http"
	"github.com/weaveplatform/infraweave/internal/registry/core/module"
)

// integrations is the cloud domain as the module view reads it: it reads
// each module through the registry's store, as the cloud domain does, so
// a module the store no longer holds is cloudapi.ErrNoModule, and a held
// one is served by the AWS integration Deploy.
type integrations struct {
	store *store
	err   error
}

func (i *integrations) Effective(_ context.Context, _ kernel.Principal, id kernel.ULID) (cloudapi.ModuleEffective, error) {
	if i.err != nil {
		return cloudapi.ModuleEffective{}, i.err
	}
	for _, m := range i.store.rows {
		if m.ID == id {
			return cloudapi.ModuleEffective{Aws: []cloudapi.ModuleAws{{
				ID: kernel.NewULID().String(), Integration: kernel.NewULID(), Name: "Deploy", Write: true,
			}}}, nil
		}
	}
	return cloudapi.ModuleEffective{}, cloudapi.ErrNoModule
}

// withIntegrations rebinds f's server with the module view reading i, over
// the service it answers.
func (f *fixture) withIntegrations(i *integrations) *module.Service {
	svc := module.New(module.Deps{Store: f.store, DB: db{}, Spaces: f.access, Authz: f.access, Pools: pools{}})
	f.srv = registryhttp.New(svc, f.access, f.access, f.accounts, registryhttp.Attached{
		Contexts: f.contexts, Environment: f.environment, Policies: f.policies, Integrations: i,
	}, "registry.example.com")
	return svc
}

// TestUnitModuleDeleteAnswersNoIntegrations checks that a module's
// delete answers the module as it was with no cloud integration, since
// its attachments go with it, where the view of a module still held lists
// them; and that a failure to read them fails the view.
func TestUnitModuleDeleteAnswersNoIntegrations(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	i := &integrations{store: f.store}
	f.withIntegrations(i)
	ctx := signedIn(t)
	if v := f.create(ctx, t); v.Integrations == nil || len(v.Integrations.AwsV2) != 1 ||
		!reflect.DeepEqual(v.AttachedAwsIntegrations, v.Integrations.AwsV2) {
		t.Fatalf("created module's integrations = %+v", v.Integrations)
	}
	res, err := f.srv.ModuleDelete(ctx, api.ModuleDeleteRequestObject{ModuleId: "terraform-aws-vpc"})
	if err != nil {
		t.Fatalf("delete = %v", err)
	}
	v := res.(api.ModuleDelete200JSONResponse).Body
	if v.Id != "terraform-aws-vpc" || v.Integrations == nil || len(v.Integrations.AwsV2) != 0 ||
		v.AttachedAwsIntegrations == nil || len(v.AttachedAwsIntegrations) != 0 ||
		v.Integrations.Azure == nil || v.AttachedAzureIntegrations == nil || len(v.AttachedAzureIntegrations) != 0 {
		t.Errorf("deleted module = %+v, integrations %+v", v, v.Integrations)
	}

	f.create(ctx, t)
	i.err = errDown
	if _, err := f.srv.Module(ctx, api.ModuleRequestObject{ModuleId: "terraform-aws-vpc"}); !errors.Is(err, errDown) {
		t.Errorf("view with the cloud domain down = %v", err)
	}
}
