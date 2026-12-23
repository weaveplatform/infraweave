package managedcloudplatform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/tunnel"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

var secrets = localdockerservices.DexSecrets{ClientSecret: "client-secret", UserPasswordBcrypt: "$2a$10$hash"}

const redirectURI = "https://zone.example.test/auth/oidc/callback"

func start(t *testing.T, h *host, s *standIn) (*IdentityProvider, error) {
	t.Helper()
	idp, err := platform(h, s).startIdentityProvider(t.Context(), cloudRun(t), secrets, redirectURI)
	if idp != nil {
		t.Cleanup(func() { _ = idp.Stop(context.Background()) })
	}
	return idp, err
}

func TestUnitIdentityProviderOpensTheTunnelBeforeDexIsConfigured(t *testing.T) {
	e := &events{}
	s := newStandIn(t, e)
	h := newHost(t, e)
	idp, err := start(t, h, s)
	if err != nil {
		t.Fatal(err)
	}
	if open, plan := e.index("tunnel open"), e.index("terraform plan"); open < 0 || plan < 0 || open > plan {
		t.Errorf("the tunnel opened at %d and Terraform planned Dex at %d: %v", open, plan, e.list)
	}
	dex, _ := h.variables["dex"].(map[string]any)
	if dex["issuer"] != s.server.URL || idp.Issuer != s.server.URL {
		t.Errorf("Dex's issuer %v and the identity provider's %q; the tunnel returned %s", dex["issuer"], idp.Issuer, s.server.URL)
	}
	if !strings.HasPrefix(s.opened, "http://127.0.0.1:") {
		t.Errorf("the tunnel's origin %q is not a loopback HTTP origin", s.opened)
	}
	if dex["redirect_uri"] != redirectURI || dex["client_id"] != "infraweave-lab" || dex["user_email"] != "lab-user@example.com" {
		t.Errorf("Dex's variable %v", dex)
	}
	if h.variables["server"] != nil {
		t.Errorf("the services root was asked for a server: %v", h.variables["server"])
	}
	if err := idp.Healthy(t.Context()); err != nil {
		t.Errorf("Healthy = %v", err)
	}
}

func TestUnitIdentityProviderUsesThePinnedDexImage(t *testing.T) {
	h := newHost(t, nil)
	if _, err := start(t, h, newStandIn(t, nil)); err != nil {
		t.Fatal(err)
	}
	dex, _ := h.variables["dex"].(map[string]any)
	if dex["image"] != deps.ImageDex {
		t.Errorf("Dex's image %v; test/deps pins %s", dex["image"], deps.ImageDex)
	}
}

