package terraform_test

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
)

// environment is the environment of the first command a stage started
// from base.
func environment(t *testing.T, base []string) []string {
	t.Helper()
	f := &fake{}
	s, _ := stage(t, f)
	s.Env = base
	if err := s.Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	return f.calls[0].env
}

// An infraweave-lab run under --fips sets Go's FIPS-only mode for itself;
// Terraform, whose S3 backend and provider installer use MD5 and SHA-1,
// never inherits it.
func TestUnitStageEnvironmentNeverCarriesFIPSOnly(t *testing.T) {
	for _, base := range [][]string{
		{"PATH=/bin", "GOFIPS140=certified", "GODEBUG=fips140=only"},
		{"PATH=/bin", "GOFIPS140=latest", "GODEBUG=fips140=on"},
		{"PATH=/bin", "GODEBUG= fips140=only ,"},
	} {
		env := environment(t, base)
		for _, kv := range env {
			key, value, _ := strings.Cut(kv, "=")
			if key == "GOFIPS140" || key == "GODEBUG" && strings.Contains(value, "fips140") {
				t.Errorf("from %q Terraform starts with %s", base, kv)
			}
		}
		if !slices.Contains(env, "PATH=/bin") {
			t.Errorf("from %q Terraform lost PATH: %q", base, env)
		}
	}
}

func TestUnitStageEnvironmentKeepsOtherGODEBUGSettings(t *testing.T) {
	env := environment(t, []string{"GODEBUG=http2client=0,fips140=only,tlsrsakex=1", "PATH=/bin"})
	want := []string{"GODEBUG=http2client=0,tlsrsakex=1", "PATH=/bin"}
	if diff := cmp.Diff(want, env[:2]); diff != "" {
		t.Errorf("environment (-want +got):\n%s", diff)
	}
	env = environment(t, []string{"GODEBUG=http2client=0", "PATH=/bin"})
	if !slices.Contains(env, "GODEBUG=http2client=0") {
		t.Errorf("a GODEBUG without fips140 changed: %q", env)
	}
}

// Up writes the variables file before Written runs and before init, and
// runs Attempted after an apply whether it passed or failed.
func TestUnitUpHandsTheVariablesOverBeforeInitAndTheStateAfterEveryApply(t *testing.T) {
	for _, failApply := range []bool{false, true} {
		answer := planning("{}")
		var hooks []string
		f := &fake{answer: func(args []string, stdout, stderr io.Writer) int {
			hooks = append(hooks, args[1])
			if failApply && args[1] == "apply" {
				return 1
			}
			return answer(args, stdout, stderr)
		}}
		s, _ := stage(t, f)
		saved := errors.New("state not saved")
		_, err := s.Up(t.Context(), terraform.Up{
			Variables: map[string]string{"owner": owner}, Output: "out",
			Written: func() error {
				if _, err := os.Stat(filepath.Join(s.Directory, terraform.VariablesFile)); err != nil {
					t.Errorf("Written ran before the variables file was written: %v", err)
				}
				hooks = append(hooks, "written")
				return nil
			},
			Attempted: func() error { hooks = append(hooks, "attempted"); return saved },
		})
		if !errors.Is(err, saved) {
			t.Errorf("a failed Attempted did not fail Up: %v", err)
		}
		if failApply && !errors.Is(err, terraform.ErrFailed) {
			t.Errorf("the failed apply's error is lost: %v", err)
		}
		if diff := cmp.Diff([]string{"written", "init", "plan", "apply", "attempted"}, hooks); diff != "" {
			t.Errorf("order with a failed apply %v (-want +got):\n%s", failApply, diff)
		}
	}
	f := &fake{}
	s, _ := stage(t, f)
	refused := errors.New("variables not saved")
	if _, err := s.Up(t.Context(), terraform.Up{Variables: map[string]string{}, Written: func() error { return refused }}); !errors.Is(err, refused) {
		t.Errorf("Up went on after Written failed: %v", err)
	}
	if len(f.calls) != 0 {
		t.Errorf("Terraform ran after Written failed: %v", f.verbs())
	}
}
