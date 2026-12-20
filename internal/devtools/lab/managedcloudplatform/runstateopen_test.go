package managedcloudplatform

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/ciidentity"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/runstate"
)

// openedWith is a platform whose run-state store is opened by a recorder
// of the environment it is opened with, over one fake cloud.
func openedWith(t *testing.T) (*Platform, *fake.Provider, *[]string) {
	t.Helper()
	pr := fake.New("aws", &fake.Cloud{Directory: t.TempDir()})
	providers := &provider.Registry{}
	providers.Register(pr)
	p := New(Settings{RunState: "s3://bucket", RunStateRegion: "eu-west-1"}, providers, t.TempDir())
	p.Environ = func() []string { return []string{"PATH=/usr/bin", "AWS_ROLE_ARN=arn:aws:iam::210987654321:role/run"} }
	var opened []string
	dir := t.TempDir()
	p.runStateOpener = func(ctx context.Context, _, _, _ string, environ []string) (runstate.Store, error) {
		opened = environ
		return runstate.Open(ctx, fileURI(dir), "", "", nil) //nolint:wrapcheck // the test's own store
	}
	return p, pr, &opened
}

// The store signs in as the providers' tools do: a job's environment names
// a role but no way to assume it until each provider's Environment adds
// its token file, which Refresh writes first.
func TestUnitRunStateStoreOpensWithTheProvidersRenewedEnvironment(t *testing.T) {
	r := chi.NewRouter()
	r.Get("/token", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"value":"github-token"}`)) })
	s := httptest.NewServer(r)
	t.Cleanup(s.Close)
	t.Setenv(ciidentity.RequestURLVariable, s.URL+"/token?api-version=2.0")
	t.Setenv(ciidentity.RequestTokenVariable, "request-token")
	p, pr, opened := openedWith(t)
	if _, err := p.openStore(t.Context()); err != nil {
		t.Fatalf("openStore = %v", err)
	}
	if !slices.ContainsFunc(*opened, func(kv string) bool { return strings.HasPrefix(kv, "TF_VAR_"+fake.CloudDirectoriesVariable+"=") }) {
		t.Errorf("the store opened with %q, without the provider's Environment", *opened)
	}
	if pr.Refreshes() != 1 {
		t.Errorf("the provider renewed its credentials %d times before the store opened, want 1", pr.Refreshes())
	}
}

func TestUnitRunStateStoreIsNotOpenedOnACredentialItCouldNotRenew(t *testing.T) {
	p, pr, opened := openedWith(t)
	pr.Unavailable("Refresh")
	if _, err := p.openStore(t.Context()); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("openStore = %v, want the renewal's failure", err)
	}
	if *opened != nil {
		t.Error("the store was opened after a failed renewal")
	}
}

// fileURI is the directory store's URI of dir. A Windows path, C:\dir,
// takes the slash a file URI's path starts with, so the drive letter is
// not read as a host and port.
func fileURI(dir string) string {
	p := filepath.ToSlash(dir)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return "file://" + p
}
