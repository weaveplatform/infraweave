package managedcloudplatform

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/stages"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// environments records the environment of every command it passes to inner.
type environments struct {
	inner command.Runner
	mu    sync.Mutex
	seen  [][]string
}

func (e *environments) Start(s command.Spec) (command.Process, error) {
	e.mu.Lock()
	e.seen = append(e.seen, slices.Clone(s.Env))
	e.mu.Unlock()
	return e.inner.Start(s) //nolint:wrapcheck // the stand-in's own error
}

func identityProviderIn(env []string) string {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, identityProviderVariable+"="); ok {
			return v
		}
	}
	return ""
}

func TestUnitHostHandsTheHostingRootItsDexInTheEnvironment(t *testing.T) {
	h := newHosting(t)
	ran := &environments{inner: &fake.Terraform{Cloud: &fake.Cloud{Directory: t.TempDir()}}}
	h.engine.Processes = command.NewProcesses(ran)
	if _, err := h.host(t); err != nil {
		t.Fatal(err)
	}
	creds := h.secrets(t)
	if len(ran.seen) == 0 {
		t.Fatal("the hosting stage ran no Terraform")
	}
	for _, env := range ran.seen {
		var got identityProvider
		if err := json.Unmarshal([]byte(identityProviderIn(env)), &got); err != nil {
			t.Fatalf("the hosting stage's identity provider: %v", err)
		}
		if got.Image != deps.ImageDex {
			t.Errorf("Dex's image %q; test/deps pins %s", got.Image, deps.ImageDex)
		}
		var config map[string]any
		if err := json.Unmarshal([]byte(got.Config), &config); err != nil {
			t.Fatal(err)
		}
		// The root alone knows the address it serves Dex at.
		if _, ok := config["issuer"]; ok {
			t.Error("the configuration names an issuer")
		}
		client := config["staticClients"].([]any)[0].(map[string]any)
		user := config["staticPasswords"].([]any)[0].(map[string]any)
		if client["id"] != "infraweave-lab" || client["secret"] != creds.IDP.ClientSecret ||
			!slices.Equal(client["redirectURIs"].([]any), []any{"https://" + h.domain() + "/auth/oidc/callback"}) {
			t.Error("Dex's client is not the run's")
		}
		if user["email"] != "lab-user@example.com" || user["hash"] != creds.IDP.UserPasswordBcrypt {
			t.Error("Dex's user is not the run's")
		}
	}
	if h.services.variables["dex"] != nil || h.services.variables["server"] != nil {
		t.Errorf("the runner's services were asked for a Dex or server: %v", h.services.variables)
	}
}

func TestUnitOnlyTheHostingStageIsGivenTheIdentityProvider(t *testing.T) {
	idp := identityProvider{Image: "dex", Config: "{}"}
	base := func(stages.Stage) []string { return []string{"A=b"} }
	for role, want := range map[capabilityprofile.RootRole]string{
		capabilityprofile.RootHostingDeployment: `{"image":"dex","config":"{}"}`,
		capabilityprofile.RootRunnerServices:    "",
	} {
		env := withIdentityProvider(base, idp)(stages.Stage{Role: role})
		if identityProviderIn(env) != want || !slices.Contains(env, "A=b") {
			t.Errorf("%s starts with %v", role, env)
		}
	}
}

func TestUnitAnIssuerIsAnHTTPSAddressOfItsOwn(t *testing.T) {
	const public = "https://abc.zone.example.test"
	for _, issuer := range []string{public + ":8443/dex", "https://dex.region.example.test/dex"} {
		if err := checkIssuer(issuer, public); err != nil {
			t.Errorf("refused %s: %v", issuer, err)
		}
	}
	for _, issuer := range []string{
		"", "http://dex.example.test/dex", "https:///dex", "https://user:pass@dex.example.test/dex", "https://dex.example.test/dex?a=b",
		"https://dex.example.test/dex#top", "https://bad host/dex", public + "/dex",
	} {
		if err := checkIssuer(issuer, public); !errors.Is(err, ErrHosting) || strings.Contains(err.Error(), "pass@") {
			t.Errorf("issuer %q = %v", issuer, err)
		}
	}
}
