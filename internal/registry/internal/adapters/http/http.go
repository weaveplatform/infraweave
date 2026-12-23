package http

import (
	"context"
	"errors"
	"fmt"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	configapi "github.com/weaveplatform/infraweave/internal/configuration/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/gpg"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/module"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/provider"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// Server is the registry domain's partial of the API's strict server.
// The route table has decided each module operation's action on the
// module's space before its handler runs, and answered 404 for a module
// the caller cannot read; a create decides its own, on the space it
// resolves.
type Server struct {
	svc       *module.Service
	keys      *gpg.Service
	providers *provider.Service
	versions  *version.Service
	authz     accessapi.Authorizer
	spaces    accessapi.Spaces
	accounts  accessapi.Accounts
	attached  Attached
	host      string
	runViews  runsapi.ModuleRunViews
}

// Attached reads what other domains attach to a module, for its view:
// the contexts, the environment they resolve to, the policies and the
// cloud integrations. A reader left nil leaves its lists empty.
type Attached struct {
	Contexts     configapi.ModuleConfiguration
	Environment  configapi.Environment
	Policies     policyapi.ModulePolicyView
	Integrations cloudapi.ModuleIntegrations
}

// New returns the partial over the service, deciding canWrite with authz,
// naming spaces through spaces and the owning account through accounts,
// reading what attaches to a module through attached, and writing each
// module's source address on host, the installation's host.
func New(svc *module.Service, authz accessapi.Authorizer, spaces accessapi.Spaces, accounts accessapi.Accounts, attached Attached, host string) Server {
	return Server{svc: svc, authz: authz, spaces: spaces, accounts: accounts, attached: attached, host: host}
}

// ModuleCreate creates a module in the space its input names.
func (s Server) ModuleCreate(ctx context.Context, req api.ModuleCreateRequestObject) (api.ModuleCreateResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	m, err := s.svc.Create(ctx, p, createInput(*req.Body))
	if err != nil {
		return nil, moduleError(err)
	}
	v, err := s.view(ctx, p, m)
	if err != nil {
		return nil, err
	}
	return api.ModuleCreate201JSONResponse{Body: v, Headers: api.ModuleCreate201ResponseHeaders{ETag: etag(m)}}, nil
}

// Module answers one module of the caller's account.
func (s Server) Module(ctx context.Context, req api.ModuleRequestObject) (api.ModuleResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	m, err := s.svc.Module(ctx, p.AccountID, req.ModuleId)
	if err != nil {
		return nil, moduleError(err)
	}
	v, err := s.view(ctx, p, m)
	if err != nil {
		return nil, err
	}
	return api.Module200JSONResponse{Body: v, Headers: api.Module200ResponseHeaders{ETag: etag(m)}}, nil
}

func principal(ctx context.Context) (kernel.Principal, error) {
	p, ok := kernel.PrincipalFrom(ctx)
	if !ok {
		//nolint:wrapcheck // a problem, answered as it is
		return kernel.Principal{}, problem.Unauthenticated.Error(
			"The request carries no valid credential.")
	}
	return p, nil
}

// moduleError answers the service's refusals. A *kernel.Invalid and a
// stale If-Match are answered as they are.
func moduleError(err error) error {
	if d, ok := errors.AsType[*module.Denied](err); ok {
		p := problem.Forbidden.New(fmt.Sprintf("You may not perform %s here.", d.Action))
		p.Action = string(d.Action)
		return &problem.Error{Problem: p}
	}
	if m, ok := errors.AsType[*module.Missing](err); ok {
		//nolint:wrapcheck // a problem, answered as it is
		return problem.NotFound.Error(fmt.Sprintf("No %s %q in this account.", m.Kind, m.ID))
	}
	if _, ok := errors.AsType[*module.IDHeldByStack](err); ok {
		return problem.AlreadyExists.Error(stacksapi.IDTaken) //nolint:wrapcheck // a problem, answered as it is
	}
	if errors.Is(err, runsapi.ErrModuleRunsActive) {
		//nolint:wrapcheck // a problem, answered as it is
		return problem.InvalidState.Error("could not delete module when there are runs in progress")
	}
	if t, ok := errors.AsType[*port.SlugTaken](err); ok {
		//nolint:wrapcheck // a problem, answered as it is
		return problem.AlreadyExists.Error(
			fmt.Sprintf("Another module of this account has the ID %q.", t.Slug))
	}
	return err
}
