package bootstrap_test

import (
	"errors"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/bootstrap"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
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

// withRepositoryRoot makes the harness mapping's fixture root write its
// secrets to the repository instead of an environment, with
// FIXTURE_INPUTS as a repository secret it lists, which the repository
// holds.
func withRepositoryRoot(t *testing.T, h *harness) {
	t.Helper()
	raw, err := repofiles.Read(t, path.Join("internal/devtools/lab/bootstrap/testdata/repo", bootstrap.MappingFile))
	if err != nil {
		t.Fatal(err)
	}
	// A Windows checkout ends the fixture's lines with CRLF.
	lf := strings.ReplaceAll(string(raw), "\r\n", "\n")
	text := strings.Replace(lf, "    environment: "+fixtureEnv+"\n", "    repository: true\n", 1)
	if text == lf {
		t.Fatal("the fixture mapping names no environment to replace")
	}
	if err := os.WriteFile(filepath.Join(h.repository, bootstrap.MappingFile), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	h.github.repository = map[string]string{"FIXTURE_INPUTS": "set by hand"}
}

func TestUnitBootstrapWritesARepositoryRootsSecretsToTheRepository(t *testing.T) {
	h := newHarness(t)
	withRepositoryRoot(t, h)
	delete(h.github.environments, fixtureEnv)
	if err := h.run(t, fixtureRoot+"\n", fixtureRoot); err != nil {
		t.Fatalf("bootstrap: %v\n%s", err, h.stderr.String())
	}
	for name, want := range map[string]string{"FIXTURE_BUCKET": bucketValue, "FIXTURE_WRITER_ROLE": writerValue} {
		if got := h.github.repositorySecret(name); got != want {
			t.Errorf("repository secret %s = %q, want %q", name, got, want)
		}
	}
	if !strings.Contains(h.stdout.String(), "Wrote 2 secrets to the repository: FIXTURE_BUCKET, FIXTURE_WRITER_ROLE") {
		t.Errorf("stdout lacks the repository write:\n%s", h.stdout.String())
	}
	if r := h.record(t); !r.Repository || r.Environment != "" || !slices.Equal(r.Secrets, []string{"FIXTURE_BUCKET", "FIXTURE_WRITER_ROLE"}) {
		t.Errorf("record = %+v, want the two secrets written to the repository", r)
	}
	if found := leaks(h.everything(t)); len(found) > 0 {
		t.Errorf("output, log, record or argv carry %q", found)
	}
}

func TestUnitCheckListsARepositoryRootsSecretsUnderTheRepository(t *testing.T) {
	h := newHarness(t)
	withRepositoryRoot(t, h)
	err := h.run(t, "", "--check")
	if !errors.Is(err, bootstrap.ErrMissing) || !strings.Contains(err.Error(), "secrets or states missing: 2") {
		t.Fatalf("check = %v, want 2 missing", err)
	}
	want := "repository: missing FIXTURE_BUCKET, FIXTURE_WRITER_ROLE\nbase/aws: applied\nfixture/aws: applied\n"
	if h.stdout.String() != want {
		t.Errorf("stdout = %q, want %q", h.stdout.String(), want)
	}
	h.runner.outputs, h.runner.changes = h.runner.applied, nil
	if err := h.run(t, "", fixtureRoot); err != nil {
		t.Fatal(err)
	}
	for args, want := range map[string]string{
		"--check":                "repository: all 3 secrets present\nbase/aws: applied\nfixture/aws: applied\n",
		"--check " + fixtureRoot: "repository: all 3 secrets present\nfixture/aws: applied\n",
	} {
		if err := h.run(t, "", strings.Fields(args)...); err != nil || h.stdout.String() != want {
			t.Errorf("%s = %v, %q, want %q", args, err, h.stdout.String(), want)
		}
	}
}

func TestUnitBootstrapRefusesARepositoryRootWhoseSecretItCannotWrite(t *testing.T) {
	h := newHarness(t)
	withRepositoryRoot(t, h)
	h.github.putStatus = http.StatusForbidden
	err := h.run(t, fixtureRoot+"\n", fixtureRoot)
	if !errors.Is(err, bootstrap.ErrGitHub) || !strings.Contains(err.Error(), "write repository secret FIXTURE_BUCKET: HTTP 403") {
		t.Errorf("bootstrap with a refused write = %v", err)
	}
	h.github.putStatus, h.github.repoKeyStatus = 0, http.StatusForbidden
	err = h.run(t, fixtureRoot+"\n", fixtureRoot)
	if !errors.Is(err, bootstrap.ErrGitHub) || !strings.Contains(err.Error(), "read the repository's public key: HTTP 403") {
		t.Errorf("bootstrap with an unreadable public key = %v", err)
	}
}

func TestUnitTheRepositorySecretsAreTheManualAndTheRepositoryRootsSecrets(t *testing.T) {
	const body = "state:\n  bucket: bkt\n  region: r\n  profile: p\n  operator: o\n" +
		"repository: {manual: [C]}\n" +
		"roots:\n  - {name: kek/aws, key: k, repository: true, secrets: {B: b}, manual: [A]}\n" +
		"  - {name: kek/gcp, key: k2, environment: e, secrets: {D: d}}\n"
	m, err := bootstrap.DecodeMapping([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if got := m.RepositorySecrets(); !slices.Equal(got, []string{"A", "B", "C"}) {
		t.Errorf("RepositorySecrets = %q, want A, B, C", got)
	}
	if order, roots := m.Environments(); !slices.Equal(order, []string{"e"}) || len(roots["e"]) != 1 {
		t.Errorf("Environments = %q, %v; a repository root is in none", order, roots)
	}
}
