package aws_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/aws"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/providertest"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

const testdata = "internal/devtools/lab/managedcloudplatform/provider/aws/testdata/"

var (
	ids   = provider.Identifiers{aws.AccountKey: "210987654321", aws.RegionKey: "eu-west-1"}
	other = provider.Identifiers{aws.AccountKey: "654321098765", aws.RegionKey: "ap-southeast-2"}
)

func arn(service, resource string) string {
	return fmt.Sprintf("arn:aws:%s:eu-west-1:210987654321:%s", service, resource)
}

func rules(t *testing.T, scene providertest.Scene) []providertest.Rule {
	t.Helper()
	raw, err := repofiles.Read(t, testdata+scene.String()+".json")
	if err != nil {
		t.Fatal(err)
	}
	var out []providertest.Rule
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// adapter is the provider answering from the rules it is given, and with
// no inline policy on the server role to any question no rule answers.
func adapter(t *testing.T, rules ...providertest.Rule) (*aws.Provider, *providertest.Recorded) {
	t.Helper()
	rec := providertest.NewRecorded(t, append(rules, noServerPolicy)...)
	return aws.New(provider.CLI{Commands: rec}, t.TempDir()), rec
}

// noServerPolicy answers that the server role holds no policy the owner
// names.
var noServerPolicy = refuse("iam get-role-policy --role-name iw-workers-server", "An error occurred (NoSuchEntity)")

func answer(match string, body any) providertest.Rule {
	raw, _ := json.Marshal(body)
	return providertest.Rule{CLI: "aws", Match: strings.Fields(match), Stdout: string(raw)}
}

func refuse(match, stderr string) providertest.Rule {
	return providertest.Rule{CLI: "aws", Match: strings.Fields(match), Exit: 254, Stderr: stderr}
}

func TestUnitProviderContract(t *testing.T) {
	p, rec := adapter(t)
	probe := provider.Resource{Kind: "ecs:cluster", ID: arn("ecs", "cluster/iw-lab-probe"), Scope: ids[aws.RegionKey]}
	providertest.Run(t, providertest.Subject{
		Provider: p, Identifiers: ids, Other: other, Probe: probe,
		Arrange: func(t *testing.T, scene providertest.Scene) { t.Helper(); rec.Set(rules(t, scene)...) },
	})
}

func TestUnitNamesAndIdentifiers(t *testing.T) {
	p, _ := adapter(t)
	if p.ID() != "aws" || p.TerraformName() != "aws" || !slices.Equal(p.Tools(), []string{"aws", "kubectl"}) {
		t.Errorf("ID %q, TerraformName %q, Tools %q", p.ID(), p.TerraformName(), p.Tools())
	}
	keys := p.IdentifierKeys()
	if err := provider.CheckIdentifiers(keys, ids); err != nil {
		t.Errorf("CheckIdentifiers = %v", err)
	}
	withZone := provider.Identifiers{aws.AccountKey: "210987654321", aws.RegionKey: "us-gov-west-1", aws.ZoneKey: "Z0123456789ABC"}
	if err := provider.CheckIdentifiers(keys, withZone); err != nil {
		t.Errorf("CheckIdentifiers with a zone = %v", err)
	}
	for _, bad := range []provider.Identifiers{
		{aws.AccountKey: "12345678901", aws.RegionKey: "eu-west-1"},
		{aws.AccountKey: "210987654321", aws.RegionKey: "europe"},
		{aws.AccountKey: "210987654321", aws.RegionKey: "eu-west-1", aws.ZoneKey: "zone"},
	} {
		if err := provider.CheckIdentifiers(keys, bad); !errors.Is(err, provider.ErrIdentifiers) {
			t.Errorf("CheckIdentifiers(%v) = %v", bad, err)
		}
	}
	keys[0].Name = "changed"
	if p.IdentifierKeys()[0].Name != aws.AccountKey {
		t.Error("IdentifierKeys shares its slice")
	}
}

func TestUnitVerifyIdentityNamesNoAccountAndFailsClosed(t *testing.T) {
	tests := []struct {
		name  string
		rule  providertest.Rule
		want  string
		unavl bool
	}{
		{"credentials are missing", providertest.Rule{CLI: "aws", Match: []string{"sts"}, Exit: 255, Stderr: "Unable to locate credentials"}, "credentials are missing", true},
		{"another account", answer("sts", map[string]string{"Account": "555555555555"}), "different account", false},
		{"an answer without an account", answer("sts", map[string]string{}), "different account", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, _ := adapter(t, tt.rule)
			err := p.VerifyIdentity(t.Context(), ids)
			if err == nil || !strings.Contains(err.Error(), tt.want) || errors.Is(err, provider.ErrUnavailable) != tt.unavl {
				t.Fatalf("VerifyIdentity = %v", err)
			}
		})
	}
}

