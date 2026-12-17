package localdockerservices_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// passedReport is a cucumber report of one gherkin feature scenario whose
// step passed.
const passedReport = `[{"uri": "features/policies/a.feature", "elements": [{"type": "scenario", "steps": [{"result": {"status": "passed"}}]}]}]`

// goTool stands in for git and go: go test writes report and exits with
// code, or, with block, runs until it is terminated.
type goTool struct {
	report string
	code   int
	block  bool
	// started receives the go test command once it starts.
	started chan command.Spec
}

func (g *goTool) Start(s command.Spec) (command.Process, error) {
	p := &process{done: make(chan struct{})}
	out := writer(s.Stdout)
	switch {
	case slices.Contains(s.Args, "rev-parse"):
		_, _ = io.WriteString(out, "0123456789abcdef0123456789abcdef01234567\n")
	case slices.Contains(s.Args, "list"):
		_, _ = io.WriteString(out, "v1.23.0\n")
	case s.Args[0] == "test":
		if g.started != nil {
			g.started <- s
		}
		if g.block {
			p.err = &command.ExitError{Code: -1}
			return p, nil
		}
		for _, kv := range s.Env {
			if file, ok := strings.CutPrefix(kv, acceptancerun.EnvCucumber+"="); ok && g.report != "" {
				if err := os.WriteFile(file, []byte(g.report), 0o600); err != nil {
					return nil, err
				}
			}
		}
		if g.code != 0 {
			p.err = &command.ExitError{Code: g.code}
		}
	}
	close(p.done)
	return p, nil
}

// runProfile runs the policy-workflows capability profile on the
// infrastructure of h, as infraweave-lab run does, and returns its result
// and error.
func runProfile(ctx context.Context, t *testing.T, h *host, g *goTool) (string, journal.Result, error) {
	t.Helper()
	if h.services == nil {
		h.services = &services{answers: []string{"200"}}
	}
	o := acceptancerun.Options{
		Suite: suiteNamed(t, "local-machine/policy-workflows"), Platform: capabilityprofile.InfrastructureLocalDockerServices, Root: t.TempDir(),
		Directory: t.TempDir(), FIPS: true, Environ: []string{"PATH=/bin", acceptancerun.EnvBinary + "=/stale"},
	}
	var progress strings.Builder
	l := acceptancerun.Lab{Commands: g, Go: "go", Git: "git", Progress: evidence.NewProgress(&progress, &evidence.Redactor{})}
	result, err := l.Run(ctx, h.platform(root(t)), o)
	return o.Directory, result, err
}

// recorded reads the run's result.json as a map, so its keys are what a
// reader of the file sees.
func recorded(t *testing.T, directory string) map[string]any {
	t.Helper()
	var r map[string]any
	readJSON(t, filepath.Join(directory, journal.ResultFile), &r)
	return r
}

func TestUnitFailedAndSuccessfulRunsAlwaysCleanUp(t *testing.T) {
	for _, code := range []int{0, 1} {
		h := newHost(t)
		g := &goTool{report: passedReport, code: code, started: make(chan command.Spec, 1)}
		directory, _, err := runProfile(t.Context(), t, h, g)
		if (err == nil) != (code == 0) {
			t.Errorf("go test exiting %d: %v", code, err)
		}
		test := <-g.started
		for _, want := range []string{
			"GOFIPS140=certified", "GODEBUG=fips140=only", acceptancerun.EnvRequireDocker + "=1",
			deployment.EnvManifest + "=" + filepath.Join(directory, acceptancerun.ManifestFile),
		} {
			if !slices.Contains(test.Env, want) {
				t.Errorf("go test's environment lacks %s: %v", want, test.Env)
			}
		}
		if slices.ContainsFunc(test.Env, func(kv string) bool { return strings.HasPrefix(kv, acceptancerun.EnvBinary+"=") }) {
			t.Errorf("go test inherited %s", acceptancerun.EnvBinary)
		}
		if !h.ran("terraform destroy") || h.applied {
			t.Errorf("go test exiting %d: not destroyed: %v", code, h.verbs())
		}
		r := recorded(t, directory)
		cleanup, _ := r["cleanup"].(map[string]any)
		if r["passed"] != (code == 0) || cleanup["passed"] != true || r["terraformVersion"] != deps.Terraform.Version ||
			r["capabilityProfile"] != "local-machine/policy-workflows" || r["fips"] != true {
			t.Errorf("go test exiting %d: result.json = %v", code, r)
		}
		for _, key := range []string{"revision", "dirty", "features", "tags", "parallelJobPartition", "images", "opa"} {
			if _, ok := r[key]; !ok {
				t.Errorf("result.json has no %s", key)
			}
		}
		if code == 0 && (r["gherkinFeatureScenarios"] != 1.0 || r["steps"] != 1.0) {
			t.Errorf("census %v", r)
		}
		if code != 0 {
			if _, err := os.Stat(filepath.Join(directory, evidence.Directory, terraform.LogFile)); err != nil {
				t.Errorf("a failed run kept no Terraform diagnostics: %v", err)
			}
		}
	}
}

