package vcsci

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/vcsplatform"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

func TestUnitVCSNightlyWithTheSameRevisionReportsNothingToRun(t *testing.T) {
	root, err := filepath.Abs("../../../..")
	if err != nil {
		t.Fatal(err)
	}
	git := exec.CommandContext(t.Context(), "git", "rev-parse", "HEAD")
	git.Dir = root
	actual, err := git.Output()
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/repos/weave/infraweave/actions/workflows/vcs-lab.yml/runs" ||
			req.URL.Query().Get("event") != "schedule" || req.URL.Query().Get("branch") != "main" || req.URL.Query().Get("status") != "success" {
			t.Errorf("nightly selection queried %s", req.URL)
		}
		if req.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Error("nightly selection omitted the workflow token")
		}
		_, _ = fmt.Fprintf(w, `{"workflow_runs":[{"head_sha":%q}]}`, strings.TrimSpace(string(actual)))
	}))
	t.Cleanup(server.Close)
	dir := t.TempDir()
	output, summary := filepath.Join(dir, "output"), filepath.Join(dir, "summary")
	env := map[string]string{
		"GITHUB_OUTPUT": output, "GITHUB_STEP_SUMMARY": summary, "GITHUB_EVENT_NAME": "schedule",
		"GITHUB_REPOSITORY": "weave/infraweave", "GITHUB_API_URL": server.URL, "GH_TOKEN": "fixture-token",
	}
	if err := planRun(t.Context(), root, "all", func(key string) string { return env[key] }); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{output: "run=false", summary: "No covered VCS inputs changed"} {
		data, err := repofiles.Read(t, name)
		if err != nil || !strings.Contains(string(data), want) {
			t.Fatalf("nightly output is %q, %v, want %q", data, err, want)
		}
	}
}

func TestUnitVCSNightlySelectsFeaturesRootsAndCoveredPackages(t *testing.T) {
	root, err := filepath.Abs("../../../..")
	if err != nil {
		t.Fatal(err)
	}
	git := exec.CommandContext(t.Context(), "git", "rev-parse", "HEAD")
	git.Dir = root
	raw, err := git.Output()
	if err != nil {
		t.Fatal(err)
	}
	base := strings.TrimSpace(string(raw))
	for _, tt := range []struct {
		file     string
		selected bool
	}{
		{"test/terraform/vcs/gitlab/main.tf", true},
		{"test/lab/suites/vcs.yaml", true},
		{"test/acceptance/features/vcs/sources.feature", true},
		{"test/acceptance/features/authz/spaces.feature", false},
		{"internal/vcs/internal/adapters/gitlab/lab_test.go", true},
		{"test/fixtures/unrelated/main.go", false},
		{"docs/testing/vcs-providers.md", false},
	} {
		t.Run(tt.file, func(t *testing.T) {
			got, err := relevantChanges(t.Context(), root, base, []string{tt.file})
			if err != nil || got != tt.selected {
				t.Errorf("select %s = %t, %v, want %t", tt.file, got, err, tt.selected)
			}
		})
	}
	if _, err := changed(t.Context(), root, strings.Repeat("0", 40)); err == nil || !strings.Contains(err.Error(), "compare VCS baseline") {
		t.Errorf("missing Git baseline = %v", err)
	}
}

func TestUnitVCSFirstNightlyRunsEveryProviderAndAnUnavailableAPIStopsSelection(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
				_, _ = fmt.Fprint(w, `{"workflow_runs":[]}`)
			}))
			t.Cleanup(server.Close)
			out := filepath.Join(t.TempDir(), "output")
			env := map[string]string{
				"GITHUB_OUTPUT": out, "GITHUB_EVENT_NAME": "schedule", "GITHUB_REPOSITORY": "weave/infraweave",
				"GITHUB_API_URL": server.URL, "GH_TOKEN": "fixture-token",
			}
			err := planRun(t.Context(), t.TempDir(), "all", func(key string) string { return env[key] })
			if status != http.StatusOK {
				if err == nil || !strings.Contains(err.Error(), "find previous VCS workflow") {
					t.Fatalf("unavailable API was treated as a passing selection: %v", err)
				}
				return
			}
			data, readErr := repofiles.Read(t, out)
			if err != nil || readErr != nil || !strings.Contains(string(data), "run=true") {
				t.Fatalf("first nightly plan = %q, %v, %v", data, err, readErr)
			}
			for _, provider := range vcsplatform.Names() {
				if !strings.Contains(string(data), fmt.Sprintf("%q", provider)) {
					t.Errorf("first nightly omitted %s", provider)
				}
			}
		})
	}
}

