package cloud

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/moby/moby/api/types/container"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/aws/awsfake"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/azure/entrafake"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/gcp/gcpfake"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// testIssuer serves an OIDC discovery document and JWKS on a chi router
// and signs the federation tokens of the relying-party fixtures' issuer.
type testIssuer struct {
	key *ecdsa.PrivateKey
	srv *httptest.Server
}

func newTestIssuer(t *testing.T) *testIssuer {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	is := &testIssuer{key: key}
	r := chi.NewRouter()
	r.Get("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{ // a test's answer
			"issuer": harness.PublicURL, "jwks_uri": harness.PublicURL + "/.well-known/jwks",
			"id_token_signing_alg_values_supported": []string{"ES256"},
		})
	})
	r.Get("/.well-known/jwks", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{ // a test's answer
			{Key: &key.PublicKey, KeyID: "test", Algorithm: "ES256", Use: "sig"},
		}})
	})
	is.srv = httptest.NewServer(r)
	t.Cleanup(is.srv.Close)
	return is
}

// RoundTrip sends every request to the issuer, keeping its path, as the
// fakes reach the fixtures' issuer.
func (is *testIssuer) RoundTrip(r *http.Request) (*http.Response, error) {
	u, _ := url.Parse(is.srv.URL)
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host, r.Host = u.Scheme, u.Host, ""
	return http.DefaultTransport.RoundTrip(r) //nolint:wrapcheck // the transport's own error
}

// token is a proposed run's federation token for stack in the space
// acme, as the platform issues it.
func (is *testIssuer) token(t *testing.T, stack string) string {
	t.Helper()
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: is.key},
		(&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", "test"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	tok, err := jwt.Signed(signer).Claims(map[string]any{
		"iss": harness.PublicURL, "aud": "infraweave.test/acme", "sub": "space:acme:stack:" + stack + ":run_type:PROPOSED:scope:read",
		"iat": now.Unix(), "nbf": now.Unix(), "exp": now.Add(10 * time.Minute).Unix(), "jti": rand.Text(),
		"spaceId": "acme", "spacePath": "/acme", "callerType": "stack", "callerId": stack, "runType": "PROPOSED",
		"runId": "01JFEDERATIONREADSCRIPTRUN", "scope": "read",
	}).Serialize()
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// serveAll serves h on every interface, where a container reaches it as
// host.docker.internal, and answers the URL a container reaches it at.
func serveAll(t *testing.T, h http.Handler) string {
	t.Helper()
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", ":0") //nolint:gosec // a container reaches the host's fakes through the gateway
	if err != nil {
		t.Fatal(err)
	}
	srv := &httptest.Server{Listener: l, Config: &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}}
	srv.Start()
	t.Cleanup(srv.Close)
	return "http://" + deps.HostName + ":" + strconv.Itoa(l.Addr().(*net.TCPAddr).Port) //nolint:forcetypeassert // a TCP listener
}

