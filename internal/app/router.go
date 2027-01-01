package app

import (
	"context"
	"log/slog"
	"maps"
	"mime/multipart"
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	accessassembly "github.com/weaveplatform/infraweave/internal/access/assembly"
	"github.com/weaveplatform/infraweave/internal/app/config"
	cloudassembly "github.com/weaveplatform/infraweave/internal/cloud/assembly"
	configurationassembly "github.com/weaveplatform/infraweave/internal/configuration/assembly"
	eventsassembly "github.com/weaveplatform/infraweave/internal/events/assembly"
	expressionsassembly "github.com/weaveplatform/infraweave/internal/expressions/assembly"
	featuresassembly "github.com/weaveplatform/infraweave/internal/features/assembly"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	operatorapi "github.com/weaveplatform/infraweave/internal/platform/gen/operator"
	workerapi "github.com/weaveplatform/infraweave/internal/platform/gen/worker"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/middleware"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore/blobs"
	policiesassembly "github.com/weaveplatform/infraweave/internal/policies/assembly"
	registryassembly "github.com/weaveplatform/infraweave/internal/registry/assembly"
	runsassembly "github.com/weaveplatform/infraweave/internal/runs/assembly"
	schedulesassembly "github.com/weaveplatform/infraweave/internal/schedules/assembly"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	stacksassembly "github.com/weaveplatform/infraweave/internal/stacks/assembly"
	stateapi "github.com/weaveplatform/infraweave/internal/state/api"
	stateassembly "github.com/weaveplatform/infraweave/internal/state/assembly"
	vcsassembly "github.com/weaveplatform/infraweave/internal/vcs/assembly"
	vendorsassembly "github.com/weaveplatform/infraweave/internal/vendors/assembly"
	workersassembly "github.com/weaveplatform/infraweave/internal/workers/assembly"
)

// BaseURL is the API's prefix, the server URL of api/api.openapi.yaml.
// BaseURL must match backend.APIAddress in internal/agent/backend; the
// isolated agent derives this API's URL from its worker endpoint.
const BaseURL = "/api/v1"

// OperatorBaseURL is the operator API's prefix, the server URL of
// api/operator.openapi.yaml.
const OperatorBaseURL = "/operator/v1"

// WorkerBaseURL is the worker API's prefix, the server URL of
// api/worker.openapi.yaml.
const WorkerBaseURL = "/worker/v1"

// RegistryBaseURL is the prefix of the registry protocols, which
// api/registry.openapi.yaml describes.
//
// ref: decision 0014 § "Routes and packages"
const RegistryBaseURL = "/registry"

// apiServer is the API's strict server. Each domain's partial embeds here
// at depth one under its domain's name, and UnimplementedStrict at depth
// two through unimplemented, so a domain's operation shadows its 501 and
// an operation two domains implement is ambiguous, which the assertion
// below fails to compile. The installation's own operations, which no
// domain owns, read queues. Domains record and write objects through
// blobs.
type apiServer struct {
	accessassembly.AccessAPI
	featuresassembly.FeaturesAPI
	workersassembly.WorkersAPI
	vendorsassembly.VendorsAPI
	stacksassembly.StacksAPI
	configurationassembly.ConfigurationAPI
	runsassembly.RunsAPI
	stateassembly.StateAPI
	cloudassembly.CloudAPI
	registryassembly.RegistryAPI
	vcsassembly.VCSAPI
	schedulesassembly.SchedulesAPI
	expressionsassembly.ExpressionsAPI
	policiesassembly.PoliciesAPI
	eventsassembly.EventsAPI
	unimplemented
	queues   QueueStats
	blobs    *blobs.Objects
	counters []Counter
}

// unimplemented holds UnimplementedStrict one level below the partials.
type unimplemented struct{ api.UnimplementedStrict }

// operatorServer is the operator API's strict server, composed as
// apiServer is: each domain's partial at depth one, the 501 stubs at two.
// The installation's own operations, which no domain owns, reach
// platform.
type operatorServer struct {
	accessassembly.AccessOperatorAPI
	featuresassembly.FeaturesOperatorAPI
	workersassembly.WorkersOperatorAPI
	cloudassembly.CloudOperatorAPI
	unimplementedOperator
	platform Platform
}

type unimplementedOperator struct {
	operatorapi.UnimplementedStrict
}

var _ operatorapi.StrictServerInterface = operatorServer{}

// Blobs is object storage as the API role holds it: records written
// through an objectstore.Writer, which has no Delete, so serve can never
// delete an object, and the fs driver's /blobs/{token} routes, or nil for
// another driver.
//
// ref: decision 0005
type Blobs struct {
	Objects *blobs.Objects
	Routes  func(chi.Router)
}

var _ api.StrictServerInterface = apiServer{}

