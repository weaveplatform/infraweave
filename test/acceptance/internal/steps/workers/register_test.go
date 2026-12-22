package workers

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/pkg/sdk"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// versionedServer answers GET /api/v1/version with version to the bearer
// of token alone, and accepts a registration whose launcher version has
// version's major and minor, as a stamped server does; a version without
// them, such as devel, accepts every launcher.
func versionedServer(t *testing.T, version, token string) *httptest.Server {
	t.Helper()
	r := chi.NewRouter()
	r.Get("/api/v1/version", func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, `{"status":401}`, http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"version": version, "commit": "", "buildDate": ""})
	})
	r.Post("/worker/v1/register", func(w http.ResponseWriter, req *http.Request) {
		var in struct {
			Registration string `json:"registration"`
		}
		var claims struct {
			Version string `json:"version"`
		}
		parts := []string{}
		if json.NewDecoder(req.Body).Decode(&in) == nil {
			parts = strings.Split(in.Registration, ".")
		}
		if len(parts) != 3 {
			http.Error(w, "malformed", http.StatusBadRequest)
			return
		}
		raw, err := base64.RawURLEncoding.DecodeString(parts[1])
		if err != nil || json.Unmarshal(raw, &claims) != nil {
			http.Error(w, "malformed", http.StatusBadRequest)
			return
		}
		if release := strings.SplitN(version, ".", 3); len(release) == 3 &&
			!strings.HasPrefix(claims.Version, release[0]+"."+release[1]+".") {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = fmt.Fprintf(w, `{"detail":"The launcher's version %q is not accepted."}`, claims.Version)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"worker": "01JWORKER000000000000000000", "sessionToken": "session"})
	})
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return srv
}

// registering is worker steps on a world whose one server is srv, whose
// clients hold token, with a pool certificate kept as "cert" for the key
// "csr".
func registering(t *testing.T, srv *httptest.Server, token string) *workerSteps {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "pool"}, NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	api, err := sdk.New(srv.URL, sdk.WithRetry(sdk.NoRetry), sdk.WithToken(token))
	if err != nil {
		t.Fatal(err)
	}
	w := &harness.World{
		Servers: []*harness.Server{{URL: srv.URL}}, APIs: []*sdk.Client{api},
		Tokens: map[string]string{}, IDs: map[string]string{}, Keys: map[string]crypto.Signer{"csr": key},
	}
	return &workerSteps{
		w: w, certs: map[string]poolCert{"cert": {cert: cert, pool: "01JPOOL0000000000000000000"}},
		registrations: map[string]string{},
	}
}

// A launcher registers with the version the server it registers with
// reports: a stamped preview server accepts only its own minor version,
// and a devel server, which reports devel, accepts any.
func TestUnitALauncherRegistersWithTheVersionTheServerReports(t *testing.T) {
	for _, version := range []string{"0.0.0-main.0123456789ab", "devel"} {
		t.Run(version, func(t *testing.T) {
			srv := versionedServer(t, version, "admin")
			w := registering(t, srv, "admin")
			if err := w.registerLauncher(t.Context(), "l", "csr", "cert", "", "A"); err != nil {
				t.Fatal(err)
			}
			if last := w.w.Last(); last.Status != http.StatusOK || w.w.Tokens["l"] != "session" {
				t.Errorf("a %s server answered the registration %d %s", version, last.Status, last.Body)
			}
		})
	}
}

// A server that does not answer its version fails the registration step
// before it signs anything, rather than registering with a guess.
func TestUnitARegistrationNeedsTheServersVersion(t *testing.T) {
	srv := versionedServer(t, "0.0.0-main.0123456789ab", "admin")
	w := registering(t, srv, "someone-else")
	if err := w.registerLauncher(t.Context(), "l", "csr", "cert", "", "A"); !errors.Is(err, harness.ErrStep) || w.registrations["l"] != "" {
		t.Errorf("a refused version read registered: %v", err)
	}
	if err := w.registerLauncher(t.Context(), "l", "csr", "cert", "", "B"); !errors.Is(err, harness.ErrStep) {
		t.Errorf("a replica without a client registered: %v", err)
	}
}
