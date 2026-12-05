package cloudplatform_test

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/aws"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/azure"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/google"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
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
		name, cloud, command, response, problem string
	}{
		{name: "all ready"},
		{name: "required input missing", cloud: "google", problem: "google: invalid cloud inputs: no private inputs file"},
		{name: "different account", command: "aws sts get-caller-identity", response: `{"Account":"000000000000"}`, problem: "aws: credentials: the provider identity does not match"},
		{name: "short quota", command: "az vm list-usage", response: `[{"name":{"value":"cores"},"limit":20,"currentValue":5}]`, problem: "azure: quota: regional vCPU quota is missing or below"},
		{name: "unknown usage", command: "gcloud compute regions describe", response: `{"quotas":[{"metric":"CPUS","limit":32}]}`, problem: "google: quota: regional vCPU quota is missing or below"},
		{name: "existing cluster unavailable", command: "gcloud container clusters describe", response: `{"status":"STOPPING"}`, problem: "google: existing cluster: the existing cluster did not match the inputs or was not ready"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			paths := workerInputs(t)
			delete(paths, tc.cloud)
			runner := &cliRunner{t: t, overrides: map[string]string{tc.command: tc.response}}
			providers := map[string]cloudplatform.Provider{
				"aws": aws.Provider{Runner: runner}, "azure": azure.Provider{Runner: runner}, "google": google.Provider{Runner: runner},
			}
			inputs, err := cloudplatform.Preflight(t.Context(), repofiles.Root(t), s, paths, providers)
			if tc.problem != "" {
				if inputs != nil || !errors.Is(err, cloudplatform.ErrPreflight) || !strings.Contains(err.Error(), tc.problem) ||
					strings.Contains(err.Error(), "000000000000") {
					t.Fatalf("expected %q without any usable inputs or identifiers, got %v", tc.problem, err)
				}
				return
			}
			if err != nil || len(inputs) != 3 || runner.calls != 9 || inputs["aws"].Platform == nil || inputs["azure"].Platform != nil {
				t.Fatalf("want all three checked, with AWS hosting, got %d inputs, %d calls, %v", len(inputs), runner.calls, err)
			}
		})
	}
}

func workerInputs(t *testing.T) map[string]string {
	t.Helper()
	const format = `{
  "cloud":{"provider":%q,"identifiers":%s},
  "cluster":{},"platform":{},
  "deployment":{"cluster":{"mode":"existing","name":"lab-workers","existing_id":%q},
  "pools":[{"mode":"Managed","capacity":2}]}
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
	t         *testing.T
	overrides map[string]string
	calls     int
}

func (r *cliRunner) Start(spec command.Spec) (command.Process, error) {
	r.t.Helper()
	r.calls++
	if spec.Bound != time.Minute || spec.Stderr != nil || spec.Stdin != nil {
		r.t.Fatalf("a cloud CLI request must be bounded and keep stderr private: %s", spec.Path)
	}
	call := strings.Join(append([]string{spec.Path}, spec.Args...), " ")
	for _, fixture := range []struct{ command, response string }{
		{"aws sts get-caller-identity", `{"Account":"123456789012"}`},
		{"aws service-quotas get-service-quota --service-code ec2 --quota-code L-1216C47A --region eu-north-1", `{"Quota":{"Value":32}}`},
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
		reply := fixture.response
		for prefix, override := range r.overrides {
			if prefix != "" && strings.HasPrefix(call, prefix+" ") {
				reply = override
			}
		}
		if _, err := io.WriteString(spec.Stdout, reply); err != nil {
			return nil, err
		}
		done := make(chan struct{})
		close(done)
		return finished{done}, nil
	}
	r.t.Fatalf("unexpected CLI command: %s", call)
	return nil, errors.New("unexpected CLI command")
}

type finished struct{ done <-chan struct{} }

func (p finished) Done() <-chan struct{}                      { return p.done }
func (finished) Wait() error                                  { return nil }
func (finished) Terminate(time.Duration, time.Duration) error { return nil }
