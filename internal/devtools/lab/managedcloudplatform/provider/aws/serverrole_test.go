package aws_test

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/aws"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// serverRoleResource is the one resource the reaper role's statement on
// the server role names, as main.tf writes it.
const serverRoleResource = "var.server_role_arn"

// policyID is the inventory ID of owner's policy on the server role.
func policyID(owner string) string { return aws.ServerRole + ":" + owner }

func TestUnitServerRoleIsTheWorkerRolesServerRole(t *testing.T) {
	raw, err := repofiles.Read(t, workerVars)
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`variable "name_prefix" \{[^}]*?default\s*=\s*"([^"]+)"`).FindSubmatch(raw)
	if m == nil || string(m[1])+"server" != aws.ServerRole {
		t.Errorf("workers-identity/aws's name_prefix default = %q, want the prefix of %q", m, aws.ServerRole)
	}
}

func TestUnitDeleteRemovesOnlyItsOwnersPolicyOnTheServerRole(t *testing.T) {
	p, rec := reaper(t, answer("iam delete-role-policy", map[string]any{}))
	r := provider.Resource{Kind: aws.KindRolePolicy, ID: policyID(reapOwner), Scope: "global", Owner: reapOwner}
	if err := p.Delete(t.Context(), labIDs, r); err != nil {
		t.Fatal(err)
	}
	if want := []string{cmd("iam delete-role-policy --role-name iw-workers-server --policy-name " + reapOwner)}; !slices.Equal(rec.Commands(), want) {
		t.Errorf("Delete ran %q, want %q", rec.Commands(), want)
	}
	for name, r := range map[string]provider.Resource{
		"another owner's policy":     {Kind: aws.KindRolePolicy, ID: policyID("iw-lab-fedcba9876543210"), Scope: "global", Owner: reapOwner},
		"a policy on another role":   {Kind: aws.KindRolePolicy, ID: "iw-workers-other:" + reapOwner, Scope: "global", Owner: reapOwner},
		"the role's own policy":      {Kind: aws.KindRolePolicy, ID: aws.ServerRole + ":infraweave-integrations", Scope: "global", Owner: reapOwner},
		"a policy without a role":    {Kind: aws.KindRolePolicy, ID: reapOwner, Scope: "global", Owner: reapOwner},
		"a policy named by its ARN":  {Kind: aws.KindRolePolicy, ID: "arn:aws:iam::210987654321:role/infraweave-workers/iw-workers-server", Scope: "global", Owner: reapOwner},
		"the server role":            {Kind: "iam:role", ID: "arn:aws:iam::210987654321:role/infraweave-workers/iw-workers-server", Scope: "global", Owner: reapOwner},
		"the server role off a path": {Kind: "iam:role", ID: "arn:aws:iam::210987654321:role/iw-workers-server", Scope: "global", Owner: reapOwner},
	} {
		p, rec := reaper(t, deletes(t)...)
		if err := p.Delete(t.Context(), labIDs, r); !errors.Is(err, aws.ErrRefused) || len(rec.Commands()) != 0 {
			t.Errorf("%s: Delete = %v after %q, want ErrRefused and no command", name, err, rec.Commands())
		}
	}
}

func TestUnitPresentReadsAServerRolePolicyBack(t *testing.T) {
	p, _ := reaper(t)
	if got := p.UnlabelledKinds(); !slices.Equal(got, []string{aws.KindRolePolicy}) {
		t.Errorf("UnlabelledKinds = %q", got)
	}
	r := provider.Resource{Kind: aws.KindRolePolicy, ID: policyID(reapOwner), Scope: "global", Owner: reapOwner}
	for name, c := range map[string]struct {
		rule        string
		present     bool
		unavailable bool
	}{
		"present":     {rule: `{"PolicyName": "x"}`, present: true},
		"absent":      {rule: "NoSuchEntity"},
		"unreadable":  {rule: "AccessDenied", unavailable: true},
		"a malformed": {rule: "{", unavailable: true},
	} {
		rule := answer("iam get-role-policy --role-name iw-workers-server --policy-name "+reapOwner, nil)
		switch {
		case strings.HasPrefix(c.rule, "{"):
			rule.Stdout = c.rule
		default:
			rule = refuse("iam get-role-policy", "An error occurred ("+c.rule+")")
		}
		p, _ := reaper(t, rule)
		got, err := p.Present(t.Context(), labIDs, r)
		if got != c.present || errors.Is(err, provider.ErrUnavailable) != c.unavailable {
			t.Errorf("%s: Present = %t, %v", name, got, err)
		}
	}
	other := provider.Resource{Kind: aws.KindRolePolicy, ID: "iw-workers-other:" + reapOwner, Scope: "global", Owner: reapOwner}
	if got, err := p.Present(t.Context(), labIDs, other); !got || err != nil {
		t.Errorf("a policy on another role: Present = %t, %v; want present", got, err)
	}
}

// The reaper role reaches the server role in one statement, which lists
// and deletes its inline policies and nothing else.
func TestUnitTheReaperRoleTouchesTheServerRoleOnlyThroughItsPolicies(t *testing.T) {
	var found bool
	for _, s := range reaperStatements(t) {
		if !slices.Contains(s.resources, serverRoleResource) {
			continue
		}
		found = true
		want := []string{"iam:ListRolePolicies", "iam:DeleteRolePolicy"}
		if s.effect != "Allow" || !slices.Equal(s.resources, []string{serverRoleResource}) || !slices.Equal(s.actions, want) {
			t.Errorf("statement %s: %s %q on %q, want Allow %q on the server role alone", s.sid, s.effect, s.actions, s.resources, want)
		}
	}
	if !found {
		t.Error("no statement names the server role")
	}
}

func TestUnitOwnedListsTheOwnersPolicyOnTheServerRole(t *testing.T) {
	policy := answer("iam get-role-policy --role-name iw-workers-server --policy-name "+taggedOwner, map[string]string{"PolicyName": taggedOwner})
	got, err := owned(t, tagSearch(), policy)
	want := []provider.Resource{{Kind: aws.KindRolePolicy, ID: policyID(taggedOwner), Scope: "global", Owner: taggedOwner}}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("Owned = %+v, %v; want %+v", got, err, want)
	}
	if got, err := owned(t, tagSearch(), refuse("iam get-role-policy", "AccessDenied")); !errors.Is(err, provider.ErrUnavailable) || got != nil {
		t.Errorf("Owned with the policy unreadable = %v, %v; want nil and ErrUnavailable", got, err)
	}
	p, rec := adapter(t, tagSearch())
	if got, err := p.Owned(t.Context(), ids, "someone"); err != nil || len(got) != 0 {
		t.Errorf("Owned of a name no run takes = %v, %v", got, err)
	}
	if slices.ContainsFunc(rec.Commands(), func(c string) bool { return strings.Contains(c, "get-role-policy") }) {
		t.Errorf("Owned of a name no run takes read the server role: %q", rec.Commands())
	}
}
