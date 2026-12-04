package vcsci

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/vcsplatform"
)

func TestUnitVCSDispatchSelectsEvenWithoutANightlyBaseline(t *testing.T) {
	output := filepath.Join(t.TempDir(), "output")
	env := map[string]string{"GITHUB_OUTPUT": output, "GITHUB_EVENT_NAME": "workflow_dispatch"}
	if err := planRun(t.Context(), t.TempDir(), "gitlab", func(key string) string { return env[key] }); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(output)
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
