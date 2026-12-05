package deps

import (
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/go-chi/chi/v5"
)

func fixtureKubernetes(t *testing.T) (BorrowedCluster, map[string]any, *httptest.Server) {
	t.Helper()
	c := BorrowedCluster{
		Container:  strings.Repeat("d", 64),
		Namespace:  "iw-0123456789abcdef0123456789abcdef",
		Kubeconfig: filepath.Join(t.TempDir(), "kubernetes.json"),
		Network:    "iw-lab-test",
	}
	router := chi.NewRouter()
	router.Get("/readyz", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, "ok") })
	router.Get("/api/v1/nodes", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"items":[{"status":{"conditions":[{"type":"Ready","status":"True"}]}}]}`)
	})
	router.Get("/api/v1/namespaces/"+c.Namespace, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"metadata": map[string]any{"name": c.Namespace}})
	})
	server := httptest.NewTLSServer(router)
	t.Cleanup(server.Close)
	c.Endpoint = server.URL
	certificate := server.TLS.Certificates[0]
	key, err := x509.MarshalPKCS8PrivateKey(certificate.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	b64 := func(kind string, data []byte) string {
		return base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: data}))
	}
	config := map[string]any{
		"current-context": "default",
		"clusters": []any{
			map[string]any{"name": "default", "cluster": map[string]any{"server": server.URL, "certificate-authority-data": b64("CERTIFICATE", certificate.Certificate[0])}},
		},
		"users": []any{
			map[string]any{
				"name": "default",
				"user": map[string]any{"client-certificate-data": b64("CERTIFICATE", certificate.Certificate[0]), "client-key-data": b64("PRIVATE KEY", key)},
			},
		},
		"contexts": []any{map[string]any{"name": "default", "context": map[string]any{"cluster": "default", "user": "default", "namespace": c.Namespace}}},
	}
	return c, config, server
}

func writeKubernetes(t *testing.T, c BorrowedCluster, config map[string]any) {
	t.Helper()
	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.Kubeconfig, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestUnitKubernetesConfigurationAndLiveTLSReadiness(t *testing.T) {
	c, config, server := fixtureKubernetes(t)
	writeKubernetes(t, c, config)
	cluster, err := ConnectKubernetes(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := cluster.Ready(t.Context()); err != nil {
		t.Fatal(err)
	}
	if cluster.Container != c.Container || cluster.Network != c.Network || cluster.HTTPClient().Transport == nil {
		t.Fatalf("cluster = %+v", cluster)
	}
	d := &Dependencies{}
	if err := d.Borrow(Borrowed{Kubernetes: &c}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Kubernetes(t.Context()); err != nil {
		t.Fatal(err)
	}
	server.Close()
	if _, err := d.Kubernetes(t.Context()); !errors.Is(err, ErrBorrowed) {
		t.Fatalf("unreachable cluster accepted: %v", err)
	}
	if _, err := (&Dependencies{}).Kubernetes(t.Context()); !errors.Is(err, ErrBorrowed) {
		t.Fatalf("missing cluster replaced: %v", err)
	}
}

func TestUnitKubernetesReadinessNeedsTheNodeAndTheNamespace(t *testing.T) {
	for _, bad := range []string{"node", "namespace", "response"} {
		t.Run(bad, func(t *testing.T) {
			c, config, server := fixtureKubernetes(t)
			router := chi.NewRouter()
			router.Get("/readyz", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, "ok") })
			router.Get("/api/v1/nodes", func(w http.ResponseWriter, _ *http.Request) {
				switch bad {
				case "node":
					_, _ = fmt.Fprint(w, `{"items":[{"status":{"conditions":[{"type":"Ready","status":"False"}]}}]}`)
				case "response":
					_, _ = fmt.Fprint(w, "not JSON")
				default:
					_, _ = fmt.Fprint(w, `{"items":[{"status":{"conditions":[{"type":"Ready","status":"True"}]}}]}`)
				}
			})
			router.Get("/api/v1/namespaces/"+c.Namespace, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, `{"metadata":{"name":"default"}}`)
			})
			server.Config.Handler = router
			writeKubernetes(t, c, config)
			cluster, err := ConnectKubernetes(c)
			if err != nil {
				t.Fatal(err)
			}
			if err := cluster.Ready(t.Context()); !errors.Is(err, ErrBorrowed) {
				t.Fatalf("an unready cluster passed: %v", err)
			}
		})
	}
}

func TestUnitKubernetesReadinessRejectsRedirectWithoutContactingTarget(t *testing.T) {
	var targetCalls atomic.Int64
	targetRouter := chi.NewRouter()
	targetRouter.Get("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		targetCalls.Add(1)
		_, _ = fmt.Fprint(w, "ok")
	})
	target := httptest.NewTLSServer(targetRouter)
	t.Cleanup(target.Close)
	c, config, source := fixtureKubernetes(t)
	router := chi.NewRouter()
	router.Get("/readyz", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/readyz", http.StatusTemporaryRedirect)
	})
	source.Config.Handler = router
	writeKubernetes(t, c, config)
	cluster, err := ConnectKubernetes(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := cluster.Ready(t.Context()); !errors.Is(err, ErrBorrowed) || !strings.Contains(err.Error(), "status 307") {
		t.Fatalf("readiness accepted or followed a redirect: %v", err)
	}
	if calls := targetCalls.Load(); calls != 0 {
		t.Fatalf("readiness contacted redirect target %d times", calls)
	}
}

func TestUnitKubernetesRejectsForeignConfiguration(t *testing.T) {
	for _, bad := range []string{"server", "insecure", "context", "namespace", "exec", "key", "ca", "malformed", "oversized", "missing"} {
		t.Run(bad, func(t *testing.T) {
			bc, config, _ := fixtureKubernetes(t)
			c := config["clusters"].([]any)[0].(map[string]any)["cluster"].(map[string]any)
			u := config["users"].([]any)[0].(map[string]any)["user"].(map[string]any)
			switch bad {
			case "server":
				c["server"] = "https://127.0.0.1:1"
			case "insecure":
				c["insecure-skip-tls-verify"] = true
			case "context":
				config["current-context"] = "unrelated"
			case "namespace":
				config["contexts"].([]any)[0].(map[string]any)["context"].(map[string]any)["namespace"] = "default"
			case "exec":
				u["exec"] = map[string]string{"command": "secret-command"}
			case "key":
				u["client-key-data"] = "not-base64-secret"
			case "ca":
				c["certificate-authority-data"] = "c2VjcmV0"
			}
			writeKubernetes(t, bc, config)
			if bad == "malformed" || bad == "oversized" {
				data := []byte("not-json-secret")
				if bad == "oversized" {
					data = make([]byte, (64<<10)+1)
				}
				if err := os.WriteFile(bc.Kubeconfig, data, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if bad == "missing" {
				if err := os.Remove(bc.Kubeconfig); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := ConnectKubernetes(bc); !errors.Is(err, ErrBorrowed) || strings.Contains(err.Error(), "secret") {
				t.Fatalf("unsafe configuration accepted/echoed: %v", err)
			}
		})
	}
}
