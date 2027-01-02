package managedcloudplatform_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/github"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/githubapp"
)

const (
	appID        = "918273"
	organization = "private-organization"
	parkedURL    = "https://private-parked.example.test/hook"
	gitlabGroup  = "private/run-group"
	gitlabToken  = "glpat-private-token-value"
	adminToken   = "ghp_private-admin-token"
)

// app is the App's client as GitHub would answer it.
type app struct {
	hook      githubapp.HookConfig
	found     bool
	selection string
	err       error
	asked     []string
	patches   int
}

func (a *app) Identity() string                                  { return "test-app" }
func (a *app) Get(context.Context) (githubapp.HookConfig, error) { return a.hook, nil }
func (a *app) Patch(_ context.Context, c githubapp.HookConfig) error {
	a.patches++
	a.hook = c
	return nil
}

func (a *app) Installation(_ context.Context, org string) (bool, string, error) {
	a.asked = append(a.asked, org)
	return a.found, a.selection, a.err
}

// hooksOnly is an App client that cannot read installations.
type hooksOnly struct{ hooks githubapp.AppHooks }

func (h hooksOnly) Identity() string { return h.hooks.Identity() }

func (h hooksOnly) Get(ctx context.Context) (githubapp.HookConfig, error) { return h.hooks.Get(ctx) }

func (h hooksOnly) Patch(ctx context.Context, c githubapp.HookConfig) error {
	return h.hooks.Patch(ctx, c)
}

func parkedApp(t *testing.T) *app {
	t.Helper()
	parked, err := githubapp.ParkingConfig(parkedURL)
	if err != nil {
		t.Fatal(err)
	}
	return &app{hook: parked, found: true, selection: "all"}
}

// appEnv is the environment of a ready App on the GitHub organization.
func appEnv(t *testing.T) map[string]string {
	t.Helper()
	key, err := repofiles.Read(t, "test/lab/githubapp/testdata/synthetic-app-key.pem")
	if err != nil {
		t.Fatal(err)
	}
	derived, err := githubapp.DeriveAppKey(appID, key)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]string{
		github.EnvOrganization: organization, github.EnvAdminToken: adminToken,
		githubapp.EnvAppID: appID, githubapp.EnvAppKey: string(key), githubapp.EnvReady: derived.Readiness, githubapp.EnvParkedURL: parkedURL,
	}
}

func check(t *testing.T, a githubapp.AppHooks, env map[string]string) error {
	t.Helper()
	g := managedcloudplatform.GitHubApp{Hooks: func(id string, _ []byte) (githubapp.AppHooks, error) {
		if id != appID {
			t.Errorf("the client was built for App %q", id)
		}
		return a, nil
	}}
	return g.Check(t.Context(), func(name string) string { return env[name] })
}

const appProblem = "the GitHub App of the run's hosting environment"

func TestUnitGitHubAppFailsNamingTheUnsetVariable(t *testing.T) {
	for _, name := range []string{
		github.EnvOrganization, github.EnvAdminToken, githubapp.EnvAppID, githubapp.EnvAppKey, githubapp.EnvReady, githubapp.EnvParkedURL,
	} {
		env := appEnv(t)
		delete(env, name)
		a := parkedApp(t)
		err := check(t, a, env)
		if !errors.Is(err, managedcloudplatform.ErrPrerequisite) || !strings.Contains(err.Error(), appProblem+": "+name+" is not set") {
			t.Errorf("without %s: %v", name, err)
		}
		if len(a.asked) != 0 {
			t.Errorf("without %s the App's installation was read", name)
		}
	}
}

func TestUnitGitHubAppFailsWhenItsKeyAndReadinessDisagree(t *testing.T) {
	env := appEnv(t)
	env[githubapp.EnvReady] = "v1:another-key"
	if err := check(
		t,
		parkedApp(t),
		env,
	); !errors.Is(err, githubapp.ErrNotReady) ||
		!strings.HasPrefix(strings.TrimPrefix(err.Error(), managedcloudplatform.ErrPrerequisite.Error()+": "), appProblem) {
		t.Errorf("a stale readiness = %v", err)
	}
}