// API is the API listener's handler: the API under BaseURL, the
// operator API under OperatorBaseURL, the worker API under WorkerBaseURL
// and the state backend under stateapi.BaseURL behind c's rate limits and
// idempotency keys, whose state g holds, with each domain's operations
// from d, the installation's own from p and objects in b, and the fs
// driver's signed-URL routes beside them. Each surface authenticates with
// its own authenticator, so none accepts another's tokens. It serves no
// probe; those are the admin listener's alone, and are never
// rate-limited.
func API(log *slog.Logger, c config.Server, g Guards, d Domains, p Platform, b Blobs) http.Handler {
	var gated Gated
	if d.Features != nil {
		gated = d.Features.Middleware
	}
	var require accessapi.Requirer
	if d.Access != nil {
		require = d.Access.Requirer()
	}
	ops := withDocsBody(withPollHold(apiOperations(), d.Workers.PollHold()), d.Registry.MaxDocsBody())
	// An issuer with a path serves its discovery routes under it too, which
	// only the access domain's settings know.
	maps.Copy(ops, federationDiscoveryOperations(d.Access.FederationDiscoveryPatterns()))
	if d.Registry != nil {
		g.Modules = d.Registry.ModuleIDs()
	}
	r := Guarded(log, c, ops, g,
		byPrefix{
			api: d.Auth, operator: d.OperatorAuth, worker: d.WorkerAuth, state: d.StateAuth,
			scim: d.SCIMAuth, registry: d.RegistryAuth,
		},
		require, gated)
	if b.Routes != nil {
		b.Routes(r)
	}
	d.Access.Routes(r)
	d.State.Routes(r)
	d.VCS.Routes(r)
	d.Policies.Routes(r)
	d.Registry.Routes(r)
	d.Events.Routes(r)
	d.Runs.Routes(r)
	r.Get(DiscoveryPattern, discovery(c.PublicURL, d.Access.Discovery(), d.Registry.Discovery()))
	strict := api.NewStrictHandlerWithOptions(
		apiServer{
			AccessAPI:        d.Access.API(),
			FeaturesAPI:      d.Features.API(d.Access.Seats),
			WorkersAPI:       d.Workers.API(),
			VendorsAPI:       d.Vendors.API(),
			StacksAPI:        d.Stacks.API(),
			ConfigurationAPI: d.Configuration.API(),
			RunsAPI:          d.Runs.API(),
			StateAPI:         d.State.API(),
			CloudAPI:         d.Cloud.API(),
			RegistryAPI:      d.Registry.API(),
			VCSAPI:           d.VCS.API(),
			SchedulesAPI:     d.Schedules.API(),
			ExpressionsAPI:   d.Expressions.API(),
			PoliciesAPI:      d.Policies.API(),
			EventsAPI:        d.Events.API(),
			queues:           p.Queues,
			blobs:            b.Objects,
			counters:         counters(d),
		},
		[]api.StrictMiddlewareFunc{responseHeaders, auditedRequest},
		api.StrictHTTPServerOptions{
			RequestErrorHandlerFunc:  problem.RequestError,
			ResponseErrorHandlerFunc: problem.LoggedResponseError(log),
		},
	)
	api.HandlerWithOptions(strict, api.ChiServerOptions{
		BaseURL:          BaseURL,
		BaseRouter:       r,
		ErrorHandlerFunc: problem.RequestError,
	})
	operator := operatorapi.NewStrictHandlerWithOptions(
		operatorServer{
			AccessOperatorAPI:   d.Access.OperatorAPI(),
			FeaturesOperatorAPI: d.Features.OperatorAPI(d.Access.OrganizationID),
			WorkersOperatorAPI:  d.Workers.OperatorAPI(),
			CloudOperatorAPI:    d.Cloud.OperatorAPI(d.Access.OrganizationAccounts, stackDeletes(d.Stacks)),
			platform:            p,
		},
		nil,
		operatorapi.StrictHTTPServerOptions{
			RequestErrorHandlerFunc:  problem.RequestError,
			ResponseErrorHandlerFunc: problem.LoggedResponseError(log),
		},
	)
	operatorapi.HandlerWithOptions(operator, operatorapi.ChiServerOptions{
		BaseURL:          OperatorBaseURL,
		BaseRouter:       r,
		ErrorHandlerFunc: problem.RequestError,
	})
	worker := workerapi.NewStrictHandlerWithOptions(
		d.Workers.Protocol(),
		nil,
		workerapi.StrictHTTPServerOptions{
			RequestErrorHandlerFunc:  problem.RequestError,
			ResponseErrorHandlerFunc: problem.LoggedResponseError(log),
		},
	)
	workerapi.HandlerWithOptions(worker, workerapi.ChiServerOptions{
		BaseURL:          WorkerBaseURL,
		BaseRouter:       r,
		ErrorHandlerFunc: problem.RequestError,
	})
	return r
}