func TestUnitAvailableVCPUsFailsWithoutAClusterSlot(t *testing.T) {
	quota := func(code string, v float64) providertest.Rule {
		return answer("get-service-quota "+code, map[string]any{"Quota": map[string]any{"Value": v}})
	}
	listed := func(n int) providertest.Rule {
		return answer("eks list-clusters", map[string]any{"clusters": make([]string, n)})
	}
	p, rec := adapter(t, quota("L-1216C47A", 64), quota("L-1194D53C", 2), listed(1))
	if got, err := p.AvailableVCPUs(t.Context(), ids); err != nil || got != 64 {
		t.Fatalf("AvailableVCPUs = %d, %v; want 64", got, err)
	}
	want := []string{
		"aws service-quotas get-service-quota --service-code ec2 --quota-code L-1216C47A --region eu-west-1 --output json",
		"aws service-quotas get-service-quota --service-code eks --quota-code L-1194D53C --region eu-west-1 --output json",
		"aws eks list-clusters --region eu-west-1 --output json",
	}
	if got := rec.Commands(); !slices.Equal(got, want) {
		t.Errorf("commands = %q, want %q", got, want)
	}
	p, _ = adapter(t, quota("L-1216C47A", 64), quota("L-1194D53C", 2), listed(2))
	if _, err := p.AvailableVCPUs(t.Context(), ids); err == nil || !errors.Is(err, aws.ErrNoClusterSlot) || errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("AvailableVCPUs without a slot = %v", err)
	}
}

func TestUnitAvailableVCPUsReadsRefusalsAsUnavailable(t *testing.T) {
	ok := []providertest.Rule{
		answer("L-1216C47A", map[string]any{"Quota": map[string]any{"Value": 8}}),
		answer("L-1194D53C", map[string]any{"Quota": map[string]any{"Value": 8}}),
		answer("eks list-clusters", map[string]any{"clusters": []string{}}),
	}
	tests := []struct {
		name     string
		override providertest.Rule
	}{
		{"the vCPU quota is denied", refuse("L-1216C47A", "AccessDenied")},
		{"the cluster quota is denied", refuse("L-1194D53C", "AccessDenied")},
		{"the cluster list is denied", refuse("eks list-clusters", "AccessDenied")},
		{"the vCPU quota is missing", answer("L-1216C47A", map[string]any{})},
		{"the cluster quota is negative", answer("L-1194D53C", map[string]any{"Quota": map[string]any{"Value": -1}})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, _ := adapter(t, append([]providertest.Rule{tt.override}, ok...)...)
			if _, err := p.AvailableVCPUs(t.Context(), ids); !errors.Is(err, provider.ErrUnavailable) {
				t.Errorf("AvailableVCPUs = %v, want ErrUnavailable", err)
			}
		})
	}
}

func TestUnitDeclaredVCPUsDeclaresNothing(t *testing.T) {
	p, rec := adapter(t)
	if n, declared, err := p.DeclaredVCPUs(t.Context(), ids, map[string]json.RawMessage{"name": json.RawMessage(`"x"`)}); n != 0 || declared || err != nil {
		t.Errorf("DeclaredVCPUs = %d, %t, %v", n, declared, err)
	}
	if len(rec.Commands()) != 0 {
		t.Errorf("DeclaredVCPUs ran %q", rec.Commands())
	}
}

func TestUnitRunningVCPUsSumsCoresTimesThreads(t *testing.T) {
	instance := func(cores, threads int) map[string]any {
		return map[string]any{"CpuOptions": map[string]any{"CoreCount": cores, "ThreadsPerCore": threads}}
	}
	p, rec := adapter(t, answer("ec2 describe-instances", map[string]any{"Reservations": []any{
		map[string]any{"Instances": []any{instance(2, 2), instance(4, 1)}},
		map[string]any{"Instances": []any{instance(8, 2)}},
	}}))
	if got, err := p.RunningVCPUs(t.Context(), ids, "iw-lab-owner"); err != nil || got != 24 {
		t.Fatalf("RunningVCPUs = %d, %v; want 24", got, err)
	}
	want := "aws ec2 describe-instances --filters Name=tag:io.infraweave.lab.owner,Values=iw-lab-owner Name=instance-state-name,Values=pending,running --region eu-west-1 --output json"
	if got := rec.Commands(); !slices.Equal(got, []string{want}) {
		t.Errorf("commands = %q, want %q", got, want)
	}
	p, _ = adapter(t, refuse("describe-instances", "UnauthorizedOperation"))
	if _, err := p.RunningVCPUs(t.Context(), ids, "iw-lab-owner"); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("RunningVCPUs refused = %v, want ErrUnavailable", err)
	}
}

