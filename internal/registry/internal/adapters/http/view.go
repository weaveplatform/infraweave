package http

import (
	"context"
	"errors"
	"slices"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/strict"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/module"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
)

// createInput is a moduleCreate body as the service takes it.
func createInput(b api.ModuleCreateInput) module.CreateInput {
	in := module.CreateInput{
		Repository: b.Repository, RepositoryURL: b.RepositoryURL, VCSIntegration: b.VcsIntegrationId,
		Settings: settingsOf(b.UpdateInput),
	}
	if b.Name != nil {
		in.Name = *b.Name
	}
	if b.TerraformProvider != nil {
		in.TerraformProvider = *b.TerraformProvider
	}
	if b.Namespace != nil {
		in.Namespace = *b.Namespace
	}
	if b.Provider != nil {
		in.Provider = string(*b.Provider)
	}
	if b.Space != nil {
		in.Space = *b.Space
	}
	if b.WorkflowTool != nil {
		tool := string(*b.WorkflowTool)
		in.Settings.WorkflowTool = &tool
	}
	return in
}

// settingsOf is a create's updateInput as the service takes it.
func settingsOf(u api.ModuleUpdateInput) module.Settings {
	out := module.Settings{
		Branch: u.Branch, Description: u.Description, ProjectRoot: u.ProjectRoot,
		Administrative: u.Administrative, GithubDeploy: u.GithubActionDeploy, Disabled: u.IsDisabled,
		LocalPreview: u.LocalPreviewEnabled, Protected: u.ProtectFromDeletion,
		RunnerImage: u.RunnerImage, SkipVendor: u.SkipVendorBinaryDownload, WorkerPool: u.WorkerPool,
		SharedAccounts: u.SharedAccounts,
	}
	if u.Space != nil {
		out.Space = *u.Space
	}
	if u.Labels != nil {
		out.Labels = *u.Labels
	}
	if u.GitSparseCheckoutPaths != nil {
		out.SparsePaths = *u.GitSparseCheckoutPaths
	}
	return out
}

// view is m as the API answers it to p.
func (s Server) view(ctx context.Context, p kernel.Principal, m port.Module) (api.Module, error) {
	tags, err := s.svc.RepositoryTags(ctx, p.AccountID, []port.Module{m})
	if err != nil {
		return api.Module{}, err //nolint:wrapcheck // the vcs domain names the read
	}
	return s.tagged(ctx, p, m, tags[m.ID])
}

// tagged is m as the API answers it to p, with what attaches to it, whether
// p starred it and tags, its repository's, which a page reads for all its
// modules at once. The lists another capability fills answer empty until it
// does.
func (s Server) tagged(ctx context.Context, p kernel.Principal, m port.Module, tags []string) (api.Module, error) {
	slugs, err := s.spaces.Slugs(ctx, p.AccountID)
	if err != nil {
		return api.Module{}, err //nolint:wrapcheck // the access domain names the read
	}
	starred, err := s.svc.Starred(ctx, p, m)
	if err != nil {
		return api.Module{}, err //nolint:wrapcheck // the store names the read
	}
	owner, err := s.accounts.Slug(ctx, m.Account)
	if err != nil {
		return api.Module{}, err //nolint:wrapcheck // as above
	}
	held, err := s.authz.Actions(ctx, p, m.Space)
	if err != nil {
		return api.Module{}, err //nolint:wrapcheck // the snapshot's read names itself
	}
	space := slugs[m.Space]
	v := api.Module{
		Id: m.Slug, Ulid: m.ID.String(), Name: m.Name, TerraformProvider: m.TerraformProvider,
		ModuleSource:   s.host + "/" + owner + "/" + m.Name + "/" + m.TerraformProvider,
		OwnerSubdomain: owner, Space: space, SpaceDetails: api.SpaceRef{Id: space},
		Provider: api.VCSProvider(m.Provider), Namespace: m.Namespace, Repository: m.Repository,
		RepositoryURL: m.RepositoryURL, Branch: m.Branch, ProjectRoot: m.ProjectRoot,
		Labels: slices.Clone(m.Labels), Description: m.Description,
		WorkflowTool: api.TerraformWorkflowTool(m.WorkflowTool), Administrative: m.Administrative,
		IsDisabled: m.Disabled, LocalPreviewEnabled: m.LocalPreview, ProtectFromDeletion: m.Protected,
		SkipVendorBinaryDownload: m.SkipVendor, GithubActionDeploy: m.GithubDeploy,
		RunnerImage: m.RunnerImage, Public: m.Public, CreatedAt: unix(m.CreatedAt.Unix()),
		CanRead: true, CanWrite: slices.Contains(held, accessapi.ActionSpaceWrite), Starred: starred,
		AttachedContexts:          []api.StackContextAttachment{},
		AttachedPolicies:          []api.StackPolicyAttachment{},
		Config:                    []api.ConfigElement{},
		RuntimeConfig:             []api.ConfigElementWithSource{},
		AttachedAwsIntegrations:   []api.StackAwsIntegrationAttachment{},
		AttachedAzureIntegrations: []api.StackAzureIntegrationAttachment{},
		ModuleShares:              []api.ModuleShare{},
		PullRequests:              []api.PullRequest{},
		RepositoryTags:            orEmpty(tags),
	}
	if m.SparsePaths != nil {
		paths := slices.Clone(m.SparsePaths)
		v.GitSparseCheckoutPaths = &paths
	}
	if m.WorkerPool != nil {
		v.WorkerPool = &api.WorkerPoolRef{Id: m.WorkerPool.String()}
	}
	if m.VCSIntegration != nil {
		v.VcsIntegration = &api.VCSIntegrationRef{Id: m.VCSIntegration.String()}
	}
	if v.Labels == nil {
		v.Labels = []string{}
	}
	if err := s.configure(ctx, p, m, &v); err != nil {
		return api.Module{}, err
	}
	if err := s.integrations(ctx, p, m, &v); err != nil {
		return api.Module{}, err
	}
	if err := s.currentAndLatest(ctx, p, m, &v); err != nil {
		return api.Module{}, err
	}
	if v.SharedAccounts, err = s.sharedAccounts(ctx, m); err != nil {
		return api.Module{}, err
	}
	if err := s.moduleShares(ctx, m, &v); err != nil {
		return api.Module{}, err
	}
	if err := s.pullRequests(ctx, m, &v); err != nil {
		return api.Module{}, err
	}
	if v.ApiHost, err = s.svc.WebHost(ctx, m); err != nil {
		return api.Module{}, err //nolint:wrapcheck // the vcs domain names the read
	}
	return v, nil
}