func TestUnitServicesVariablesAreTheServicesRootsVariables(t *testing.T) {
	s := newStandIn(t, nil)
	h := newHost(t, nil)
	r := cloudRun(t)
	idp, err := platform(h, s).startIdentityProvider(t.Context(), r, secrets, redirectURI)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = idp.Stop(context.Background()) })
	main, err := repofiles.Read(t, path.Join(localdockerservices.DefaultRoot, "main.tf"))
	if err != nil {
		t.Fatal(err)
	}
	declared := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^variable "(\w+)"`).FindAllStringSubmatch(string(main), -1) {
		declared[m[1]] = true
	}
	raw, err := repofiles.Read(t, filepath.Join(r.Directory, ServicesDirectory, terraform.VariablesFile))
	if err != nil {
		t.Fatal(err)
	}
	var variables map[string]any
	if err := json.Unmarshal(raw, &variables); err != nil {
		t.Fatal(err)
	}
	for key := range variables {
		if !declared[key] {
			t.Errorf("the variables file sets %q, which the services root does not declare", key)
		}
	}
	if variables["capability_profile"] != r.Suite.ID() || variables["owner"] != r.Owner || variables["dex"] == nil {
		t.Errorf("variables %v", variables)
	}
	recorded, err := journal.Read(filepath.Join(r.Directory, ServicesDirectory))
	if err != nil || recorded.CapabilityProfile != r.Suite.ID() || recorded.Issuer != idp.Issuer {
		t.Errorf("the services journal = %+v, %v", recorded, err)
	}
	held, err := repofiles.Read(t, filepath.Join(r.Directory, ServicesDirectory, DexSecretsFile))
	if err != nil || !strings.Contains(string(held), secrets.ClientSecret) {
		t.Errorf("Dex's secrets file = %s, %v", held, err)
	}
	if info, err := os.Stat(filepath.Join(r.Directory, ServicesDirectory, DexSecretsFile)); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Errorf("Dex's secrets file mode = %v, %v", info, err)
	}
	if strings.Contains(string(raw), secrets.ClientSecret) {
		t.Error("the variables file holds Dex's client secret")
	}
}

func TestUnitIdentityProviderFailsWhenTheIssuerNeverAnswers(t *testing.T) {
	for name, answer := range map[string]http.HandlerFunc{
		"503": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) },
		"another issuer": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"issuer":"https://dex:5556"}`)
		},
		"no document": func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `<html>`) },
	} {
		t.Run(name, func(t *testing.T) {
			e := &events{}
			s := newStandIn(t, e)
			h := newHost(t, e)
			h.dex = answer
			if _, err := start(t, h, s); !errors.Is(err, ErrIdentityProvider) || !strings.Contains(err.Error(), "within 1s") {
				t.Fatalf("start = %v", err)
			}
			if !s.stopped.Load() {
				t.Error("the tunnel was left open")
			}
		})
	}
}

func TestUnitIdentityProviderStopsTheTunnelWhenDexFails(t *testing.T) {
	for _, verb := range []string{"plan", "apply"} {
		t.Run(verb, func(t *testing.T) {
			e := &events{}
			s := newStandIn(t, e)
			h := newHost(t, e)
			h.fail = verb
			if _, err := start(t, h, s); !errors.Is(err, ErrIdentityProvider) {
				t.Fatalf("start = %v", err)
			}
			if e.index("tunnel stop") < e.index("terraform "+verb) {
				t.Errorf("the tunnel was not stopped after Dex failed: %v", e.list)
			}
		})
	}
	s := newStandIn(t, nil)
	h := newHost(t, nil)
	h.server = true
	if _, err := start(t, h, s); !errors.Is(err, localdockerservices.ErrOutput) || !s.stopped.Load() {
		t.Errorf("start with a server in the output = %v; tunnel stopped %t", err, s.stopped.Load())
	}
}

func TestUnitIdentityProviderFailsWhenTheTunnelDoesNotOpen(t *testing.T) {
	e := &events{}
	s := newStandIn(t, e)
	s.fail = errors.New("trycloudflare.com refused the tunnel")
	if _, err := start(t, newHost(t, e), s); !errors.Is(err, ErrIdentityProvider) || !errors.Is(err, s.fail) {
		t.Fatalf("start = %v", err)
	}
	if e.index("terraform init") >= 0 {
		t.Errorf("Dex was applied without a tunnel: %v", e.list)
	}
}

// Nothing trusts the tunnel's URL before Dex is configured with it, so a
// tunnel whose name the internet never learns is replaced, and Dex names
// the one that was reached.
func TestUnitIdentityProviderReplacesATunnelTheInternetNeverReaches(t *testing.T) {
	e := &events{}
	s := newStandIn(t, e)
	s.unreached = TunnelAttempts - 1
	h := newHost(t, e)
	idp, err := start(t, h, s)
	if err != nil {
		t.Fatal(err)
	}
	if s.tunnels != TunnelAttempts || s.stopped.Load() || e.index("tunnel stop") > e.index("terraform init") {
		t.Errorf("%d tunnels opened, the last stopped %t: %v", s.tunnels, s.stopped.Load(), e.list)
	}
	if err := idp.Healthy(t.Context()); err != nil {
		t.Errorf("Healthy = %v", err)
	}

	e = &events{}
	s = newStandIn(t, e)
	s.unreached = TunnelAttempts
	if _, err := start(t, newHost(t, e), s); !errors.Is(err, ErrIdentityProvider) || !errors.Is(err, tunnel.ErrUnreachable) {
		t.Fatalf("start = %v", err)
	}
	if s.tunnels != TunnelAttempts || !s.stopped.Load() || e.index("terraform init") >= 0 {
		t.Errorf("%d tunnels opened, the last stopped %t: %v", s.tunnels, s.stopped.Load(), e.list)
	}
}

