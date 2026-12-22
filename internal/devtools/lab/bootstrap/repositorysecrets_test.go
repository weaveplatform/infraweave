package bootstrap_test

import (
	"errors"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/bootstrap"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

// withRepositorySecrets gives the harness's mapping the repository
// secrets SHARED_GROUP and SHARED_TOKEN, and the repository the values of
// have.
func withRepositorySecrets(t *testing.T, h *harness, have ...string) {
	t.Helper()
	raw, err := repofiles.Read(t, path.Join("internal/devtools/lab/bootstrap/testdata/repo", bootstrap.MappingFile))
	if err != nil {
		t.Fatal(err)
	}
	raw = append(raw, "repository:\n  manual: [SHARED_TOKEN, SHARED_GROUP]\n"...)
	if err := os.WriteFile(filepath.Join(h.repository, bootstrap.MappingFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	h.github.repository = map[string]string{}
	for _, name := range have {
		h.github.repository[name] = "set by hand"
	}
}

func TestUnitCheckListsTheRepositorySecretsTheRepositoryLacks(t *testing.T) {
	h := newHarness(t)
	withRepositorySecrets(t, h, "SHARED_TOKEN")
	err := h.run(t, "", "--check")
	if !errors.Is(err, bootstrap.ErrMissing) || !strings.Contains(err.Error(), "secrets or states missing: 3") {
		t.Fatalf("check = %v, want 3 missing", err)
	}
	want := "repository: missing SHARED_GROUP\n" +
		"fixture-cloud: missing FIXTURE_BUCKET, FIXTURE_WRITER_ROLE\nbase/aws: applied\nfixture/aws: applied\n"
	if h.stdout.String() != want {
		t.Errorf("stdout = %q, want %q", h.stdout.String(), want)
	}
	h.github.repository["SHARED_GROUP"] = "set by hand"
	h.runner.outputs, h.runner.changes = h.runner.applied, nil
	if err := h.run(t, "", fixtureRoot); err != nil {
		t.Fatal(err)
	}
	if err := h.run(t, "", "--check"); err != nil {
		t.Fatal(err)
	}
	want = "repository: all 2 secrets present\nfixture-cloud: all 3 secrets present\nbase/aws: applied\nfixture/aws: applied\n"
	if h.stdout.String() != want {
		t.Errorf("stdout = %q, want %q", h.stdout.String(), want)
	}
	if err := h.run(t, "", "--check", fixtureRoot); err != nil || h.stdout.String() != "fixture-cloud: all 3 secrets present\nfixture/aws: applied\n" {
		t.Errorf("check of one root = %v, %q; it checks that root's environment alone", err, h.stdout.String())
	}
}

// GitHub gives a job the environment's secret over the repository's of
// the same name, so a leftover environment copy hides the repository
// secret from every job that waits on the environment.
func TestUnitCheckReportsAnEnvironmentSecretThatShadowsARepositorySecret(t *testing.T) {
	h := newHarness(t)
	withRepositorySecrets(t, h, "SHARED_GROUP", "SHARED_TOKEN")
	h.runner.outputs, h.runner.changes = h.runner.applied, nil
	if err := h.run(t, "", fixtureRoot); err != nil {
		t.Fatal(err)
	}
	h.github.environments[fixtureEnv]["SHARED_TOKEN"] = "a leftover copy"
	h.github.environments[fixtureEnv]["SHARED_GROUP"] = "a leftover copy"
	shadow := "fixture-cloud: shadows the repository secrets SHARED_GROUP, SHARED_TOKEN; delete the environment's copies\n"
	for args, want := range map[string]string{
		"--check": "repository: all 2 secrets present\nfixture-cloud: all 3 secrets present\n" + shadow +
			"base/aws: applied\nfixture/aws: applied\n",
		"--check " + fixtureRoot: "fixture-cloud: all 3 secrets present\n" + shadow + "fixture/aws: applied\n",
	} {
		err := h.run(t, "", strings.Fields(args)...)
		if !errors.Is(err, bootstrap.ErrShadowed) || errors.Is(err, bootstrap.ErrMissing) || !strings.Contains(err.Error(), "shadow repository secrets: 2") {
			t.Errorf("%s = %v, want 2 shadowed and none missing", args, err)
		}
		if h.stdout.String() != want {
			t.Errorf("%s stdout = %q, want %q", args, h.stdout.String(), want)
		}
	}
	delete(h.github.repository, "SHARED_GROUP")
	err := h.run(t, "", "--check")
	if !errors.Is(err, bootstrap.ErrShadowed) || !errors.Is(err, bootstrap.ErrMissing) {
		t.Errorf("check with a missing and a shadowed secret = %v, want both", err)
	}
}

func TestUnitCheckRefusesARepositoryWhoseSecretsItCannotList(t *testing.T) {
	h := newHarness(t)
	withRepositorySecrets(t, h)
	h.github.repoListStatus = http.StatusForbidden
	err := h.run(t, "", "--check")
	if !errors.Is(err, bootstrap.ErrGitHub) || !strings.Contains(err.Error(), "check the repository: GitHub: list repository secrets: HTTP 403") {
		t.Errorf("check of an unreadable repository = %v", err)
	}
	if h.stdout.String() != "" {
		t.Errorf("stdout = %q, want nothing before the failure", h.stdout.String())
	}
}