func responseHeaders(next api.StrictHandlerFunc, _ string) api.StrictHandlerFunc {
	return func(ctx context.Context, w http.ResponseWriter, r *http.Request, request any) (any, error) {
		return next(middleware.WithResponseHeaders(ctx, w.Header()), w, r, request) //nolint:wrapcheck // strict handler error classification is unchanged
	}
}

// auditedRequest lets the entries an operation records say what was asked and
// from where.
func auditedRequest(next api.StrictHandlerFunc, operation string) api.StrictHandlerFunc {
	return func(ctx context.Context, w http.ResponseWriter, r *http.Request, request any) (any, error) {
		ctx = audit.WithRequest(ctx, operation, bodyOf(request), accessapi.ClientAddr(ctx))
		return next(ctx, w, r, request) //nolint:wrapcheck // strict handler error classification is unchanged
	}
}

// bodyOf is the decoded JSON body of a strict handler's request object, nil
// for a request without one and for an upload, which is a reader.
func bodyOf(request any) any {
	v := reflect.ValueOf(request)
	if v.Kind() != reflect.Struct {
		return nil
	}
	body := v.FieldByName("Body")
	if !body.IsValid() || body.Kind() != reflect.Pointer || body.IsNil() {
		return nil
	}
	if _, upload := body.Interface().(*multipart.Reader); upload {
		return nil
	}
	return body.Interface()
}

// withPollHold is ops with the worker poll's Hold, poll: a poll answers when a
// run, a signal or its wait comes, which may be after the listener's write
// timeout.
//
// ref: decision 0008 § "The worker API"
func withPollHold(ops Operations, poll time.Duration) Operations {
	ops = maps.Clone(ops)
	key := http.MethodPost + " " + WorkerBaseURL + "/poll"
	op := ops[key]
	op.Hold = poll
	ops[key] = op
	return ops
}

// withDocsBody is ops with the MaxBody of the documentation upload, limit:
// the archive its body carries may be larger than any other API body.
func withDocsBody(ops Operations, limit int64) Operations {
	ops = maps.Clone(ops)
	key := http.MethodPost + " " + BaseURL + "/terraform-provider-versions/{terraformProviderVersionId}/upload-docs"
	op := ops[key]
	op.MaxBody = limit
	ops[key] = op
	return ops
}

// byPrefix authenticates a request under OperatorBaseURL with operator,
// one under WorkerBaseURL with worker, one under stateapi.BaseURL with
// state, one under accessapi.SCIMBaseURL with scim, one under
// RegistryBaseURL with registry and every other with api; a nil one
// refuses every credential. Every request under RegistryBaseURL is the
// registry protocol's, which no credential is required for, so a path no
// route serves there answers the router's 404 whatever it carries.
// Every request under stateapi.BaseURL is a state route's, so a method no
// route serves answers 405 to a run token and 401 to anything else; a
// public route there, a state URL's, passes with no credential, as a
// public route of api does.
type byPrefix struct{ api, operator, worker, state, scim, registry accessapi.Authenticator }

func (b byPrefix) Middleware(access func(*http.Request) accessapi.Access) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		api := orRefuse(b.api).Middleware(access)(next)
		operator := orRefuse(b.operator).Middleware(access)(next)
		worker := orRefuse(b.worker).Middleware(access)(next)
		scim := orRefuse(b.scim).Middleware(func(*http.Request) accessapi.Access { return accessapi.SCIM })(next)
		registry := orRefuse(b.registry).Middleware(func(*http.Request) accessapi.Access { return accessapi.Registry })(next)
		state := orRefuse(b.state).Middleware(func(r *http.Request) accessapi.Access {
			if access(r) == accessapi.Public {
				return accessapi.Public
			}
			return accessapi.State
		})(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch p := routePath(r); {
			case under(p, "/webhooks/vcs"), under(p, "/webhooks/slack"), under(p, "/webhooks/teams"):
				next.ServeHTTP(w, r)
			case under(p, OperatorBaseURL):
				operator.ServeHTTP(w, r)
			case under(p, WorkerBaseURL):
				worker.ServeHTTP(w, r)
			case under(p, stateapi.BaseURL):
				state.ServeHTTP(w, r)
			case under(p, accessapi.SCIMBaseURL):
				scim.ServeHTTP(w, r)
			case under(p, RegistryBaseURL):
				registry.ServeHTTP(w, r)
			default:
				api.ServeHTTP(w, r)
			}
		})
	}
}

// under reports whether path is base or below it, so /worker/v10 is not
// under /worker/v1.
func under(path, base string) bool {
	return path == base || strings.HasPrefix(path, base+"/")
}

func orRefuse(a accessapi.Authenticator) accessapi.Authenticator {
	if a == nil {
		return refuseAll{}
	}
	return a
}

// stackDeletes is the stacks domain's delete, or nil when there is no
// stacks domain, for tests that construct none.
func stackDeletes(d *stacksassembly.Domain) stacksapi.StackDeletes {
	if d == nil {
		return nil
	}
	return d.Deletes()
}
