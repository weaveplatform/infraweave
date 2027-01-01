package audit_test

import (
	"io/fs"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/weaveplatform/infraweave/test/repofiles"
)

// shared are the actions several operations record: a full and a partial
// update, one change through two routes, or a single and a batch form.
var shared = []string{
	"account.delete",
	"api_key.update",
	"api_key_role_binding.create",
	"api_key_role_binding.update",
	"aws_integration.create",
	"aws_integration.delete",
	"aws_integration.update",
	"azure_devops_repo_integration.update",
	"azure_integration.update",
	"bitbucket_cloud_integration.update",
	"bitbucket_datacenter_integration.update",
	"context.update",
	"drift_detection_integration.update",
	"github_enterprise_integration.create",
	"github_enterprise_integration.update",
	"gitlab_integration.update",
	"gpg_key.update",
	"identity_provider.create",
	"identity_provider.delete",
	"identity_provider.update",
	"managed_user.update",
	"managed_user_group.update",
	"managed_user_group_integration.update",
	"module.update",
	"named_webhook.update",
	"policy.update",
	"role.update",
	"run.trigger",
	"scheduled_delete.update",
	"scheduled_run.update",
	"scheduled_task.update",
	"security_key.delete",
	"space.update",
	"stack.state_lock_break",
	"stack.update",
	"stack_dependency.create",
	"stack_dependency.update",
	"stack_role_binding.create",
	"stack_role_binding.update",
	"terraform_provider.update",
	"terraform_provider_version.update",
	"user_group_role_binding.create",
	"user_group_role_binding.update",
	"user_role_binding.create",
	"user_role_binding.update",
	"vcs_integration.rotate_webhook_secret",
	"webhook.update",
	"worker_pool.update",
}

type operation struct {
	ID       string `yaml:"operationId"`
	Action   string `yaml:"x-infraweave-audit-action"`        //nolint:tagliatelle // the document's spelling
	Resource string `yaml:"x-infraweave-audit-resource-type"` //nolint:tagliatelle // the document's spelling
	Event    string `yaml:"x-infraweave-audit-event-type"`    //nolint:tagliatelle // the document's spelling
}

// changing are the served specification's operations that aren't a GET.
func changing(t *testing.T) []operation {
	t.Helper()
	b, err := repofiles.Read(t, "api/api.openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths map[string]struct {
			Post   *operation `yaml:"post"`
			Put    *operation `yaml:"put"`
			Patch  *operation `yaml:"patch"`
			Delete *operation `yaml:"delete"`
		} `yaml:"paths"`
	}
	if err := yaml.Unmarshal(b, &spec); err != nil {
		t.Fatal(err)
	}
	var out []operation
	for _, path := range slices.Sorted(maps.Keys(spec.Paths)) {
		p := spec.Paths[path]
		for _, o := range []*operation{p.Post, p.Put, p.Patch, p.Delete} {
			if o != nil {
				out = append(out, *o)
			}
		}
	}
	return out
}

var (
	constant = regexp.MustCompile(`(?m)^\s*(\w+)\s*=\s*"([a-z_]+\.[a-z_]+)"$`)
	use      = regexp.MustCompile(`\baudit\.([A-Z]\w*)`)
	records  = regexp.MustCompile(`\baudit\.|AuditEntry\b`)
	method   = regexp.MustCompile(`(?m)^func \([^)]*\) ([A-Z]\w*)\(`)
	literal  = regexp.MustCompile(`"([a-z_]+\.[a-z_]+)"`)
)

// constants are the action constants file declares, by value.
func constants(t *testing.T, file string) map[string]string {
	t.Helper()
	b, err := repofiles.Read(t, "internal/platform/audit/"+file)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, m := range constant.FindAllStringSubmatch(string(b), -1) {
		out[m[2]] = m[1]
	}
	return out
}

// TestUnitAuditActionsCoverMutations holds every changing operation to an
// audit action, and every action to a place that records it: one without is
// listed in pendingAuditActions, and one with may not be. An operation no
// domain serves answers 501 and records nothing.
func TestUnitAuditActionsCoverMutations(t *testing.T) {
	operations := map[string][]string{}
	for _, o := range changing(t) {
		switch {
		case o.Action == "":
			t.Errorf("operation %s has no x-infraweave-audit-action", o.ID)
		case o.Action == "none":
		case o.Resource == "" || !slices.Contains([]string{"CREATE", "UPDATE", "DELETE", "NONE"}, o.Event):
			t.Errorf("operation %s names the resource type %q and event type %q", o.ID, o.Resource, o.Event)
		default:
			operations[o.Action] = append(operations[o.Action], o.ID)
		}
	}
	for action, ids := range operations {
		if several := len(ids) > 1; several != slices.Contains(shared, action) {
			t.Errorf("%s belongs to %v; listed as shared: %t", action, ids, !several)
		}
	}

	generated, own := constants(t, "actions.gen.go"), constants(t, "event_actions.go")
	for action := range operations {
		if generated[action] == "" {
			t.Errorf("%s has no constant; run make generate", action)
		}
	}
	known := maps.Clone(generated)
	for action, name := range own {
		if generated[action] != "" {
			t.Errorf("%s is an operation's action and an event's", action)
		}
		known[action] = name
	}

	used, served := map[string]bool{}, map[string]bool{}
	err := fs.WalkDir(repofiles.FS(t, "internal"), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") ||
			strings.HasSuffix(path, ".gen.go") || strings.HasPrefix(path, "platform/audit/") {
			return err
		}
		b, err := repofiles.Read(t, "internal/"+path)
		if err != nil {
			return err
		}
		for _, m := range use.FindAllStringSubmatch(string(b), -1) {
			used[m[1]] = true
		}
		for _, m := range method.FindAllStringSubmatch(string(b), -1) {
			served[strings.ToLower(m[1][:1])+m[1][1:]] = true
		}
		// Slack's and Teams's buttons have IDs of the same spelling, in
		// files that record nothing.
		if records.Match(b) {
			for _, m := range literal.FindAllStringSubmatch(string(b), -1) {
				if name := known[m[1]]; name != "" {
					t.Errorf("internal/%s spells %s; use audit.%s", path, m[1], name)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	for action, ids := range operations {
		if slices.ContainsFunc(ids, func(id string) bool { return served[id] }) {
			continue
		}
		if used[known[action]] {
			t.Errorf("%s is recorded and no domain serves %v", action, ids)
		}
		delete(known, action)
	}

	pending := map[string]string{}
	for domain, actions := range pendingAuditActions {
		for _, a := range actions {
			pending[a] = domain
		}
	}
	for action, name := range known {
		switch domain, listed := pending[action]; {
		case used[name] && listed:
			t.Errorf("%s is recorded; take it off %s's list", action, domain)
		case !used[name] && !listed:
			t.Errorf("%s has no recording call and is not listed as pending", action)
		}
		delete(pending, action)
	}
	for action, domain := range pending {
		t.Errorf("%s lists %s, which is no action", domain, action)
	}
}
