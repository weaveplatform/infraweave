package vcsci

import (
	"encoding/json"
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
	if err := mergeCoverage(t.Context(), artifacts, output, revision); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(output, "vcs.out")); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(artifacts, "vcs-coverage-gitlab", journal.ResultFile)
	if err := journal.WriteJSON(file, journal.Result{Revision: revision, Skipped: true}); err != nil {
		t.Fatal(err)
	}
	if err := mergeCoverage(t.Context(), artifacts, t.TempDir(), revision); err == nil || !strings.Contains(err.Error(), "gitlab") {
		t.Fatalf("required provider skip was accepted: %v", err)
	}
}
