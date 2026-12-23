package managedcloudplatform

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/password"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

// TestAccIdentityProviderServesDiscoveryThroughItsFront applies the
// runner's services root with real Terraform and Docker, Dex alone with
// the stand-in tunnel's URL as its issuer, and reads the real Dex's
// discovery document through the front and through the tunnel. Without
// Docker it skips, except where INFRAWEAVE_ACCEPT_REQUIRE_DOCKER is set.
func TestAccIdentityProviderServesDiscoveryThroughItsFront(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()
	if err := deps.DockerReachable(ctx); err != nil {
		if os.Getenv("INFRAWEAVE_ACCEPT_REQUIRE_DOCKER") != "" {
			t.Fatal(err)
		}
		t.Skip(err)
	}
	bin := pinnedTerraform(ctx, t)
	var hash bytes.Buffer
	if err := password.Hash(password.Bcrypt, strings.NewReader("user-password\n"), &hash); err != nil {
		t.Fatal(err)
	}
	s := newStandIn(t, nil)
	p := &Platform{Root: repofiles.Root(t), Terraform: bin, Docker: "docker", Tunnel: s, Reached: s.reached, Client: s.server.Client(), Environ: toolEnviron}
	r := cloudRun(t)
	r.Progress = evidence.NewProgress(testWriter{t}, &evidence.Redactor{})
	services := testinfrastructure.Run{Suite: r.Suite, Directory: filepath.Join(r.Directory, ServicesDirectory), Owner: r.Owner, Progress: r.Progress}
	t.Cleanup(func() {
		if _, err := os.Stat(services.Directory); err != nil {
			return
		}
		c, err := p.services().Down(context.Background(), services)
		if err != nil || !c.Passed {
			t.Errorf("the services root's cleanup = %+v, %v", c, err)
		}
	})
	held := localdockerservices.DexSecrets{ClientSecret: "acceptance-client-secret", UserPasswordBcrypt: strings.TrimSpace(hash.String())}
	idp, err := p.startIdentityProvider(ctx, r, held, "https://zone.example.test/auth/oidc/callback")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := idp.Stop(context.Background()); err != nil {
			t.Error(err)
		}
	})
	if idp.Issuer != s.server.URL {
		t.Errorf("issuer %q; the tunnel's URL is %s", idp.Issuer, s.server.URL)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, idp.front.origin+discoveryPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var doc struct {
		Issuer                string `json:"issuer"`
		AuthorizationEndpoint string `json:"authorization_endpoint"` //nolint:tagliatelle // OpenID Connect discovery's key
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("discovery through the front = %d, %v", resp.StatusCode, err)
	}
	if doc.Issuer != s.server.URL || !strings.HasPrefix(doc.AuthorizationEndpoint, s.server.URL+"/") {
		t.Errorf("Dex's discovery document through the front names issuer %q and authorization endpoint %q", doc.Issuer, doc.AuthorizationEndpoint)
	}
	if err := idp.Healthy(ctx); err != nil {
		t.Errorf("Healthy through the tunnel = %v", err)
	}
}

// pinnedTerraform is the Terraform release test/deps pins: the pinned
// Linux build on Linux and, elsewhere, terraform on the PATH once it
// reports that release.
func pinnedTerraform(ctx context.Context, t *testing.T) string {
	t.Helper()
	if runtime.GOOS != "linux" {
		version, err := terraform.Version(ctx, command.Exec{}, "terraform")
		if err != nil || version != deps.Terraform.Version {
			t.Fatalf("terraform on the PATH is %q, %v; the test needs %s", version, err, deps.Terraform.Version)
		}
		return "terraform"
	}
	d := &deps.Dependencies{}
	t.Cleanup(func() { _ = d.Close(context.WithoutCancel(ctx)) })
	bin, err := d.Tool(ctx, deps.Terraform, runtime.GOARCH)
	if err != nil {
		t.Fatal(err)
	}
	return bin
}

// testWriter writes the run's progress to the test's log.
type testWriter struct{ t *testing.T }

func (w testWriter) Write(p []byte) (int, error) {
	w.t.Log(strings.TrimRight(string(p), "\n"))
	return len(p), nil
}

// toolEnviron is the test's environment without the FIPS settings a FIPS
// test run carries: they belong to the platform under test, and Terraform
// under fips140=only panics on the SHA-1 fingerprint of the registry's
// signing key.
func toolEnviron() []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "GODEBUG=") || strings.HasPrefix(kv, "GOFIPS140=")
	})
}
