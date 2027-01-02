package aws_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/aws"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/providertest"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

const (
	reaperdata = testdata + "reaper/"
	reaperRole = "test/terraform/cloud/reaper-identity/aws/main.tf"
	workerVars = "test/terraform/cloud/workers-identity/aws/variables.tf"
	zoneID     = "Z0123456789ABC"
	reapOwner  = "iw-lab-0123456789abcdef"
)

var labIDs = provider.Identifiers{aws.AccountKey: "210987654321", aws.RegionKey: "eu-west-1", aws.ZoneKey: zoneID}

// cmd is a command line as the recorded runner keeps it.
func cmd(args string) string { return "aws " + args + " --region eu-west-1 --output json" }

// parseRules reads a recorded answers file.
func parseRules(t *testing.T, raw string) []providertest.Rule {
	t.Helper()
	var out []providertest.Rule
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// short is the owner's short ID, the label a record's name carries.
func short(owner string) string { return journal.ShortID(owner) }

// deletes are the recorded answers of every command Delete issues, with
// the owner's short ID in the record the zone lists.
func deletes(t *testing.T) []providertest.Rule {
	t.Helper()
	raw, err := repofiles.Read(t, reaperdata+"deletes.json")
	if err != nil {
		t.Fatal(err)
	}
	return parseRules(t, strings.ReplaceAll(string(raw), "@SHORT@", short(reapOwner)))
}

// scripted is a runner whose answers depend on what it was asked before:
// next returns the rules for one command, and the recorded runner answers.
type scripted struct {
	rec  *providertest.Recorded
	next func(spec command.Spec) []providertest.Rule
}

func (s *scripted) Start(spec command.Spec) (command.Process, error) {
	s.rec.Set(s.next(spec)...)
	return s.rec.Start(spec)
}

func scriptedAdapter(t *testing.T, next func(spec command.Spec) []providertest.Rule) (*aws.Provider, *providertest.Recorded) {
	t.Helper()
	rec := providertest.NewRecorded(t)
	p := aws.New(provider.CLI{Commands: &scripted{rec: rec, next: next}}, t.TempDir())
	p.SetPollInterval(time.Millisecond)
	return p, rec
}

func reaper(t *testing.T, rules ...providertest.Rule) (*aws.Provider, *providertest.Recorded) {
	t.Helper()
	p, rec := adapter(t, rules...)
	p.SetPollInterval(time.Millisecond)
	return p, rec
}

func owned1(kind, id string) provider.Resource {
	return provider.Resource{Kind: kind, ID: id, Scope: "eu-west-1", Owner: reapOwner}
}

func tagged(arn, owner string) map[string]any {
	tags := []map[string]string{{"Key": journal.OwnerLabel, "Value": owner}}
	return map[string]any{"ResourceARN": arn, "Tags": tags}
}

func TestUnitLabResourcesListsEveryOwnerAndPages(t *testing.T) {
	other := "iw-lab-fedcba9876543210"
	cluster := arn("ecs", "cluster/iwlab-a")
	first := tagged(cluster, reapOwner)
	first["Tags"] = append(first["Tags"].([]map[string]string),
		map[string]string{"Key": "io.infraweave.lab.expires-at", "Value": "2026-12-08T12:00:00Z"},
		map[string]string{"Key": "io.infraweave.lab.workflow-run", "Value": "4242"})
	p, rec := reaper(t,
		answer("get-resources --tag-filters Key=io.infraweave.lab.owner --max-items 500 --starting-token tok1", map[string]any{
			"ResourceTagMappingList": []any{tagged(arn("ec2", "vpc/vpc-2"), other), tagged(arn("ec2", "subnet/subnet-3"), "")},
		}),
		answer("get-resources --tag-filters Key=io.infraweave.lab.owner --max-items 500", map[string]any{
			"ResourceTagMappingList": []any{first, tagged(arn("kms", "key/1234"), other)}, "NextToken": "tok1",
		}),
		answer("ecs describe-clusters", map[string]any{"clusters": []any{map[string]string{"status": "ACTIVE"}}}),
		answer("kms describe-key", map[string]any{"KeyMetadata": map[string]string{"KeyState": "Enabled"}}),
		answer("iam list-roles --path-prefix /infraweave-workers/", map[string]any{"Roles": []any{
			map[string]string{"RoleName": "iwlab-task", "Arn": "arn:aws:iam::210987654321:role/infraweave-workers/iwlab-task"},
			map[string]string{"RoleName": "iwlab-untagged", "Arn": "arn:aws:iam::210987654321:role/infraweave-workers/iwlab-untagged"},
			map[string]string{"RoleName": "iwlab-vanished", "Arn": "arn:aws:iam::210987654321:role/infraweave-workers/iwlab-vanished"},
		}}),
		answer("iam list-role-tags --role-name iwlab-task", map[string]any{"Tags": []map[string]string{{"Key": journal.OwnerLabel, "Value": reapOwner}}}),
		answer("iam list-role-tags --role-name iwlab-untagged", map[string]any{"Tags": []map[string]string{{"Key": "team", "Value": "builds"}}}),
		refuse("iam list-role-tags --role-name iwlab-vanished", "An error occurred (NoSuchEntity)"),
		answer("iam list-open-id-connect-providers", map[string]any{"OpenIDConnectProviderList": []any{
			map[string]string{"Arn": "arn:aws:iam::210987654321:oidc-provider/fed.zone.example.com"},
			map[string]string{"Arn": "arn:aws:iam::210987654321:oidc-provider/token.actions.githubusercontent.com"},
			map[string]string{"Arn": "arn:aws:iam::210987654321:oidc-provider/vanished.example.com"},
		}}),
		answer("iam list-open-id-connect-provider-tags --open-id-connect-provider-arn arn:aws:iam::210987654321:oidc-provider/fed.zone.example.com",
			map[string]any{"Tags": []map[string]string{{"Key": journal.OwnerLabel, "Value": other}}}),
		answer("iam list-open-id-connect-provider-tags --open-id-connect-provider-arn arn:aws:iam::210987654321:oidc-provider/token.actions", map[string]any{"Tags": []any{}}),
		refuse("iam list-open-id-connect-provider-tags --open-id-connect-provider-arn arn:aws:iam::210987654321:oidc-provider/vanished", "An error occurred (NoSuchEntity)"),
		answer("iam list-role-policies --role-name iw-workers-server", map[string]any{"PolicyNames": []string{
			"infraweave-integrations", "entra-web-identity", reapOwner, "iw-lab-", "iw-lab-UPPER", "server",
		}}),
	)
	got, err := p.LabResources(t.Context(), labIDs)
	if err != nil {
		t.Fatalf("LabResources = %v", err)
	}
	want := []provider.Resource{
		{Kind: "ecs:cluster", ID: cluster, Scope: "eu-west-1", Owner: reapOwner, ExpiresAt: "2026-12-08T12:00:00Z", WorkflowRun: "4242"},
		{Kind: "kms:key", ID: arn("kms", "key/1234"), Scope: "eu-west-1", Owner: other},
		{Kind: "ec2:vpc", ID: arn("ec2", "vpc/vpc-2"), Scope: "eu-west-1", Owner: other},
		{Kind: "iam:role", ID: "arn:aws:iam::210987654321:role/infraweave-workers/iwlab-task", Scope: "global", Owner: reapOwner},
		{Kind: "iam:oidc-provider", ID: "arn:aws:iam::210987654321:oidc-provider/fed.zone.example.com", Scope: "global", Owner: other},
		{Kind: aws.KindRolePolicy, ID: aws.ServerRole + ":" + reapOwner, Scope: "global", Owner: reapOwner},
	}
	if !slices.Equal(got, want) {
		t.Errorf("LabResources = %+v\nwant %+v", got, want)
	}
	if first := rec.Commands()[0]; first != cmd("resourcegroupstaggingapi get-resources --tag-filters Key=io.infraweave.lab.owner --max-items 500") {
		t.Errorf("the owner search = %q, want a tag filter with no values", first)
	}
}

func TestUnitLabResourcesDropsWhatTheServiceSaysIsGone(t *testing.T) {
	gone, live := arn("ecs", "cluster/iwlab-gone"), arn("ecs", "cluster/iwlab-live")
	p, _ := reaper(t,
		answer("get-resources", map[string]any{"ResourceTagMappingList": []any{tagged(gone, reapOwner), tagged(live, reapOwner)}}),
		answer("ecs describe-clusters --clusters "+gone, map[string]any{"clusters": []any{map[string]string{"status": "INACTIVE"}}}),
		answer("ecs describe-clusters --clusters "+live, map[string]any{"clusters": []any{map[string]string{"status": "ACTIVE"}}}),
		answer("iam list-roles", map[string]any{"Roles": []any{}}),
		answer("iam list-open-id-connect-providers", map[string]any{"OpenIDConnectProviderList": []any{}}),
		refuse("iam list-role-policies --role-name iw-workers-server", "An error occurred (NoSuchEntity)"),
	)
	got, err := p.LabResources(t.Context(), labIDs)
	if err != nil || len(got) != 1 || got[0].ID != live {
		t.Errorf("LabResources = %+v, %v; want only the live cluster", got, err)
	}
}

func TestUnitLabResourcesReportsWhatItCannotRead(t *testing.T) {
	cluster := arn("ecs", "cluster/iwlab-a")
	search := answer("get-resources", map[string]any{"ResourceTagMappingList": []any{tagged(cluster, reapOwner)}})
	describe := answer("ecs describe-clusters", map[string]any{"clusters": []any{map[string]string{"status": "ACTIVE"}}})
	roles := answer("iam list-roles", map[string]any{"Roles": []any{map[string]string{"RoleName": "iwlab-task", "Arn": "arn:aws:iam::210987654321:role/x"}}})
	noRoles := answer("iam list-roles", map[string]any{"Roles": []any{}})
	noProviders := answer("iam list-open-id-connect-providers", map[string]any{"OpenIDConnectProviderList": []any{}})
	providers := answer(
		"iam list-open-id-connect-providers",
		map[string]any{"OpenIDConnectProviderList": []any{map[string]string{"Arn": "arn:aws:iam::210987654321:oidc-provider/x"}}},
	)
	tests := []struct {
		name  string
		rules []providertest.Rule
	}{
		{"the tag search is refused", []providertest.Rule{refuse("get-resources", "AccessDenied")}},
		{
			"a repeated page token",
			[]providertest.Rule{answer("get-resources", map[string]any{"NextToken": "same"}), answer("get-resources --starting-token same", map[string]any{"NextToken": "same"})},
		},
		{"a readback is refused", []providertest.Rule{search, refuse("ecs describe-clusters", "AccessDenied")}},
		{"the role listing is refused", []providertest.Rule{search, describe, refuse("iam list-roles", "AccessDenied")}},
		{"a role's tags are refused", []providertest.Rule{search, describe, roles, refuse("iam list-role-tags", "AccessDenied")}},
		{"the provider listing is refused", []providertest.Rule{search, describe, noRoles, refuse("iam list-open-id-connect-providers", "AccessDenied")}},
		{"a provider's tags are refused", []providertest.Rule{search, describe, noRoles, providers, refuse("iam list-open-id-connect-provider-tags", "AccessDenied")}},
		{"the server role's policies are refused", []providertest.Rule{search, describe, noRoles, noProviders, refuse("iam list-role-policies", "AccessDenied")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, _ := reaper(t, tt.rules...)
			got, err := p.LabResources(t.Context(), labIDs)
			if !errors.Is(err, provider.ErrUnavailable) || got != nil {
				t.Errorf("LabResources = %v, %v; want nil and ErrUnavailable", got, err)
			}
		})
	}
}

func TestUnitDeletionOrderIsTheFixedOrderOfEveryKind(t *testing.T) {
	p, _ := reaper(t)
	want := []string{
		"eks:cluster", "ecs:service", "ecs:cluster", "ecs:task-definition",
		"elasticloadbalancing:listener-rule", "elasticloadbalancing:listener", "elasticloadbalancing:loadbalancer", "elasticloadbalancing:targetgroup",
		"rds:db", "rds:subgrp", "rds:pg",
		"ec2:vpc-endpoint", "ec2:natgateway", "ec2:elastic-ip", "ec2:network-interface", "ec2:security-group", "ec2:subnet", "ec2:route-table", "ec2:internet-gateway", "ec2:vpc",
		"secretsmanager:secret", "logs:log-group", "acm:certificate", "kms:key", "s3:bucket", "iam:role-policy", "iam:role", "route53:record",
		"iam:oidc-provider", "ssm:parameter",
	}
	got := p.DeletionOrder()
	if !slices.Equal(got, want) {
		t.Errorf("DeletionOrder = %q, want %q", got, want)
	}
	got[0] = "changed"
	if p.DeletionOrder()[0] != "eks:cluster" {
		t.Error("DeletionOrder shares its slice")
	}
	actions := aws.RemoverActions()
	if len(actions) != len(want) {
		t.Errorf("%d kinds are deletable, the order holds %d", len(actions), len(want))
	}
	for _, kind := range want {
		if len(actions[kind]) == 0 {
			t.Errorf("%s declares no IAM action", kind)
		}
	}
}

func TestUnitDeleteRunsEachKindsCommands(t *testing.T) {
	record := zoneID + "/" + short(reapOwner) + ".zone.example.com/A"
	change := `{"ChangeBatch":{"Changes":[{"Action":"DELETE","ResourceRecordSet":{"Name":"` + short(
		reapOwner,
	) + `.zone.example.com.","Type":"A","TTL":60,"ResourceRecords":[{"Value":"192.0.2.1"}]}}]},"HostedZoneId":"` + zoneID + `"}`
	tests := []struct {
		kind, id string
		want     []string
	}{
		{"eks:cluster", arn("eks", "cluster/iwlab-x"), []string{"eks delete-cluster --name iwlab-x", "eks describe-cluster --name iwlab-x"}},
		{"ecs:service", arn("ecs", "service/iwlab-x/dex"), []string{
			"ecs update-service --cluster iwlab-x --service dex --desired-count 0", "ecs delete-service --cluster iwlab-x --service dex --force",
		}},
		{"ecs:cluster", arn("ecs", "cluster/iwlab-x"), []string{"ecs delete-cluster --cluster " + arn("ecs", "cluster/iwlab-x")}},
		{
			"ecs:task-definition",
			arn("ecs", "task-definition/iwlab-idp:1"),
			[]string{"ecs deregister-task-definition --task-definition " + arn("ecs", "task-definition/iwlab-idp:1")},
		},
		{
			"elasticloadbalancing:listener-rule",
			arn("elasticloadbalancing", "listener-rule/app/iwlab/1/2/3"),
			[]string{"elbv2 delete-rule --rule-arn " + arn("elasticloadbalancing", "listener-rule/app/iwlab/1/2/3")},
		},
		{
			"elasticloadbalancing:listener",
			arn("elasticloadbalancing", "listener/app/iwlab/1/2"),
			[]string{"elbv2 delete-listener --listener-arn " + arn("elasticloadbalancing", "listener/app/iwlab/1/2")},
		},
		{
			"elasticloadbalancing:loadbalancer",
			arn("elasticloadbalancing", "loadbalancer/app/iwlab/1"),
			[]string{"elbv2 delete-load-balancer --load-balancer-arn " + arn("elasticloadbalancing", "loadbalancer/app/iwlab/1")},
		},
		{
			"elasticloadbalancing:targetgroup",
			arn("elasticloadbalancing", "targetgroup/iwlab/1"),
			[]string{"elbv2 delete-target-group --target-group-arn " + arn("elasticloadbalancing", "targetgroup/iwlab/1")},
		},
		{"rds:db", arn("rds", "db:iwlab-db"), []string{
			"rds modify-db-instance --db-instance-identifier iwlab-db --no-deletion-protection --apply-immediately",
			"rds delete-db-instance --db-instance-identifier iwlab-db --skip-final-snapshot --delete-automated-backups",
			"rds describe-db-instances --db-instance-identifier iwlab-db",
		}},
		{"rds:subgrp", arn("rds", "subgrp:iwlab-sg"), []string{"rds delete-db-subnet-group --db-subnet-group-name iwlab-sg"}},
		{"rds:pg", arn("rds", "pg:iwlab-pg"), []string{"rds delete-db-parameter-group --db-parameter-group-name iwlab-pg"}},
		{"ec2:vpc-endpoint", arn("ec2", "vpc-endpoint/vpce-1"), []string{"ec2 delete-vpc-endpoints --vpc-endpoint-ids vpce-1"}},
		{"ec2:natgateway", "nat-1", []string{"ec2 delete-nat-gateway --nat-gateway-id nat-1", "ec2 describe-nat-gateways --nat-gateway-ids nat-1"}},
		{"ec2:natgateway", arn("ec2", "natgateway/nat-1"), []string{"ec2 delete-nat-gateway --nat-gateway-id nat-1", "ec2 describe-nat-gateways --nat-gateway-ids nat-1"}},
		{"ec2:elastic-ip", arn("ec2", "elastic-ip/eipalloc-1"), []string{
			"ec2 describe-addresses --allocation-ids eipalloc-1", "ec2 disassociate-address --association-id eipassoc-1", "ec2 release-address --allocation-id eipalloc-1",
		}},
		{"ec2:network-interface", arn("ec2", "network-interface/eni-1"), []string{"ec2 delete-network-interface --network-interface-id eni-1"}},
		{"ec2:security-group", arn("ec2", "security-group/sg-1"), []string{
			"ec2 describe-security-group-rules --filters Name=group-id,Values=sg-1",
			"ec2 revoke-security-group-ingress --group-id sg-1 --security-group-rule-ids sgr-in1 sgr-in2",
			"ec2 revoke-security-group-egress --group-id sg-1 --security-group-rule-ids sgr-out1",
			"ec2 delete-security-group --group-id sg-1",
		}},
		{"ec2:subnet", arn("ec2", "subnet/subnet-1"), []string{"ec2 delete-subnet --subnet-id subnet-1"}},
		{"ec2:route-table", arn("ec2", "route-table/rtb-1"), []string{
			"ec2 describe-route-tables --route-table-ids rtb-1", "ec2 disassociate-route-table --association-id rtbassoc-2", "ec2 delete-route-table --route-table-id rtb-1",
		}},
		{
			"ec2:internet-gateway",
			arn("ec2", "internet-gateway/igw-1"),
			[]string{
				"ec2 describe-internet-gateways --internet-gateway-ids igw-1",
				"ec2 detach-internet-gateway --internet-gateway-id igw-1 --vpc-id vpc-1",
				"ec2 delete-internet-gateway --internet-gateway-id igw-1",
			},
		},
		{"ec2:vpc", arn("ec2", "vpc/vpc-1"), []string{"ec2 delete-vpc --vpc-id vpc-1"}},
		{
			"secretsmanager:secret",
			arn("secretsmanager", "secret:iwlab-db-AbCdEf"),
			[]string{"secretsmanager delete-secret --secret-id " + arn("secretsmanager", "secret:iwlab-db-AbCdEf") + " --force-delete-without-recovery"},
		},
		{"logs:log-group", arn("logs", "log-group:/iwlab/server:*"), []string{"logs delete-log-group --log-group-name /iwlab/server"}},
		{"acm:certificate", arn("acm", "certificate/c-1"), []string{"acm delete-certificate --certificate-arn " + arn("acm", "certificate/c-1")}},
		{"kms:key", arn("kms", "key/1234"), []string{"kms schedule-key-deletion --key-id 1234 --pending-window-in-days 7"}},
		{"s3:bucket", "arn:aws:s3:::iwlab-objects", []string{"s3api list-object-versions --bucket iwlab-objects --max-items 1000", "s3api delete-bucket --bucket iwlab-objects"}},
		{aws.KindRolePolicy, aws.ServerRole + ":" + reapOwner, []string{"iam delete-role-policy --role-name iw-workers-server --policy-name " + reapOwner}},
		{"iam:role", "arn:aws:iam::210987654321:role/infraweave-workers/iwlab-task", []string{
			"iam list-attached-role-policies --role-name iwlab-task", "iam detach-role-policy --role-name iwlab-task --policy-arn arn:aws:iam::aws:policy/Example",
			"iam list-role-policies --role-name iwlab-task", "iam delete-role-policy --role-name iwlab-task --policy-name inline", "iam delete-role --role-name iwlab-task",
		}},
		{
			"route53:record",
			record,
			[]string{"route53 list-resource-record-sets --hosted-zone-id " + zoneID, "route53 change-resource-record-sets --cli-input-json " + change},
		},
		{
			"iam:oidc-provider",
			"arn:aws:iam::210987654321:oidc-provider/fed.zone.example.com",
			[]string{"iam delete-open-id-connect-provider --open-id-connect-provider-arn arn:aws:iam::210987654321:oidc-provider/fed.zone.example.com"},
		},
		{
			"ssm:parameter",
			arn("ssm", "parameter/"+reapOwner+"/federation/token"),
			[]string{"ssm delete-parameter --name /" + reapOwner + "/federation/token"},
		},
	}
	covered := map[string]bool{}
	for _, tt := range tests {
		covered[tt.kind] = true
		t.Run(tt.kind+" "+tt.id, func(t *testing.T) {
			p, rec := reaper(t, deletes(t)...)
			r := owned1(tt.kind, tt.id)
			if strings.HasPrefix(tt.id, "arn:aws:iam") || strings.HasPrefix(tt.id, "arn:aws:s3") || tt.kind == "route53:record" {
				r.Scope = "global"
			}
			if err := p.Delete(t.Context(), labIDs, r); err != nil {
				t.Fatalf("Delete = %v", err)
			}
			want := make([]string, len(tt.want))
			for i, c := range tt.want {
				want[i] = cmd(c)
			}
			if got := rec.Commands(); !slices.Equal(got, want) {
				t.Errorf("commands:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
		})
	}
	for _, kind := range aws.New(provider.CLI{}, "").DeletionOrder() {
		if !covered[kind] {
			t.Errorf("no table entry runs the commands of %s", kind)
		}
	}
}

func TestUnitDeleteDisassociatesAnAddressBeforeReleasingIt(t *testing.T) {
	id := arn("ec2", "elastic-ip/eipalloc-1")
	t.Run("an associated address", func(t *testing.T) {
		p, rec := reaper(t, deletes(t)...)
		if err := p.Delete(t.Context(), labIDs, owned1("ec2:elastic-ip", id)); err != nil {
			t.Fatal(err)
		}
		cmds := rec.Commands()
		dis, rel := slices.Index(cmds, cmd("ec2 disassociate-address --association-id eipassoc-1")), slices.Index(cmds, cmd("ec2 release-address --allocation-id eipalloc-1"))
		if dis < 0 || rel < 0 || dis > rel {
			t.Errorf("commands = %q, want the disassociation before the release", cmds)
		}
	})
	t.Run("an address no one holds", func(t *testing.T) {
		p, rec := reaper(t, answer("describe-addresses", map[string]any{"Addresses": []any{map[string]string{"AllocationId": "eipalloc-1"}}}),
			providertest.Rule{CLI: "aws", Match: []string{"release-address"}})
		if err := p.Delete(t.Context(), labIDs, owned1("ec2:elastic-ip", id)); err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(rec.Commands(), func(c string) bool { return strings.Contains(c, "disassociate-address") }) {
			t.Errorf("commands = %q, want no disassociation", rec.Commands())
		}
	})
	t.Run("an association that went meanwhile", func(t *testing.T) {
		p, _ := reaper(t, answer("describe-addresses", map[string]any{"Addresses": []any{map[string]string{"AssociationId": "eipassoc-1"}}}),
			refuse("disassociate-address", "InvalidAssociationID.NotFound"), providertest.Rule{CLI: "aws", Match: []string{"release-address"}})
		if err := p.Delete(t.Context(), labIDs, owned1("ec2:elastic-ip", id)); err != nil {
			t.Errorf("Delete = %v", err)
		}
	})
	t.Run("a disassociation that is refused", func(t *testing.T) {
		p, rec := reaper(t, answer("describe-addresses", map[string]any{"Addresses": []any{map[string]string{"AssociationId": "eipassoc-1"}}}),
			refuse("disassociate-address", "UnauthorizedOperation"))
		if err := p.Delete(t.Context(), labIDs, owned1("ec2:elastic-ip", id)); err == nil {
			t.Error("Delete passes")
		}
		if slices.ContainsFunc(rec.Commands(), func(c string) bool { return strings.Contains(c, "release-address") }) {
			t.Errorf("commands = %q, want no release", rec.Commands())
		}
	})
}

func TestUnitDeleteRevokesSecurityGroupRulesBeforeTheGroup(t *testing.T) {
	id := arn("ec2", "security-group/sg-1")
	p, rec := reaper(t, deletes(t)...)
	if err := p.Delete(t.Context(), labIDs, owned1("ec2:security-group", id)); err != nil {
		t.Fatal(err)
	}
	cmds := rec.Commands()
	group := slices.Index(cmds, cmd("ec2 delete-security-group --group-id sg-1"))
	for _, c := range []string{
		"ec2 revoke-security-group-ingress --group-id sg-1 --security-group-rule-ids sgr-in1 sgr-in2",
		"ec2 revoke-security-group-egress --group-id sg-1 --security-group-rule-ids sgr-out1",
	} {
		if i := slices.Index(cmds, cmd(c)); i < 0 || i > group {
			t.Errorf("commands = %q, want %q before the group's deletion", cmds, c)
		}
	}
	t.Run("a group with no rules", func(t *testing.T) {
		p, rec := reaper(
			t,
			answer("describe-security-group-rules", map[string]any{"SecurityGroupRules": []any{}}),
			providertest.Rule{CLI: "aws", Match: []string{"delete-security-group"}},
		)
		if err := p.Delete(t.Context(), labIDs, owned1("ec2:security-group", id)); err != nil || len(rec.Commands()) != 2 {
			t.Errorf("Delete = %v after %q", err, rec.Commands())
		}
	})
	t.Run("a rule that is refused", func(t *testing.T) {
		p, rec := reaper(t, answer("describe-security-group-rules", map[string]any{"SecurityGroupRules": []any{map[string]any{"SecurityGroupRuleId": "sgr-1"}}}),
			refuse("revoke-security-group-ingress", "UnauthorizedOperation"))
		if err := p.Delete(t.Context(), labIDs, owned1("ec2:security-group", id)); err == nil || len(rec.Commands()) != 2 {
			t.Errorf("Delete = %v after %q, want a failure before the group's deletion", err, rec.Commands())
		}
	})
}

func TestUnitDeleteTreatsNotFoundAsDone(t *testing.T) {
	record := zoneID + "/" + short(reapOwner) + ".zone.example.com/A"
	ids := map[string]string{
		"eks:cluster": arn("eks", "cluster/iwlab-x"), "ecs:service": arn("ecs", "service/iwlab-x/dex"), "ecs:cluster": arn("ecs", "cluster/iwlab-x"),
		"ecs:task-definition":                arn("ecs", "task-definition/iwlab-idp:1"),
		"elasticloadbalancing:listener-rule": arn("elasticloadbalancing", "listener-rule/app/iwlab/1/2/3"),
		"elasticloadbalancing:listener":      arn("elasticloadbalancing", "listener/app/iwlab/1/2"),
		"elasticloadbalancing:loadbalancer":  arn("elasticloadbalancing", "loadbalancer/app/iwlab/1"),
		"elasticloadbalancing:targetgroup":   arn("elasticloadbalancing", "targetgroup/iwlab/1"),
		"rds:db":                             arn("rds", "db:iwlab-db"), "rds:subgrp": arn("rds", "subgrp:iwlab-sg"), "rds:pg": arn("rds", "pg:iwlab-pg"),
		"ec2:vpc-endpoint": arn("ec2", "vpc-endpoint/vpce-1"), "ec2:natgateway": "nat-1", "ec2:elastic-ip": arn("ec2", "elastic-ip/eipalloc-1"),
		"ec2:network-interface": arn("ec2", "network-interface/eni-1"), "ec2:security-group": arn("ec2", "security-group/sg-1"),
		"ec2:subnet": arn("ec2", "subnet/subnet-1"), "ec2:route-table": arn("ec2", "route-table/rtb-1"),
		"ec2:internet-gateway": arn("ec2", "internet-gateway/igw-1"), "ec2:vpc": arn("ec2", "vpc/vpc-1"),
		"secretsmanager:secret": arn("secretsmanager", "secret:iwlab-db-AbCdEf"), "logs:log-group": arn("logs", "log-group:/iwlab/server:*"),
		"acm:certificate": arn("acm", "certificate/c-1"), "kms:key": arn("kms", "key/1234"), "s3:bucket": "arn:aws:s3:::iwlab-objects",
		"iam:role": "arn:aws:iam::210987654321:role/infraweave-workers/iwlab-task", "route53:record": record,
		"iam:oidc-provider": "arn:aws:iam::210987654321:oidc-provider/fed.zone.example.com",
		"ssm:parameter":     arn("ssm", "parameter/"+reapOwner+"/federation/token"),
	}
	for kind, id := range ids {
		t.Run(kind+" is already gone", func(t *testing.T) {
			p, rec := reaper(t, providertest.Rule{CLI: "aws", Exit: 254, Stderr: "An error occurred (ResourceNotFoundException): it was not found"})
			r := owned1(kind, id)
			if kind == "iam:role" || kind == "iam:oidc-provider" || kind == "s3:bucket" || kind == "route53:record" {
				r.Scope = "global"
			}
			if err := p.Delete(t.Context(), labIDs, r); err != nil {
				t.Errorf("Delete = %v", err)
			}
			if len(rec.Commands()) == 0 {
				t.Error("Delete ran no command")
			}
		})
		t.Run(kind+" refused otherwise", func(t *testing.T) {
			p, _ := reaper(t, providertest.Rule{CLI: "aws", Exit: 254, Stderr: "An error occurred (AccessDeniedException)"})
			r := owned1(kind, id)
			if kind == "iam:role" || kind == "iam:oidc-provider" || kind == "s3:bucket" || kind == "route53:record" {
				r.Scope = "global"
			}
			if err := p.Delete(t.Context(), labIDs, r); err == nil {
				t.Error("Delete passes on a refusal")
			}
		})
	}
	t.Run("a command that cannot start", func(t *testing.T) {
		p := aws.New(provider.CLI{Commands: failing{}}, t.TempDir())
		err := p.Delete(t.Context(), labIDs, owned1("ec2:vpc", arn("ec2", "vpc/vpc-1")))
		if !errors.Is(err, provider.ErrUnavailable) {
			t.Errorf("Delete = %v, want ErrUnavailable", err)
		}
	})
}

// failing is a runner whose tool cannot start.
type failing struct{}

func (failing) Start(command.Spec) (command.Process, error) { return nil, errors.New("no such tool") }

func TestUnitDeleteRefusesAKindOutsideTheOrder(t *testing.T) {
	p, rec := reaper(t)
	err := p.Delete(t.Context(), labIDs, owned1("ec2:instance", arn("ec2", "instance/i-1")))
	if !errors.Is(err, aws.ErrDeletionOrder) {
		t.Errorf("Delete = %v, want ErrDeletionOrder", err)
	}
	if len(rec.Commands()) != 0 {
		t.Errorf("Delete ran %q", rec.Commands())
	}
}

func TestUnitDeleteRefusesWhatItCannotAttributeToTheAccountAndOwner(t *testing.T) {
	vpc := arn("ec2", "vpc/vpc-1")
	tests := []struct {
		name string
		r    provider.Resource
	}{
		{"no owner", provider.Resource{Kind: "ec2:vpc", ID: vpc, Scope: "eu-west-1"}},
		{"an owner that is not a run's", provider.Resource{Kind: "ec2:vpc", ID: vpc, Scope: "eu-west-1", Owner: "someone-else"}},
		{"another region's ARN", owned1("ec2:vpc", "arn:aws:ec2:us-east-1:210987654321:vpc/vpc-1")},
		{"another account's ARN", owned1("ec2:vpc", "arn:aws:ec2:eu-west-1:555555555555:vpc/vpc-1")},
		{"another scope", provider.Resource{Kind: "ec2:vpc", ID: vpc, Scope: "us-east-1", Owner: reapOwner}},
		{"an ARN of another kind", owned1("ec2:vpc", arn("ec2", "subnet/subnet-1"))},
		{"an ARN that names nothing", owned1("ec2:vpc", arn("ec2", "vpc"))},
		{"an ID with whitespace", owned1("ec2:vpc", "vpc-1 --force")},
		{"an empty ID", owned1("ec2:vpc", "")},
		{"an ECS service with no cluster", owned1("ecs:service", arn("ecs", "service/dex"))},
		{"a parameter outside its owner's hierarchy", owned1("ssm:parameter", arn("ssm", "parameter/iw-lab-fedcba9876543210/federation/token"))},
		{"a parameter at the top of the hierarchy", owned1("ssm:parameter", arn("ssm", "parameter/"+reapOwner))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, rec := reaper(t)
			if err := p.Delete(t.Context(), labIDs, tt.r); !errors.Is(err, aws.ErrRefused) {
				t.Errorf("Delete = %v, want ErrRefused", err)
			}
			if len(rec.Commands()) != 0 {
				t.Errorf("Delete ran %q", rec.Commands())
			}
		})
	}
}

func TestUnitDeleteOfARecordRequiresTheOwnersName(t *testing.T) {
	owner := short(reapOwner)
	record := func(zone, name string) provider.Resource {
		return provider.Resource{Kind: "route53:record", ID: zone + "/" + name + "/A", Scope: "global", Owner: reapOwner}
	}
	t.Run("the owner's domain and its subdomains", func(t *testing.T) {
		for _, name := range []string{owner + ".zone.example.com", owner + ".zone.example.com.", "_x1." + owner + ".zone.example.com.", strings.ToUpper(owner) + ".zone.example.com"} {
			p, rec := reaper(t, answer("list-resource-record-sets", map[string]any{"ResourceRecordSets": []any{
				map[string]any{"Name": strings.ToLower(name), "Type": "A", "TTL": 60},
			}}), providertest.Rule{CLI: "aws", Match: []string{"change-resource-record-sets"}})
			if err := p.Delete(t.Context(), labIDs, record(zoneID, name)); err != nil {
				t.Errorf("Delete(%s) = %v", name, err)
			}
			if got := rec.Commands(); len(got) != 2 || !strings.Contains(got[1], `"Action":"DELETE"`) {
				t.Errorf("commands = %q, want the listing and one DELETE change", got)
			}
		}
	})
	t.Run("a name that is not the owner's", func(t *testing.T) {
		other := short("iw-lab-fedcba9876543210")
		for _, r := range []provider.Resource{
			record(zoneID, other+".zone.example.com"),
			record(zoneID, "zone.example.com"),
			record(zoneID, owner),
			record(zoneID, "www."+owner[:9]+".zone.example.com"),
			record("ZOTHERZONE", owner+".zone.example.com"),
			record("", owner+".zone.example.com"),
			{Kind: "route53:record", ID: zoneID + "/" + owner + ".zone.example.com", Scope: "global", Owner: reapOwner},
			{Kind: "route53:record", ID: "a/b/c/d", Scope: "global", Owner: reapOwner},
		} {
			p, rec := reaper(t)
			if err := p.Delete(t.Context(), labIDs, r); !errors.Is(err, aws.ErrRefused) {
				t.Errorf("Delete(%s) = %v, want ErrRefused", r.ID, err)
			}
			if len(rec.Commands()) != 0 {
				t.Errorf("Delete(%s) ran %q", r.ID, rec.Commands())
			}
		}
	})
	t.Run("a cloud without a DNS zone", func(t *testing.T) {
		p, rec := reaper(t)
		noZone := provider.Identifiers{aws.AccountKey: "210987654321", aws.RegionKey: "eu-west-1"}
		if err := p.Delete(t.Context(), noZone, record(zoneID, owner+".zone.example.com")); !errors.Is(err, aws.ErrRefused) || len(rec.Commands()) != 0 {
			t.Errorf("Delete = %v after %q, want ErrRefused and no command", err, rec.Commands())
		}
	})
	t.Run("a record that is not in the zone", func(t *testing.T) {
		p, _ := reaper(t, answer("list-resource-record-sets", map[string]any{"ResourceRecordSets": []any{map[string]any{"Name": "x.example.com.", "Type": "A"}}}))
		if err := p.Delete(t.Context(), labIDs, record(zoneID, owner+".zone.example.com")); err != nil {
			t.Errorf("Delete of a record the zone no longer holds = %v", err)
		}
	})
	t.Run("a listing that is malformed", func(t *testing.T) {
		p, _ := reaper(t, providertest.Rule{CLI: "aws", Match: []string{"list-resource-record-sets"}, Stdout: `{"ResourceRecordSets": [1]}`})
		if err := p.Delete(t.Context(), labIDs, record(zoneID, owner+".zone.example.com")); !errors.Is(err, provider.ErrUnavailable) {
			t.Errorf("Delete = %v, want ErrUnavailable", err)
		}
	})
}

func TestUnitDeleteWaitsForAsynchronousDeletes(t *testing.T) {
	polls := func(match string, answers []providertest.Rule, rest ...providertest.Rule) func(command.Spec) []providertest.Rule {
		n := 0
		return func(spec command.Spec) []providertest.Rule {
			if !strings.Contains(strings.Join(spec.Args, " "), match) {
				return rest
			}
			rule := answers[min(n, len(answers)-1)]
			n++
			return []providertest.Rule{rule}
		}
	}
	tests := []struct {
		name, kind, id, describe string
		answers                  []providertest.Rule
		rest                     []providertest.Rule
	}{
		{
			"an EKS cluster that is deleting", "eks:cluster", arn("eks", "cluster/iwlab-x"), "eks describe-cluster",
			[]providertest.Rule{answer("eks", map[string]any{"cluster": map[string]string{"status": "DELETING"}}), refuse("eks", "ResourceNotFoundException")},
			[]providertest.Rule{answer("eks delete-cluster", map[string]any{})},
		},
		{
			"a NAT gateway that is deleting",
			"ec2:natgateway",
			"nat-1",
			"ec2 describe-nat-gateways",
			[]providertest.Rule{
				answer("ec2", map[string]any{"NatGateways": []any{map[string]string{"State": "deleting"}}}),
				answer("ec2", map[string]any{"NatGateways": []any{map[string]string{"State": "deleted"}}}),
			},
			[]providertest.Rule{answer("ec2 delete-nat-gateway", map[string]any{})},
		},
		{
			"a NAT gateway the service forgot", "ec2:natgateway", "nat-1", "ec2 describe-nat-gateways",
			[]providertest.Rule{refuse("ec2", "NatGatewayNotFound")},
			[]providertest.Rule{answer("ec2 delete-nat-gateway", map[string]any{})},
		},
		{
			"an instance that is deleting", "rds:db", arn("rds", "db:iwlab-db"), "rds describe-db-instances",
			[]providertest.Rule{answer("rds", map[string]any{"DBInstances": []any{map[string]string{"DBInstanceStatus": "deleting"}}}), refuse("rds", "DBInstanceNotFound")},
			[]providertest.Rule{answer("rds modify-db-instance", map[string]any{}), answer("rds delete-db-instance", map[string]any{})},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, rec := scriptedAdapter(t, polls(tt.describe, tt.answers, tt.rest...))
			if err := p.Delete(t.Context(), labIDs, owned1(tt.kind, tt.id)); err != nil {
				t.Fatalf("Delete = %v", err)
			}
			count := 0
			for _, c := range rec.Commands() {
				if strings.Contains(c, tt.describe) {
					count++
				}
			}
			if count != len(tt.answers) {
				t.Errorf("the readback ran %d times, want %d", count, len(tt.answers))
			}
		})
	}
	t.Run("a deletion that outlives the bound", func(t *testing.T) {
		p, _ := scriptedAdapter(t, polls("describe-cluster", []providertest.Rule{answer("eks", map[string]any{"cluster": map[string]string{"status": "DELETING"}})},
			answer("eks delete-cluster", map[string]any{})))
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		if err := p.Delete(ctx, labIDs, owned1("eks:cluster", arn("eks", "cluster/iwlab-x"))); err == nil {
			t.Error("Delete passes while the cluster is still deleting")
		}
	})
	t.Run("a readback that is refused", func(t *testing.T) {
		p, _ := reaper(t, answer("eks delete-cluster", map[string]any{}), refuse("eks describe-cluster", "AccessDenied"))
		if err := p.Delete(t.Context(), labIDs, owned1("eks:cluster", arn("eks", "cluster/iwlab-x"))); !errors.Is(err, provider.ErrUnavailable) {
			t.Errorf("Delete = %v, want ErrUnavailable", err)
		}
	})
}

func TestUnitDeleteReadsAVpcEndpointThatCouldNotBeDeleted(t *testing.T) {
	id := arn("ec2", "vpc-endpoint/vpce-1")
	unsuccessful := func(code string) providertest.Rule {
		return answer("delete-vpc-endpoints", map[string]any{"Unsuccessful": []any{map[string]any{"Error": map[string]string{"Code": code}}}})
	}
	for name, tt := range map[string]struct {
		rule providertest.Rule
		fail bool
	}{
		"not found":          {unsuccessful("InvalidVpcEndpointId.NotFound"), false},
		"in use":             {unsuccessful("DependencyViolation"), true},
		"an empty answer":    {providertest.Rule{CLI: "aws", Match: []string{"delete-vpc-endpoints"}}, false},
		"a malformed answer": {providertest.Rule{CLI: "aws", Match: []string{"delete-vpc-endpoints"}, Stdout: "not json"}, true},
	} {
		t.Run(name, func(t *testing.T) {
			p, _ := reaper(t, tt.rule)
			if err := p.Delete(t.Context(), labIDs, owned1("ec2:vpc-endpoint", id)); (err != nil) != tt.fail {
				t.Errorf("Delete = %v, want failure %t", err, tt.fail)
			}
		})
	}
}

// objectsOf reads the objects a delete-objects command's --delete file
// names while the command runs, since the file does not outlive it.
func objectsOf(t *testing.T, spec command.Spec) string {
	t.Helper()
	i := slices.Index(spec.Args, "--delete")
	if i < 0 || !strings.HasPrefix(spec.Args[i+1], "file://") {
		t.Fatalf("delete-objects = %q, want --delete file://", spec.Args)
	}
	raw, err := os.ReadFile(filepath.FromSlash(strings.TrimPrefix(spec.Args[i+1], "file://"))) //nolint:forbidigo // the page the provider just staged
	if err != nil {
		t.Fatalf("read the staged objects: %v", err)
	}
	return string(raw)
}

func TestUnitDeleteEmptiesABucketInPagesBeforeDeletingIt(t *testing.T) {
	var staged []string
	lists := 0
	dir := t.TempDir()
	rec := providertest.NewRecorded(t)
	p := aws.New(provider.CLI{Commands: &scripted{rec: rec, next: func(spec command.Spec) []providertest.Rule {
		argv := strings.Join(spec.Args, " ")
		switch {
		case strings.Contains(argv, "list-object-versions"):
			lists++
			if lists == 1 {
				return []providertest.Rule{answer("list-object-versions", map[string]any{
					"Versions":      []any{map[string]string{"Key": "secret/object.txt", "VersionId": "v1"}},
					"DeleteMarkers": []any{map[string]string{"Key": "secret/gone.txt", "VersionId": "v2"}},
				})}
			}
			return []providertest.Rule{{CLI: "aws", Match: []string{"list-object-versions"}}}
		case strings.Contains(argv, "delete-objects"):
			staged = append(staged, objectsOf(t, spec))
			return []providertest.Rule{answer("delete-objects", map[string]any{})}
		}
		return []providertest.Rule{{CLI: "aws", Match: []string{"delete-bucket"}}}
	}}}, dir)
	if err := p.Delete(t.Context(), labIDs, owned1("s3:bucket", "arn:aws:s3:::iwlab-objects")); err != nil {
		t.Fatalf("Delete = %v", err)
	}
	if lists != 2 || len(staged) != 1 {
		t.Fatalf("listed %d times and staged %d pages, want 2 and 1", lists, len(staged))
	}
	for _, want := range []string{`"Key":"secret/object.txt"`, `"VersionId":"v1"`, `"Key":"secret/gone.txt"`, `"VersionId":"v2"`, `"Quiet":true`} {
		if !strings.Contains(staged[0], want) {
			t.Errorf("the staged page %s lacks %s", staged[0], want)
		}
	}
	for _, c := range rec.Commands() {
		if strings.Contains(c, "secret/") {
			t.Errorf("command %q names an object key", c)
		}
	}
	if last := rec.Commands()[len(rec.Commands())-1]; last != cmd("s3api delete-bucket --bucket iwlab-objects") {
		t.Errorf("the last command = %q, want the bucket's deletion", last)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("the staged files %v outlive the command", left)
	}
}

func TestUnitDeleteKeepsABucketWhoseObjectsRemain(t *testing.T) {
	versions := answer("list-object-versions", map[string]any{"Versions": []any{map[string]string{"Key": "k", "VersionId": "v"}}})
	tests := []struct {
		name  string
		rules []providertest.Rule
	}{
		{"the listing is refused", []providertest.Rule{refuse("list-object-versions", "AccessDenied")}},
		{"the listing is malformed", []providertest.Rule{{CLI: "aws", Match: []string{"list-object-versions"}, Stdout: "not json"}}},
		{"an object is not deleted", []providertest.Rule{versions, answer("delete-objects", map[string]any{"Errors": []any{map[string]string{"Code": "AccessDenied"}}})}},
		{"the deletion is refused", []providertest.Rule{versions, refuse("delete-objects", "AccessDenied")}},
		{"the deletion answers malformed JSON", []providertest.Rule{versions, {CLI: "aws", Match: []string{"delete-objects"}, Stdout: "not json"}}},
		{"the bucket is refused", []providertest.Rule{{CLI: "aws", Match: []string{"list-object-versions"}}, refuse("delete-bucket", "BucketNotEmpty")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, rec := reaper(t, tt.rules...)
			if err := p.Delete(t.Context(), labIDs, owned1("s3:bucket", "arn:aws:s3:::iwlab-objects")); err == nil {
				t.Error("Delete passes")
			}
			if slices.Contains(rec.Commands(), cmd("s3api delete-bucket --bucket iwlab-objects")) && tt.name != "the bucket is refused" {
				t.Errorf("commands = %q, want the bucket kept", rec.Commands())
			}
		})
	}
	t.Run("the staging directory cannot be written", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "absent")
		p := aws.New(provider.CLI{Commands: providertest.NewRecorded(t, versions)}, missing)
		if err := p.Delete(t.Context(), labIDs, owned1("s3:bucket", "arn:aws:s3:::iwlab-objects")); err == nil {
			t.Error("Delete passes without a place to stage the objects")
		}
	})
}

