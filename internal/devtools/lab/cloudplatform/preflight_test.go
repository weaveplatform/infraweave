package cloudplatform_test

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/aws"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/azure"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/google"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
	"github.com/weaveplatform/infraweave/test/lab/suite"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

const (
	awsCluster    = "arn:aws:eks:eu-north-1:123456789012:cluster/lab-workers"
	azureCluster  = "/subscriptions/97507e1c-12ad-4826-bc44-6d043bd32889/resourceGroups/lab_group/providers/Microsoft.ContainerService/managedClusters/lab-workers"
	googleCluster = "projects/lab-project/locations/europe-west1/clusters/lab-workers"
)

func TestUnitPreflightRequiresEverySelectedCloud(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the managed cloud runner requires POSIX private file modes")
	}
	t.Parallel()
	catalog, err := suite.Load()
	if err != nil {
		t.Fatal(err)
	}
	s, err := catalog.Suite("workers-multicloud")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, cloud, command, response, problem, forbid string
		fail                                            bool
	}{
		{name: "all ready"},
		{name: "required input missing", cloud: "google", problem: "google: invalid cloud inputs: no private inputs file"},
		{
			name: "AWS credentials absent", command: "aws sts get-caller-identity", fail: true,
			problem: "aws: credentials: aws sts: provider CLI could not verify", forbid: "aws service-quotas",
		},
		{
			name: "different AWS account", command: "aws sts get-caller-identity", response: `{"Account":"000000000000"}`,
			problem: "aws: credentials: the provider identity does not match", forbid: "aws service-quotas",
		},
		{
			name: "Azure credentials absent", command: "az account show", fail: true,
			problem: "azure: credentials: az account: provider CLI could not verify", forbid: "az vm list-usage",
		},
		{
			name: "different Entra tenant", command: "az account show",
			response: `{"id":"97507e1c-12ad-4826-bc44-6d043bd32889","tenantId":"00000000-0000-4000-8000-000000000001"}`,
			problem:  "azure: credentials: the provider identity does not match", forbid: "az vm list-usage",
		},
		{
			name: "Google credentials absent", command: "gcloud projects describe", fail: true,
			problem: "google: credentials: gcloud projects: provider CLI could not verify", forbid: "gcloud compute regions describe",
		},
		{
			name: "different Google project", command: "gcloud projects describe", response: `{"projectNumber":"000000000000","lifecycleState":"ACTIVE"}`,
			problem: "google: credentials: the provider identity does not match", forbid: "gcloud compute regions describe",
		},
		{name: "short quota", command: "az vm list-usage", response: `[{"name":{"value":"cores"},"limit":20,"currentValue":5}]`, problem: "azure: quota: regional vCPU quota is missing or below"},
		{name: "quota reported for a different metric", command: "az vm list-usage", response: `[{"name":{"value":"virtualMachines"},"limit":40,"currentValue":3}]`, problem: "azure: quota: regional vCPU quota is missing or below", forbid: "az aks show"},
		{name: "unknown usage", command: "gcloud compute regions describe", response: `{"quotas":[{"metric":"CPUS","limit":32}]}`, problem: "google: quota: regional vCPU quota is missing or below"},
		{name: "no regional CPU quota", command: "gcloud compute regions describe", response: `{"quotas":[{"metric":"DISKS_TOTAL_GB","limit":1000,"usage":20}]}`, problem: "google: quota: regional vCPU quota is missing or below", forbid: "gcloud container clusters describe"},
		{name: "EKS cluster query denied", command: "aws eks describe-cluster", fail: true, problem: "aws: existing cluster: aws eks: provider CLI could not verify"},
		{name: "AKS cluster stopped", command: "az aks show", response: fmt.Sprintf(`{"id":%q,"provisioningState":"Succeeded","powerState":{"code":"Stopped"}}`, azureCluster), problem: "azure: existing cluster: the existing cluster did not match the inputs or was not ready"},
		{name: "AKS query denied", command: "az aks show", fail: true, problem: "azure: existing cluster: az aks: provider CLI could not verify"},
		{name: "existing cluster unavailable", command: "gcloud container clusters describe", response: `{"status":"STOPPING"}`, problem: "google: existing cluster: the existing cluster did not match the inputs or was not ready"},
		{name: "GKE query denied", command: "gcloud container clusters describe", fail: true, problem: "google: existing cluster: gcloud container: provider CLI could not verify"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			paths := workerInputs(t)
			delete(paths, tc.cloud)
			runner := &cliRunner{t: t, overrides: map[string]string{tc.command: tc.response}}
			if tc.fail {
				runner.failPrefix = tc.command
			}
			providers := map[string]cloudplatform.Provider{
				"aws": aws.Provider{Runner: runner}, "azure": azure.Provider{Runner: runner}, "google": google.Provider{Runner: runner},
			}
			inputs, err := cloudplatform.Preflight(t.Context(), repofiles.Root(t), s, paths, providers)
			if tc.problem != "" {
				if inputs != nil || !errors.Is(err, cloudplatform.ErrPreflight) || !strings.Contains(err.Error(), tc.problem) ||
					strings.Contains(err.Error(), "000000000000") || strings.Contains(err.Error(), "00000000-0000-4000") {
					t.Fatalf("expected %q without any usable inputs or identifiers, got %v", tc.problem, err)
				}
				if tc.forbid != "" && slices.ContainsFunc(runner.calls, func(call string) bool { return strings.HasPrefix(call, tc.forbid+" ") }) {
					t.Fatalf("preflight checked %s after rejecting the credentials", tc.forbid)
				}
				return
			}
			if err != nil || len(inputs) != 3 || len(runner.calls) != 9 || inputs["aws"].Platform == nil || inputs["azure"].Platform != nil {
				t.Fatalf("want all three checked, with AWS hosting, got %d inputs, %d calls, %v", len(inputs), len(runner.calls), err)
			}
		})
	}
}