func TestUnitClusterReadsNotFoundAsAbsentAndAnyOtherFailureAsUnavailable(t *testing.T) {
	tests := []struct {
		name string
		rule providertest.Rule
		want provider.ClusterState
		err  bool
	}{
		{"not found", refuse("eks describe-cluster", "An error occurred (ResourceNotFoundException)"), provider.ClusterAbsent, false},
		{"active", answer("eks describe-cluster", map[string]any{"cluster": map[string]string{"status": "ACTIVE"}}), provider.ClusterReady, false},
		{"creating", answer("eks describe-cluster", map[string]any{"cluster": map[string]string{"status": "CREATING"}}), provider.ClusterNotReady, false},
		{"deleting", answer("eks describe-cluster", map[string]any{"cluster": map[string]string{"status": "DELETING"}}), provider.ClusterNotReady, false},
		{"access denied", refuse("eks describe-cluster", "AccessDenied"), provider.ClusterAbsent, true},
		{"malformed", providertest.Rule{CLI: "aws", Match: []string{"eks"}, Stdout: "not json"}, provider.ClusterAbsent, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, rec := adapter(t, tt.rule)
			got, err := p.Cluster(t.Context(), ids, "run-workers")
			if tt.err != errors.Is(err, provider.ErrUnavailable) || (err == nil && got != tt.want) {
				t.Fatalf("Cluster = %s, %v; want %s, error %t", got, err, tt.want, tt.err)
			}
			if want := "aws eks describe-cluster --name run-workers --region eu-west-1 --output json"; rec.Commands()[0] != want {
				t.Errorf("command = %q, want %q", rec.Commands()[0], want)
			}
		})
	}
}

func TestUnitClusterIDAndCredentialNameTheCluster(t *testing.T) {
	p, _ := adapter(t)
	if got, want := p.ClusterID(ids, "run-workers"), "arn:aws:eks:eu-west-1:210987654321:cluster/run-workers"; got != want {
		t.Errorf("ClusterID = %q, want %q", got, want)
	}
	want := kube.Credential{Command: "aws", Args: []string{"eks", "get-token", "--cluster-name", "run-workers", "--region", "eu-west-1", "--output", "json"}}
	if got := p.ClusterCredential(ids, "run-workers"); got.Command != want.Command || !slices.Equal(got.Args, want.Args) || got.ProvideClusterInfo {
		t.Errorf("ClusterCredential = %+v, want %+v", got, want)
	}
}

func TestUnitPresentReadsUnparsableAndUnknownKindsAsPresent(t *testing.T) {
	p, rec := adapter(t)
	for _, id := range []string{"not-an-arn", arn("s3", "bucket-without-a-type"), arn("ec2", "vpc/vpc-live"), arn("ecs", "cluster")} {
		if got, err := p.Present(t.Context(), ids, provider.Resource{ID: id}); err != nil || !got {
			t.Errorf("Present(%s) = %t, %v; want true", id, got, err)
		}
	}
	if len(rec.Commands()) != 0 {
		t.Errorf("Present ran %q", rec.Commands())
	}
}

func TestUnitPresentReadsAnIncompleteAnswerAsUnavailable(t *testing.T) {
	for _, id := range []string{arn("ecs", "task-definition/td:1"), arn("kms", "key/k")} {
		p, _ := adapter(t, providertest.Rule{CLI: "aws", Stdout: "{}"})
		if _, err := p.Present(t.Context(), ids, provider.Resource{ID: id}); !errors.Is(err, provider.ErrUnavailable) {
			t.Errorf("Present(%s) with an empty answer = %v, want ErrUnavailable", id, err)
		}
	}
	p, _ := adapter(t, providertest.Rule{CLI: "aws", Stdout: `{"NatGateways": "none"}`})
	if _, err := p.Present(t.Context(), ids, provider.Resource{ID: arn("ec2", "natgateway/nat-1")}); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("Present with a mistyped answer = %v, want ErrUnavailable", err)
	}
}
