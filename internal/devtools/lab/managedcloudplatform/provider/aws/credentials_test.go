package aws_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/ciidentity"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/aws"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/providertest"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

const requestToken = "request-token-0123456789"

var jobEnvironment = []string{
	"PATH=/usr/bin", "AWS_ACCESS_KEY_ID=AKIAEXAMPLE", "AWS_SECRET_ACCESS_KEY=secret", "AWS_SESSION_TOKEN=session",
	"AWS_WEB_IDENTITY_TOKEN_FILE=/stale", "AWS_ROLE_SESSION_NAME=stale", "AWS_ROLE_ARN=arn:aws:iam::210987654321:role/run",
	"ACTIONS_ID_TOKEN_REQUEST_URL=http://127.0.0.1:1/token?api-version=2.0", "ACTIONS_ID_TOKEN_REQUEST_TOKEN=" + requestToken, "HOME=/home/user",
}

func TestUnitEnvironmentSwapsStaticKeysForTheWebIdentityFile(t *testing.T) {
	dir := t.TempDir()
	p := aws.New(provider.CLI{}, dir)
	base := slices.Clone(jobEnvironment)
	got := p.Environment(base)
	want := []string{
		"PATH=/usr/bin", "AWS_ROLE_ARN=arn:aws:iam::210987654321:role/run",
		"ACTIONS_ID_TOKEN_REQUEST_URL=http://127.0.0.1:1/token?api-version=2.0", "ACTIONS_ID_TOKEN_REQUEST_TOKEN=" + requestToken, "HOME=/home/user",
		"AWS_WEB_IDENTITY_TOKEN_FILE=" + filepath.Join(dir, "aws-web-identity-token"), "AWS_ROLE_SESSION_NAME=infraweave-lab",
	}
	if !slices.Equal(got, want) {
		t.Errorf("Environment = %q, want %q", got, want)
	}
	if !slices.Equal(base, jobEnvironment) {
		t.Error("Environment changed its argument")
	}
}

func TestUnitEnvironmentIsUnchangedOutsideAJob(t *testing.T) {
	p := aws.New(provider.CLI{}, t.TempDir())
	withoutEndpoint := []string{"PATH=/usr/bin", "AWS_ACCESS_KEY_ID=AKIAEXAMPLE", "AWS_ROLE_ARN=arn:aws:iam::210987654321:role/run"}
	withoutRole := []string{
		"PATH=/usr/bin", "AWS_ACCESS_KEY_ID=AKIAEXAMPLE", "AWS_ROLE_ARN=",
		"ACTIONS_ID_TOKEN_REQUEST_URL=http://127.0.0.1:1/token?api-version=2.0", "ACTIONS_ID_TOKEN_REQUEST_TOKEN=" + requestToken,
	}
	for name, base := range map[string][]string{"no token endpoint": withoutEndpoint, "no role": withoutRole, "nothing": nil} {
		if got := p.Environment(base); !slices.Equal(got, base) {
			t.Errorf("Environment with %s = %q, want %q", name, got, base)
		}
	}
}

// tokenEndpoint serves GitHub's token endpoint and records the audiences
// it is asked for; each token it issues is numbered.
func tokenEndpoint(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	var audiences []string
	r := chi.NewRouter()
	r.Get("/token", func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "bearer "+requestToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		audiences = append(audiences, req.URL.Query().Get("audience"))
		_, _ = w.Write([]byte(`{"value":"github-token-` + strconv.Itoa(len(audiences)) + `"}`))
	})
	s := httptest.NewServer(r)
	t.Cleanup(s.Close)
	return s, &audiences
}

