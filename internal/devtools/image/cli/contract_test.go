package cli

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/image/runnerimage"
)

func TestUnitRunnerContractNeedsAKindAndAReference(t *testing.T) {
	for _, args := range [][]string{
		{"runner", "contract", "pulumi"},
		{"runner", "contract", "pulumi", "ref", "extra"},
	} {
		r := &recorder{}
		if _, err := runIn(t, t.TempDir(), r, args...); err == nil || len(r.calls) != 0 {
			t.Errorf("%v: %v, ran %v", args, err, r.calls)
		}
	}
	r := &recorder{}
	_, err := runIn(t, t.TempDir(), r, "runner", "contract", "pulumi", "ref")
	if !errors.Is(err, runnerimage.ErrRunnerImage) || !strings.Contains(err.Error(), "none of the platforms") || len(r.calls) != 0 {
		t.Errorf("without a platform: %v, ran %v", err, r.calls)
	}
	t.Setenv(EnvPrefix+"_RUNNER_CONTRACT_VERSION", "3.281.0")
	_, err = runIn(t, t.TempDir(), r, "runner", "contract", "pulumi", "infraweave.test/infraweave-runner-pulumi:check", "--platform", "linux/arm64")
	if !errors.Is(err, errStopped) || len(r.calls) != 1 {
		t.Fatalf("pulumi: %v, ran %v; want docker run first", err, r.calls)
	}
	args := r.calls[0].Args
	if r.calls[0].Path != "docker" || args[0] != "run" || !slices.Contains(args, "linux/arm64") ||
		!slices.Contains(args, "RUNNER_TOOL_VERSION=3.281.0") || !slices.Contains(args, "infraweave.test/infraweave-runner-pulumi:check") {
		t.Errorf("ran %s %v", r.calls[0].Path, args)
	}
}
