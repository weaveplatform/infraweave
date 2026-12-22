package aws_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/providertest"
)

const taggedOwner = "iw-lab-owner"

func tagSearch(arns ...string) providertest.Rule {
	list := make([]map[string]any, 0, len(arns))
	for _, a := range arns {
		list = append(list, map[string]any{"ResourceARN": a})
	}
	return answer("resourcegroupstaggingapi get-resources", map[string]any{"ResourceTagMappingList": list})
}

func owned(t *testing.T, rules ...providertest.Rule) ([]provider.Resource, error) {
	t.Helper()
	p, _ := adapter(t, rules...)
	return p.Owned(t.Context(), ids, taggedOwner)
}

func TestUnitOwnedReadsBackWhatTheTagSearchStillLists(t *testing.T) {
	type answers struct{ gone, live providertest.Rule }
	entries := []struct {
		name    string
		arn     string
		command string
		answers answers
	}{
		{
			"ECS cluster", arn("ecs", "cluster/iwlab-x"), "ecs describe-clusters --clusters " + arn("ecs", "cluster/iwlab-x"),
			answers{
				answer("ecs describe-clusters", map[string]any{"clusters": []any{map[string]string{"status": "INACTIVE"}}}),
				answer("ecs describe-clusters", map[string]any{"clusters": []any{map[string]string{"status": "ACTIVE"}}}),
			},
		},
		{
			"ECS service", arn("ecs", "service/iwlab-x/dex"), "ecs describe-services --cluster iwlab-x --services " + arn("ecs", "service/iwlab-x/dex"),
			answers{
				answer("ecs describe-services", map[string]any{"services": []any{map[string]string{"status": "INACTIVE"}}, "failures": []any{}}),
				answer("ecs describe-services", map[string]any{"services": []any{map[string]string{"status": "ACTIVE"}}, "failures": []any{}}),
			},
		},
		{
			"ECS task definition", arn("ecs", "task-definition/iwlab-idp:1"), "ecs describe-task-definition --task-definition " + arn("ecs", "task-definition/iwlab-idp:1"),
			answers{
				answer("ecs describe-task-definition", map[string]any{"taskDefinition": map[string]string{"status": "INACTIVE"}}),
				answer("ecs describe-task-definition", map[string]any{"taskDefinition": map[string]string{"status": "ACTIVE"}}),
			},
		},
		{
			"KMS key", arn("kms", "key/1234"), "kms describe-key --key-id " + arn("kms", "key/1234"),
			answers{
				answer("kms describe-key", map[string]any{"KeyMetadata": map[string]string{"KeyState": "PendingDeletion"}}),
				answer("kms describe-key", map[string]any{"KeyMetadata": map[string]string{"KeyState": "Enabled"}}),
			},
		},
		{
			"NAT gateway", arn("ec2", "natgateway/nat-1"), "ec2 describe-nat-gateways --nat-gateway-ids nat-1",
			answers{
				answer("ec2 describe-nat-gateways", map[string]any{"NatGateways": []any{map[string]string{"State": "deleted"}}}),
				answer("ec2 describe-nat-gateways", map[string]any{"NatGateways": []any{map[string]string{"State": "available"}}}),
			},
		},
		{
			"VPC endpoint", arn("ec2", "vpc-endpoint/vpce-1"), "ec2 describe-vpc-endpoints --vpc-endpoint-ids vpce-1",
			answers{
				answer("ec2 describe-vpc-endpoints", map[string]any{"VpcEndpoints": []any{map[string]string{"State": "Deleted"}}}),
				answer("ec2 describe-vpc-endpoints", map[string]any{"VpcEndpoints": []any{map[string]string{"State": "Available"}}}),
			},
		},
		{
			"security group rule", arn("ec2", "security-group-rule/sgr-1"), "ec2 describe-security-group-rules --security-group-rule-ids sgr-1",
			answers{
				answer("ec2 describe-security-group-rules", map[string]any{"SecurityGroupRules": []any{}}),
				answer("ec2 describe-security-group-rules", map[string]any{"SecurityGroupRules": []any{map[string]string{"SecurityGroupRuleId": "sgr-1"}}}),
			},
		},
	}
	for _, e := range entries {
		t.Run(e.name, func(t *testing.T) {
			for state, rule := range map[string]providertest.Rule{"gone": e.answers.gone, "live": e.answers.live} {
				p, rec := adapter(t, tagSearch(e.arn), rule)
				got, err := p.Owned(t.Context(), ids, taggedOwner)
				if err != nil || (state == "live") != (len(got) == 1) {
					t.Errorf("Owned with the resource %s = %v, %v", state, got, err)
				}
				if want := "aws " + e.command + " --region eu-west-1 --output json"; !slices.Contains(rec.Commands(), want) {
					t.Errorf("commands = %q, want %q among them", rec.Commands(), want)
				}
			}
		})
	}
	t.Run("a describe that finds nothing", func(t *testing.T) {
		missing := map[string]string{
			arn("ecs", "service/iwlab-x/dex"):         "ClusterNotFoundException",
			arn("ecs", "task-definition/iwlab-idp:1"): "Unable to describe task definition",
			arn("kms", "key/1234"):                    "NotFoundException",
			arn("ec2", "natgateway/nat-1"):            "NatGatewayNotFound",
			arn("ec2", "vpc-endpoint/vpce-1"):         "InvalidVpcEndpointId.NotFound",
			arn("ec2", "security-group-rule/sgr-1"):   "InvalidSecurityGroupRuleId.NotFound",
		}
		for a, marker := range missing {
			got, err := owned(t, tagSearch(a), refuse("describe", "An error occurred ("+marker+")"))
			if err != nil || len(got) != 0 {
				t.Errorf("Owned with %s missing = %v, %v", marker, got, err)
			}
		}
	})
	t.Run("a kind with no readback is kept", func(t *testing.T) {
		got, err := owned(t, tagSearch(arn("ec2", "vpc/vpc-live"), arn("s3", "bucket-without-a-type")))
		if err != nil || len(got) != 2 || got[0].Kind != "ec2:vpc" || got[1].Kind != "s3:bucket" {
			t.Errorf("Owned = %+v, %v", got, err)
		}
	})
	t.Run("a describe refused otherwise", func(t *testing.T) {
		for _, a := range []string{arn("kms", "key/refused"), arn("ecs", "cluster/refused")} {
			got, err := owned(t, tagSearch(a), refuse("describe", "AccessDeniedException"))
			if !errors.Is(err, provider.ErrUnavailable) || got != nil || !strings.Contains(err.Error(), "readback was refused") {
				t.Errorf("Owned with %s refused = %v, %v; want ErrUnavailable", a, got, err)
			}
			if strings.Contains(err.Error(), "210987654321") {
				t.Errorf("the error names the account: %v", err)
			}
		}
	})
}

