package integration

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/outbound"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// The session tags of an integration that tags its sessions: the run's
// ULID, the slug of the stack, or of the module in its place, and its
// space's slug. They are not transitive.
//
// ref: report 12 § "2.5 Session tagging"
const (
	TagRun   = "run"
	TagStack = "stack"
	TagSpace = "space"
)

// errScope is a phase request whose scope is neither read nor write.
var errScope = errors.New("cloud: a phase's scope is read or write")

// errPhaseTarget is a phase request that names both a stack and a module,
// or neither.
var errPhaseTarget = errors.New("cloud: a phase names a stack or a module")

// phaseTarget is what a phase reads of the stack or the module whose run
// it is: the target in a stack's shape, whether it is a module, the
// private worker pool a module's runs take, the account's tree and the
// AWS and the Azure attachments, stored and computed, that serve it.
type phaseTarget struct {
	st         stacksapi.Stack
	module     bool
	pool       *kernel.ULID
	tree       Tree
	aws, azure []Attachment
}

// phaseTarget reads the stack or the module r names with the attachments
// that serve it.
func (s *Service) phaseTarget(ctx context.Context, r cloudapi.PhaseRequest) (phaseTarget, error) {
	if (r.Module == nil) == r.Stack.IsZero() {
		return phaseTarget{}, errPhaseTarget
	}
	nodes, err := s.spaces.Tree(ctx, r.Account)
	if err != nil {
		return phaseTarget{}, err //nolint:wrapcheck // the access domain names the read
	}
	tree := index(nodes)
	if r.Module != nil {
		if s.modules == nil {
			return phaseTarget{}, cloudapi.ErrNoModule
		}
		m, err := s.modules.Module(ctx, r.Account, *r.Module)
		if err != nil {
			return phaseTarget{}, err //nolint:wrapcheck // the registry names the read
		}
		aws, azure, err := s.moduleAttachments(ctx, r.Account, m, tree)
		if err != nil {
			return phaseTarget{}, err
		}
		return phaseTarget{
			st: moduleStack(r.Account, m), module: true, pool: m.WorkerPool, tree: tree, aws: aws, azure: azure,
		}, nil
	}
	st, err := s.stacks.Get(ctx, r.Account, r.Stack)
	if err != nil {
		return phaseTarget{}, err //nolint:wrapcheck // the stacks domain names the read
	}
	labels, err := s.stacks.Labels(ctx, r.Account, []kernel.ULID{st.ID})
	if err != nil {
		return phaseTarget{}, err //nolint:wrapcheck // as above
	}
	aws, err := s.Effective(ctx, r.Account, st, labels[st.ID], tree)
	if err != nil {
		return phaseTarget{}, err
	}
	azure, err := s.effective(ctx, s.azureKind(), r.Account, []stacksapi.Stack{st}, map[kernel.ULID][]string{st.ID: labels[st.ID]}, tree)
	if err != nil {
		return phaseTarget{}, err
	}
	return phaseTarget{st: st, tree: tree, aws: aws, azure: azure[st.ID]}, nil
}

// phase answers the cloud credentials of the phase r names, for a
// stack's run or a module's alike, the module standing in the stack's
// place: those of the integration whose attachment, stored or computed,
// serves the side r.Scope, assumed with the external ID of that side, or
// the legacy external ID of a stack's legacy AWS role, and the run's
// session name, for the integration's duration in its region, with the
// session tags when it tags its sessions, beside the variables of the
// Azure attachment that serves the side and the exchange its worker
// makes, as azurePhase answers them, and, for a stack, the Google Cloud
// integration's token, or the exchange its worker makes, on either side,
// as gcpPhase answers them. An integration the server assumes is assumed
// now, once per handover, and its credentials are answered as the four
// computed AWS variables, each a secret, and kept nowhere. An integration
// a private worker assumes is answered as the assumption the worker
// makes, with the integration's custom external ID when it sets one. A
// side no attachment serves answers nothing. STS refusing or failing the
// assumption is a *kernel.Invalid naming the integration and STS's error
// code, never a credential.
//
// ref: decision 0006 "AWS external ID and session name"
// ref: report 12 § "2.1 Behaviour"
func (s *Service) phase(ctx context.Context, r cloudapi.PhaseRequest) (cloudapi.Phase, error) {
	side := Side(r.Scope)
	if side != Read && side != Write {
		return cloudapi.Phase{}, fmt.Errorf("%w: %q", errScope, r.Scope)
	}
	tg, err := s.phaseTarget(ctx, r)
	if err != nil {
		return cloudapi.Phase{}, err
	}
	st := tg.st
	azure, exchange, err := s.azurePhase(ctx, r.Account, tg, side)
	if err != nil {
		return cloudapi.Phase{}, err
	}
	var gcpX *cloudapi.GCPExchange
	if !tg.module {
		var gcpVars []cloudapi.Variable
		if gcpVars, gcpX, err = s.gcpPhase(ctx, r.Account, st); err != nil {
			return cloudapi.Phase{}, err
		}
		azure = append(azure, gcpVars...)
	}
	n := slices.IndexFunc(tg.aws, func(a Attachment) bool {
		return (side == Read && a.Read) || (side == Write && a.Write)
	})
	if n < 0 {
		return cloudapi.Phase{Environment: azure, AzureExchange: exchange, GCPExchange: gcpX}, nil
	}
	i, err := s.store.Get(ctx, r.Account, tg.aws[n].Integration, NoLock)
	if err != nil {
		return cloudapi.Phase{}, err //nolint:wrapcheck // the store names the read
	}
	account, err := s.accounts.Slug(ctx, r.Account)
	if err != nil {
		return cloudapi.Phase{}, err //nolint:wrapcheck // the access domain names the read
	}
	a := PhaseAssumption(i, st, tg.tree[st.Space].Slug, account, r.Run, side)
	if i.Worker {
		return cloudapi.Phase{Environment: azure, AzureExchange: exchange, GCPExchange: gcpX, WorkerAssumptions: []cloudapi.Assumption{{
			Integration: i.ID, IntegrationName: i.Name, AssumeWith: i.AssumeWith, RoleARN: a.RoleARN,
			ExternalID: a.ExternalID, SessionName: a.SessionName, DurationSeconds: i.Duration,
			Region: a.Region, Tags: a.Tags,
		}}}, nil
	}
	session, err := s.roles.Assume(outbound.About(ctx, i.subject()), a)
	if err != nil {
		return cloudapi.Phase{}, &refusal{
			err: assumeFailed(i, err), code: "cloud.aws_role", text: "The AWS role of a run could not be assumed.",
			component: internalerror.Component{Kind: internalerror.AWSIntegration, ID: i.ID}, space: i.Space,
		}
	}
	return cloudapi.Phase{AzureExchange: exchange, GCPExchange: gcpX, Environment: append(azure,
		cloudapi.Variable{Name: cloudapi.AWSAccessKeyID, Value: session.AccessKeyID, Secret: true},
		cloudapi.Variable{Name: cloudapi.AWSSecretAccessKey, Value: session.SecretAccessKey, Secret: true},
		cloudapi.Variable{Name: cloudapi.AWSSecurityToken, Value: session.SessionToken, Secret: true},
		cloudapi.Variable{Name: cloudapi.AWSSessionToken, Value: session.SessionToken, Secret: true},
	)}, nil
}