func TestUnitGitHubAppFailsWhenTheAppIsNotInstalled(t *testing.T) {
	a := parkedApp(t)
	a.found = false
	err := check(t, a, appEnv(t))
	if !errors.Is(err, managedcloudplatform.ErrPrerequisite) || !strings.Contains(err.Error(), appProblem+" is not installed on the GitHub organization") {
		t.Errorf("an App not installed = %v", err)
	}
	if len(a.asked) != 1 || a.asked[0] != organization {
		t.Errorf("the installation was read for %v", a.asked)
	}
	a.err = errors.New("the GitHub App's installation could not be read")
	if err := check(t, a, appEnv(t)); !errors.Is(err, managedcloudplatform.ErrPrerequisite) || !strings.Contains(err.Error(), "could not be read") {
		t.Errorf("an unread installation = %v", err)
	}
	if err := check(t, hooksOnly{a}, appEnv(t)); !errors.Is(err, managedcloudplatform.ErrPrerequisite) || !strings.Contains(err.Error(), "cannot read installations") {
		t.Errorf("a client without installations = %v", err)
	}
	g := managedcloudplatform.GitHubApp{Hooks: func(string, []byte) (githubapp.AppHooks, error) { return nil, errors.New("no client") }}
	env := appEnv(t)
	if err := g.Check(t.Context(), func(n string) string { return env[n] }); !errors.Is(err, managedcloudplatform.ErrPrerequisite) {
		t.Errorf("a failed client = %v", err)
	}
}

func TestUnitGitHubAppFailsWhenItsInstallationCoversSelectedRepositories(t *testing.T) {
	a := parkedApp(t)
	a.selection = "selected"
	err := check(t, a, appEnv(t))
	want := appProblem + " is installed on selected repositories only, so a new run repository would be unreachable"
	if !errors.Is(err, managedcloudplatform.ErrPrerequisite) || !strings.Contains(err.Error(), want) {
		t.Errorf("a selected installation = %v", err)
	}
}

func TestUnitGitHubAppFailsWhenItsWebhookIsLeased(t *testing.T) {
	a := parkedApp(t)
	a.hook.URL = "https://leased.trycloudflare.com/webhooks/1"
	err := check(t, a, appEnv(t))
	want := appProblem + " has its webhook leased: another run of the same hosting environment holds it, or a run left it leased; " + github.ParkInstruction
	if !errors.Is(err, github.ErrHook) || !errors.Is(err, managedcloudplatform.ErrPrerequisite) || !strings.Contains(err.Error(), want) {
		t.Errorf("a leased hook = %v", err)
	}
	if a.patches != 0 {
		t.Error("the check parked the hook")
	}
}

func TestUnitGitHubAppPassesWhenInstalledAndParked(t *testing.T) {
	a := parkedApp(t)
	if err := check(t, a, appEnv(t)); err != nil {
		t.Errorf("a ready App = %v", err)
	}
	if got := managedcloudplatform.Registered(); len(got) != len(capabilityprofile.Prerequisites) || got[capabilityprofile.PrerequisiteGitHubApp] == nil ||
		got[capabilityprofile.PrerequisiteGitLabToken] == nil || got[capabilityprofile.PrerequisiteServerCloudTrust] == nil {
		t.Errorf("Registered = %v; want every prerequisite name", got)
	}
}

// gitlab answers the group's page with status for the token, and 401 for
// any other.
func gitlab(t *testing.T, status int) string {
	t.Helper()
	r := chi.NewRouter()
	r.Get("/api/v4/groups/{group}", func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Header.Get("PRIVATE-TOKEN") != gitlabToken:
			w.WriteHeader(http.StatusUnauthorized)
		case chi.URLParam(req, "group") != "private%2Frun-group" && req.URL.RawPath != "/api/v4/groups/private%2Frun-group":
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(status)
		}
	})
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return srv.URL
}

func gitlabEnv() map[string]string {
	return map[string]string{managedcloudplatform.EnvGitLabGroup: gitlabGroup, managedcloudplatform.EnvGitLabToken: gitlabToken}
}