// The ECS API reference for DescribeTasks says "stopped tasks appear in
// the returned results for at least one hour" and that "If you have tasks
// with tags, and then delete the cluster, the tagged tasks are returned in
// the response", so the tag search lists a platform task that has
// stopped: it is absent once DescribeTasks answers it STOPPED or MISSING.
func TestUnitAnOwnedECSTaskIsAbsentOnceItStops(t *testing.T) {
	task := arn("ecs", "task/iwlab-ebeba3888b/a513ee8f2d304f9b873e9e651ad17c4b")
	described := func(lastStatus string) providertest.Rule {
		return answer("ecs describe-tasks", map[string]any{"tasks": []any{map[string]string{"taskArn": task, "lastStatus": lastStatus}}, "failures": []any{}})
	}
	for name, c := range map[string]struct {
		rule    providertest.Rule
		present bool
	}{
		"STOPPED":                  {described("STOPPED"), false},
		"DELETED":                  {described("DELETED"), false},
		"MISSING":                  {answer("ecs describe-tasks", map[string]any{"tasks": []any{}, "failures": []any{map[string]string{"arn": task, "reason": "MISSING"}}}), false},
		"ClusterNotFoundException": {refuse("ecs describe-tasks", "An error occurred (ClusterNotFoundException) when calling the DescribeTasks operation: Cluster not found."), false},
		"RUNNING":                  {described("RUNNING"), true},
		"DEPROVISIONING":           {described("DEPROVISIONING"), true},
	} {
		t.Run(name, func(t *testing.T) {
			p, rec := adapter(t, tagSearch(task), c.rule)
			got, err := p.Owned(t.Context(), ids, taggedOwner)
			if err != nil || c.present != (len(got) == 1) {
				t.Errorf("Owned with the task answered %s = %v, %v; want present %v", name, got, err, c.present)
			}
			want := "aws ecs describe-tasks --cluster iwlab-ebeba3888b --tasks " + task + " --region eu-west-1 --output json"
			if !slices.Contains(rec.Commands(), want) {
				t.Errorf("commands = %q, want %q among them", rec.Commands(), want)
			}
		})
	}
}

