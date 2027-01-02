package cloudhttp

import (
	"context"
	"fmt"
	"time"

	"github.com/weaveplatform/infraweave/internal/cloud/core/integration"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/apihealth"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/strict"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

func etag(i integration.Integration) *string {
	t := strict.ETag(i.Version)
	return &t
}

// view is i as the API answers it.
func (s Server) view(ctx context.Context, i integration.Integration) (api.AwsIntegration, error) {
	vs, err := s.views(ctx, i.Account, i)
	if err != nil {
		return api.AwsIntegration{}, err
	}
	return vs[0], nil
}

// views are all as the API answers them, each with its attachments,
// stored and computed, and the spaces and stacks they name read once.
func (s Server) views(ctx context.Context, acct kernel.AccountID, all ...integration.Integration) ([]api.AwsIntegration, error) {
	slugs, err := s.spaces.Slugs(ctx, acct)
	if err != nil {
		return nil, err //nolint:wrapcheck // the access domain names the read
	}
	attached := make([][]integration.Attachment, len(all))
	var each []integration.Attachment
	for n, i := range all {
		if attached[n], err = s.svc.AttachedTo(ctx, i); err != nil {
			return nil, err //nolint:wrapcheck // the store names the read
		}
		each = append(each, attached[n]...)
	}
	stacks, err := s.svc.Targets(ctx, acct, each)
	if err != nil {
		return nil, err //nolint:wrapcheck // the stacks domain and the registry name the read
	}
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]kernel.ULID, len(all))
	for n, i := range all {
		ids[n] = i.ID
	}
	notifications, err := s.edges.counts.Of(ctx, p, ids)
	if err != nil {
		return nil, fmt.Errorf("count open notifications: %w", err)
	}
	kept, err := s.health.Of(ctx, acct, internalerror.AWSIntegration, ids...)
	if err != nil {
		return nil, err //nolint:wrapcheck // names the read
	}
	out := make([]api.AwsIntegration, len(all))
	for n, i := range all {
		with := api.AwsIntegrationWorkerAssumeWith(i.AssumeWith)
		v := api.AwsIntegration{
			Id: i.ID.String(), Kind: api.AwsIntegrationKindAwsIntegration, Name: i.Name,
			Space: slugs[i.Space], SpaceDetails: api.SpaceRef{Id: slugs[i.Space]},
			RoleArn: i.RoleARN, Region: i.Region, DurationSeconds: &i.Duration,
			GenerateCredentialsInWorker: i.Worker, ExternalId: i.ExternalID,
			Labels: labelsOf(i.Labels), AutoattachEnabled: i.Autoattach,
			TagAssumeRole: i.TagSession, Legacy: i.Legacy, WorkerAssumeWith: with,
			NotificationCount: notifications[i.ID],
			Health:            apihealth.View(kept[i.ID]),
			AttachedScans:     []api.AwsIntegrationScanAttachment{},
			AttachedStacks:    []api.AwsIntegrationStackAttachment{},
		}
		for _, a := range attached[n] {
			st, ok := stacks[a.Stack]
			if !ok {
				continue
			}
			v.AttachedStacks = append(v.AttachedStacks, attachmentView(a, st, slugs[st.Space]))
		}
		v.HasAttachedStacks = len(v.AttachedStacks) > 0
		out[n] = v
	}
	return out, nil
}

