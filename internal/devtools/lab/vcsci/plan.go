package vcsci

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/go-github/v93/github"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/vcsplatform"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/suite"
)

var (
	commit = regexp.MustCompile(`^[a-f0-9]{40}$`)
	vcsTag = regexp.MustCompile(`(?m)^[\t ]*(?:@\S+[\t ]+)*@vcs-lab(?:[\t ]|$)`)
)

func githubActions(getenv func(string) string) (*github.Client, string, string, error) {
	owner, repo, ok := strings.Cut(getenv("GITHUB_REPOSITORY"), "/")
	token := getenv("GH_TOKEN")
	if !ok || owner == "" || repo == "" || token == "" {
		return nil, "", "", fmt.Errorf("%w: GITHUB_REPOSITORY and GH_TOKEN are required", errWorkflow)
	}
	options := []github.ClientOptionsFunc{github.WithHTTPClient(&http.Client{Timeout: 20 * time.Second}), github.WithAuthToken(token)}
	if api := getenv("GITHUB_API_URL"); api != "" {
		options = append(options, github.WithURLs(&api, &api))
	}
	client, err := github.NewClient(options...)
	if err != nil {
		return nil, "", "", fmt.Errorf("configure VCS workflow's GitHub client: %w", err)
	}
	return client, owner, repo, nil
}

func planRun(ctx context.Context, root, selected string, getenv func(string) string) error {
	providers := vcsplatform.Names()
	if selected != "all" {
		if !slices.Contains(providers, selected) {
			return fmt.Errorf("%w: %q", vcsplatform.ErrProvider, selected)
		}
		providers = []string{selected}
	}
	run := true
	switch getenv("GITHUB_EVENT_NAME") {
	case "workflow_dispatch":
	case "schedule":
		base, err := lastNightly(ctx, getenv)
		if err != nil {
			return err
		}
		if base != "" {
			run, err = changed(ctx, root, base)
			if err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("%w: vcs plan requires a nightly schedule or a dispatch", errWorkflow)
	}
	matrix, err := json.Marshal(providers)
	if err != nil {
		return fmt.Errorf("encode the VCS matrix: %w", err)
	}
	if err := appendOutput(getenv("GITHUB_OUTPUT"), fmt.Sprintf("run=%t\nproviders=%s\nterraform=%s\n", run, matrix, deps.Terraform.Version)); err != nil {
		return err
	}
	if !run {
		return appendOutput(getenv("GITHUB_STEP_SUMMARY"), "No covered VCS inputs changed since the last nightly pass.\n")
	}
	return nil
}

func lastNightly(ctx context.Context, getenv func(string) string) (string, error) {
	client, owner, repo, err := githubActions(getenv)
	if err != nil {
		return "", err
	}
	runs, _, err := client.Actions.ListWorkflowRunsByFileName(ctx, owner, repo, "vcs-lab.yml", &github.ListWorkflowRunsOptions{
		Branch: "main", Event: "schedule", Status: "success", ListOptions: github.ListOptions{PerPage: 1},
	})
	if err != nil {
		return "", fmt.Errorf("find previous VCS workflow: %w", err)
	}
	if len(runs.WorkflowRuns) > 0 {
		return runs.WorkflowRuns[0].GetHeadSHA(), nil
	}
	return "", nil
}

func changed(ctx context.Context, root, base string) (bool, error) {
	if !commit.MatchString(base) {
		return false, fmt.Errorf("%w: invalid baseline revision", errWorkflow)
	}
	cmd := exec.CommandContext(ctx, "git", "diff", "--no-renames", "--name-only", "-z", base, "HEAD", "--")
	cmd.Dir = root
	raw, err := cmd.Output()
	if err != nil {
		return false, fmt.Errorf("compare VCS baseline: %w", err)
	}
	if len(raw) == 0 {
		return false, nil
	}
	paths := strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
	return relevantChanges(ctx, root, base, paths)
}

func relevantChanges(ctx context.Context, root, base string, paths []string) (bool, error) {
	for _, file := range paths {
		if vcsInput(file) {
			return true, nil
		}
	}
	catalog, err := suite.Load()
	if err != nil {
		return false, fmt.Errorf("read VCS suite: %w", err)
	}
	s, err := catalog.Suite("vcs")
	if err != nil {
		return false, fmt.Errorf("read VCS suite: %w", err)
	}
	features, err := plan.SuiteFeatures(root, s)
	if err != nil {
		return false, fmt.Errorf("select VCS features: %w", err)
	}
	for _, feature := range features {
		if slices.Contains(paths, path.Join(plan.AcceptanceDir, feature)) {
			return true, nil
		}
	}
	for _, file := range paths {
		if !strings.HasPrefix(file, plan.AcceptanceDir+"/features/") || !strings.HasSuffix(file, ".feature") {
			continue
		}
		//nolint:gosec // the argument starts with a validated commit and names a changed checkout path
		previous := exec.CommandContext(ctx, "git", "show", base+":"+file)
		previous.Dir = root
		if raw, err := previous.Output(); err == nil && vcsTag.Match(raw) {
			return true, nil
		}
	}
	if !slices.ContainsFunc(paths, func(file string) bool { return strings.HasSuffix(file, ".go") }) {
		return false, nil
	}
	return packagesChanged(ctx, root, paths)
}

func vcsInput(file string) bool {
	for _, prefix := range []string{"test/terraform/vcs/", "test/terraform/dockerservices/", "internal/devtools/lab/", "test/lab/vcsfixture/", "test/lab/githubapp/"} {
		if strings.HasPrefix(file, prefix) {
			return true
		}
	}
	return slices.Contains([]string{
		"go.mod", "go.sum", ".github/workflows/vcs-lab.yml", "test/lab/suites/vcs.yaml", "test/lab/suites/partitions.yaml",
	}, file)
}

func packagesChanged(ctx context.Context, root string, changed []string) (bool, error) {
	cmd := exec.CommandContext(ctx, "go", "list", "-deps", "-test", "-f", "{{if .Module}}{{if .Module.Main}}{{.Dir}}{{end}}{{end}}",
		"./cmd/infraweave", "./test/acceptance", "./internal/vcs/internal/adapters/...")
	cmd.Dir = root
	raw, err := cmd.Output()
	if err != nil {
		return false, fmt.Errorf("list VCS coverage packages: %w", err)
	}
	dirs := strings.Split(strings.TrimSpace(string(raw)), "\n")
	for _, file := range changed {
		if strings.HasSuffix(file, ".go") && slices.Contains(dirs, filepath.Join(root, filepath.Dir(file))) {
			return true, nil
		}
	}
	return false, nil
}