func TestUnitRefreshWritesAFreshToken(t *testing.T) {
	s, audiences := tokenEndpoint(t)
	t.Setenv(ciidentity.RequestURLVariable, s.URL+"/token?api-version=2.0")
	t.Setenv(ciidentity.RequestTokenVariable, requestToken)
	t.Setenv("AWS_ROLE_ARN", "arn:aws:iam::210987654321:role/run")
	dir := t.TempDir()
	p := aws.New(provider.CLI{}, dir)
	path := filepath.Join(dir, "aws-web-identity-token")
	for i, want := range []string{"github-token-1", "github-token-2"} {
		if err := p.Refresh(t.Context()); err != nil {
			t.Fatalf("Refresh %d = %v", i+1, err)
		}
		if got, err := repofiles.Read(t, path); err != nil || string(got) != want {
			t.Errorf("token file after Refresh %d = %q, %v; want %q", i+1, got, err, want)
		}
	}
	if !slices.Equal(*audiences, []string{"sts.amazonaws.com", "sts.amazonaws.com"}) {
		t.Errorf("audiences = %q", *audiences)
	}
	if !slices.Contains(p.Environment(os.Environ()), "AWS_WEB_IDENTITY_TOKEN_FILE="+path) {
		t.Error("Environment does not name the file Refresh writes")
	}
}

func TestUnitRefreshDoesNothingWithoutAJobAndNamesNoTokenOnFailure(t *testing.T) {
	dir := t.TempDir()
	p := aws.New(provider.CLI{}, dir)
	t.Setenv(ciidentity.RequestURLVariable, "")
	t.Setenv(ciidentity.RequestTokenVariable, "")
	t.Setenv("AWS_ROLE_ARN", "arn:aws:iam::210987654321:role/run")
	if err := p.Refresh(t.Context()); err != nil {
		t.Errorf("Refresh outside a job = %v", err)
	}
	s, _ := tokenEndpoint(t)
	t.Setenv(ciidentity.RequestURLVariable, s.URL+"/token?api-version=2.0")
	t.Setenv(ciidentity.RequestTokenVariable, "wrong-"+requestToken)
	t.Setenv("AWS_ROLE_ARN", "")
	if err := p.Refresh(t.Context()); err != nil {
		t.Errorf("Refresh without a role = %v", err)
	}
	t.Setenv("AWS_ROLE_ARN", "arn:aws:iam::210987654321:role/run")
	if err := p.Refresh(t.Context()); err == nil || strings.Contains(err.Error(), requestToken) {
		t.Errorf("Refresh with a refused request token = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "aws-web-identity-token")); err == nil {
		t.Error("Refresh wrote a token file without a token")
	}
	t.Setenv(ciidentity.RequestTokenVariable, requestToken)
	if err := aws.New(provider.CLI{}, filepath.Join(dir, "missing")).Refresh(t.Context()); err == nil {
		t.Error("Refresh into a missing directory succeeded")
	}
}

// environs records the environment each command starts with.
type environs struct {
	*providertest.Recorded
	envs [][]string
}

func (e *environs) Start(s command.Spec) (command.Process, error) {
	e.envs = append(e.envs, s.Env)
	return e.Recorded.Start(s) //nolint:wrapcheck // the recorder's own answer
}

// In a job that may mint tokens, the aws CLI the provider starts signs in
// with the web identity token file Refresh writes, not with the job's
// environment as it is, which names a role and no way to assume it.
func TestUnitCommandsStartWithTheWebIdentityTokenFile(t *testing.T) {
	dir := t.TempDir()
	rec := &environs{Recorded: providertest.NewRecorded(t, answer("sts", map[string]string{"Account": "210987654321"}))}
	p := aws.New(provider.CLI{Commands: rec, Environ: func() []string { return slices.Clone(jobEnvironment) }}, dir)
	if err := p.VerifyIdentity(t.Context(), ids); err != nil {
		t.Fatalf("VerifyIdentity = %v", err)
	}
	if len(rec.envs) != 1 {
		t.Fatalf("%d commands started, want 1", len(rec.envs))
	}
	env := rec.envs[0]
	if !slices.Contains(env, "AWS_WEB_IDENTITY_TOKEN_FILE="+filepath.Join(dir, "aws-web-identity-token")) {
		t.Errorf("the aws CLI started without the web identity token file: %q", env)
	}
	if slices.Contains(env, "AWS_ACCESS_KEY_ID=AKIAEXAMPLE") {
		t.Errorf("the aws CLI started with the job's static key: %q", env)
	}
}
