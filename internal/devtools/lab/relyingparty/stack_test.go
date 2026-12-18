package relyingparty_test

import (
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/relyingparty"
)

// Every relying party of each root names the stack whose runs a proof
// makes against it, a fed-<cloud>- slug, since the deployment manifest
// refuses one with no stack.
func TestUnitEveryRelyingPartyOfTheRootsNamesItsStack(t *testing.T) {
	t.Parallel()
	for cloud, root := range map[string]struct {
		dir, inputs string
		load        func(*testing.T) relyingparty.Root
	}{
		"aws":   {awsRoot, awsInputs, loadAWS},
		"azure": {azureRoot, azureInputs, loadAzure},
		"gcp":   {gcpRoot, gcpInputs, loadGCP},
	} {
		t.Run(cloud, func(t *testing.T) {
			t.Parallel()
			e := evaluate(t, root.load(t), inputsOf(t, root.inputs))
			if len(e.RelyingParties) == 0 {
				t.Fatalf("%s prints no relying party", root.dir)
			}
			for _, rp := range e.RelyingParties {
				if !strings.HasPrefix(rp.Stack, "fed-"+cloud+"-") || rp.Stack == "fed-"+cloud+"-" {
					t.Errorf("%s: stack %q, want a fed-%s- slug", rp.Name, rp.Stack, cloud)
				}
			}
		})
	}
}