func TestUnitIdentityProviderNeverAdoptsAnEarlierRunsDirectory(t *testing.T) {
	for _, existing := range []string{TunnelDirectory, ServicesDirectory} {
		t.Run(existing, func(t *testing.T) {
			s := newStandIn(t, nil)
			r := cloudRun(t)
			if err := os.Mkdir(filepath.Join(r.Directory, existing), 0o700); err != nil {
				t.Fatal(err)
			}
			if _, err := platform(newHost(t, nil), s).startIdentityProvider(t.Context(), r, secrets, redirectURI); !errors.Is(err, os.ErrExist) {
				t.Errorf("start = %v", err)
			}
		})
	}
}

func TestUnitHealthyFailsOnceTheTunnelIsGone(t *testing.T) {
	s := newStandIn(t, nil)
	idp, err := start(t, newHost(t, nil), s)
	if err != nil {
		t.Fatal(err)
	}
	if err := idp.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := idp.Stop(t.Context()); err != nil {
		t.Errorf("a second Stop = %v", err)
	}
	if err := idp.Healthy(t.Context()); !errors.Is(err, ErrIdentityProvider) || !strings.Contains(err.Error(), "502") {
		t.Errorf("Healthy after the tunnel stopped = %v", err)
	}
	s.server.Close()
	if err := idp.Healthy(t.Context()); !errors.Is(err, ErrIdentityProvider) {
		t.Errorf("Healthy with nothing listening = %v", err)
	}
	idp.Issuer = "https://bad host"
	if err := idp.Healthy(t.Context()); !errors.Is(err, ErrIdentityProvider) {
		t.Errorf("Healthy of an issuer that is no URL = %v", err)
	}
}

var errStop = errors.New("cloudflared did not stop")

func TestUnitStopReportsATunnelThatDidNotStop(t *testing.T) {
	f, err := listenDexFront(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	idp := &IdentityProvider{front: f, stop: func(context.Context) error { return errStop }}
	if err := idp.Stop(t.Context()); !errors.Is(err, errStop) || !errors.Is(err, ErrIdentityProvider) {
		t.Errorf("Stop = %v", err)
	}
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, f.origin, nil)
	if resp, err := http.DefaultClient.Do(req); err == nil {
		_ = resp.Body.Close()
		t.Error("the front still answers")
	}
}

func TestUnitAwaitStopsWithItsContext(t *testing.T) {
	s := newStandIn(t, nil)
	idp := &IdentityProvider{Issuer: s.server.URL, client: s.server.Client()}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := idp.await(ctx, time.Minute, time.Second); !errors.Is(err, context.Canceled) {
		t.Errorf("await of a cancelled context = %v", err)
	}
}