// A refused readback names the cloud's answer, so a cleanup that ends
// unknown says whether the credentials, a permission or the service
// refused it.
func TestUnitARefusedReadbackNamesTheCloudsAnswer(t *testing.T) {
	const expired = "An error occurred (ExpiredTokenException) when calling the AssumeRoleWithWebIdentity operation: Token expired"
	for name, rules := range map[string][]providertest.Rule{
		"the server role's policy": {tagSearch(), refuse("iam get-role-policy", expired)},
		"a listed resource":        {tagSearch(arn("kms", "key/refused")), refuse("kms describe-key", expired)},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := owned(t, rules...)
			if !errors.Is(err, provider.ErrUnavailable) || !strings.Contains(err.Error(), "ExpiredTokenException") {
				t.Errorf("Owned = %v, want ErrUnavailable naming the CLI's ExpiredTokenException", err)
			}
		})
	}
}

func TestUnitOwnedKeepsOnlyWhatServicesStillReport(t *testing.T) {
	listed := []string{
		arn("ecs", "cluster/iwlab-gone"), arn("ecs", "cluster/iwlab-live"), arn("ecs", "task-definition/iwlab-idp:1"),
		arn("ecs", "service/iwlab-gone/infraweave"), arn("ecs", "service/iwlab-live/dex"), arn("kms", "key/pending"),
		arn("kms", "key/missing"), arn("ec2", "natgateway/nat-deleted"), arn("ec2", "vpc-endpoint/vpce-missing"),
		arn("ec2", "security-group-rule/sgr-missing"), arn("ec2", "vpc/vpc-live"), arn("s3", "bucket-without-a-type"),
	}
	status := func(s string) map[string]any { return map[string]any{"status": s} }
	got, err := owned(t, tagSearch(listed...),
		answer("describe-clusters iwlab-gone", map[string]any{"clusters": []any{status("INACTIVE")}}),
		answer("describe-clusters iwlab-live", map[string]any{"clusters": []any{status("ACTIVE")}}),
		answer("describe-services service/iwlab-gone/infraweave", map[string]any{"services": []any{status("INACTIVE")}, "failures": []any{}}),
		answer("describe-services service/iwlab-live/dex", map[string]any{"services": []any{status("ACTIVE")}, "failures": []any{}}),
		answer("describe-task-definition", map[string]any{"taskDefinition": status("INACTIVE")}),
		answer("describe-key key/pending", map[string]any{"KeyMetadata": map[string]string{"KeyState": "PendingDeletion"}}),
		refuse("describe-key key/missing", "An error occurred (NotFoundException) when calling the DescribeKey operation"),
		answer("describe-nat-gateways", map[string]any{"NatGateways": []any{map[string]string{"State": "deleted"}}}),
		refuse("describe-vpc-endpoints", "An error occurred (InvalidVpcEndpointId.NotFound)"),
		refuse("describe-security-group-rules", "An error occurred (InvalidSecurityGroupRuleId.NotFound)"),
	)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(got))
	for _, r := range got {
		ids = append(ids, r.ID)
		if r.Owner != taggedOwner || r.Scope != "eu-west-1" {
			t.Errorf("resource %+v lacks the owner or the region", r)
		}
	}
	want := []string{arn("ecs", "cluster/iwlab-live"), arn("ecs", "service/iwlab-live/dex"), arn("ec2", "vpc/vpc-live"), arn("s3", "bucket-without-a-type")}
	if !slices.Equal(ids, want) {
		t.Errorf("Owned = %q, want %q", ids, want)
	}
}

