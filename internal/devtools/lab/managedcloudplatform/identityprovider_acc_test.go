package managedcloudplatform

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/weaveplatform/infraweave/test/deps"
)

// TestAccDexServesTheConfigurationARunGivesTheHostingRoot starts the
// pinned Dex on the configuration a hosting root mounts, with an issuer
// merged in as the roots merge it, and signs the run's test user in with
// the run's client. Without Docker it skips, except where
// INFRAWEAVE_ACCEPT_REQUIRE_DOCKER is set.
func TestAccDexServesTheConfigurationARunGivesTheHostingRoot(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	if err := deps.DockerReachable(ctx); err != nil {
		if os.Getenv("INFRAWEAVE_ACCEPT_REQUIRE_DOCKER") != "" {
			t.Fatal(err)
		}
		t.Skip(err)
	}
	creds, err := sharedSecrets()
	if err != nil {
		t.Fatal(err)
	}
	const issuer = "https://zone.example.test:8443/dex"
	idp := creds.identityProvider("zone.example.test")
	config := map[string]any{}
	if err := json.Unmarshal([]byte(idp.Config), &config); err != nil {
		t.Fatal(err)
	}
	config["issuer"] = issuer
	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	c, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image: idp.Image, ExposedPorts: []string{dexPort + "/tcp"}, Cmd: []string{"dex", "serve", "/etc/infraweave/config"},
			Files:      []testcontainers.ContainerFile{{Reader: strings.NewReader(string(raw)), ContainerFilePath: "/etc/infraweave/config", FileMode: 0o444}},
			WaitingFor: wait.ForHTTP("/dex/healthz").WithPort(dexPort + "/tcp"),
		},
		Started: true,
	})
	testcontainers.CleanupContainer(t, c)
	if err != nil {
		t.Fatal(err)
	}
	origin, err := c.PortEndpoint(ctx, dexPort+"/tcp", "http")
	if err != nil {
		t.Fatal(err)
	}
	var discovery struct {
		Issuer string `json:"issuer"`
	}
	if code := ask(ctx, t, http.MethodGet, origin+"/dex/.well-known/openid-configuration", nil, creds, &discovery); code != http.StatusOK || discovery.Issuer != issuer {
		t.Errorf("discovery = %d, issuer %q", code, discovery.Issuer)
	}
	form := url.Values{"grant_type": {"password"}, "scope": {"openid email"}, "username": {creds.IDP.UserEmail}, "password": {creds.IDP.UserPassword}}
	var token struct {
		IDToken string `json:"id_token"` //nolint:tagliatelle // OpenID Connect's key
	}
	if code := ask(ctx, t, http.MethodPost, origin+"/dex/token", form, creds, &token); code != http.StatusOK || token.IDToken == "" {
		t.Errorf("the run's user signs in with its client: %d, an ID token %t", code, token.IDToken != "")
	}
	form.Set("password", creds.BreakGlass.Password)
	if code := ask(ctx, t, http.MethodPost, origin+"/dex/token", form, creds, nil); code == http.StatusOK {
		t.Error("the user signs in with another password")
	}
}

// ask sends a request authenticated as the run's client, decodes a 200's
// JSON into out and returns the status.
func ask(ctx context.Context, t *testing.T, method, to string, form url.Values, s Secrets, out any) int {
	t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, to, body)
	if err != nil {
		t.Fatal(err)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetBasicAuth(s.IDP.ClientID, s.IDP.ClientSecret)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusOK && out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatal(err)
		}
	}
	return resp.StatusCode
}
