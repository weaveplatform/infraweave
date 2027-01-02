package integration

import (
	"context"
	"errors"
	"fmt"
	"slices"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// BindModules binds the registry's side of a module's attachments, which
// internal/app constructs after this domain. Until it is bound an ID that
// names no stack names nothing.
func (s *Service) BindModules(m cloudapi.ModuleAttachments) { s.modules = m }

// moduleStack is a module in the shape of a stack, as the attachment
// rules and the views read a target.
func moduleStack(acct kernel.AccountID, m cloudapi.ModuleTarget) stacksapi.Stack {
	return stacksapi.Stack{ID: m.ID, Account: acct, Slug: m.Slug, Name: m.Name, Space: m.Space}
}

// target reads acct's stack slug, or its module slug when no stack has
// it, and reports which; a *Missing when acct has neither. A stack and a
// module share their IDs, so at most one answers.
func (s *Service) target(ctx context.Context, acct kernel.AccountID, slug string) (stacksapi.Stack, bool, error) {
	st, err := s.stack(ctx, acct, slug)
	if _, missing := errors.AsType[*Missing](err); !missing || s.modules == nil {
		return st, false, err
	}
	m, merr := s.modules.Target(ctx, acct, slug)
	if errors.Is(merr, cloudapi.ErrNoModule) {
		return stacksapi.Stack{}, false, err
	} else if merr != nil {
		return stacksapi.Stack{}, false, merr //nolint:wrapcheck // the registry names the read
	}
	return moduleStack(acct, m), true, nil
}

// targetOf reads the stack or the module a serves; stacksapi.ErrNotFound
// when it is gone.
func (s *Service) targetOf(ctx context.Context, acct kernel.AccountID, a Attachment) (stacksapi.Stack, error) {
	if !a.Module {
		return s.stacks.Get(ctx, acct, a.Stack) //nolint:wrapcheck // the stacks domain names the read
	}
	return s.moduleByID(ctx, acct, a.Stack)
}

// moduleByID reads acct's module id in the shape of a stack;
// stacksapi.ErrNotFound when acct lacks it or no module is bound.
func (s *Service) moduleByID(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (stacksapi.Stack, error) {
	if s.modules == nil {
		return stacksapi.Stack{}, fmt.Errorf("%w: module %s", stacksapi.ErrNotFound, id)
	}
	m, err := s.modules.Module(ctx, acct, id)
	if errors.Is(err, cloudapi.ErrNoModule) {
		return stacksapi.Stack{}, fmt.Errorf("%w: module %s", stacksapi.ErrNotFound, id)
	} else if err != nil {
		return stacksapi.Stack{}, err //nolint:wrapcheck // the registry names the read
	}
	return moduleStack(acct, m), nil
}

// TargetOf reads the stack or the module a serves, which a view names.
func (s *Service) TargetOf(ctx context.Context, acct kernel.AccountID, a Attachment) (stacksapi.Stack, error) {
	return s.targetOf(ctx, acct, a)
}

// Targets reads the stacks and the modules all serve, keyed by ID, those
// gone left out.
func (s *Service) Targets(ctx context.Context, acct kernel.AccountID, all []Attachment) (map[kernel.ULID]stacksapi.Stack, error) {
	var ids []kernel.ULID
	var modules []kernel.ULID
	for _, a := range all {
		if a.Module {
			modules = append(modules, a.Stack)
		} else {
			ids = append(ids, a.Stack)
		}
	}
	out, err := s.stacks.ByIDs(ctx, acct, ids)
	if err != nil {
		return nil, err //nolint:wrapcheck // the stacks domain names the read
	}
	for _, id := range modules {
		if _, ok := out[id]; ok {
			continue
		}
		m, err := s.moduleByID(ctx, acct, id)
		if errors.Is(err, stacksapi.ErrNotFound) {
			continue
		} else if err != nil {
			return nil, err
		}
		out[id] = m
	}
	return out, nil
}

// holdModule holds acct's module slug and its space in the caller's
// transaction, so no move or delete passes the attachment being made.
func (s *Service) holdModule(ctx context.Context, acct kernel.AccountID, m stacksapi.Stack) error {
	if _, err := s.modules.Target(ctx, acct, m.Slug); errors.Is(err, cloudapi.ErrNoModule) {
		return &Missing{Kind: "stack", ID: m.Slug}
	} else if err != nil {
		return err //nolint:wrapcheck // the registry names the lock
	}
	return s.spaces.Hold(ctx, acct, m.Space) //nolint:wrapcheck // the access domain names the lock
}

// awsOf is a module's AWS attachment as the service reads one.
func awsOf(m cloudapi.ModuleAwsAttachment) Attachment {
	return Attachment{
		Account: m.Account, ID: m.ID, Integration: m.Integration, Stack: m.Module,
		Read: m.Read, Write: m.Write, Module: true, CreatedAt: m.CreatedAt,
	}
}

// awsOfAll is each of all as awsOf reads it.
func awsOfAll(all []cloudapi.ModuleAwsAttachment) []Attachment {
	out := make([]Attachment, len(all))
	for n, m := range all {
		out[n] = awsOf(m)
	}
	return out
}

// moduleAws reads the stored AWS attachments of acct's module.
func (s *Service) moduleAws(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]Attachment, error) {
	if s.modules == nil {
		return nil, nil
	}
	all, err := s.modules.ModuleAws(ctx, acct, module)
	return awsOfAll(all), err //nolint:wrapcheck // the registry names the read
}

// awsModules reads the stored module attachments of acct's AWS
// integration.
func (s *Service) awsModules(ctx context.Context, acct kernel.AccountID, integration kernel.ULID) ([]Attachment, error) {
	if s.modules == nil {
		return nil, nil
	}
	all, err := s.modules.AwsAttachments(ctx, acct, integration)
	return awsOfAll(all), err //nolint:wrapcheck // the registry names the read
}

// moduleAwsAttachment reads acct's stored module AWS attachment id; false
// when acct has none or no module is bound.
func (s *Service) moduleAwsAttachment(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (Attachment, bool, error) {
	if s.modules == nil {
		return Attachment{}, false, nil
	}
	m, ok, err := s.modules.AwsAttachment(ctx, acct, id)
	return awsOf(m), ok, err //nolint:wrapcheck // the registry names the read
}

// attached is a refusal's conflict for a second attachment of the kind k
// of one integration to the module slug.
func attachedConflict(k kind, slug string) error {
	return &Conflict{Detail: fmt.Sprintf("the %s is attached to module %s already", k.noun, slug)}
}

// module reads acct's module slug in the shape of a stack; a *Missing
// when acct lacks it or no module is bound.
func (s *Service) module(ctx context.Context, acct kernel.AccountID, slug string) (stacksapi.Stack, error) {
	if s.modules == nil {
		return stacksapi.Stack{}, &Missing{Kind: "module", ID: slug}
	}
	m, err := s.modules.Target(ctx, acct, slug)
	if errors.Is(err, cloudapi.ErrNoModule) {
		return stacksapi.Stack{}, &Missing{Kind: "module", ID: slug}
	} else if err != nil {
		return stacksapi.Stack{}, err //nolint:wrapcheck // the registry names the read
	}
	return moduleStack(acct, m), nil
}

// ModuleAttachable reads a page of the AWS integrations p's account's
// module slug may attach that p may read, by name, by the reach rule a
// stack's follow. The route has decided SPACE_READ on the module's space.
func (s *Service) ModuleAttachable(ctx context.Context, p kernel.Principal, slug string, page Page) ([]Integration, bool, error) {
	m, err := s.module(ctx, p.AccountID, slug)
	if err != nil {
		return nil, false, err
	}
	return s.attachable(ctx, p, m.Space, page)
}

// ModuleAzureAttachable reads a page of the Azure integrations p's
// account's module slug may attach that p may read, by name, as
// ModuleAttachable reads the AWS ones.
func (s *Service) ModuleAzureAttachable(ctx context.Context, p kernel.Principal, slug string, page Page) ([]AzureIntegration, bool, error) {
	m, err := s.module(ctx, p.AccountID, slug)
	if err != nil {
		return nil, false, err
	}
	return s.azureAttachable(ctx, p, m.Space, page)
}

// ModuleIntegrations is the service as the module view reads a module's
// integrations.
type ModuleIntegrations struct{ s *Service }

var _ cloudapi.ModuleIntegrations = ModuleIntegrations{}

// ModuleIntegrations is the service's reader of a module's integrations.
func (s *Service) ModuleIntegrations() ModuleIntegrations { return ModuleIntegrations{s: s} }

// Effective reads the integrations that serve p's account's module,
// computed as a stack's are: its stored attachments, then one for each
// side they leave free from the first integration in its reach whose
// autoattach labels name one of the module's labels for that side. An
// integration in a space p may not read is left out, as it answers as one
// that does not exist everywhere else.
func (m ModuleIntegrations) Effective(ctx context.Context, p kernel.Principal, module kernel.ULID) (cloudapi.ModuleEffective, error) {
	s := m.s
	if s.modules == nil {
		return cloudapi.ModuleEffective{}, cloudapi.ErrNoModule
	}
	acct := p.AccountID
	t, err := s.modules.Module(ctx, acct, module)
	if err != nil {
		return cloudapi.ModuleEffective{}, err //nolint:wrapcheck // the registry names the read
	}
	nodes, err := s.spaces.Tree(ctx, acct)
	if err != nil {
		return cloudapi.ModuleEffective{}, err //nolint:wrapcheck // the access domain names the read
	}
	aws, azure, err := s.moduleAttachments(ctx, acct, t, index(nodes))
	if err != nil {
		return cloudapi.ModuleEffective{}, err
	}
	out := cloudapi.ModuleEffective{Aws: []cloudapi.ModuleAws{}, Azure: []cloudapi.ModuleAzure{}}
	if len(aws)+len(azure) == 0 {
		return out, nil
	}
	readable, err := s.authz.Reachable(ctx, p, accessapi.ActionSpaceRead)
	if err != nil {
		return cloudapi.ModuleEffective{}, err //nolint:wrapcheck // the snapshot's read names itself
	}
	if out.Aws, err = s.moduleAwsViews(ctx, acct, t.Slug, aws, readable); err != nil {
		return cloudapi.ModuleEffective{}, err
	}
	if out.Azure, err = s.moduleAzureViews(ctx, acct, azure, readable); err != nil {
		return cloudapi.ModuleEffective{}, err
	}
	return out, nil
}

// moduleAttachments are the AWS and the Azure attachments, stored and
// computed, that serve acct's module t in the account's tree.
func (s *Service) moduleAttachments(ctx context.Context, acct kernel.AccountID, t cloudapi.ModuleTarget, tree Tree) ([]Attachment, []Attachment, error) {
	aws, err := s.moduleEffective(ctx, s.aws(), acct, t, tree)
	if err != nil {
		return nil, nil, err
	}
	azure, err := s.moduleEffective(ctx, s.azureKind(), acct, t, tree)
	if err != nil {
		return nil, nil, err
	}
	return aws, azure, nil
}

// moduleEffective is effective of the kind k for the module t, whose
// stored attachments k.onModule reads.
func (s *Service) moduleEffective(ctx context.Context, k kind, acct kernel.AccountID, t cloudapi.ModuleTarget, tree Tree) ([]Attachment, error) {
	onModule := k.onModule
	k.stored = func(ctx context.Context, acct kernel.AccountID, ids []kernel.ULID, _ bool) (map[kernel.ULID][]Attachment, error) {
		rows, err := onModule(ctx, acct, ids[0])
		return map[kernel.ULID][]Attachment{ids[0]: rows}, err
	}
	st := moduleStack(acct, t)
	all, err := s.effective(ctx, k, acct, []stacksapi.Stack{st}, map[kernel.ULID][]string{st.ID: t.Labels}, tree)
	if err != nil {
		return nil, err
	}
	for n := range all[st.ID] {
		all[st.ID][n].Module = true
	}
	return all[st.ID], nil
}

// integrationsOf are the IDs of the integrations all name, sorted and
// distinct.
func integrationsOf(all []Attachment) []kernel.ULID {
	ids := make([]kernel.ULID, len(all))
	for n, a := range all {
		ids[n] = a.Integration
	}
	slices.SortFunc(ids, byID)
	return slices.Compact(ids)
}

// moduleAwsViews are the AWS attachments all of the module slug as
// ModuleIntegrations answers them, those whose integration lives outside
// the spaces readable left out.
func (s *Service) moduleAwsViews(ctx context.Context, acct kernel.AccountID, slug string, all []Attachment, readable []kernel.ULID) ([]cloudapi.ModuleAws, error) {
	out := []cloudapi.ModuleAws{}
	if len(all) == 0 {
		return out, nil
	}
	integrations, err := s.store.ByIDs(ctx, acct, integrationsOf(all))
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	account, err := s.accounts.Slug(ctx, acct)
	if err != nil {
		return nil, err //nolint:wrapcheck // the access domain names the read
	}
	for _, a := range all {
		i, ok := integrations[a.Integration]
		if !ok || !slices.Contains(readable, i.Space) {
			continue
		}
		out = append(out, cloudapi.ModuleAws{
			ID: a.APIID(), Integration: i.ID, Name: i.Name, RoleARN: i.RoleARN,
			ExternalID: AttachmentExternalID(i, account, slug, a.Read, a.Write),
			Duration:   i.Duration, Labels: labels(i.Labels), Worker: i.Worker, Legacy: i.Legacy,
			Read: a.Read, Write: a.Write, Auto: a.Auto,
		})
	}
	return out, nil
}

// moduleAzureViews are the Azure attachments all of a module as
// ModuleIntegrations answers them, those whose integration lives outside
// the spaces readable left out.
func (s *Service) moduleAzureViews(ctx context.Context, acct kernel.AccountID, all []Attachment, readable []kernel.ULID) ([]cloudapi.ModuleAzure, error) {
	out := []cloudapi.ModuleAzure{}
	if len(all) == 0 {
		return out, nil
	}
	integrations, err := s.azure.ByIDs(ctx, acct, integrationsOf(all))
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	for _, a := range all {
		i, ok := integrations[a.Integration]
		if !ok || !slices.Contains(readable, i.Space) {
			continue
		}
		out = append(out, cloudapi.ModuleAzure{
			ID: a.APIID(), Integration: i.ID, Name: i.Name, DisplayName: i.DisplayName,
			Labels: labels(i.Labels), DefaultSubscriptionID: i.DefaultSubscription,
			SubscriptionID: a.Subscription, Read: a.Read, Write: a.Write, Auto: a.Auto,
		})
	}
	return out, nil
}

// setAwsSides sets the sides of the stored AWS attachment a, a module's
// through the registry.
func (s *Service) setAwsSides(ctx context.Context, a Attachment, read, write bool) error {
	if !a.Module {
		return s.store.SetSides(ctx, a.Account, a.ID, read, write) //nolint:wrapcheck // the store names the write
	}
	ok, err := s.modules.UpdateAws(ctx, a.Account, a.ID, read, write)
	if err == nil && !ok {
		return fmt.Errorf("%w: attachment %s", ErrNotFound, a.ID)
	}
	return err //nolint:wrapcheck // the registry names the write
}

// detachModuleAws deletes the module's stored AWS attachment a through
// the registry.
func (s *Service) detachModuleAws(ctx context.Context, a Attachment) error {
	_, ok, err := s.modules.DetachAws(ctx, a.Account, a.ID)
	if err == nil && !ok {
		return fmt.Errorf("%w: attachment %s", ErrNotFound, a.ID)
	}
	return err //nolint:wrapcheck // the registry names the write
}

// azureOf is a module's Azure attachment as the service reads one.
func azureOf(m cloudapi.ModuleAzureAttachment) Attachment {
	return Attachment{
		Account: m.Account, ID: m.ID, Integration: m.Integration, Stack: m.Module,
		Read: m.Read, Write: m.Write, Module: true, Subscription: m.SubscriptionID, CreatedAt: m.CreatedAt,
	}
}

// azureOfAll is each of all as azureOf reads it.
func azureOfAll(all []cloudapi.ModuleAzureAttachment) []Attachment {
	out := make([]Attachment, len(all))
	for n, m := range all {
		out[n] = azureOf(m)
	}
	return out
}

// moduleAzure reads the stored Azure attachments of acct's module.
func (s *Service) moduleAzure(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]Attachment, error) {
	if s.modules == nil {
		return nil, nil
	}
	all, err := s.modules.ModuleAzure(ctx, acct, module)
	return azureOfAll(all), err //nolint:wrapcheck // the registry names the read
}

// azureModules reads the stored module attachments of acct's Azure
// integration.
func (s *Service) azureModules(ctx context.Context, acct kernel.AccountID, integration kernel.ULID) ([]Attachment, error) {
	if s.modules == nil {
		return nil, nil
	}
	all, err := s.modules.AzureAttachments(ctx, acct, integration)
	return azureOfAll(all), err //nolint:wrapcheck // the registry names the read
}

// moduleAzureAttachment reads acct's stored module Azure attachment id;
// false when acct has none or no module is bound.
func (s *Service) moduleAzureAttachment(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (Attachment, bool, error) {
	if s.modules == nil {
		return Attachment{}, false, nil
	}
	m, ok, err := s.modules.AzureAttachment(ctx, acct, id)
	return azureOf(m), ok, err //nolint:wrapcheck // the registry names the read
}

// storeAzure writes the Azure attachment a, a module's through the
// registry, whose target's slug is slug.
func (s *Service) storeAzure(ctx context.Context, a Attachment, slug string) error {
	if !a.Module {
		return s.azure.Attach(ctx, a) //nolint:wrapcheck // the store names the write
	}
	err := s.modules.AttachAzure(ctx, cloudapi.ModuleAzureAttachment{
		Account: a.Account, ID: a.ID, Module: a.Stack, Integration: a.Integration,
		Read: a.Read, Write: a.Write, SubscriptionID: a.Subscription, CreatedAt: a.CreatedAt,
	})
	if errors.Is(err, cloudapi.ErrModuleAttached) {
		return attachedConflict(s.azureKind(), slug)
	}
	return err //nolint:wrapcheck // the registry names the write
}

// setAzure sets the sides and the subscription of the stored Azure
// attachment a, a module's through the registry.
func (s *Service) setAzure(ctx context.Context, a Attachment, read, write bool, sub *string) error {
	if !a.Module {
		return s.azure.SetAttachment(ctx, a.Account, a.ID, read, write, sub) //nolint:wrapcheck // the store names the write
	}
	ok, err := s.modules.UpdateAzure(ctx, a.Account, a.ID, read, write, sub)
	if err == nil && !ok {
		return fmt.Errorf("%w: attachment %s", ErrNotFound, a.ID)
	}
	return err //nolint:wrapcheck // the registry names the write
}

// detachAzure deletes the stored Azure attachment a, a module's through
// the registry.
func (s *Service) detachAzure(ctx context.Context, a Attachment) error {
	if !a.Module {
		return s.azure.Detach(ctx, a.Account, a.ID) //nolint:wrapcheck // the store names the write
	}
	_, ok, err := s.modules.DetachAzure(ctx, a.Account, a.ID)
	if err == nil && !ok {
		return fmt.Errorf("%w: attachment %s", ErrNotFound, a.ID)
	}
	return err //nolint:wrapcheck // the registry names the write
}

// targetNoun names a target in a refusal: "module" or "stack".
func targetNoun(module bool) string {
	if module {
		return "module"
	}
	return "stack"
}
