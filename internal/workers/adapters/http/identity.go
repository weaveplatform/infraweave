package workershttp

import (
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// identityInput is the identity a create or an update declares, nil for
// none.
func identityInput(in *api.WorkerPoolIdentity) *workersapi.WorkerIdentity {
	if in == nil {
		return nil
	}
	return &workersapi.WorkerIdentity{
		Provider: workersapi.IdentityProvider(in.Provider), Issuer: in.Issuer, Subject: in.Subject,
	}
}

// identityView is a pool's declared identity as the API shows it, nil for
// none.
func identityView(in *workersapi.WorkerIdentity) *api.WorkerPoolIdentity {
	if in == nil {
		return nil
	}
	return &api.WorkerPoolIdentity{
		Provider: api.WorkerPoolIdentityProvider(in.Provider), Issuer: in.Issuer, Subject: in.Subject,
	}
}
