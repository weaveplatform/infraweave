package harness

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

const e2eProbe = "INFRAWEAVE_E2E_FEATURES_PROBE"

func TestUnitE2EFeaturesFailRatherThanSkipWithoutALabDeployment(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for manifest, want := range map[string]string{
		"": deployment.EnvLabManifest + " is not set",
		filepath.Join(t.TempDir(), "acceptance.json"): "read deployment manifest",
	} {
		cmd := exec.CommandContext(t.Context(), binary, "-test.run=^TestUnitE2EFeaturesProbe$", "-test.count=1")
		cmd.Env = append(os.Environ(), e2eProbe+"=1", deployment.EnvLabManifest+"="+manifest, EnvNoDocker+"=1")
		output, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(output), want) || strings.Contains(string(output), "SKIP") {
			t.Errorf("manifest %q: %v\n%s\nwant a failure naming %q", manifest, err, output, want)
		}
	}
}

func TestUnitE2EFeaturesProbe(t *testing.T) {
	if os.Getenv(e2eProbe) == "" {
		t.Skip("isolated TestE2EFeatures prerequisite probe")
	}
	E2EFeatures(t, nil)
}
