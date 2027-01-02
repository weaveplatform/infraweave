package image

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// publishingWorkflows are the two workflows that publish an image, by file
// name under .github/workflows, with the bake target and the contract each
// publishes.
var publishingWorkflows = map[string]struct{ target, contract string }{
	"server-image.yml":     {TargetServer, "server-image.json"},
	"worker-artifacts.yml": {TargetWorker, "worker-artifacts.json"},
}

// publishStep is a step of the publish job, as far as these tests read it.
type publishStep struct {
	Name string            `yaml:"name"`
	Uses string            `yaml:"uses"`
	If   string            `yaml:"if"`
	Env  map[string]string `yaml:"env"`
	With map[string]string `yaml:"with"`
	Run  string            `yaml:"run"`
}

// publishingWorkflow is a publishing workflow's call interface and its
// publish job.
type publishingWorkflow struct {
	On struct {
		Call struct {
			Inputs map[string]struct {
				Required bool    `yaml:"required"`
				Default  *string `yaml:"default"`
			} `yaml:"inputs"`
			Outputs map[string]struct {
				Value string `yaml:"value"`
			} `yaml:"outputs"`
		} `yaml:"workflow_call"` //nolint:tagliatelle // GitHub Actions' spelling
	} `yaml:"on"`
	Jobs struct {
		Publish struct {
			If      string            `yaml:"if"`
			Outputs map[string]string `yaml:"outputs"`
			Steps   []publishStep     `yaml:"steps"`
		} `yaml:"publish"`
	} `yaml:"jobs"`
	// triggers are the keys of on.
	triggers []string
}

// readPublishingWorkflow decodes .github/workflows/<name>.
func readPublishingWorkflow(t *testing.T, name string) publishingWorkflow {
	t.Helper()
	raw, err := repofiles.Read(t, filepath.Join(".github", "workflows", name))
	if err != nil {
		t.Fatal(err)
	}
	var w publishingWorkflow
	if err := yaml.Unmarshal(raw, &w); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var keys struct {
		On map[string]any `yaml:"on"`
	}
	if err := yaml.Unmarshal(raw, &keys); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	w.triggers = slices.Sorted(maps.Keys(keys.On))
	return w
}

// steps are the publish job's steps for which match holds.
func (w publishingWorkflow) steps(match func(publishStep) bool) []publishStep {
	var out []publishStep
	for _, s := range w.Jobs.Publish.Steps {
		if match(s) {
			out = append(out, s)
		}
	}
	return out
}

// runs are the publish job's steps whose script contains text.
func (w publishingWorkflow) runs(text string) []publishStep {
	return w.steps(func(s publishStep) bool { return strings.Contains(s.Run, text) })
}

// one is the single step of steps, failing the test when there is not
// exactly one.
func one(t *testing.T, name, what string, steps []publishStep) publishStep {
	t.Helper()
	if len(steps) != 1 {
		t.Fatalf("%s: %d steps %s; want one", name, len(steps), what)
	}
	return steps[0]
}

func TestUnitThePublishingWorkflowsAreCallableWithoutAVersion(t *testing.T) {
	for name := range publishingWorkflows {
		t.Run(name, func(t *testing.T) {
			w := readPublishingWorkflow(t, name)
			version, ok := w.On.Call.Inputs["version"]
			if !ok || version.Required || version.Default == nil || *version.Default != "" {
				t.Errorf("on.workflow_call.inputs.version = %+v; want not required, default ''", version)
			}
			outputs := slices.Sorted(maps.Keys(w.On.Call.Outputs))
			if want := []string{"cover-image", "image", "version"}; !slices.Equal(outputs, want) {
				t.Errorf("on.workflow_call.outputs = %v; want %v", outputs, want)
			}
			for _, output := range outputs {
				if got, want := w.On.Call.Outputs[output].Value, "${{ jobs.publish.outputs."+output+" }}"; got != want {
					t.Errorf("output %s reads %q; want %q", output, got, want)
				}
				if w.Jobs.Publish.Outputs[output] == "" {
					t.Errorf("job publish sets no output %s", output)
				}
			}
			if !slices.Contains(w.triggers, "workflow_dispatch") {
				t.Errorf("on = %v; want workflow_dispatch among them", w.triggers)
			}
		})
	}
}

