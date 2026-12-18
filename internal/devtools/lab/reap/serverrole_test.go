package reap_test

import (
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/aws"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/reap"
)

// serverRoleARN is workers-identity/aws's server role in the fake account.
const serverRoleARN = "arn:aws:iam::" + awsAccount + ":role/infraweave-workers/" + aws.ServerRole

// serverRole is an aws account whose server role holds inline policies,
// which the role's own two and the runs' share. tagOwner, when set, is an
// owner tag on the role itself, which the tag search then lists as well.
type serverRole struct {
	mu       sync.Mutex
	policies []string
	tagOwner string
	deleted  bool
}

func (s *serverRole) cloud() *cloudFake {
	c := &cloudFake{}
	c.handle = func(args []string) (string, bool) {
		s.mu.Lock()
		defer s.mu.Unlock()
		argv := strings.Join(args, " ")
		value := func(flag string) string {
			if i := slices.Index(args, flag); i >= 0 && i+1 < len(args) {
				return args[i+1]
			}
			return ""
		}
		tags := []map[string]string{}
		if s.tagOwner != "" {
			tags = append(tags, map[string]string{"Key": journal.OwnerLabel, "Value": s.tagOwner})
		}
		answer := func(v any) (string, bool) {
			raw, _ := json.Marshal(v)
			return string(raw), true
		}
		switch {
		case strings.Contains(argv, "resourcegroupstaggingapi get-resources"):
			hits := []any{}
			if s.tagOwner != "" && (strings.Contains(argv, "Values="+s.tagOwner) || !strings.Contains(argv, "Values=")) {
				hits = append(hits, map[string]any{"ResourceARN": serverRoleARN, "Tags": tags})
			}
			return answer(map[string]any{"ResourceTagMappingList": hits})
		case strings.Contains(argv, "iam list-roles"):
			return answer(map[string]any{"Roles": []any{map[string]string{"RoleName": aws.ServerRole, "Arn": serverRoleARN}}})
		case strings.Contains(argv, "iam list-role-tags"):
			return answer(map[string]any{"Tags": tags})
		case strings.Contains(argv, "iam list-open-id-connect-providers"):
			return `{"OpenIDConnectProviderList": []}`, true
		case strings.Contains(argv, "route53 get-hosted-zone"):
			return `{"HostedZone": {"Name": "runs.example.com."}}`, true
		case strings.Contains(argv, "route53 list-resource-record-sets"):
			return `{"ResourceRecordSets": []}`, true
		case value("--role-name") != aws.ServerRole:
			return "", false
		case strings.Contains(argv, "iam list-role-policies"):
			return answer(map[string]any{"PolicyNames": s.policies})
		case strings.Contains(argv, "iam get-role-policy"):
			if !slices.Contains(s.policies, value("--policy-name")) {
				return "An error occurred (NoSuchEntity)", false
			}
			return answer(map[string]any{"PolicyName": value("--policy-name")})
		case strings.Contains(argv, "iam delete-role-policy"):
			s.policies = slices.DeleteFunc(s.policies, func(p string) bool { return p == value("--policy-name") })
			return "{}", true
		case strings.Contains(argv, "iam delete-role "):
			s.deleted = true
			return "{}", true
		}
		return "", false
	}
	return c
}

func (s *serverRole) left() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.policies)
}

// rolePolicies are the server role's own policies, which name no run.
var rolePolicies = []string{"infraweave-integrations", "entra-web-identity"}

// deletedPolicies are the commands c ran that delete a policy or a role.
func deletedPolicies(c *cloudFake) []string {
	var out []string
	for _, ran := range c.commands() {
		if strings.Contains(ran, "iam delete-role") || strings.Contains(ran, "iam detach-role-policy") {
			out = append(out, ran)
		}
	}
	return out
}