func TestUnitOwnedReadsTheExpiryAndTheWorkflowRunFromTheTags(t *testing.T) {
	tags := []map[string]string{
		{"Key": "io.infraweave.lab.owner", "Value": taggedOwner},
		{"Key": "io.infraweave.lab.expires-at", "Value": "2026-12-08T12:00:00Z"},
		{"Key": "io.infraweave.lab.workflow-run", "Value": "4242"},
		{"Key": "Name", "Value": "ignored"},
	}
	got, err := owned(t, answer("get-resources", map[string]any{"ResourceTagMappingList": []any{map[string]any{"ResourceARN": arn("ec2", "vpc/vpc-1"), "Tags": tags}}}))
	if err != nil || len(got) != 1 {
		t.Fatalf("Owned = %v, %v", got, err)
	}
	if r := got[0]; r.Kind != "ec2:vpc" || r.ExpiresAt != "2026-12-08T12:00:00Z" || r.WorkflowRun != "4242" || r.Owner != taggedOwner {
		t.Errorf("resource = %+v", r)
	}
}

func TestUnitOwnedPagesTheTagSearch(t *testing.T) {
	page := func(token string, next string, arns ...string) providertest.Rule {
		match := "get-resources"
		if token != "" {
			match += " --starting-token " + token
		}
		list := make([]map[string]string, 0, len(arns))
		for _, a := range arns {
			list = append(list, map[string]string{"ResourceARN": a})
		}
		out := map[string]any{"ResourceTagMappingList": list}
		if next != "" {
			out["NextToken"] = next
		}
		return answer(match, out)
	}
	a, b, c := arn("ec2", "vpc/vpc-a"), arn("ec2", "vpc/vpc-b"), arn("ec2", "vpc/vpc-c")
	// The later page comes first so that the first rule that matches a
	// command is the page that command asks for.
	p, rec := adapter(t, page("tok-2", "", c), page("tok-1", "tok-2", b), page("", "tok-1", a))
	got, err := p.Owned(t.Context(), ids, taggedOwner)
	if err != nil || len(got) != 3 || got[0].ID != a || got[1].ID != b || got[2].ID != c {
		t.Fatalf("Owned = %v, %v; want the three pages in order", got, err)
	}
	if n := len(slices.DeleteFunc(rec.Commands(), func(c string) bool { return !strings.Contains(c, "get-resources") })); n != 3 {
		t.Errorf("the search ran %d commands, want 3: %q", n, rec.Commands())
	}
	first := rec.Commands()[0]
	for _, part := range []string{"--tag-filters Key=io.infraweave.lab.owner,Values=" + taggedOwner, "--max-items 500", "--region eu-west-1"} {
		if !strings.Contains(first, part) {
			t.Errorf("the first page asked %q, want it to hold %q", first, part)
		}
	}
	p, _ = adapter(t, refuse("get-resources --starting-token tok-1", "ThrottlingException"), page("", "tok-1", a))
	if got, err := p.Owned(t.Context(), ids, taggedOwner); !errors.Is(err, provider.ErrUnavailable) || got != nil {
		t.Errorf("Owned with a refused second page = %v, %v; want nil and ErrUnavailable", got, err)
	}
}