func TestUnitDeleteCommandsAreCoveredByTheReaperRole(t *testing.T) {
	raw, err := repofiles.Read(t, reaperRole)
	if err != nil {
		t.Fatal(err)
	}
	role := string(raw)
	granted := regexp.MustCompile(`"([a-z0-9]+:[A-Za-z0-9*]+)"`).FindAllStringSubmatch(role, -1)
	var literals, prefixes []string
	for _, m := range granted {
		if strings.HasSuffix(m[1], "*") {
			prefixes = append(prefixes, strings.TrimSuffix(m[1], "*"))
		} else {
			literals = append(literals, m[1])
		}
	}
	covered := func(action string) bool {
		return slices.Contains(literals, action) || slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(action, p) })
	}
	for kind, actions := range aws.RemoverActions() {
		for _, a := range actions {
			if !covered(a) {
				t.Errorf("%s needs %s, which the reaper role does not grant", kind, a)
			}
		}
	}
	for _, a := range aws.ListActions() {
		if !covered(a) {
			t.Errorf("LabResources needs %s, which the reaper role does not grant", a)
		}
	}
}

func TestUnitRolePathPrefixIsTheWorkerRolesPath(t *testing.T) {
	raw, err := repofiles.Read(t, workerVars)
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`variable "iam_path" \{[^}]*?default\s*=\s*"([^"]+)"`).FindSubmatch(raw)
	if m == nil || string(m[1]) != aws.RolePathPrefix {
		t.Errorf("workers-identity/aws's iam_path default = %q, want %q", m, aws.RolePathPrefix)
	}
}

