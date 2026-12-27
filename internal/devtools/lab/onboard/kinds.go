package onboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/weaveplatform/infraweave/pkg/client/api"
)

// leftoverKind is a kind a gherkin feature scenario creates that keeps its
// space from being deleted: its name in steps and records, the REST
// collection that lists it, and its list, delete and read routes. A list
// is sent as the session's user unless as names a bearer. whole reads a
// member whose list answers only its ID, and is nil for the other kinds.
type leftoverKind struct {
	name, collection string
	list             func(ctx context.Context, b *browser, cursor *string, as ...api.RequestEditorFn) (*http.Response, error)
	del, read        func(ctx context.Context, b *browser, item named) (*http.Response, error)
	whole            func(ctx context.Context, b *browser, id string, as ...api.RequestEditorFn) (*http.Response, error)
}

// workerPools is the collection of the one kind that also belongs in the
// run space: the run's own pools are attached there until their
// hosting's teardown.
const workerPools = "worker-pools"

// leftoverKinds are in the order offboarding deletes them. Stacks go
// first: a stack's deletion also deletes its AWS and Azure attachments
// and its Google Cloud integration with that integration's service
// account, which belongs to the stack and has no name or list of its own,
// so no integration is attached when its own deletion comes. Modules
// follow, which attach the same kinds. The platform refuses to delete a
// context, a policy, an integration or a worker pool that a stack or a
// module uses, so those come after both, and before the run space, which
// refuses its deletion while it holds one.
var leftoverKinds = []leftoverKind{
	{
		name: "stack", collection: "stacks",
		list: func(ctx context.Context, b *browser, cursor *string, as ...api.RequestEditorFn) (*http.Response, error) {
			return b.api.Stacks(ctx, &api.StacksParams{Cursor: cursor}, as...)
		},
		del: func(ctx context.Context, b *browser, item named) (*http.Response, error) {
			return b.api.StackDelete(ctx, item.ID, nil)
		},
		read: func(ctx context.Context, b *browser, item named) (*http.Response, error) {
			return b.api.Stack(ctx, item.ID)
		},
	},
	{
		name: "module", collection: "modules",
		list: func(ctx context.Context, b *browser, cursor *string, as ...api.RequestEditorFn) (*http.Response, error) {
			return b.api.Modules(ctx, &api.ModulesParams{Cursor: cursor}, as...)
		},
		del: func(ctx context.Context, b *browser, item named) (*http.Response, error) {
			return b.api.ModuleDelete(ctx, item.ID, nil)
		},
		read: func(ctx context.Context, b *browser, item named) (*http.Response, error) {
			return b.api.Module(ctx, item.ID)
		},
	},
	{
		name: "terraform provider", collection: "terraform-providers",
		list: func(ctx context.Context, b *browser, cursor *string, as ...api.RequestEditorFn) (*http.Response, error) {
			return b.api.TerraformProviders(ctx, &api.TerraformProvidersParams{Cursor: cursor}, as...)
		},
		del: func(ctx context.Context, b *browser, item named) (*http.Response, error) {
			return b.api.TerraformProviderDelete(ctx, item.ID, nil)
		},
		read: func(ctx context.Context, b *browser, item named) (*http.Response, error) {
			return b.api.TerraformProvider(ctx, item.ID)
		},
	},
	{
		name: "context", collection: "contexts",
		list: func(ctx context.Context, b *browser, cursor *string, as ...api.RequestEditorFn) (*http.Response, error) {
			return b.api.Contexts(ctx, &api.ContextsParams{Cursor: cursor}, as...)
		},
		del: func(ctx context.Context, b *browser, item named) (*http.Response, error) {
			return b.api.ContextDelete(ctx, item.ID, nil)
		},
		read: func(ctx context.Context, b *browser, item named) (*http.Response, error) {
			return b.api.Context(ctx, item.ID)
		},
	},
	{
		name: "policy", collection: "policies",
		list: func(ctx context.Context, b *browser, cursor *string, as ...api.RequestEditorFn) (*http.Response, error) {
			return b.api.Policies(ctx, &api.PoliciesParams{Cursor: cursor}, as...)
		},
		del: func(ctx context.Context, b *browser, item named) (*http.Response, error) {
			return b.api.PolicyDelete(ctx, item.ID, nil)
		},
		read: func(ctx context.Context, b *browser, item named) (*http.Response, error) {
			return b.api.Policy(ctx, item.ID)
		},
	},
	{
		name: "azure integration", collection: "azure-integrations",
		list: func(ctx context.Context, b *browser, cursor *string, as ...api.RequestEditorFn) (*http.Response, error) {
			return b.api.AzureIntegrations(ctx, &api.AzureIntegrationsParams{Cursor: cursor}, as...)
		},
		del: func(ctx context.Context, b *browser, item named) (*http.Response, error) {
			return b.api.AzureIntegrationDelete(ctx, item.ID, nil)
		},
		read: func(ctx context.Context, b *browser, item named) (*http.Response, error) {
			return b.api.AzureIntegration(ctx, item.ID)
		},
	},
	{
		name: "aws integration", collection: "aws-integrations",
		list: func(ctx context.Context, b *browser, cursor *string, as ...api.RequestEditorFn) (*http.Response, error) {
			return b.api.AwsIntegrations(ctx, &api.AwsIntegrationsParams{Cursor: cursor}, as...)
		},
		del: func(ctx context.Context, b *browser, item named) (*http.Response, error) {
			return b.api.AwsIntegrationDelete(ctx, item.ID, nil)
		},
		read: func(ctx context.Context, b *browser, item named) (*http.Response, error) {
			return b.api.AwsIntegration(ctx, item.ID)
		},
	},
	{
		name: "vcs integration", collection: "vcs-integrations",
		list: func(ctx context.Context, b *browser, cursor *string, as ...api.RequestEditorFn) (*http.Response, error) {
			return b.api.VcsIntegrations(ctx, &api.VcsIntegrationsParams{Cursor: cursor}, as...)
		},
		del: deleteVCSIntegration,
		read: func(ctx context.Context, b *browser, item named) (*http.Response, error) {
			return b.api.VcsIntegration(ctx, item.ID, &api.VcsIntegrationParams{Provider: item.Provider})
		},
	},
	{
		name: "webhook", collection: "named-webhooks-integrations",
		list: func(ctx context.Context, b *browser, cursor *string, as ...api.RequestEditorFn) (*http.Response, error) {
			return b.api.SearchNamedWebhooksIntegrations(ctx, api.SearchInput{After: cursor}, as...)
		},
		del: func(ctx context.Context, b *browser, item named) (*http.Response, error) {
			return b.api.NamedWebhooksIntegrationDelete(ctx, item.ID, nil)
		},
		read: func(ctx context.Context, b *browser, item named) (*http.Response, error) {
			return b.api.NamedWebhooksIntegration(ctx, item.ID)
		},
		whole: func(ctx context.Context, b *browser, id string, as ...api.RequestEditorFn) (*http.Response, error) {
			return b.api.NamedWebhooksIntegration(ctx, id, as...)
		},
	},
	{
		name: "worker pool", collection: "worker-pools",
		list: func(ctx context.Context, b *browser, cursor *string, as ...api.RequestEditorFn) (*http.Response, error) {
			return b.api.WorkerPools(ctx, &api.WorkerPoolsParams{Cursor: cursor}, as...)
		},
		del: func(ctx context.Context, b *browser, item named) (*http.Response, error) {
			return b.api.WorkerPoolDelete(ctx, item.ID, nil)
		},
		read: func(ctx context.Context, b *browser, item named) (*http.Response, error) {
			return b.api.WorkerPool(ctx, item.ID)
		},
	},
}