func TestUnitVCSPreflightRejectsMissingWorkflowContext(t *testing.T) {
	empty := func(string) string { return "" }
	if err := planRun(t.Context(), t.TempDir(), "all", empty); err == nil {
		t.Error("a plan outside a workflow was accepted")
	}
	if err := planRun(t.Context(), t.TempDir(), "unknown", empty); err == nil {
		t.Error("an unknown provider was accepted")
	}
	if _, err := lastNightly(t.Context(), empty); err == nil {
		t.Error("the Actions client accepted a missing repository and token")
	}
	if _, err := changed(t.Context(), t.TempDir(), "invalid"); err == nil {
		t.Error("selection accepted an invalid baseline revision")
	}
	if err := appendOutput("", "none"); err == nil {
		t.Error("missing Actions output file was accepted")
	}
	if err := appendOutput(t.TempDir(), "none"); err == nil {
		t.Error("a directory was accepted as the Actions output file")
	}
	if err := planRun(t.Context(), t.TempDir(), "all", func(name string) string {
		if name == "GITHUB_EVENT_NAME" {
			return "workflow_dispatch"
		}
		return ""
	}); err == nil || !strings.Contains(err.Error(), "output file") {
		t.Errorf("dispatch without an output file = %v", err)
	}
	badAPI := map[string]string{"GITHUB_REPOSITORY": "weave/infraweave", "GH_TOKEN": "fixture-token", "GITHUB_API_URL": "https://%"}
	if _, _, _, err := githubActions(func(name string) string { return badAPI[name] }); err == nil {
		t.Error("an invalid GitHub API URL was accepted")
	}
	if err := reportRun(t.Context(), "unknown", t.TempDir(), "success", empty); err == nil {
		t.Error("report accepted an unknown provider")
	}
	if err := mergeCoverage(t.Context(), t.TempDir(), t.TempDir(), "invalid"); err == nil {
		t.Error("coverage accepted an invalid revision")
	}
	rootErr := errors.New("the checkout is missing")
	cmd := NewCommand(func() (string, error) { return "", rootErr })
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"plan", "all"})
	if err := cmd.ExecuteContext(t.Context()); !errors.Is(err, rootErr) {
		t.Errorf("plan accepted a missing checkout: %v", err)
	}
}

func TestUnitVCSWorkflowCommandsUseTheWorkflowEnvironment(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GITHUB_EVENT_NAME", "workflow_dispatch")
	t.Setenv("GITHUB_OUTPUT", filepath.Join(dir, "output"))
	t.Setenv("GITHUB_STEP_SUMMARY", filepath.Join(dir, "summary"))
	if err := journal.WriteJSON(filepath.Join(dir, journal.ResultFile), journal.Result{Skipped: true, SkipReason: "missing licence"}); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"plan", "all"}, {"report", "bitbucket-dc", dir, "success"}} {
		cmd := NewCommand(func() (string, error) { return dir, nil })
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetArgs(args)
		if err := cmd.ExecuteContext(t.Context()); err != nil {
			t.Fatalf("vcs %v: %v", args, err)
		}
	}
	if raw, err := repofiles.Read(t, filepath.Join(dir, "summary")); err != nil || !strings.Contains(string(raw), "bitbucket-dc skipped\n\nmissing licence") {
		t.Fatalf("summary = %q, %v", raw, err)
	}
	if err := journal.WriteJSON(filepath.Join(dir, journal.ResultFile), journal.Result{Passed: true, Census: &journal.Census{Scenarios: 3, Steps: 42}}); err != nil {
		t.Fatal(err)
	}
	if err := reportRun(t.Context(), "gitlab", dir, "success", os.Getenv); err != nil {
		t.Fatal(err)
	}
	if raw, err := repofiles.Read(t, filepath.Join(dir, "summary")); err != nil || !strings.Contains(string(raw), "gitlab passed\n\n3 scenarios and 42 steps passed") {
		t.Fatalf("summary = %q, %v", raw, err)
	}
}