// readScript runs federation-read.sh beside the clouds' exchange scripts
// in the OpenTofu runner image with env and files mounted in
// /mnt/workspace, the run's token in its file, and answers its output and
// exit code. The files are readable by the image's run user, as the
// runner writes a run's files for it.
func readScript(ctx context.Context, t *testing.T, env, files map[string]string, token string) (string, int) {
	t.Helper()
	scripts := []string{"federation-read.sh", "aws/aws-exchange.sh", "azure/azure-exchange.sh", "gcp/gcp-exchange.sh"}
	mounts := make([]testcontainers.ContainerFile, 0, 1+len(files)+len(scripts))
	mounts = append(mounts, testcontainers.ContainerFile{
		Reader: strings.NewReader(token), ContainerFilePath: workspace + "infraweave.oidc", FileMode: 0o644,
	})
	for name, content := range files {
		mounts = append(mounts, testcontainers.ContainerFile{
			Reader: strings.NewReader(content), ContainerFilePath: workspace + name, FileMode: 0o644,
		})
	}
	for _, p := range scripts {
		b, err := repofiles.Read(t, fixtures+"/"+p)
		if err != nil {
			t.Fatal(err)
		}
		mounts = append(mounts, testcontainers.ContainerFile{
			Reader: bytes.NewReader(b), ContainerFilePath: "/work/" + p[strings.LastIndex(p, "/")+1:], FileMode: 0o644,
		})
	}
	c, err := testcontainers.Run(ctx, harness.RunnerOpenTofu,
		testcontainers.WithEntrypoint("sh", "-c", "cd /work && sh federation-read.sh"),
		testcontainers.WithEnv(env),
		testcontainers.WithFiles(mounts...),
		testcontainers.WithHostConfigModifier(func(hc *container.HostConfig) {
			hc.ExtraHosts = append(hc.ExtraHosts, deps.HostGateway)
		}),
		testcontainers.WithWaitStrategy(wait.ForExit().WithExitTimeout(2*time.Minute)),
	)
	if c != nil {
		t.Cleanup(func() { _ = c.Terminate(context.WithoutCancel(ctx)) })
	}
	if err != nil {
		t.Fatal(err)
	}
	logs, err := c.Logs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	out, _ := io.ReadAll(logs)
	state, err := c.State(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return string(out), state.ExitCode
}

// secretShapes are what a token or credential the fakes issue looks like:
// a JWT or Entra access token, a Google Cloud access token, and an STS session's
// access key ID.
var secretShapes = regexp.MustCompile(`eyJ[A-Za-z0-9_-]{8,}|ya29\.[A-Za-z0-9._-]+|ASIA[A-Z0-9]{16}`)

// The script reads each relying party's value with the credential its
// cloud's fake issued for the run's token, printing the principal and the
// value's SHA-256, and prints a refusing relying party's error code; no
// output holds the run's token, a token or credential a fake issued, or
// the value.
func TestAccFederationReadScriptPrintsNoSecret(t *testing.T) {
	ctx := t.Context()
	if err := deps.DockerReachable(ctx); err != nil {
		t.Fatal(err)
	}
	is := newTestIssuer(t)
	client := &http.Client{Transport: is, Timeout: 30 * time.Second}
	aws, entra, gcp := awsfake.New(), entrafake.New(), gcpfake.New(gcpfake.Options{})
	aws.SetIssuerClient(client)
	entra.SetIssuerClient(client)
	gcp.SetIssuerClient(client)
	w := &harness.World{Suite: &harness.Suite{T: t}, IDs: map[string]string{"space": "acme"}}
	w.IDs["aws.sts"], w.IDs["entra.url"], w.IDs["gcp.url"] = serveAll(t, aws), serveAll(t, entra), serveAll(t, gcp)
	r := &relyingPartySteps{w: w, fed: &federationSteps{w: w, aws: aws, entra: entra, gcp: gcp}, values: map[string]string{}}
	r.parties = map[string][]deployment.RelyingParty{}
	want := map[string]string{
		"aws/token": "", "aws/token-other-space": "AccessDenied",
		"azure/token": "", "azure/token-other-stack": "AADSTS700213",
		"gcp/token-impersonated": "", "gcp/token-direct": "", "gcp/token-other-space": "invalid_grant",
	}
	for _, cloud := range []string{"aws", "azure", "gcp"} {
		if err := r.trust(cloud); err != nil {
			t.Fatal(err)
		}
		for _, p := range r.parties[cloud] {
			refusal, ok := want[cloud+"/"+p.Name]
			if !ok {
				continue
			}
			t.Run(cloud+"/"+p.Name, func(t *testing.T) {
				env, files, err := r.environment(p, "token")
				if err != nil {
					t.Fatal(err)
				}
				token := is.token(t, p.Stack)
				out, code := readScript(ctx, t, env, files, token)
				t.Logf("federation-read.sh printed:\n%s", out)
				if refusal == "" {
					if _, err := logVerdict(p, deployment.ExpectGranted, out); err != nil || code != 0 {
						t.Errorf("exit %d: %v", code, err)
					}
				} else if !strings.Contains(out, "federation: refused "+refusal) || code != 1 {
					t.Errorf("exit %d, want 1 and the refusal %s", code, refusal)
				}
				for what, secret := range map[string]string{"the run's token": token, "the value": r.values[cloud+"/"+p.Name]} {
					if strings.Contains(out, secret) {
						t.Errorf("the output holds %s", what)
					}
				}
				for _, c := range aws.Calls() {
					for _, s := range []string{c.Issued.SecretAccessKey, c.Issued.SessionToken} {
						if s != "" && strings.Contains(out, s) {
							t.Errorf("the output holds a credential STS issued")
						}
					}
				}
				if m := secretShapes.FindString(out); m != "" {
					t.Errorf("the output holds what looks like a token or credential: %.12s…", m)
				}
			})
		}
	}
}
