package harness

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// featuresProbe names the entry TestUnitFeaturesProbe runs.
const featuresProbe = "INFRAWEAVE_FEATURES_PROBE"

func TestUnitE2EFeaturesFailRatherThanSkipWithoutALabDeployment(t *testing.T) {
	cases := map[string]string{
		"": deployment.EnvManifest + " is not set",
		filepath.Join(t.TempDir(), "acceptance.json"): "read deployment manifest",
	}
	if ownerOnlyFiles {
		// A policies run deploys Docker services, so its manifest without
		// them is refused, naming the section.
		unusable := filepath.Join(t.TempDir(), "acceptance.json")
		if err := os.WriteFile(
			unusable,
			[]byte(`{"schema":`+strconv.Itoa(deployment.Schema)+`,"owner":"iw-lab-test","capabilityProfile":"local-machine/policy-workflows"}`),
			0o600,
		); err != nil {
			t.Fatal(err)
		}
		cases[unusable] = "deployment manifest services: missing"
	}
	for manifest, want := range cases {
		output, failed := probeFeatures(t, "e2e", deployment.EnvManifest+"="+manifest)
		if !failed || !strings.Contains(output, want) || strings.Contains(output, "SKIP") || strings.Contains(output, "scenario order seed") {
			t.Errorf("manifest %q:\n%s\nwant a failure naming %q before any scenario, never a skip", manifest, output, want)
		}
	}
}

func TestUnitAccFeaturesRefuseADeploymentManifest(t *testing.T) {
	output, failed := probeFeatures(t, "acc", deployment.EnvManifest+"="+filepath.Join(t.TempDir(), "acceptance.json"))
	if !failed || !strings.Contains(output, "TestAccFeatures serves local-testcontainers") || strings.Contains(output, "scenario order seed") {
		t.Errorf("Features with a deployment manifest:\n%s\nwant it refused before any scenario, naming TestE2EFeatures", output)
	}
}

// probeFeatures reruns this test binary's TestUnitFeaturesProbe with
// entry, "e2e" or "acc", and env, without Docker, and returns its output
// and whether it failed.
func probeFeatures(t *testing.T, entry string, env ...string) (string, bool) {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), binary, "-test.run=^TestUnitFeaturesProbe$", "-test.count=1", "-test.v")
	cmd.Env = append(append(os.Environ(), featuresProbe+"="+entry, EnvNoDocker+"=1"), env...)
	output, err := cmd.CombinedOutput()
	return string(output), err != nil
}

func TestUnitFeaturesProbe(t *testing.T) {
	switch os.Getenv(featuresProbe) {
	case "e2e":
		E2EFeatures(t, nil)
	case "acc":
		Features(t, nil)
	default:
		t.Skip("isolated features entry probe")
	}
}