func TestUnitProviderPassesTheReaperContract(t *testing.T) {
	p, rec := adapter(t)
	probe := provider.Resource{Kind: "ecs:cluster", ID: arn("ecs", "cluster/iw-lab-probe"), Scope: ids[aws.RegionKey], Owner: providertest.Owner}
	providertest.RunReaper(t, providertest.Subject{
		Provider: p, Identifiers: ids, Other: other, Probe: probe,
		Arrange: func(t *testing.T, scene providertest.Scene) { t.Helper(); rec.Set(rules(t, scene)...) },
	})
}

// federationRules are the recorded answers of the file below reaperdata
// named file, the IAM and SSM leftovers of a credential-federation/aws
// root.
func federationRules(t *testing.T, file string) []providertest.Rule {
	t.Helper()
	raw, err := repofiles.Read(t, reaperdata+file)
	if err != nil {
		t.Fatal(err)
	}
	return parseRules(t, string(raw))
}

// federationKinds are the kinds a credential-federation/aws root creates.
var federationKinds = []string{"iam:oidc-provider", "iam:role", "ssm:parameter"}

func TestUnitTheReaperDeletesAnOrphanedFederationProviderRolesAndParameters(t *testing.T) {
	t.Parallel()
	p, rec := reaper(t, slices.Concat(federationRules(t, "federation.json"), deletes(t))...)
	listed, err := p.LabResources(t.Context(), labIDs)
	if err != nil {
		t.Fatalf("LabResources = %v", err)
	}
	role := "arn:aws:iam::210987654321:role/infraweave-workers/" + reapOwner + "-fed-token"
	oidc := "arn:aws:iam::210987654321:oidc-provider/0a1b2c3d4e.zone.example.com"
	token, refusal := arn("ssm", "parameter/"+reapOwner+"/federation/token"), arn("ssm", "parameter/"+reapOwner+"/federation/server-other-stack")
	var mine []provider.Resource
	for _, r := range listed {
		if r.Owner == reapOwner {
			mine = append(mine, r)
		}
	}
	want := []provider.Resource{
		{Kind: "ssm:parameter", ID: token, Scope: "eu-west-1", Owner: reapOwner},
		{Kind: "ssm:parameter", ID: refusal, Scope: "eu-west-1", Owner: reapOwner},
		{Kind: "iam:role", ID: role, Scope: "global", Owner: reapOwner, ExpiresAt: "2026-12-08T12:00:00Z"},
		{Kind: "iam:oidc-provider", ID: oidc, Scope: "global", Owner: reapOwner},
	}
	if !slices.Equal(mine, want) {
		t.Fatalf("the owner's resources = %+v\nwant %+v", mine, want)
	}
	for _, kind := range federationKinds {
		if !slices.Contains(p.DeletionOrder(), kind) {
			t.Errorf("DeletionOrder lacks %s", kind)
		}
	}
	// A reap deletes an owner's resources kind by kind in DeletionOrder.
	listing := len(rec.Commands())
	for _, kind := range p.DeletionOrder() {
		for _, r := range mine {
			if r.Kind != kind {
				continue
			}
			if err := p.Delete(t.Context(), labIDs, r); err != nil {
				t.Errorf("Delete(%s) = %v", r.ID, err)
			}
		}
	}
	name := reapOwner + "-fed-token"
	wantCommands := []string{
		cmd("iam list-attached-role-policies --role-name " + name),
		cmd("iam detach-role-policy --role-name " + name + " --policy-arn arn:aws:iam::aws:policy/Example"),
		cmd("iam list-role-policies --role-name " + name),
		cmd("iam delete-role-policy --role-name " + name + " --policy-name inline"),
		cmd("iam delete-role --role-name " + name),
		cmd("iam delete-open-id-connect-provider --open-id-connect-provider-arn " + oidc),
		cmd("ssm delete-parameter --name /" + reapOwner + "/federation/token"),
		cmd("ssm delete-parameter --name /" + reapOwner + "/federation/server-other-stack"),
	}
	if got := rec.Commands()[listing:]; !slices.Equal(got, wantCommands) {
		t.Errorf("the reap's commands:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(wantCommands, "\n"))
	}
}

func TestUnitTheReaperNeverDeletesAFederationKindWithoutTheOwnerTag(t *testing.T) {
	t.Parallel()
	t.Run("an untagged leftover is not listed", func(t *testing.T) {
		t.Parallel()
		p, rec := reaper(t, federationRules(t, "untagged-federation.json")...)
		listed, err := p.LabResources(t.Context(), labIDs)
		if err != nil || len(listed) != 0 {
			t.Errorf("LabResources = %+v, %v; want nothing", listed, err)
		}
		for _, c := range rec.Commands() {
			if strings.Contains(c, " delete-") {
				t.Errorf("listing ran %q", c)
			}
		}
	})
	t.Run("a resource without a valid owner is refused before any command", func(t *testing.T) {
		t.Parallel()
		ids := map[string]string{
			"iam:oidc-provider": "arn:aws:iam::210987654321:oidc-provider/0a1b2c3d4e.zone.example.com",
			"iam:role":          "arn:aws:iam::210987654321:role/infraweave-workers/" + reapOwner + "-fed-token",
			"ssm:parameter":     arn("ssm", "parameter/"+reapOwner+"/federation/token"),
		}
		for _, kind := range federationKinds {
			for _, owner := range []string{"", "someone-else"} {
				p, rec := reaper(t, deletes(t)...)
				r := provider.Resource{Kind: kind, ID: ids[kind], Scope: "eu-west-1", Owner: owner}
				if kind != "ssm:parameter" {
					r.Scope = "global"
				}
				if err := p.Delete(t.Context(), labIDs, r); !errors.Is(err, aws.ErrRefused) || len(rec.Commands()) != 0 {
					t.Errorf("Delete(%s owned by %q) = %v after %q, want ErrRefused and no command", kind, owner, err, rec.Commands())
				}
			}
		}
	})
	t.Run("the reaper role deletes them only while they carry the owner tag", func(t *testing.T) {
		t.Parallel()
		statements := reaperStatements(t)
		deletes := map[string]string{
			"iam:DeleteOpenIDConnectProvider": `:oidc-provider/*"`,
			"iam:DeleteRole":                  `:role/*"`,
			"iam:DeleteRolePolicy":            `:role/*"`,
			"ssm:DeleteParameter":             `:parameter/iw-lab-*/federation/*"`,
		}
		granted := map[string]bool{}
		for _, s := range statements {
			if slices.Equal(s.resources, []string{serverRoleResource}) {
				continue
			}
			for action, resource := range deletes {
				if !slices.ContainsFunc(s.actions, func(a string) bool { return grants(a, action) }) {
					continue
				}
				granted[action] = true
				if s.effect != "Allow" {
					continue
				}
				if !s.ownerTagged {
					t.Errorf("statement %s grants %s without the owner tag condition", s.sid, action)
				}
				if len(s.resources) != 1 || !strings.HasSuffix(s.resources[0], resource) {
					t.Errorf("statement %s grants %s on %q, want only %s", s.sid, action, s.resources, strings.Trim(resource, `:"`))
				}
			}
		}
		for action := range deletes {
			if !granted[action] {
				t.Errorf("no statement grants %s", action)
			}
		}
	})
}

// grants reports whether the policy action pattern a covers action.
func grants(a, action string) bool {
	if prefix, ok := strings.CutSuffix(a, "*"); ok {
		return strings.HasPrefix(action, prefix)
	}
	return a == action
}

// statement is one statement block of the reaper role's policy documents:
// its literal actions and effect, its resources as written, and whether a
// condition requires the owner tag on the resource.
type statement struct {
	sid, effect string
	actions     []string
	resources   []string
	ownerTagged bool
}

// reaperStatements reads every statement of the reaper role's policy
// documents.
func reaperStatements(t *testing.T) []statement {
	t.Helper()
	raw, err := repofiles.Read(t, reaperRole)
	if err != nil {
		t.Fatal(err)
	}
	file, diags := hclsyntax.ParseConfig(raw, reaperRole, hcl.InitialPos)
	if diags.HasErrors() {
		t.Fatal(diags)
	}
	literal := func(a *hclsyntax.Attribute) cty.Value {
		t.Helper()
		v, d := a.Expr.Value(nil)
		if d.HasErrors() {
			t.Fatalf("%s: %s is not a literal", a.SrcRange, a.Name)
		}
		return v
	}
	strs := func(v cty.Value) []string {
		var out []string
		for it := v.ElementIterator(); it.Next(); {
			_, e := it.Element()
			out = append(out, e.AsString())
		}
		return out
	}
	var out []statement
	for _, doc := range file.Body.(*hclsyntax.Body).Blocks { //nolint:forcetypeassert // hclsyntax always parses to its own body
		if doc.Type != "data" || len(doc.Labels) != 2 || doc.Labels[0] != "aws_iam_policy_document" {
			continue
		}
		for _, b := range doc.Body.Blocks {
			if b.Type != "statement" {
				continue
			}
			s := statement{effect: "Allow"}
			if a, ok := b.Body.Attributes["sid"]; ok {
				s.sid = literal(a).AsString()
			}
			if a, ok := b.Body.Attributes["effect"]; ok {
				s.effect = literal(a).AsString()
			}
			if a, ok := b.Body.Attributes["actions"]; ok {
				s.actions = strs(literal(a))
			}
			if a, ok := b.Body.Attributes["resources"]; ok {
				for _, e := range a.Expr.(*hclsyntax.TupleConsExpr).Exprs { //nolint:forcetypeassert // every resources attribute is a list
					s.resources = append(s.resources, string(e.Range().SliceBytes(raw)))
				}
			}
			for _, c := range b.Body.Blocks {
				if c.Type != "condition" {
					continue
				}
				// A condition built from locals, such as the region's, is not
				// the owner tag's, which is written out.
				test, testDiags := c.Body.Attributes["test"].Expr.Value(nil)
				variable, variableDiags := c.Body.Attributes["variable"].Expr.Value(nil)
				values, valuesDiags := c.Body.Attributes["values"].Expr.Value(nil)
				if testDiags.HasErrors() || variableDiags.HasErrors() || valuesDiags.HasErrors() {
					continue
				}
				if test.AsString() == "Null" && variable.AsString() == "aws:ResourceTag/"+journal.OwnerLabel && slices.Equal(strs(values), []string{"false"}) {
					s.ownerTagged = true
				}
			}
			out = append(out, s)
		}
	}
	return out
}