func labelsOf(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

func attachmentView(a integration.Attachment, st stacksapi.Stack, space string) api.AwsIntegrationStackAttachment {
	return api.AwsIntegrationStackAttachment{
		Id: a.APIID(), IsAutoattached: a.Auto, IsModule: a.Module, Read: a.Read, Write: a.Write,
		StackId: st.Slug, StackName: st.Name, SpaceDetails: api.SpaceRef{Id: space},
	}
}

// attachment is a as the API answers it, with the stack or the module it
// serves read.
func (s Server) attachment(ctx context.Context, a integration.Attachment) (api.AwsIntegrationStackAttachment, error) {
	st, err := s.svc.TargetOf(ctx, a.Account, a)
	if err != nil {
		return api.AwsIntegrationStackAttachment{}, err //nolint:wrapcheck // the stacks domain and the registry name the read
	}
	return s.attachmentOn(ctx, a, st)
}

// attachmentOn is a on st as the API answers it.
func (s Server) attachmentOn(ctx context.Context, a integration.Attachment, st stacksapi.Stack) (api.AwsIntegrationStackAttachment, error) {
	slugs, err := s.spaces.Slugs(ctx, st.Account)
	if err != nil {
		return api.AwsIntegrationStackAttachment{}, err //nolint:wrapcheck // the access domain names the read
	}
	return attachmentView(a, st, slugs[st.Space]), nil
}

// inputView is i as an update's body, which a merge patch applies to.
func inputView(i integration.Integration, space string) api.AwsIntegrationUpdateRequest {
	with := api.AwsIntegrationWorkerAssumeWith(i.AssumeWith)
	return api.AwsIntegrationUpdateRequest{
		Name: i.Name, Space: &space, RoleArn: i.RoleARN, Region: i.Region,
		DurationSeconds: i.Duration, GenerateCredentialsInWorker: i.Worker,
		ExternalID: i.ExternalID, Labels: labelsOf(i.Labels), AutoattachEnabled: &i.Autoattach,
		TagAssumeRole: &i.TagSession, WorkerAssumeWith: &with,
	}
}

// legacyView is the legacy integration i of st as the API answers it.
func (s Server) legacyView(ctx context.Context, i integration.Integration, st stacksapi.Stack) (api.StackIntegrationAws, error) {
	statement, link, err := s.svc.LegacyPolicy(ctx, st)
	if err != nil {
		return api.StackIntegrationAws{}, err //nolint:wrapcheck // the service names it
	}
	v := api.StackIntegrationAws{
		Activated: true, AssumedRoleArn: &i.RoleARN, AssumeRoleLink: link,
		AssumeRolePolicyStatement: statement, DurationSeconds: &i.Duration,
		GenerateCredentialsInWorker: i.Worker, Region: i.Region,
	}
	if i.ExternalID != "" {
		v.ExternalID = &i.ExternalID
	}
	return v, nil
}

func azureETag(i integration.AzureIntegration) *string {
	t := strict.ETag(i.Version)
	return &t
}

// unix is t's seconds as the API's int32 timestamps carry them, which
// hold every time before 2038.
func unix(t time.Time) int32 { return int32(t.Unix()) } //nolint:gosec // as above

// azureView is i as the API answers it.
func (s Server) azureView(ctx context.Context, i integration.AzureIntegration) (api.AzureIntegration, error) {
	vs, err := s.azureViews(ctx, i.Account, i)
	if err != nil {
		return api.AzureIntegration{}, err
	}
	return vs[0], nil
}

// azureViews are all as the API answers them, each with its attachments,
// stored and computed, and the spaces and stacks they name read once.
func (s Server) azureViews(ctx context.Context, acct kernel.AccountID, all ...integration.AzureIntegration) ([]api.AzureIntegration, error) {
	slugs, err := s.spaces.Slugs(ctx, acct)
	if err != nil {
		return nil, err //nolint:wrapcheck // the access domain names the read
	}
	attached := make([][]integration.Attachment, len(all))
	var every []integration.Attachment
	for n, i := range all {
		if attached[n], err = s.svc.AzureAttachedTo(ctx, i); err != nil {
			return nil, err //nolint:wrapcheck // the store names the read
		}
		every = append(every, attached[n]...)
	}
	stacks, err := s.svc.Targets(ctx, acct, every)
	if err != nil {
		return nil, err //nolint:wrapcheck // the stacks or the registry names the read
	}
	ids := make([]kernel.ULID, len(all))
	for n, i := range all {
		ids[n] = i.ID
	}
	kept, err := s.health.Of(ctx, acct, internalerror.AzureIntegration, ids...)
	if err != nil {
		return nil, err //nolint:wrapcheck // names the read
	}
	out := make([]api.AzureIntegration, len(all))
	for n, i := range all {
		v := api.AzureIntegration{
			Id: i.ID.String(), Name: i.Name, Space: slugs[i.Space],
			SpaceDetails: api.SpaceRef{Id: slugs[i.Space]}, TenantId: i.TenantID,
			ApplicationId: i.ApplicationID, ObjectId: i.ObjectID, DisplayName: i.DisplayName,
			ServicePrincipalObjectId: i.ServicePrincipal,
			AdminConsentURL:          integration.AdminConsentURL(i.TenantID, i.ApplicationID),
			AdminConsentProvided:     i.ConsentProvided,
			DefaultSubscriptionId:    i.DefaultSubscription, Labels: labelsOf(i.Labels),
			AutoattachEnabled: i.Autoattach, CreatedAt: unix(i.CreatedAt), UpdatedAt: unix(i.UpdatedAt),
			AttachedStacks: []api.AzureIntegrationStackAttachment{},
			CredentialType: api.AzureIntegrationCredentialType(i.Credential),
			Health:         apihealth.View(kept[i.ID]),
		}
		for _, a := range attached[n] {
			st, ok := stacks[a.Stack]
			if !ok {
				continue
			}
			v.AttachedStacks = append(v.AttachedStacks, azureAttachmentView(a, st, slugs[st.Space]))
		}
		v.HasAttachedStacks = len(v.AttachedStacks) > 0
		out[n] = v
	}
	return out, nil
}

// azureAttachmentView is a on st as the API answers it. An attachment
// with no subscription of its own, an automatic one's included, uses the
// integration's default.
func azureAttachmentView(a integration.Attachment, st stacksapi.Stack, space string) api.AzureIntegrationStackAttachment {
	return api.AzureIntegrationStackAttachment{
		Id: a.APIID(), IsAutoattached: a.Auto, IsModule: a.Module, Read: a.Read, Write: a.Write,
		StackId: st.Slug, StackName: st.Name, SpaceDetails: api.SpaceRef{Id: space},
		SubscriptionId: a.Subscription,
	}
}

// azureAttachmentOn is a on st as the API answers it.
func (s Server) azureAttachmentOn(ctx context.Context, a integration.Attachment, st stacksapi.Stack) (api.AzureIntegrationStackAttachment, error) {
	slugs, err := s.spaces.Slugs(ctx, st.Account)
	if err != nil {
		return api.AzureIntegrationStackAttachment{}, err //nolint:wrapcheck // the access domain names the read
	}
	return azureAttachmentView(a, st, slugs[st.Space]), nil
}

// azureInputView is i as an update's body, which a merge patch applies
// to.
func azureInputView(i integration.AzureIntegration, space string) api.AzureIntegrationUpdateRequest {
	credential := api.AzureIntegrationCredentialType(i.Credential)
	return api.AzureIntegrationUpdateRequest{
		Name: i.Name, Space: &space, DefaultSubscriptionId: i.DefaultSubscription,
		Labels: labelsOf(i.Labels), AutoattachEnabled: &i.Autoattach, CredentialType: &credential,
	}
}