func TestUnitAnInterruptedRunStillCleansUp(t *testing.T) {
	h := newHost(t)
	g := &goTool{block: true, started: make(chan command.Spec, 1)}
	ctx, cancel := context.WithCancelCause(t.Context())
	go func() {
		<-g.started
		cancel(errInterrupted)
	}()
	directory, _, err := runProfile(ctx, t, h, g)
	if !errors.Is(err, errInterrupted) {
		t.Errorf("Run = %v", err)
	}
	if !h.ran("terraform destroy") || h.applied {
		t.Errorf("not destroyed after the interruption: %v", h.verbs())
	}
	r := recorded(t, directory)
	if cleanup, _ := r["cleanup"].(map[string]any); r["passed"] != false || cleanup["passed"] != true {
		t.Errorf("result.json = %v", r)
	}
}

func TestUnitAnInterruptedApplyStillCleansUp(t *testing.T) {
	h := newHost(t)
	h.block = "terraform apply"
	ctx, cancel := context.WithCancelCause(t.Context())
	go func() {
		<-h.started
		h.mu.Lock()
		h.applied = true
		h.mu.Unlock()
		cancel(errInterrupted)
	}()
	directory, _, err := runProfile(ctx, t, h, &goTool{})
	if !errors.Is(err, errInterrupted) {
		t.Errorf("Run = %v", err)
	}
	r := recorded(t, directory)
	if r["passed"] != false || r["cleanup"] == nil && r["cleanupError"] == nil {
		t.Errorf("result.json = %v", r)
	}
}

func TestUnitACleanupFailureCannotReportSuccess(t *testing.T) {
	h := newHost(t)
	h.remain = true
	directory, result, err := runProfile(t.Context(), t, h, &goTool{report: passedReport})
	if !errors.Is(err, localdockerservices.ErrAbsence) || result.Passed {
		t.Errorf("Run = %+v, %v", result, err)
	}
	r := recorded(t, directory)
	if r["passed"] != false || !strings.Contains(r["cleanupError"].(string), "aaaaaaaaaaaa") {
		t.Errorf("result.json = %v", r)
	}
	var c journal.Cleanup
	readJSON(t, filepath.Join(directory, journal.CleanupFile), &c)
	if c.Passed || len(c.After.Containers) != 1 {
		t.Errorf("cleanup.json = %+v", c)
	}
}

func TestUnitAPreflightFailureProvisionsNothing(t *testing.T) {
	h := newHost(t)
	h.noTerraform = true
	directory, _, err := runProfile(t.Context(), t, h, &goTool{report: passedReport})
	if !errors.Is(err, localdockerservices.ErrPrerequisite) {
		t.Errorf("Run = %v", err)
	}
	if _, err := os.Stat(filepath.Join(directory, journal.File)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a journal after a failed preflight: %v", err)
	}
	var r journal.Result
	raw, _ := json.Marshal(recorded(t, directory))
	if json.Unmarshal(raw, &r) != nil || r.Passed || !strings.Contains(r.Error, "Terraform") {
		t.Errorf("result.json = %+v", r)
	}
}