func TestUnitCloudProvidersConfigureFreshKubernetesCredentials(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		provider cloudplatform.ClusterAccess
		ids      map[string]string
		want     kube.Credential
	}{
		{
			name: "EKS", provider: aws.Provider{}, ids: map[string]string{"region": "eu-north-1"},
			want: kube.Credential{Command: "aws", Args: []string{"eks", "get-token", "--cluster-name", "lab-workers", "--region", "eu-north-1", "--output", "json", "--no-cli-pager"}},
		},
		{
			name: "AKS", provider: azure.Provider{},
			want: kube.Credential{Command: "kubelogin", Args: []string{"get-token", "--login", "azurecli", "--server-id", "6dae42f8-4368-4678-94ff-3960e28e3630"}},
		},
		{
			name: "GKE", provider: google.Provider{}, want: kube.Credential{Command: "gke-gcloud-auth-plugin", ProvideClusterInfo: true},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := tc.provider.ClusterCredential(tc.ids, "lab-workers")
			if got.Command != tc.want.Command || !slices.Equal(got.Args, tc.want.Args) || got.ProvideClusterInfo != tc.want.ProvideClusterInfo {
				t.Fatalf("credential plugin = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestUnitAWSCreatingAClusterRequiresQuotaHeadroom(t *testing.T) {
	t.Parallel()
	const (
		ec2Quota = "aws service-quotas get-service-quota --service-code ec2"
		eksQuota = "aws service-quotas get-service-quota --service-code eks"
		clusters = "aws eks list-clusters"
	)
	for _, tc := range []struct {
		name, command, output, problem string
		calls                          int
		fail                           bool
	}{
		{name: "room for one cluster", calls: 3},
		{name: "insufficient vCPUs", command: ec2Quota, output: `{"Quota":{"Value":15}}`, problem: "regional vCPU quota", calls: 1},
		{name: "unreported EKS quota", command: eksQuota, output: `{"Quota":{}}`, problem: "quota value missing", calls: 2},
		{name: "full EKS quota", command: clusters, output: `{"clusters":["first","second"]}`, problem: "EKS cluster quota has no headroom", calls: 3},
		{name: "unknown EKS usage", command: clusters, output: `{"clusters":null}`, problem: "EKS cluster quota has no headroom", calls: 3},
		{name: "vCPU quota read denied", command: ec2Quota, problem: "provider CLI could not verify", calls: 1, fail: true},
		{name: "cluster list denied", command: clusters, problem: "provider CLI could not verify", calls: 3, fail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			runner := &cliRunner{t: t, overrides: map[string]string{tc.command: tc.output}}
			if tc.fail {
				runner.failPrefix = tc.command
			}
			p := aws.Provider{Runner: runner}
			err := p.CheckQuota(t.Context(), map[string]string{"region": "eu-north-1"}, 16, true)
			if tc.problem == "" && err != nil || tc.problem != "" && (err == nil || !strings.Contains(err.Error(), tc.problem)) ||
				len(runner.calls) != tc.calls {
				t.Fatalf("AWS quota preflight made %d calls and returned %v", len(runner.calls), err)
			}
		})
	}
}

func TestUnitPreflightChecksTerraformLocksBeforeProviderCredentials(t *testing.T) {
	t.Parallel()
	catalog, err := suite.Load()
	if err != nil {
		t.Fatal(err)
	}
	selected, err := catalog.Suite("workers-aws")
	if err != nil {
		t.Fatal(err)
	}
	repository := t.TempDir()
	cluster := filepath.Join(repository, "test", "terraform", "cloud", "workers", "aws", "cluster")
	if err := os.MkdirAll(cluster, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cluster, "versions.tf"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	runner := &cliRunner{t: t}
	providers := map[string]cloudplatform.Provider{"aws": aws.Provider{Runner: runner}}
	inputs, err := cloudplatform.Preflight(t.Context(), repository, selected, nil, providers)
	if inputs != nil || !errors.Is(err, cloudplatform.ErrPreflight) ||
		!strings.Contains(err.Error(), "aws: cloud preflight failed: cluster requires .terraform.lock.hcl") || len(runner.calls) != 0 {
		t.Fatalf("missing cluster lock should stop preflight before credentials: %v (%d calls)", err, len(runner.calls))
	}
}

func workerInputs(t *testing.T) map[string]string {
	t.Helper()
	const format = `{
  "cloud":{"provider":%q,"identifiers":%s},
  "cluster":{},"platform":{},
  "deployment":{"cluster":{"mode":"existing","name":"lab-workers","existing_id":%q},
  "namespace":{"name":"lab-workers","setup_owned":false},
  "management_credentials_ref":{"name":"controller","id_key":"key-id","secret_key":"key-secret"},
  "pools":[{"mode":"Managed","capacity":2,"resource_name":"lab","credentials_ref":"lab-key"}]}
}`
	paths := make(map[string]string)
	for _, fixture := range []struct{ cloud, identifiers, cluster string }{
		{"aws", `{"region":"eu-north-1","account_id":"123456789012"}`, awsCluster},
		{"azure", `{"tenant_id":"d604b54e-ce17-477a-8586-df237e5185bc","subscription_id":"97507e1c-12ad-4826-bc44-6d043bd32889","location":"uksouth","resource_group_name":"lab_group"}`, azureCluster},
		{"google", `{"project_id":"lab-project","project_number":"111222333444","location":"europe-west1"}`, googleCluster},
	} {
		path := filepath.Join(t.TempDir(), "inputs.json")
		raw := fmt.Sprintf(format, fixture.cloud, fixture.identifiers, fixture.cluster)
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		paths[fixture.cloud] = path
	}
	return paths
}

type cliRunner struct {
	t          *testing.T
	overrides  map[string]string
	failPrefix string
	calls      []string
}

func (r *cliRunner) Start(spec command.Spec) (command.Process, error) {
	r.t.Helper()
	if spec.Bound != time.Minute || spec.Stderr != nil || spec.Stdin != nil {
		r.t.Fatalf("a cloud CLI request must be bounded and keep stderr private: %s", spec.Path)
	}
	call := strings.Join(append([]string{spec.Path}, spec.Args...), " ")
	r.calls = append(r.calls, call)
	for _, fixture := range []struct{ command, response string }{
		{"aws sts get-caller-identity --region eu-north-1", `{"Account":"123456789012"}`},
		{"aws service-quotas get-service-quota --service-code ec2 --quota-code L-1216C47A --region eu-north-1", `{"Quota":{"Value":32}}`},
		{"aws service-quotas get-service-quota --service-code eks --quota-code L-1194D53C --region eu-north-1", `{"Quota":{"Value":2}}`},
		{"aws eks list-clusters --region eu-north-1", `{"clusters":["first"]}`},
		{"aws eks describe-cluster --name lab-workers --region eu-north-1", fmt.Sprintf(`{"cluster":{"status":"ACTIVE","arn":%q}}`, awsCluster)},
		{"az account show --subscription 97507e1c-12ad-4826-bc44-6d043bd32889", `{"id":"97507e1c-12ad-4826-bc44-6d043bd32889","tenantId":"d604b54e-ce17-477a-8586-df237e5185bc"}`},
		{"az vm list-usage", `[{"name":{"value":"cores"},"limit":20,"currentValue":4}]`},
		{"az aks show", fmt.Sprintf(`{"id":%q,"provisioningState":"Succeeded","powerState":{"code":"Running"}}`, azureCluster)},
		{"gcloud projects describe lab-project", `{"projectNumber":"111222333444","lifecycleState":"ACTIVE"}`},
		{"gcloud compute regions describe", `{"quotas":[{"metric":"CPUS","limit":32,"usage":16}]}`},
		{"gcloud container clusters describe", `{"status":"RUNNING"}`},
	} {
		if !strings.HasPrefix(call, fixture.command+" ") {
			continue
		}
		done := make(chan struct{})
		close(done)
		if r.failPrefix != "" && strings.HasPrefix(call, r.failPrefix+" ") {
			return finished{done: done, err: &command.ExitError{Code: 1}}, nil
		}
		reply := fixture.response
		for prefix, override := range r.overrides {
			if prefix != "" && strings.HasPrefix(call, prefix+" ") {
				reply = override
			}
		}
		if _, err := io.WriteString(spec.Stdout, reply); err != nil {
			return nil, err
		}
		return finished{done: done}, nil
	}
	r.t.Fatalf("unexpected CLI command: %s", call)
	return nil, errors.New("unexpected CLI command")
}

type finished struct {
	done <-chan struct{}
	err  error
}

func (p finished) Done() <-chan struct{}                      { return p.done }
func (p finished) Wait() error                                { return p.err }
func (finished) Terminate(time.Duration, time.Duration) error { return nil }
