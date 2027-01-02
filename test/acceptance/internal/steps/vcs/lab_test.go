package vcs

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	gherkin "github.com/cucumber/gherkin/go/v42"
	messages "github.com/cucumber/messages/go/v34"

	"github.com/weaveplatform/infraweave/internal/platform/rego"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/internal/vcs/adapters/labrepo"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

func TestUnitLivePolicyProgramsCompileWithActualOPA(t *testing.T) {
	const path = "test/acceptance/features/vcs/provider_feedback.feature"
	file, err := repofiles.Open(t, path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	document, err := gherkin.ParseGherkinDocument(file, (&messages.Incrementing{}).NewId)
	if err != nil {
		t.Fatal(err)
	}
	evaluator, err := rego.New(rego.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	request := regexp.MustCompile(`^token "h" sends "POST /api/v1/policies" with '(.*)' through A$`)
	checked := map[string]bool{}
	for _, scenario := range gherkin.Pickles(*document, path, (&messages.Incrementing{}).NewId) {
		live := false
		for _, tag := range scenario.Tags {
			live = live || tag.Name == "@case:policy-live-exit"
		}
		if !live {
			continue
		}
		for _, step := range scenario.Steps {
			match := request.FindStringSubmatch(step.Text)
			if len(match) == 0 || checked[match[1]] {
				continue
			}
			var input struct {
				Type   rego.Type       `json:"type"`
				Engine rego.EngineType `json:"engineType"`
				Body   string          `json:"body"`
			}
			if err := json.Unmarshal([]byte(match[1]), &input); err != nil {
				t.Fatal(err)
			}
			if err := evaluator.Check(t.Context(), rego.Policy{Type: input.Type, Engine: input.Engine, Body: input.Body}); err != nil {
				t.Fatalf("live workflow's authored program does not compile: %v", err)
			}
			checked[match[1]] = true
		}
	}
	if len(checked) == 0 {
		t.Fatal("no live workflow programs were checked")
	}
	t.Logf("compiled %d authored live workflow programs; upstream execution remains the vcs-provider-integration gate", len(checked))
}

func TestUnitLiveLabIgnoresInheritedFakeTags(t *testing.T) {
	w := &harness.World{
		IDs:  map[string]string{},
		Tags: []string{"@vcs-provider-integration", "@vcs", "@github", "@provider:github-public", "@gitlab", "@bitbucket-cloud", "@bitbucket-data-center", "@azure-devops"},
	}
	for name, fake := range map[string]harness.Fake{
		"github":                &githubSteps{w: w},
		"gitlab":                &gitlabSteps{w: w},
		"bitbucket-cloud":       &bitbucketCloudSteps{w: w},
		"bitbucket-data-center": &bitbucketDCSteps{w: w},
		"azure-devops":          &azureDevOpsSteps{w: w},
	} {
		t.Run(name, func(t *testing.T) {
			defer fake.Stop()
			settings, ca, err := fake.VCS(t.Context(), w)
			if err != nil || len(settings) != 0 || len(ca) != 0 {
				t.Fatalf("live lab inherited fake configuration: settings=%v CA bytes=%d error=%v", settings, len(ca), err)
			}
		})
	}
}

func TestUnitALiveLabsCAFileReachesOnlyTheProcessTargetsServers(t *testing.T) {
	const roots = "-----BEGIN CERTIFICATE-----\nc3lzdGVtIHJvb3Rz\n-----END CERTIFICATE-----\n"
	file := filepath.Join(t.TempDir(), "roots.pem")
	if err := os.WriteFile(file, []byte(roots), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(labrepo.EnvCAFile, file)
	for target, want := range map[harness.Target]string{harness.Process: roots, &harness.Deployed{}: ""} {
		w := harness.StepWorld(t, target, nil)
		w.Tags = []string{"@vcs-provider-integration", "@version-control-provider:gitlab"}
		settings, ca, err := (&labSteps{w: w}).VCS(t.Context(), w)
		if err != nil || len(settings) != 0 || string(ca) != want {
			t.Errorf("on the %s target the lab's servers get settings %v and CA %q (%v), want CA %q", target.Name(), settings, ca, err, want)
		}
	}
}
