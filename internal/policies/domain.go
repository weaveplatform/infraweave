package policies

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/go-chi/chi/v5"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/cron"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/expr"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/rego"
	"github.com/weaveplatform/infraweave/internal/platform/sql/integrity"
	"github.com/weaveplatform/infraweave/internal/platform/sql/migrate"
	policieshttp "github.com/weaveplatform/infraweave/internal/policies/adapters/http"
	"github.com/weaveplatform/infraweave/internal/policies/adapters/postgres"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/internal/policies/core/inputbuilder"
	"github.com/weaveplatform/infraweave/internal/policies/core/policy"
	"github.com/weaveplatform/infraweave/internal/policies/core/sampling"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// ContractPattern is the policy schema route on the API listener.
const ContractPattern = policieshttp.ContractPattern

// Domain wires policy persistence, management and contract publication on the
// shared API listener.
type Domain struct {
	server  policieshttp.Server
	svc     *policy.Service
	store   *postgres.Store
	samples *sampling.Service
}

// Deps supplies persistence, space ownership, authorization and the bounded runtime.
type Deps struct {
	DB           postgres.DB
	Spaces       accessapi.Spaces
	Authz        accessapi.Authorizer
	Runtime      *rego.Engine
	Events       *outbox.Outbox
	Stacks       stacksapi.Stacks
	Targets      stacksapi.AttachmentTargets
	Now          func() time.Time
	LoginChanges accessapi.LoginPolicyChanges
	Keys         *crypt.Keyring
	Objects      Objects
}

// Objects is the blob-owned sealed retention contract supplied by app.
type Objects = sampling.Objects

// SealedColumns include pending upload staging in the rotation inventory.
func SealedColumns() []crypt.Column { return postgres.SealedColumns() }

// Entity identifies policy IDs to the shared subject resolver.
const Entity = "policy"

// Stream is the policies domain's migration stream, before runs.
func Stream() migrate.Stream { return postgres.Stream() }

// Keys declares the policies other domains hold, for the shared integrity
// audit.
func Keys() []integrity.Key { return postgres.Keys() }

// Held declares cross-domain ownership for the shared integrity audit.
func Held() []integrity.Held { return postgres.Held() }

// SpaceGuard prevents removing spaces that still own policies.
func (d *Domain) SpaceGuard() accessapi.SpaceGuard { return d.svc }

// Surfaces supplies the domain-owned compiler to the shared editor registry.
func (d *Domain) Surfaces() []expr.Surface { return []expr.Surface{d.svc.CheckSurface()} }

// New constructs policy management over its owned store and domain ports.
func New(d Deps) *Domain {
	store := postgres.NewWithSamples(d.DB, d.Keys)
	var samples *sampling.Service
	if d.Keys != nil && d.Objects != nil {
		samples = sampling.New(sampling.Deps{DB: d.DB, Store: store, Queue: queue.New(d.DB), Objects: d.Objects, Now: d.Now})
	}
	svc := policy.New(
		policy.Deps{
			Store:        store,
			DB:           d.DB,
			Spaces:       d.Spaces,
			Authz:        d.Authz,
			Runtime:      d.Runtime,
			Events:       d.Events,
			Stacks:       d.Stacks,
			Targets:      d.Targets,
			Queue:        queue.New(d.DB),
			Now:          d.Now,
			LoginChanges: d.LoginChanges,
			Sampling:     samples,
			Evidence:     store,
			Catalogue:    store,
		},
	)
	return &Domain{server: policieshttp.New(svc, d.Spaces), svc: svc, store: store, samples: samples}
}

// PurgeBatch bounds each account-deletion transaction.
const PurgeBatch = 500