func TestUnitFailedVCSRunOpensOrCommentsOnItsIssue(t *testing.T) {
	for _, issueExists := range []bool{false, true} {
		t.Run(fmt.Sprint(issueExists), func(t *testing.T) {
			var posted atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				const issues = "/repos/weave/infraweave/issues"
				switch {
				case req.Method == http.MethodGet && req.URL.Path == issues:
					if issueExists {
						_, _ = fmt.Fprint(w, `[{"title":"vcs-lab failed on gitlab","number":42}]`)
						return
					}
					_, _ = fmt.Fprint(w, `[]`)
				case req.Method == http.MethodPost && (req.URL.Path == issues && !issueExists || req.URL.Path == issues+"/42/comments" && issueExists):
					posted.Store(true)
					w.WriteHeader(http.StatusCreated)
					_, _ = fmt.Fprint(w, `{}`)
				default:
					t.Errorf("unexpected issue request %s %s", req.Method, req.URL.Path)
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			t.Cleanup(server.Close)
			dir := t.TempDir()
			summary := filepath.Join(dir, "summary")
			env := map[string]string{
				"GITHUB_REPOSITORY": "weave/infraweave", "GITHUB_API_URL": server.URL,
				"GH_TOKEN": "fixture-token", "GITHUB_STEP_SUMMARY": summary,
			}
			if err := reportRun(t.Context(), "gitlab", dir, "failure", func(key string) string { return env[key] }); err == nil {
				t.Fatal("report accepted a failed provider")
			}
			data, err := repofiles.Read(t, summary)
			if err != nil || !strings.Contains(string(data), "gitlab failed") || !posted.Load() {
				t.Errorf("summary = %q, %v, issue written = %t", data, err, posted.Load())
			}
		})
	}
}

func TestUnitVCSDispatchSelectsEvenWithoutANightlyBaseline(t *testing.T) {
	output := filepath.Join(t.TempDir(), "output")
	env := map[string]string{"GITHUB_OUTPUT": output, "GITHUB_EVENT_NAME": "workflow_dispatch"}
	if err := planRun(t.Context(), t.TempDir(), "gitlab", func(key string) string { return env[key] }); err != nil {
		t.Fatal(err)
	}
	content, err := repofiles.Read(t, output)
	if err != nil || !strings.Contains(string(content), "run=true\nproviders=[\"gitlab\"]\nterraform=") {
		t.Fatalf("dispatch produced %q, %v", content, err)
	}
}

func TestUnitVCSCoverageRequiresAllRequiredProvidersAtOneRevision(t *testing.T) {
	const revision = "0123456789abcdef0123456789abcdef01234567"
	artifacts := t.TempDir()
	for _, provider := range vcsplatform.Names() {
		dir := filepath.Join(artifacts, "vcs-coverage-"+provider)
		profile := filepath.Join(dir, "coverage")
		if err := os.MkdirAll(profile, 0o700); err != nil {
			t.Fatal(err)
		}
		skip := provider == "bitbucket-dc"
		cleanup := json.RawMessage(`{"passed":true}`)
		result := journal.Result{Revision: revision, Passed: !skip, Skipped: skip, Cleanup: &cleanup}
		if err := journal.WriteJSON(filepath.Join(dir, journal.ResultFile), result); err != nil {
			t.Fatal(err)
		}
		if !skip {
			if err := os.WriteFile(filepath.Join(profile, "coverage.out"), []byte("mode: atomic\nexample.test/main.go:1.1,2.1 1 1\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	output := t.TempDir()
	t.Setenv("GITHUB_SHA", revision)
	cmd := NewCommand(func() (string, error) { return "", nil })
	cmd.SetArgs([]string{"coverage", artifacts, output})
	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(output, "vcs.out")); err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(artifacts, "vcs-coverage-azure-devops", "coverage", "coverage.out")
	if err := os.WriteFile(profile, []byte("invalid profile\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := mergeCoverage(t.Context(), artifacts, t.TempDir(), revision); err == nil || !strings.Contains(err.Error(), "merge VCS coverage") {
		t.Errorf("coverage accepted a corrupt provider profile: %v", err)
	}
	file := filepath.Join(artifacts, "vcs-coverage-gitlab", journal.ResultFile)
	if err := journal.WriteJSON(file, journal.Result{Revision: revision, Skipped: true}); err != nil {
		t.Fatal(err)
	}
	if err := mergeCoverage(t.Context(), artifacts, t.TempDir(), revision); err == nil || !strings.Contains(err.Error(), "gitlab") {
		t.Fatalf("required provider skip was accepted: %v", err)
	}
	if err := mergeCoverage(t.Context(), t.TempDir(), t.TempDir(), revision); err == nil {
		t.Error("coverage accepted absent provider receipts")
	}
	if err := os.Rename(filepath.Join(artifacts, "vcs-coverage-azure-devops", "coverage"), filepath.Join(t.TempDir(), "counters")); err != nil {
		t.Fatal(err)
	}
	if err := mergeCoverage(t.Context(), artifacts, t.TempDir(), revision); err == nil || !strings.Contains(err.Error(), "azure-devops has no coverage counters") {
		t.Errorf("a passing provider without counters was accepted: %v", err)
	}
}