func checkGitLab(t *testing.T, api string, env map[string]string) error {
	t.Helper()
	return managedcloudplatform.GitLabToken{API: api}.Check(t.Context(), func(n string) string { return env[n] })
}

func TestUnitGitLabTokenFailsNamingTheUnsetVariable(t *testing.T) {
	for _, name := range []string{managedcloudplatform.EnvGitLabGroup, managedcloudplatform.EnvGitLabToken} {
		env := gitlabEnv()
		delete(env, name)
		if err := checkGitLab(t, "http://127.0.0.1:1", env); !errors.Is(err, managedcloudplatform.ErrPrerequisite) || !strings.Contains(err.Error(), name+" is not set") {
			t.Errorf("without %s: %v", name, err)
		}
	}
	if err := checkGitLab(t, gitlab(t, http.StatusOK), gitlabEnv()); err != nil {
		t.Errorf("an accepted token = %v", err)
	}
}

func TestUnitGitLabTokenFailsWhenGitLabRefusesIt(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound} {
		err := checkGitLab(t, gitlab(t, status), gitlabEnv())
		want := managedcloudplatform.EnvGitLabToken + " is not accepted for the group " + managedcloudplatform.EnvGitLabGroup + " names"
		if !errors.Is(err, managedcloudplatform.ErrPrerequisite) || !strings.Contains(err.Error(), want) {
			t.Errorf("GitLab answering %d = %v", status, err)
		}
	}
	env := gitlabEnv()
	env[managedcloudplatform.EnvGitLabToken] = "another-token"
	if err := checkGitLab(t, gitlab(t, http.StatusOK), env); err == nil {
		t.Error("a token GitLab does not know passed")
	}
	if err := checkGitLab(
		t,
		gitlab(t, http.StatusInternalServerError),
		gitlabEnv(),
	); !errors.Is(err, managedcloudplatform.ErrPrerequisite) ||
		!strings.Contains(err.Error(), "answered 500") {
		t.Errorf("GitLab failing = %v", err)
	}
	if err := checkGitLab(t, "http://127.0.0.1:1", gitlabEnv()); !errors.Is(err, managedcloudplatform.ErrPrerequisite) || !strings.Contains(err.Error(), "could not be reached") {
		t.Errorf("GitLab unreachable = %v", err)
	}
	if err := checkGitLab(t, "http://[::1", gitlabEnv()); !errors.Is(err, managedcloudplatform.ErrPrerequisite) {
		t.Errorf("an invalid API = %v", err)
	}
}

func TestUnitPrerequisiteProblemsCarryNoSecretOrIdentifier(t *testing.T) {
	problems := make([]error, 0, 8)
	for _, mutate := range []func(*app, map[string]string){
		func(_ *app, env map[string]string) { delete(env, github.EnvAdminToken) },
		func(_ *app, env map[string]string) { env[githubapp.EnvReady] = "v1:" + organization },
		func(a *app, _ map[string]string) { a.found = false },
		func(a *app, _ map[string]string) { a.selection = "selected" },
		func(a *app, _ map[string]string) { a.hook.URL = "https://leased.trycloudflare.com/webhooks/1" },
	} {
		a, env := parkedApp(t), appEnv(t)
		mutate(a, env)
		problems = append(problems, check(t, a, env))
	}
	for _, status := range []int{http.StatusUnauthorized, http.StatusInternalServerError} {
		problems = append(problems, checkGitLab(t, gitlab(t, status), gitlabEnv()))
	}
	problems = append(problems, checkGitLab(t, "http://127.0.0.1:1", gitlabEnv()))
	key := appEnv(t)[githubapp.EnvAppKey]
	for _, err := range problems {
		if err == nil {
			t.Error("a broken prerequisite passed")
			continue
		}
		for _, private := range []string{appID, organization, parkedURL, gitlabGroup, "run-group", gitlabToken, adminToken, key, "BEGIN"} {
			if strings.Contains(err.Error(), private) {
				t.Errorf("%q carries %q", err, private)
			}
		}
	}
}