// errProvider is a VCS integration of a provider with no delete route
// here, which would otherwise stay and refuse the run space's deletion.
var errProvider = errors.New("a vcs integration's provider has no delete route")

// deleteVCSIntegration deletes item through its provider's own route: the
// API lists every provider's integrations together and deletes each apart.
func deleteVCSIntegration(ctx context.Context, b *browser, item named) (*http.Response, error) {
	switch item.Provider {
	case api.VCSProviderGITHUB, api.VCSProviderGITHUBENTERPRISE:
		return b.api.GithubEnterpriseIntegrationDelete(ctx, item.ID, nil) //nolint:wrapcheck // remove names the step
	case api.VCSProviderGITLAB:
		return b.api.GitlabIntegrationDelete(ctx, item.ID, nil) //nolint:wrapcheck // remove names the step
	case api.VCSProviderBITBUCKETCLOUD:
		return b.api.BitbucketCloudIntegrationDelete(ctx, item.ID, nil) //nolint:wrapcheck // remove names the step
	case api.VCSProviderBITBUCKETDATACENTER:
		return b.api.BitbucketDatacenterIntegrationDelete(ctx, item.ID, nil) //nolint:wrapcheck // remove names the step
	case api.VCSProviderAZUREDEVOPS:
		return b.api.AzureDevOpsRepoIntegrationDelete(ctx, item.ID, nil) //nolint:wrapcheck // remove names the step
	default:
		return nil, fmt.Errorf("%w: %s", errProvider, item.Provider)
	}
}

