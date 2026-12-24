package managedcloudplatform

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/agent/executor/kubernetes"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/aws"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/azure"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/gcp"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

var (
	// clusterOutputBlock is a file's cluster output, up to the closing
	// brace at the start of a line.
	clusterOutputBlock = regexp.MustCompile(`(?s)output "cluster" \{\n(.*?)\n\}\n`)
	// passThrough is a cluster output that is its module's cluster output.
	passThrough = regexp.MustCompile(`^\s*value\s*=\s*module\.cluster\.cluster\s*$`)
	// outputKey is a top-level key of a cluster output object: the
	// module's own, or one a root merges into it.
	outputKey = regexp.MustCompile(`(?m)^    ([a-z_]+)\s*=`)
)

// uncommented is src without its comment lines.
func uncommented(src string) string {
	var code []string
	for _, line := range strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") {
			code = append(code, line)
		}
	}
	return strings.Join(code, "\n")
}

// clusterOutputOf is the body of the file's cluster output.
func clusterOutputOf(t *testing.T, path string) string {
	t.Helper()
	raw, err := repofiles.Read(t, path)
	if err != nil {
		t.Fatal(err)
	}
	m := clusterOutputBlock.FindStringSubmatch(uncommented(string(raw)))
	if m == nil {
		t.Fatalf("%s declares no cluster output", path)
	}
	return m[1]
}

// Each worker cluster root's cluster output is its module's, unchanged,
// and holds exactly the keys checkCluster requires: preflight reads the
// node pools from the cluster inputs, so a root adds nothing to it.
func TestUnitEachWorkerClusterRootOutputsExactlyTheClusterKeys(t *testing.T) {
	t.Parallel()
	for _, cloud := range []string{"aws", "azure", "gcp"} {
		t.Run(cloud, func(t *testing.T) {
			t.Parallel()
			root := "test/terraform/cloud/workers/" + cloud + "/cluster/outputs.tf"
			module := "deploy/terraform/modules/workers/" + cloud + "/cluster/outputs.tf"
			moduleKeys := outputKey.FindAllStringSubmatch(clusterOutputOf(t, module), -1)
			if len(moduleKeys) == 0 {
				t.Fatalf("%s's cluster output names no key", module)
			}
			shape := map[string]json.RawMessage{}
			for _, k := range moduleKeys {
				shape[k[1]] = json.RawMessage("null")
			}
			body := clusterOutputOf(t, root)
			if !passThrough.MatchString(body) {
				t.Errorf("%s's cluster output is not module.cluster.cluster unchanged", root)
				for _, k := range outputKey.FindAllStringSubmatch(body, -1) {
					shape[k[1]] = json.RawMessage("null")
				}
			}
			raw, _ := json.Marshal(shape) //nolint:errchkjson // a map of raw messages always encodes
			if _, err := exactKeys(raw, "the cluster output", clusterKeys...); err != nil {
				t.Errorf("%s: %v", root, err)
			}
		})
	}
}

// identifiersObject is the identifiers object of a file's cloud variable.
var (
	identifiersObject = regexp.MustCompile(`(?s)variable "cloud" \{.*?identifiers\s*=\s*object\(\{(.*?)\}\)`)
	objectKey         = regexp.MustCompile(`([a-z_]+)\s*=\s*string`)
)

// Terraform drops an object attribute its type does not declare, and
// checkHosting holds the hosting output's identifiers to the ones it gave:
// each worker root and module declares exactly its provider's required
// identifiers, which workerCloud gives them.
func TestUnitEachWorkerRootDeclaresItsProvidersRequiredIdentifiers(t *testing.T) {
	t.Parallel()
	for _, pr := range []provider.Provider{aws.New(provider.CLI{}, t.TempDir()), azure.New(provider.CLI{}), gcp.New(provider.CLI{})} {
		var want []string
		for _, k := range pr.IdentifierKeys() {
			if !k.Optional {
				want = append(want, k.Name)
			}
		}
		slices.Sort(want)
		cloud := pr.ID()
		for _, file := range []string{
			"test/terraform/cloud/workers/" + cloud + "/cluster/variables.tf",
			"test/terraform/cloud/workers/" + cloud + "/deployment/variables.tf",
			"deploy/terraform/modules/workers/" + cloud + "/cluster/variables.tf",
			"deploy/terraform/modules/workers/" + cloud + "/variables.tf",
		} {
			raw, err := repofiles.Read(t, file)
			if err != nil {
				t.Fatal(err)
			}
			m := identifiersObject.FindStringSubmatch(uncommented(string(raw)))
			if m == nil {
				t.Errorf("%s declares no cloud identifiers object", file)
				continue
			}
			var got []string
			for _, k := range objectKey.FindAllStringSubmatch(m[1], -1) {
				got = append(got, k[1])
			}
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Errorf("%s declares the identifiers %q, want %s's required %q", file, got, cloud, want)
			}
		}
	}
}

// EKS Auto Mode moves Pods off a node it can do without, and the run whose
// Pod it moves fails as evicted, whatever the Pod requests. Only a
// disruption budget the run Pods always exhaust keeps it from taking one.
func TestUnitTheEKSRootKeepsAutoModeFromEvictingARunningRun(t *testing.T) {
	t.Parallel()
	raw, err := repofiles.Read(t, "test/terraform/cloud/workers/aws/deployment/disruption.tf")
	if err != nil {
		t.Fatal(err)
	}
	code := uncommented(string(raw))
	for what, want := range map[string]*regexp.Regexp{
		"a budget":                regexp.MustCompile(`resource "kubernetes_pod_disruption_budget_v1" "runs"`),
		"the installation's Pods": regexp.MustCompile(`namespace\s*=\s*var\.namespace\.name`),
		"every run Pod's label":   regexp.MustCompile(`key\s*=\s*"` + regexp.QuoteMeta(kubernetes.LabelRun) + `"\s*\n\s*operator\s*=\s*"Exists"`),
		"more Pods than ever run": regexp.MustCompile(`min_available\s*=\s*"?[0-9]{5,}"?\n`),
	} {
		if !want.MatchString(code) {
			t.Errorf("the disruption budget does not name %s", what)
		}
	}
}
