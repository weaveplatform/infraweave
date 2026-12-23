package vcs

import (
	"context"
	"fmt"
	"net/http"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// registerCheckModules adds a module on the check repository whose test
// runs the commit's infraweave/modules aggregate reports.
func registerCheckModules(sc *godog.ScenarioContext, s *checkSteps) {
	harness.ProcessOnly(
		sc,
		`^a "(GitHub|GitLab|Bitbucket Cloud|Bitbucket DC|Azure DevOps)" check module "([^"]+)" with mode "(INDIVIDUAL|AGGREGATED|ALL)", `+
			`a case "([^"]+)" and a negative case "([^"]+)"$`,
		s.module,
	)
	sc.Step(`^the check module "([^"]+)" commits a case "([^"]+)" that fails$`, s.failCase)
}

// brokenTerraform is a configuration terraform init refuses.
const brokenTerraform = "resource \"terraform_data\" {\n"

// module creates the integration in mode, as a check stack does, and the
// module name on the check repository, whose file names the case plain and
// the negative case negative, which fails, at the commit kept as checkCommit.
func (s *checkSteps) module(ctx context.Context, provider, name, mode, plain, negative string) error {
	if err := s.seed(provider); err != nil {
		return err
	}
	if s.integration == "" {
		s.body["customInput"] = map[string]any{"name": "Checks", "spaceID": "acme", "isDefault": true, "vcsChecks": mode, "vcsCheckOptions": map[string]any{}}
		id, err := s.create(ctx, s.path, s.body)
		if err != nil {
			return err
		}
		s.integration = id
		s.w.IDs["checkIntegration"] = id
	}
	cases := "tests:\n  - name: " + plain + "\n  - name: " + negative + "\n    negative: true\n    project_root: examples/" + negative + "\n"
	files := deploymentFiles("one")
	files[".infraweave/config.yml"] = cases
	files["examples/"+negative+"/main.tf"] = brokenTerraform
	s.w.IDs["checkCommit"] = s.repo.Commit("main", "module cases", files)
	r, err := s.w.Do(ctx, "A", "h", http.MethodPost, "/api/v1/modules", map[string]any{
		"provider": s.kind, "namespace": s.namespace, "repository": "infra", "name": name, "terraformProvider": "aws",
		"vcsIntegrationId": s.integration,
		"updateInput":      map[string]any{"branch": "main", "space": "acme", "workerPool": s.w.IDs["pool"]},
	})
	if err != nil {
		return err
	}
	if r.Status != http.StatusCreated {
		return fmt.Errorf("%w: the check module answered %d: %s", harness.ErrStep, r.Status, r.Body)
	}
	return nil
}

// failCase commits a root configuration that fails, so the case plain,
// which runs at the root, fails too, and keeps the commit as checkCommit.
func (s *checkSteps) failCase(_, _ string) error {
	files := map[string]string{"main.tf": brokenTerraform}
	s.w.IDs["checkCommit"] = s.repo.Commit("main", "failing root", files)
	return nil
}
