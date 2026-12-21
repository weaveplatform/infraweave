package managedcloudplatform

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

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