// named is the part of a listed member offboarding and the leftover check
// read. A Terraform provider has no name, so its ID, which is its type,
// stands for it. Provider is a VCS integration's.
type named struct {
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	Space    spaceID         `json:"space"`
	Provider api.VCSProvider `json:"provider"`
}

// called is the name a record gives the member.
func (n named) called() string {
	if n.Name == "" {
		return n.ID
	}
	return n.Name
}

// spaceID is the ID of a member's space, which most kinds give as a string
// and a VCS integration as an object.
type spaceID string

func (s *spaceID) UnmarshalJSON(raw []byte) error {
	var ref struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(raw, &ref) == nil {
		*s = spaceID(ref.ID)
		return nil
	}
	return json.Unmarshal(raw, (*string)(s)) //nolint:wrapcheck // the page's decoding names the step
}

// spaceTree is an account's spaces and the run space among them, empty in
// an account without one.
type spaceTree struct {
	spaces   []api.Space
	parent   map[string]string
	runSpace string
}

func newSpaceTree(spaces []api.Space, runSpace string) spaceTree {
	t := spaceTree{spaces: spaces, parent: map[string]string{}, runSpace: runSpace}
	for _, s := range spaces {
		if s.ParentSpace != nil {
			t.parent[s.Id] = *s.ParentSpace
		}
	}
	return t
}

// inRunSpace reports whether space is the run space or below it.
func (t spaceTree) inRunSpace(space string) bool {
	return t.runSpace != "" && (space == t.runSpace || below(t.parent, space, t.runSpace))
}

// holds reports whether item, a member of k, is one a gherkin feature
// scenario left in the run space or below it: every one is, whatever its
// name, since a scenario may name what it creates without its prefix and
// each refuses the space's deletion alike, but a worker pool must carry a
// scenario's name.
func (t spaceTree) holds(k leftoverKind, item named) bool {
	return t.inRunSpace(string(item.Space)) && (k.collection != workerPools || scenarios(item.called()))
}

// left are the spaces under the run space, a space's children before it,
// and each other space a gherkin feature scenario named.
func (t spaceTree) left() []api.Space {
	left := slices.DeleteFunc(slices.Clone(t.spaces), func(s api.Space) bool {
		return s.Id == t.runSpace || !scenarios(s.Name) && !t.inRunSpace(s.Id)
	})
	slices.SortStableFunc(left, func(a, b api.Space) int { return t.depth(b.Id) - t.depth(a.Id) })
	return left
}

// depth is how many spaces are above id; a cycle, which no platform
// answers, ends the count.
func (t spaceTree) depth(id string) int {
	for n := range len(t.parent) {
		p, ok := t.parent[id]
		if !ok {
			return n
		}
		id = p
	}
	return len(t.parent)
}
