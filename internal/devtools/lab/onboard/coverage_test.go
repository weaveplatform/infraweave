package onboard

import (
	"archive/tar"
	"bytes"
	"crypto/x509"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/labcoverage"
)

func TestUnitCollectServerCoverageOnlyRetainsAuthenticatedCompleteSnapshots(t *testing.T) {
	t.Parallel()
	const hash = "0123456789abcdef0123456789abcdef"
	meta := "covmeta." + hash
	counters := "covcounters." + hash + ".1.2"
	for _, tc := range []struct {
		name, contentType, problem string
		files                      []string
		status                     int
		wrongCredential            bool
	}{
		{name: "complete snapshot", status: http.StatusOK, contentType: labcoverage.ContentType, files: []string{meta, counters}},
		{name: "incomplete snapshot", status: http.StatusOK, contentType: labcoverage.ContentType, files: []string{meta}, problem: "collect server coverage data"},
		{name: "API error body", status: http.StatusOK, contentType: "application/json", problem: "server coverage answered 200"},
		{name: "redirect", status: http.StatusTemporaryRedirect, problem: "server coverage answered 307"},
		{name: "wrong credential", wrongCredential: true, problem: "authenticate server coverage collection"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var payload bytes.Buffer
			archive := tar.NewWriter(&payload)
			for _, name := range tc.files {
				if err := archive.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: 1}); err != nil {
					t.Fatal(err)
				}
				if _, err := archive.Write([]byte{1}); err != nil {
					t.Fatal(err)
				}
			}
			if err := archive.Close(); err != nil {
				t.Fatal(err)
			}
			platform := &fake{}
			server := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
					platform.token(w, r)
				case r.Method == http.MethodGet && r.URL.Path == labcoverage.ServerPath:
					if tc.wrongCredential || !platform.operator(r) {
						t.Error("coverage route was called without the expected operator token")
						w.WriteHeader(http.StatusUnauthorized)
						return
					}
					w.Header().Set("Content-Type", tc.contentType)
					if tc.status == http.StatusTemporaryRedirect {
						w.Header().Set("Location", "/unexpected")
					}
					w.WriteHeader(tc.status)
					if _, err := w.Write(payload.Bytes()); err != nil {
						t.Error(err)
					}
				default:
					t.Errorf("unexpected coverage request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			pool := x509.NewCertPool()
			pool.AddCert(server.Certificate())
			config := Config{Platform: Platform{PublicURL: server.URL}, Secrets: testSecrets, RootCAs: pool}
			if tc.wrongCredential {
				config.Secrets.OperatorSecret = "invalid-s3cret"
			}
			destination := filepath.Join(t.TempDir(), "server-coverage")
			err := CollectServerCoverage(t.Context(), config, destination)
			if tc.problem != "" {
				if err == nil || !strings.Contains(err.Error(), tc.problem) || strings.Contains(err.Error(), "s3cret") {
					t.Fatalf("expected a redacted %q failure, got %v", tc.problem, err)
				}
				if _, err := os.Stat(destination); !os.IsNotExist(err) {
					t.Fatalf("failed collection left a coverage directory: %v", err)
				}
				return
			}
			if err != nil || !labcoverage.Present(destination) {
				t.Fatalf("complete server snapshot was not retained: %v", err)
			}
		})
	}
}