// Purge resumes an account cleanup safely after any completed batch.
func (d *Domain) Purge(ctx context.Context, acct kernel.AccountID) error {
	if d.samples != nil {
		if err := d.samples.PurgeAccount(ctx, acct); err != nil {
			return fmt.Errorf("policies: purge retained evidence: %w", err)
		}
	}
	for {
		done, err := d.store.Purge(ctx, acct, PurgeBatch)
		if err != nil || done {
			return err //nolint:wrapcheck // the store names the purge
		}
	}
}

// RegisterEvents installs the policy change contract before outbox consumers start.
func RegisterEvents(kinds *outbox.Kinds) error {
	for _, kind := range []struct {
		name    string
		version int
		schema  []byte
	}{
		{policyapi.ChangedKind, policyapi.ChangedVersion, policyapi.ChangedSchema},
		{policyapi.EvaluatedKind, policyapi.EvaluationEventVersion, policyapi.EvaluatedSchema},
	} {
		if err := kinds.Register(kind.name, kind.version, kind.schema); err != nil {
			return fmt.Errorf("policies: register %s: %w", kind.name, err)
		}
	}
	return nil
}

// Evaluator supplies transactional decision evidence without owning run state.
func (d *Domain) Evaluator() policyapi.Evaluator { return d.svc }

// LoginEvaluator supplies the access-owned account-entry policy boundary.
func (d *Domain) LoginEvaluator() accessapi.LoginEvaluator { return d.svc }

// RunInputBuilder supplies the typed projection for run workflow callers.
func (d *Domain) RunInputBuilder() policyapi.RunInputBuilder { return inputbuilder.Builder{} }

// TaskInputBuilder supplies the typed pre-creation command/session projection.
func (d *Domain) TaskInputBuilder() policyapi.TaskInputBuilder { return inputbuilder.Builder{} }

// NotificationInputBuilder supplies the typed projection of an event for
// notification policies.
func (d *Domain) NotificationInputBuilder() policyapi.NotificationInputBuilder {
	return inputbuilder.Builder{}
}

// PushInputBuilder supplies the typed projection for stored provider events.
func (d *Domain) PushInputBuilder() policyapi.PushInputBuilder { return inputbuilder.Builder{} }

// ModuleTriggerInputBuilder projects a module's release for its trigger
// policies.
func (d *Domain) ModuleTriggerInputBuilder() policyapi.ModuleTriggerInputBuilder {
	return inputbuilder.Builder{}
}

// InternalErrors records a failure a caller finds in a decision.
func (d *Domain) InternalErrors() policyapi.InternalErrors { return d.svc }

// Autoattach names the durable stack-change consumer on every replica.
const Autoattach = "policies.autoattach"

// Subscribe installs policy reconciliation before the shared outbox starts.
func (d *Domain) Subscribe(events *outbox.Outbox) error {
	return events.Subscribe(stacksapi.ChangedKind, Autoattach, stackChanged(d.svc.StackChanged)) //nolint:wrapcheck // the outbox names the consumer
}

// Jobs binds accepted space versions to reconciliation of their current tree.
func (d *Domain) Jobs() []queue.Registration {
	jobs := []queue.Registration{{Kind: policy.Reconcile, Handler: func(ctx context.Context, j queue.Job) error {
		return d.svc.ReconcileAccount(ctx, kernel.AccountID{ULID: j.Account})
	}, Options: queue.HandlerOptions{Feature: "policies"}}}
	if d.samples != nil {
		jobs = append(
			jobs,
			queue.Registration{Kind: sampling.UploadKind, Handler: d.samples.Upload, Options: queue.HandlerOptions{Feature: "policies"}},
			queue.Registration{Kind: sampling.DeletedPolicyKind, Handler: d.samples.RetirePolicySamples},
		)
	}
	return jobs
}

// StackGuard fences explicit attachment reach and removes deleted stack rows.
func (d *Domain) StackGuard() stacksapi.StackGuard { return d.svc.StackGuard() }

