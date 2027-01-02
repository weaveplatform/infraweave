package stackshttp

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/stacks/core/stack"
)

// cloudFacts are the cloud integrations of a page of stacks, by stack.
type cloudFacts struct {
	aws         map[kernel.ULID][]stacksapi.AwsAttachment
	azure       map[kernel.ULID][]stacksapi.AzureAttachment
	credentials map[kernel.ULID][]string
	gcp         map[kernel.ULID]stacksapi.GCPIntegration
	legacy      map[kernel.ULID]stacksapi.LegacyAws
}

func (s Server) cloud(ctx context.Context, p kernel.Principal, all []stack.Stack, ids []kernel.ULID) (cloudFacts, error) {
	var out cloudFacts
	var err error
	if out.aws, err = s.edges.attachments.AwsAttachments(ctx, p, ids); err != nil {
		return cloudFacts{}, err //nolint:wrapcheck // the cloud domain names the read
	}
	if out.azure, err = s.edges.attachments.AzureAttachments(ctx, p, ids); err != nil {
		return cloudFacts{}, err //nolint:wrapcheck // as above
	}
	if out.credentials, err = s.edges.credentials.CredentialVariables(ctx, p.AccountID, ids); err != nil {
		return cloudFacts{}, err //nolint:wrapcheck // as above
	}
	if out.gcp, err = s.edges.credentials.GCPIntegrations(ctx, p.AccountID, ids); err != nil {
		return cloudFacts{}, err //nolint:wrapcheck // as above
	}
	refs := make([]stacksapi.Stack, 0, len(all))
	for _, st := range all {
		refs = append(refs, st.Stack)
	}
	if out.legacy, err = s.edges.credentials.LegacyAws(ctx, p.AccountID, refs); err != nil {
		return cloudFacts{}, err //nolint:wrapcheck // as above
	}
	return out, nil
}

// sourceFacts are what the vcs domain knows of a page of stacks'
// repositories, by stack.
type sourceFacts struct {
	requests map[kernel.ULID][]stacksapi.PullRequest
	hosts    map[kernel.ULID]string
	tags     map[kernel.ULID][]string
}

func (s Server) source(ctx context.Context, acct kernel.AccountID, all []stack.Stack) (sourceFacts, error) {
	settings := make([]stacksapi.Settings, 0, len(all))
	for _, st := range all {
		settings = append(settings, st.Settings)
	}
	var out sourceFacts
	var err error
	if out.requests, err = s.edges.requests.PullRequests(ctx, acct, settings); err != nil {
		return sourceFacts{}, err //nolint:wrapcheck // the VCS read port names its failed boundary
	}
	if out.hosts, err = s.edges.requests.WebHosts(ctx, acct, settings); err != nil {
		return sourceFacts{}, err //nolint:wrapcheck // as above
	}
	if out.tags, err = s.edges.tags.RepositoryTags(ctx, acct, settings); err != nil {
		return sourceFacts{}, err //nolint:wrapcheck // as above
	}
	return out, nil
}

func (f sourceFacts) view(v *api.Stack, stack kernel.ULID) {
	v.PullRequests = requestViews(f.requests[stack])
	v.RepositoryTags = orEmpty(f.tags[stack])
	if host, ok := f.hosts[stack]; ok {
		v.ApiHost = &host
	}
}