// A run whose state is gone left its grants on the server role as an
// inline policy named for its owner, which is the reaper's to delete.
func TestUnitTheReaperDeletesADeadRunsPolicyOnTheServerRole(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner := "iw-lab-0050"
	role := &serverRole{policies: append(slices.Clone(rolePolicies), owner)}
	cloud := role.cloud()
	r := reapWith(t, f, aws.New(provider.CLI{Commands: cloud}, t.TempDir()), "aws", awsIdentifiers())
	o := ownerOf(t, r, owner)
	want := []reap.Resource{{Cloud: "aws", Kind: aws.KindRolePolicy, ID: aws.ServerRole + ":" + owner}}
	if o.Decision != reap.DecisionReaped || !r.Passed || len(o.Deleted) != 1 || o.Deleted[0].Kind != want[0].Kind || o.Deleted[0].ID != want[0].ID {
		t.Errorf("%+v passed=%t; want %v deleted", o, r.Passed, want)
	}
	if left := role.left(); !slices.Equal(left, rolePolicies) {
		t.Errorf("the server role holds %q, want only %q", left, rolePolicies)
	}
	if ran := deletedPolicies(cloud); len(ran) != 1 || !strings.HasSuffix(strings.Fields(ran[0])[5], owner) {
		t.Errorf("the reap deleted %q, want the owner's policy alone", ran)
	}
}

// A run whose workflow run is active keeps its policy on the server role,
// whatever its expiry.
func TestUnitTheReaperLeavesALiveRunsPolicyOnTheServerRole(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner := "iw-lab-0051"
	d := &journal.Deployment{
		Schema: journal.Schema, Owner: owner, HostingEnvironment: "aws", Terraform: "terraform", WorkflowRun: "77", ExpiresAt: pastTTL,
	}
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.Put(t.Context(), runstate.JournalKey(owner), raw); err != nil {
		t.Fatal(err)
	}
	f.gh.set("77", "in_progress")
	role := &serverRole{policies: append(slices.Clone(rolePolicies), owner)}
	cloud := role.cloud()
	r := reapWith(t, f, aws.New(provider.CLI{Commands: cloud}, t.TempDir()), "aws", awsIdentifiers())
	if o := ownerOf(t, r, owner); o.Decision != reap.DecisionSkippedRunActive || len(o.Deleted) != 0 || !r.Passed {
		t.Errorf("%+v passed=%t", o, r.Passed)
	}
	if left := role.left(); !slices.Contains(left, owner) || len(left) != 3 {
		t.Errorf("the server role holds %q, want the live run's policy kept", left)
	}
	if ran := deletedPolicies(cloud); len(ran) != 0 {
		t.Errorf("the reap ran %q", ran)
	}
}

// The server role outlives every run: even carrying a dead run's owner
// tag, which the tag search then lists, it is refused and only that run's
// policy on it is deleted.
func TestUnitTheReaperNeverDeletesTheServerRole(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner := "iw-lab-0052"
	// The role stays, so the readback waits out the bound.
	f.settings.Bound = 500 * time.Millisecond
	role := &serverRole{policies: append(slices.Clone(rolePolicies), owner), tagOwner: owner}
	cloud := role.cloud()
	r := reapWith(t, f, aws.New(provider.CLI{Commands: cloud}, t.TempDir()), "aws", awsIdentifiers())
	o := ownerOf(t, r, owner)
	if o.Decision != reap.DecisionFailed || !strings.Contains(o.Error, "the server role outlives every run") ||
		!slices.ContainsFunc(o.Remaining, func(res reap.Resource) bool { return res.ID == serverRoleARN }) {
		t.Errorf("%+v; want the role refused and remaining", o)
	}
	if role.deleted {
		t.Error("the reap deleted the server role")
	}
	if left := role.left(); !slices.Equal(left, rolePolicies) {
		t.Errorf("the server role holds %q, want the dead run's policy gone and the role's own kept", left)
	}
	for _, ran := range cloud.commands() {
		if strings.Contains(ran, "delete-role ") || strings.Contains(ran, "detach-role-policy") || strings.Contains(ran, "list-attached-role-policies") {
			t.Errorf("the reap ran %q on the server role", ran)
		}
	}
}