func TestUnitAPreviewPublishesTheCoverImagesAndAReleaseDoesNot(t *testing.T) {
	for name, p := range publishingWorkflows {
		t.Run(name, func(t *testing.T) {
			w := readPublishingWorkflow(t, name)
			cover := one(t, name, "building the -cover binaries", w.runs("binaries --cover"))
			if cover.If != "${{ !inputs.version }}" {
				t.Errorf("the -cover binaries build if %q; want ${{ !inputs.version }}", cover.If)
			}
			push := one(t, name, "pushing", w.runs("--push"))
			if !strings.Contains(push.Run, "targets=("+p.target+")\n") ||
				!strings.Contains(push.Run, `if [ -z "$RELEASE" ]; then targets+=(`+p.target+`-cover); fi`) ||
				!strings.Contains(push.Run, `bake "${targets[@]}"`) {
				t.Errorf("the push step does not add %s-cover only without a release:\n%s", p.target, push.Run)
			}
			if push.Env["RELEASE"] != "${{ inputs.version }}" {
				t.Errorf("the push step's RELEASE is %q; want ${{ inputs.version }}", push.Env["RELEASE"])
			}
			attach := one(t, name, "attaching to the release", w.runs("gh release upload"))
			if strings.Contains(attach.Run, "images.json") {
				t.Errorf("images.json is attached to the release: %s", attach.Run)
			}
			upload := one(t, name, "uploading the artifact", w.steps(func(s publishStep) bool {
				return strings.HasPrefix(s.Uses, "actions/upload-artifact@")
			}))
			if path := upload.With["path"]; !strings.Contains(path, p.contract) || !strings.Contains(path, "images.json") {
				t.Errorf("the artifact holds %q; want %s and images.json", path, p.contract)
			}
		})
	}
}

func TestUnitAReleaseIsPublishedOnlyFromMainAndAPreviewAlsoFromACloudRunBranch(t *testing.T) {
	const condition = "github.repository == 'weaveplatform/infraweave' && (github.ref == 'refs/heads/main' || " +
		"(startsWith(github.ref, 'refs/heads/cloud-run/') && !inputs.version))"
	for name := range publishingWorkflows {
		t.Run(name, func(t *testing.T) {
			w := readPublishingWorkflow(t, name)
			if w.Jobs.Publish.If != condition {
				t.Errorf("job publish runs if %q; want %q", w.Jobs.Publish.If, condition)
			}
			sign := one(t, name, "signing", w.runs("cosign sign"))
			identity := `identity="https://github.com/$GITHUB_REPOSITORY/.github/workflows/` + name + `@$GITHUB_REF"`
			if !strings.Contains(sign.Run, `for ref in "${refs[@]}"; do`) || !strings.Contains(sign.Run, identity) ||
				!strings.Contains(sign.Run, `--certificate-identity "$identity"`) {
				t.Errorf("the sign step does not sign and verify every reference at the run's ref:\n%s", sign.Run)
			}
			if main := w.steps(func(s publishStep) bool { return strings.Contains(s.Run, "@refs/heads/main") }); len(main) != 0 {
				t.Errorf("step %q names the main identity instead of the run's ref", main[0].Name)
			}
			manifest := one(t, name, "recording the contract", w.runs(" manifest "))
			if !strings.Contains(manifest.Run, `--signer-ref "$GITHUB_REF"`) {
				t.Errorf("the contract does not record the run's ref:\n%s", manifest.Run)
			}
		})
	}
}

// TestUnitAPreviewVersionNamesItsRun checks that two runs publishing the same
// commit publish different versions. An installation pins the chart's version
// and digest, so a second chart under the same version breaks the first run's.
func TestUnitAPreviewVersionNamesItsRun(t *testing.T) {
	for name := range publishingWorkflows {
		t.Run(name, func(t *testing.T) {
			step := one(t, name, "name the preview version", readPublishingWorkflow(t, name).runs(`preview="`))
			previews := 0
			for line := range strings.Lines(step.Run) {
				line = strings.TrimSpace(line)
				if !strings.HasPrefix(line, "preview=") {
					continue
				}
				previews++
				if !strings.HasSuffix(line, `.${revision:0:12}.$GITHUB_RUN_ID"`) {
					t.Errorf("%s does not name the commit and the run", line)
				}
			}
			if previews != 2 {
				t.Errorf("%d preview versions; want main's and a cloud-run branch's", previews)
			}
		})
	}
}
