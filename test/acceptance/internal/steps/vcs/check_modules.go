package vcs

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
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
	harness.ProcessOnly(
		sc,
		`^a "(GitHub|GitLab|Bitbucket Cloud|Bitbucket DC|Azure DevOps)" check module "([^"]+)" using "(terraform|opentofu)" with mode "(INDIVIDUAL|ALL)" and the cases:$`,
		s.moduleOf,
	)
	sc.Step(`^the check module using "(terraform|opentofu)" commits the cases:$`, s.commitCases)
	sc.Step(`^the commit "(\w+)" of the check repository eventually has the checks:$`, s.commitChecks)
	sc.Step(`^the commit "(\w+)" of the check repository has no check named "([^"]+)"$`, s.commitLacks)
	harness.ProcessOnly(sc, `^GitLab pushes a changed commit to the check repository's branch "([^"]+)", kept as "(\w+)"$`, s.pushBranch)
	sc.Step(`^the check module "([^"]+)" commits a case "([^"]+)" that fails$`, s.failCase)
}

// brokenTerraform is a configuration terraform init refuses.
const brokenTerraform = "resource \"terraform_data\" {\n"

// module creates the integration in mode, as a check stack does, and the
// module name on the check repository, whose file names the case plain and
// the negative case negative, which fails, at the commit kept as checkCommit.
func (s *checkSteps) module(ctx context.Context, provider, name, mode, plain, negative string) error {
	if err := s.moduleIntegration(ctx, provider, mode); err != nil {
		return err
	}
	cases := "tests:\n  - name: " + plain + "\n  - name: " + negative + "\n    negative: true\n    project_root: examples/" + negative + "\n"
	files := deploymentFiles("one")
	files[".infraweave/config.yml"] = cases
	files["examples/"+negative+"/main.tf"] = brokenTerraform
	s.w.IDs["checkCommit"] = s.repo.Commit("main", "module cases", files)
	return s.createModule(ctx, name)
}

// moduleIntegration creates the provider's integration in mode, once, as a
// check stack does.
func (s *checkSteps) moduleIntegration(ctx context.Context, provider, mode string) error {
	if err := s.seed(provider); err != nil {
		return err
	}
	if s.integration != "" {
		return nil
	}
	s.body["customInput"] = map[string]any{"name": "Checks", "spaceID": "acme", "isDefault": true, "vcsChecks": mode, "vcsCheckOptions": map[string]any{}}
	id, err := s.create(ctx, s.path, s.body)
	if err != nil {
		return err
	}
	s.integration = id
	s.w.IDs["checkIntegration"] = id
	return nil
}

// createModule creates the module name, of aws, on the check repository.
func (s *checkSteps) createModule(ctx context.Context, name string) error {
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

// moduleOf creates the module name on the check repository, tested with
// vendor by the cases of table at the commit kept as checkCommit.
func (s *checkSteps) moduleOf(ctx context.Context, provider, name, vendor, mode string, table *godog.Table) error {
	if err := s.moduleIntegration(ctx, provider, mode); err != nil {
		return err
	}
	if err := s.commitCases(vendor, table); err != nil {
		return err
	}
	return s.createModule(ctx, name)
}

// caseRoots are the configurations a test case of the check module runs.
var caseRoots = map[string]string{
	"one resource":     "resource \"terraform_data\" \"one\" {}\n",
	"two resources":    "resource \"terraform_data\" \"two\" {\n  count = 2\n}\n",
	"no resource":      "output \"none\" {\n  value = \"none\"\n}\n",
	"an apply failing": "resource \"terraform_data\" \"one\" {\n  provisioner \"local-exec\" {\n    command = \"exit 1\"\n  }\n}\n",
}

// commitCases commits, as checkCommit, a file that names a test case of
// vendor per row of table, name, configuration and whether it is negative,
// each in a directory of its own.
func (s *checkSteps) commitCases(vendor string, table *godog.Table) error {
	tool := "TERRAFORM_FOSS"
	if vendor == "opentofu" {
		tool = "OPEN_TOFU"
	}
	files := deploymentFiles("cases")
	var file strings.Builder
	file.WriteString("test_defaults:\n  terraform_workflow_tool: " + tool + "\ntests:\n")
	for _, row := range table.Rows[1:] {
		name, root := row.Cells[0].Value, "examples/"+row.Cells[0].Value
		configuration, ok := caseRoots[row.Cells[1].Value]
		if !ok {
			return fmt.Errorf("%w: no test case configuration %q", harness.ErrStep, row.Cells[1].Value)
		}
		files[root+"/main.tf"] = configuration
		fmt.Fprintf(&file, "  - name: %s\n    project_root: %s\n    negative: %s\n", name, root, row.Cells[2].Value)
	}
	files[".infraweave/config.yml"] = file.String()
	s.w.IDs["checkCommit"] = s.repo.Commit("main", "module cases", files)
	return nil
}

// commitChecks waits for the newest report of each check table names, by
// name, native state, text its description starts with and the end of its
// link, on the commit.
func (s *checkSteps) commitChecks(ctx context.Context, commit string, table *godog.Table) error {
	var got []nativeCheck
	err := deps.Eventually(ctx, "the checks of "+commit, func(context.Context) (bool, error) {
		got = slices.DeleteFunc(s.snapshots(false), func(c nativeCheck) bool { return c.SHA != s.w.IDs[commit] })
		for _, row := range table.Rows[1:] {
			name, state, text, link := row.Cells[0].Value, row.Cells[1].Value, row.Cells[2].Value, s.w.Resolve(row.Cells[3].Value)
			if !slices.ContainsFunc(got, func(c nativeCheck) bool {
				return c.Name == name && c.State == state && strings.HasPrefix(c.Summary, text) && strings.HasSuffix(c.URL, link)
			}) {
				return false, nil
			}
		}
		return true, nil
	})
	if err != nil {
		return fmt.Errorf("%w: the commit has the checks %+v: %w", harness.ErrStep, got, err)
	}
	return nil
}

func (s *checkSteps) commitLacks(commit, name string) error {
	for _, c := range s.snapshots(true) {
		if c.SHA == s.w.IDs[commit] && c.Name == name {
			return fmt.Errorf("%w: the commit has the check %+v", harness.ErrStep, c)
		}
	}
	return nil
}

// pushBranch pushes a commit on branch, made from checkCommit, that changes
// the root configuration, and keeps it as key.
func (s *checkSteps) pushBranch(ctx context.Context, branch, key string) error {
	if s.provider != "GitLab" {
		return fmt.Errorf("%w: a branch push needs GitLab", harness.ErrStep)
	}
	before := s.w.IDs["checkCommit"]
	s.repo.Branch(branch, before)
	s.w.IDs[key] = s.repo.Commit(branch, "a proposed change", deploymentFiles("proposed"))
	return s.deliverPush(ctx, branch, before, s.w.IDs[key])
}

// failCase commits a root configuration that fails, so the case plain,
// which runs at the root, fails too, and keeps the commit as checkCommit.
func (s *checkSteps) failCase(_, _ string) error {
	files := map[string]string{"main.tf": brokenTerraform}
	s.w.IDs["checkCommit"] = s.repo.Commit("main", "failing root", files)
	return nil
}