func stackChanged(run func(context.Context, kernel.AccountID, kernel.ULID) error) outbox.Handler {
	return func(ctx context.Context, ev outbox.Event, _ queue.Job) error {
		var changed stacksapi.Changed
		if err := json.Unmarshal(ev.Document, &changed); err != nil {
			return queue.Permanent(fmt.Errorf("policies: decode %s %s: %w", ev.Kind, ev.ID, err)) //nolint:wrapcheck // marks an invalid event
		}
		return run(ctx, kernel.AccountID{ULID: ev.Account}, changed.Stack)
	}
}

// SpaceOf resolves a policy subject using both its account and immutable ID.
func (d *Domain) SpaceOf() accessapi.SpaceOf { return d.svc.SpaceOf }

// ModuleChanges hears of each module write, which internal/app hands the
// registry.
func (d *Domain) ModuleChanges() policyapi.ModuleChanges { return d.svc }

// ModuleGuard is the domain's say in a module's move, which internal/app
// hands the registry.
func (d *Domain) ModuleGuard() policyapi.ModuleGuard { return d.svc.ModuleGuard() }

// ModulePolicies reads the policies a module's view shows, which
// internal/app hands the registry.
func (d *Domain) ModulePolicies() policyapi.ModulePolicyView { return d.svc.ModuleView() }

// BindModules binds the registry's side of a module's policy
// attachments, which internal/app constructs after this domain.
func (d *Domain) BindModules(m policyapi.ModuleAttachments) { d.svc.BindModules(m) }

// BindNotificationCounts binds the events domain's count of each policy's
// open notifications, a back edge internal/app binds after it constructs
// that domain; until then a policy answers none.
func (d *Domain) BindNotificationCounts(n kernel.NotificationCounts) {
	d.server.BindNotificationCounts(n)
}

// AttachmentEntity resolves subjects by attachment ID rather than policy ID.
const AttachmentEntity = "policy_attachment"

// AttachmentSpaceOf resolves the owning stack's space for attachment mutations.
func (d *Domain) AttachmentSpaceOf() accessapi.SpaceOf { return d.svc.AttachmentSpaceOf }

// CaptureEntity resolves input handles without treating them as policy IDs.
const CaptureEntity = "policy_input_capture"

// CaptureSpaceOf resolves account-owned input capture subjects for shared auth.
func (d *Domain) CaptureSpaceOf() accessapi.SpaceOf { return d.svc.CaptureSpaceOf }

// StackPolicies is the readable projection port bound by app after construction.
func (d *Domain) StackPolicies() stacksapi.StackPolicies { return d.svc }

// Identities supplies account-qualified policy existence for historical views.
func (d *Domain) Identities() policyapi.PolicyIdentities { return d.svc }

// Routes registers the domain's routes. A nil domain serves none, for tests
// which construct only the domains their request reaches.
func (d *Domain) Routes(r chi.Router) {
	if d != nil {
		d.server.Routes(r)
	}
}

// PoliciesAPI is the domain's partial of the shared strict server.
type PoliciesAPI = policieshttp.Server

// API is the domain's shared API partial. The zero partial still reads linked
// build metadata for tests constructing only the API surface under inspection.
func (d *Domain) API() PoliciesAPI {
	if d == nil {
		return PoliciesAPI{}
	}
	return d.server
}

// SampleRetentions supplies safe historical status without sharing raw input.
func (d *Domain) SampleRetentions() policyapi.SampleRetentions {
	if d.samples == nil {
		return nil
	}
	return d.samples
}

// SampleReader authorizes raw policy evidence for the runs-owned receipt link.
func (d *Domain) SampleReader() policyapi.SampleReader { return d.svc }

// Cron removes retained private evidence even when the policy feature is disabled.
func (d *Domain) Cron() []cron.Task {
	if d == nil || d.samples == nil {
		return nil
	}
	return []cron.Task{{Kind: sampling.CleanupKind, Every: sampling.CleanupEvery, Handler: func(ctx context.Context, _ queue.Job) error { return d.samples.Cleanup(ctx) }}}
}