// currentAndLatest fills v's current, m's most recently created version
// of any state, and latest, its ACTIVE version of the highest number;
// each is null while there is none.
func (s Server) currentAndLatest(ctx context.Context, p kernel.Principal, m port.Module, v *api.Module) error {
	if s.versions == nil {
		return nil
	}
	for _, read := range []struct {
		into *(*api.Version)
		read func(context.Context, kernel.AccountID, kernel.ULID) (version.Version, error)
	}{
		{&v.Current, s.versions.Current},
		{&v.Latest, s.versions.Latest},
	} {
		got, err := read.read(ctx, m.Account, m.ID)
		if errors.Is(err, version.ErrNotFound) {
			continue
		} else if err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		view, err := s.versionView(ctx, p, m, got)
		if err != nil {
			return err
		}
		*read.into = &view
	}
	return nil
}

// integrations fills v's integrations, attachedAwsIntegrations and
// attachedAzureIntegrations with the cloud integrations that serve m, and with m's webhooks, the other
// integrations answering as a stack with none of them does. A deleted module, which the cloud domain no longer
// finds, answers none, since its attachments went with it.
func (s Server) integrations(ctx context.Context, p kernel.Principal, m port.Module, v *api.Module) error {
	if s.attached.Integrations == nil {
		return nil
	}
	e, err := s.attached.Integrations.Effective(ctx, p, m.ID)
	if errors.Is(err, cloudapi.ErrNoModule) {
		e, err = cloudapi.ModuleEffective{}, nil
	}
	if err != nil {
		return err //nolint:wrapcheck // the cloud domain names the read
	}
	aws := make([]api.StackAwsIntegrationAttachment, 0, len(e.Aws))
	for _, a := range e.Aws {
		aws = append(aws, api.StackAwsIntegrationAttachment{
			Id: a.ID, IntegrationId: a.Integration.String(), Name: a.Name, RoleArn: a.RoleARN,
			ExternalId: a.ExternalID, DurationSeconds: a.Duration, Labels: orEmpty(a.Labels),
			GenerateCredentialsInWorker: a.Worker, Legacy: a.Legacy, Read: a.Read, Write: a.Write,
			IsAutoattached: a.Auto,
		})
	}
	azure := make([]api.StackAzureIntegrationAttachment, 0, len(e.Azure))
	for _, a := range e.Azure {
		azure = append(azure, api.StackAzureIntegrationAttachment{
			Id: a.ID, IntegrationId: a.Integration.String(), IntegrationName: a.Name,
			IntegrationDisplayName: a.DisplayName, Labels: orEmpty(a.Labels),
			DefaultSubscriptionId: a.DefaultSubscriptionID, SubscriptionId: a.SubscriptionID,
			Read: a.Read, Write: a.Write, IsAutoattached: a.Auto,
		})
	}
	hooks, channels, err := s.svc.EventIntegrations(ctx, m)
	if err != nil {
		return err //nolint:wrapcheck // the events domain names the read
	}
	webhooks := make([]api.WebhooksIntegration, 0, len(hooks))
	for _, w := range hooks {
		webhooks = append(webhooks, api.WebhooksIntegration{Id: w.ID.String(), Endpoint: w.Endpoint, Enabled: w.Enabled, RetryOnFailure: w.Retry})
	}
	v.AttachedAwsIntegrations, v.AttachedAzureIntegrations = aws, azure
	v.Integrations = &api.StackIntegrations{
		AwsV2: slices.Clone(aws), Azure: slices.Clone(azure),
		Gcp:      api.StackIntegrationGcp{TokenScopes: []string{}},
		Slack:    api.StackIntegrationSlack{Activated: len(channels.Slack) > 0, ChannelNames: append([]string{}, channels.Slack...)},
		Teams:    api.StackIntegrationTeams{Activated: len(channels.Teams) > 0, ChannelNames: append([]string{}, channels.Teams...)},
		Webhooks: webhooks,
	}
	return nil
}

// orEmpty is l, or an empty list for nil, which the API answers as [].
func orEmpty(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

// etag is m's entity tag, which an If-Match names to change it.
func etag(m port.Module) *string {
	t := strict.ETag(m.Version)
	return &t
}

// unix is seconds as the API's int32 timestamps carry them, which hold
// every time before 2038.
func unix(s int64) int32 { return int32(s) } //nolint:gosec // as above

// unixOf is t as unix answers it; nil for a time never set.
func unixOf(t *time.Time) *int32 {
	if t == nil {
		return nil
	}
	s := unix(t.Unix())
	return &s
}