// subject is what a call made for i is made for.
func (i Integration) subject() outbound.Subject {
	return outbound.Subject{Account: i.Account, Kind: internalerror.AWSIntegration, ID: i.ID}
}

// PhaseAssumption is the assumption of i's role for run's phase on side
// of the stack st, or of a module in its shape, in the space whose slug is space, in the account whose
// slug is account: the side's external ID, or the legacy external ID of
// a legacy integration, either replaced by a worker's integration's
// custom external ID when it sets one; the run's session name; the
// integration's duration and region; and the session tags when the
// integration tags its sessions.
//
// ref: decision 0006 "AWS external ID and session name"
func PhaseAssumption(i Integration, st stacksapi.Stack, space, account string, run kernel.ULID, side Side) Assumption {
	external := ExternalID(account, i.ID, st.Slug, side)
	if i.Legacy {
		external = LegacyExternalID(account, st.Slug)
	}
	if i.Worker {
		external = cmp.Or(i.ExternalID, external)
	}
	a := Assumption{
		RoleARN: i.RoleARN, ExternalID: external, SessionName: SessionName(run, st.Slug, account),
		Duration: time.Duration(i.Duration) * time.Second,
	}
	if i.Region != nil {
		a.Region = *i.Region
	}
	if i.TagSession {
		a.Tags = map[string]string{TagRun: run.String(), TagStack: st.Slug, TagSpace: space}
	}
	return a
}

// accessDenied is STS's error code for a refused assumption, the one
// Roles answers as a *Refused.
const accessDenied = "AccessDenied"

// assumeFailed is err, the failure of assuming i's role at a handover, as
// the *kernel.Invalid that fails the run in preparation: it names the
// integration, the role and STS's error code and message, after the trust
// text clients match on for a refusal.
func assumeFailed(i Integration, err error) error {
	prefix := fmt.Sprintf("AWS integration %s could not assume role %s", i.Name, i.RoleARN)
	if errors.Is(err, ErrUnsupported) {
		return &kernel.Invalid{Detail: prefix + ": the installation holds no AWS credentials."}
	}
	if upstream, ok := errors.AsType[*Upstream](err); ok {
		return &kernel.Invalid{Detail: fmt.Sprintf("%s: %s.", prefix, upstream.Detail())}
	}
	if refused, ok := errors.AsType[*Refused](err); ok {
		return &kernel.Invalid{Detail: fmt.Sprintf("%s: %s: %s.", prefix, accessDenied, kernel.Refusal(TrustDetail, refused.Message))}
	}
	return err
}

// CredentialVariables are the computed variables the runs of each of
// stacks receive their cloud credentials in, keyed by stack ID and sorted:
// the AWS variables for a stack an AWS attachment serves, stored or
// computed, on either side, the Azure ones azureVariables names, and the
// Google Cloud one for a stack whose integration the server mints tokens
// for; a stack none serves is absent.
func (s *Service) CredentialVariables(ctx context.Context, acct kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID][]string, error) {
	attached, err := s.Attached(ctx, acct, stacks)
	if err != nil {
		return nil, err
	}
	out, err := s.azureVariables(ctx, acct, stacks)
	if err != nil {
		return nil, err
	}
	for id, as := range attached {
		if len(as) > 0 {
			out[id] = append(out[id], cloudapi.AWSVariables()...)
		}
	}
	if err := s.gcpVariables(ctx, acct, stacks, out); err != nil {
		return nil, err
	}
	for id := range out {
		slices.Sort(out[id])
	}
	return out, nil
}
