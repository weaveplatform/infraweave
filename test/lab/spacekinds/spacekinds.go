package spacekinds

// Kind is one of the kinds a space's deletion is refused for.
type Kind struct {
	// Guard is what the product's guard calls the kind in the refusal.
	Guard string
	// Collections are the REST collections below /api/v1/ whose members a
	// POST creates and a DELETE of /<collection>/<id> removes.
	Collections []string
	// Lists are the REST collections below /api/v1/ whose GET lists them, or,
	// when Searched, whose /search does.
	Lists    []string
	Searched bool
	// Attaches is whether other kinds are attached to a member, which
	// keeps those from being deleted before it.
	Attaches bool
}

// All are the kinds, those others are attached to first.
var All = []Kind{
	{Guard: "stacks", Collections: []string{"stacks"}, Lists: []string{"stacks"}, Attaches: true},
	{
		Guard:       "modules, modules shared to it or Terraform providers",
		Collections: []string{"modules", "terraform-providers"}, Lists: []string{"modules", "terraform-providers"}, Attaches: true,
	},
	{Guard: "contexts", Collections: []string{"contexts"}, Lists: []string{"contexts"}},
	{Guard: "policies", Collections: []string{"policies"}, Lists: []string{"policies"}},
	{
		Guard:       "AWS or Azure integrations",
		Collections: []string{"aws-integrations", "azure-integrations"}, Lists: []string{"aws-integrations", "azure-integrations"},
	},
	{
		Guard: "VCS integrations",
		Collections: []string{
			"github-enterprise-integrations", "gitlab-integrations", "bitbucket-cloud-integrations",
			"bitbucket-datacenter-integrations", "azure-dev-ops-repo-integrations",
		},
		Lists: []string{"vcs-integrations"},
	},
	{Guard: "webhooks", Collections: []string{"named-webhooks-integrations"}, Lists: []string{"named-webhooks-integrations"}, Searched: true},
	{Guard: "worker pools", Collections: []string{"worker-pools"}, Lists: []string{"worker-pools"}},
}