func TestUnitDexFrontAnswers503UntilItHasAnUpstream(t *testing.T) {
	f, err := listenDexFront(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.close)
	if !strings.HasPrefix(f.origin, "http://127.0.0.1:") {
		t.Errorf("origin %q", f.origin)
	}
	get := func() (int, string) {
		t.Helper()
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, f.origin+discoveryPath, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}
	if code, _ := get(); code != http.StatusServiceUnavailable {
		t.Errorf("before an upstream the front answers %d", code)
	}
	dir := filepath.Join(t.TempDir(), "pki")
	if err := pki.Issue(dir, pki.Dex); err != nil {
		t.Fatal(err)
	}
	h := newHost(t, nil)
	h.dex = func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"issuer":"https://dex"}`) }
	h.variables = map[string]any{"pki_directory": dir, "dex": map[string]any{"issuer": "https://dex"}}
	endpoint := h.output()["dex"].(map[string]any)["endpoint"].(string)
	for name, tc := range map[string]struct{ endpoint, ca string }{
		"an endpoint that is not HTTPS": {"http://127.0.0.1:1", filepath.Join(dir, pki.CA)},
		"an endpoint that is no URL":    {"https://bad host", filepath.Join(dir, pki.CA)},
		"no CA":                         {endpoint, filepath.Join(dir, "missing.pem")},
		"a CA without a certificate":    {endpoint, filepath.Join(dir, pki.KeyOf(pki.Dex))},
	} {
		if err := f.proxy(tc.endpoint, tc.ca); !errors.Is(err, ErrIdentityProvider) {
			t.Errorf("proxy with %s = %v", name, err)
		}
	}
	if code, _ := get(); code != http.StatusServiceUnavailable {
		t.Errorf("after a refused upstream the front answers %d", code)
	}
	if err := f.proxy(endpoint, filepath.Join(dir, pki.CA)); err != nil {
		t.Fatal(err)
	}
	if code, body := get(); code != http.StatusOK || !strings.Contains(body, `"https://dex"`) {
		t.Errorf("through the front Dex answers %d %s", code, body)
	}
}

// Dex's certificate is verified against the run's CA: an upstream under
// another CA's certificate answers 502, never its document.
func TestUnitDexFrontRefusesAnUpstreamTheRunsCADidNotSign(t *testing.T) {
	f, err := listenDexFront(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.close)
	ours, theirs := filepath.Join(t.TempDir(), "ours"), filepath.Join(t.TempDir(), "theirs")
	for _, dir := range []string{ours, theirs} {
		if err := pki.Issue(dir, pki.Dex); err != nil {
			t.Fatal(err)
		}
	}
	h := newHost(t, nil)
	h.variables = map[string]any{"pki_directory": theirs, "dex": map[string]any{"issuer": "https://dex"}}
	endpoint := h.output()["dex"].(map[string]any)["endpoint"].(string)
	if err := f.proxy(endpoint, filepath.Join(ours, pki.CA)); err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, f.origin+discoveryPath, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Errorf("an upstream under another CA answered %d through the front", resp.StatusCode)
	}
}

func TestUnitAZeroPlatformUsesTheQuickTunnelAndTheDefaultBounds(t *testing.T) {
	var p Platform
	if _, ok := p.tunnel().(tunnel.Quick); !ok {
		t.Errorf("the default tunnel is %T", p.tunnel())
	}
	if c := p.client(); c.Timeout != discoveryRequestBound || c.Transport != nil {
		t.Errorf("the default client %+v", c)
	}
	if p.discoveryBound() != DiscoveryBound || p.poll() != Poll {
		t.Errorf("bounds %s, %s", p.discoveryBound(), p.poll())
	}
}

func TestUnitIdentityProviderReportsItsProgress(t *testing.T) {
	var printed bytes.Buffer
	r := cloudRun(t)
	r.Progress = evidence.NewProgress(&printed, &evidence.Redactor{})
	idp, err := platform(newHost(t, nil), newStandIn(t, nil)).startIdentityProvider(t.Context(), r, secrets, redirectURI)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = idp.Stop(context.Background()) })
	for _, want := range []string{"opening the quick tunnel for Dex", "Dex answers at the tunnel's issuer"} {
		if !strings.Contains(printed.String(), want) {
			t.Errorf("progress %q lacks %q", printed.String(), want)
		}
	}
}
