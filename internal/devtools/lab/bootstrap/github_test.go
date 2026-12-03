package bootstrap_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/bootstrap"
)

func TestUnitTheGitHubSecretsAreSealedListedAcrossPagesAndNeverEchoed(t *testing.T) {
	f, url := newGitHubFake(t)
	s, err := bootstrap.NewGitHub(token, bootstrap.DefaultRepository, url)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"A", "B"} {
		if err := s.Put(t.Context(), fixtureEnv, name, "value-of-"+name); err != nil {
			t.Fatal(err)
		}
	}
	if f.secret(fixtureEnv, "B") != "value-of-B" {
		t.Errorf("B = %q", f.secret(fixtureEnv, "B"))
	}
	names, err := s.Names(t.Context(), fixtureEnv)
	slices.Sort(names)
	if err != nil || !slices.Equal(names, []string{"A", "B", "FIXTURE_INPUTS"}) {
		t.Errorf("Names = %v, %v", names, err)
	}
	if err := s.Environment(t.Context(), "none"); !errors.Is(err, bootstrap.ErrNoEnvironment) {
		t.Errorf("Environment(none) = %v", err)
	}
	if err := s.Put(t.Context(), "none", "A", "v"); !errors.Is(err, bootstrap.ErrGitHub) {
		t.Errorf("Put to no environment = %v", err)
	}
	wrong, err := bootstrap.NewGitHub("wrong-token", bootstrap.DefaultRepository, url)
	if err != nil {
		t.Fatal(err)
	}
	if err := wrong.Environment(t.Context(), fixtureEnv); !errors.Is(err, bootstrap.ErrGitHub) || err.Error() != "GitHub: read environment fixture-cloud: HTTP 401" {
		t.Errorf("Environment as a wrong token = %v", err)
	}
	gone, err := bootstrap.NewGitHub(token, bootstrap.DefaultRepository, "http://127.0.0.1:1/")
	if err != nil {
		t.Fatal(err)
	}
	if err := gone.Environment(t.Context(), fixtureEnv); err == nil || err.Error() != "GitHub: read environment fixture-cloud: no response" {
		t.Errorf("Environment without GitHub = %v", err)
	}
}

func TestUnitNewGitHubRefusesARepositoryThatIsNotOwnerSlashName(t *testing.T) {
	for _, repo := range []string{"", "owner", "/name", "owner/", "a/b/c"} {
		if _, err := bootstrap.NewGitHub(token, repo, ""); !errors.Is(err, bootstrap.ErrGitHub) {
			t.Errorf("NewGitHub(%q) = %v", repo, err)
		}
	}
	if _, err := bootstrap.NewGitHub(token, bootstrap.DefaultRepository, ""); err != nil {
		t.Errorf("NewGitHub of api.github.com = %v", err)
	}
}

func TestUnitTokenComesFromGHAuthTokenOnStandardOutput(t *testing.T) {
	r := newRunner()
	got, err := bootstrap.Token(t.Context(), r, "gh")
	if err != nil || got != token {
		t.Errorf("Token = %q, %v", got, err)
	}
	if want := []string{"gh auth token"}; !slices.Equal(r.verbs(), want) {
		t.Errorf("ran %v, want %v", r.verbs(), want)
	}
}

func TestUnitDefaultToolsReachTheRealServices(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "credentials"))
	if err := os.WriteFile(filepath.Join(dir, "config"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	tools := bootstrap.DefaultTools(func() (string, error) { return dir, nil })
	if _, err := tools.AWS(t.Context(), bootstrap.State{Profile: "infraweave-lab", Region: "eu-north-1"}); err == nil {
		t.Error("an absent profile loaded")
	}
	if _, err := tools.GitHub(token, bootstrap.DefaultRepository); err != nil {
		t.Errorf("GitHub = %v", err)
	}
	if repo, err := tools.Repository(); err != nil || repo != dir || tools.GH != "gh" || tools.Getenv("AWS_CONFIG_FILE") == "" {
		t.Errorf("tools = %+v", tools)
	}
}
