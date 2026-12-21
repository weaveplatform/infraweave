package deployment

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/test/deps"
)

// local is a services manifest whose files live in a private directory of
// the test's own.
func local(t *testing.T) *Manifest {
	t.Helper()
	pki := filepath.Join(t.TempDir(), "pki")
	if err := os.Mkdir(pki, 0o700); err != nil {
		t.Fatal(err)
	}
	m := &Manifest{
		Schema: Schema, Owner: "iw-lab-test", CapabilityProfile: "local-machine/policy-workflows",
		Services: &Services{CapabilityProfile: "local-machine/policy-workflows"},
	}
	m.Services.Postgres = Postgres{Container: strings.Repeat("a", 64), DSN: "postgres://infraweave:infraweave@127.0.0.1:5432/infraweave?sslmode=disable"}
	m.Services.ObjectStore = ObjectStore{Container: strings.Repeat("b", 64), Endpoint: "http://127.0.0.1:9000"}
	m.Services.Gitea = Gitea{Container: strings.Repeat("c", 64), URL: "https://127.0.0.1:3000", CAFile: filepath.Join(pki, "gitea-ca.pem")}
	return m
}

// inspect answers docker inspect for m's containers as the services root
// labels and publishes them.
func inspect(m *Manifest) DockerCommand {
	return func(_ context.Context, args ...string) ([]byte, error) {
		if len(args) != 2 || args[0] != "inspect" {
			return nil, fmt.Errorf("unexpected mutation: %v", args)
		}
		ids := map[string]string{m.Services.Postgres.Container: "postgres", m.Services.ObjectStore.Container: "objectstore", m.Services.Gitea.Container: "gitea"}
		addresses := map[string]string{"postgres": m.Services.Postgres.DSN, "objectstore": m.Services.ObjectStore.Endpoint, "gitea": m.Services.Gitea.URL}
		ports := map[string]string{"postgres": "5432", "objectstore": "9000", "gitea": "3000", "dex": "5556", "kubernetes": "6443"}
		if m.Services.Dex != nil {
			ids[m.Services.Dex.Container] = "dex"
			addresses["dex"] = m.Services.Dex.Endpoint
		}
		if m.Kubernetes != nil {
			ids[m.Kubernetes.Container] = "kubernetes"
			addresses["kubernetes"] = m.Kubernetes.Endpoint
		}
		service := ids[args[1]]
		if service == "" {
			return nil, errors.New("unknown container")
		}
		endpoint, err := url.Parse(addresses[service])
		if err != nil {
			return nil, err
		}
		return json.Marshal([]any{map[string]any{
			"State": map[string]bool{"Running": true},
			"Config": map[string]any{"Labels": map[string]string{
				labelOwner: m.Owner, labelCapabilityProfile: m.Services.CapabilityProfile, labelManagedBy: "terraform", labelService: service,
			}},
			"NetworkSettings": map[string]any{"Ports": map[string]any{
				ports[service] + "/tcp": []any{map[string]string{"HostIp": endpoint.Hostname(), "HostPort": endpoint.Port()}},
			}},
		}})
	}
}

func TestUnitVerifyRequiresTerraformOwnership(t *testing.T) {
	m := local(t)
	if err := Verify(t.Context(), m, inspect(m)); err != nil {
		t.Fatal(err)
	}
	for _, label := range []string{labelOwner, labelCapabilityProfile, labelManagedBy, labelService, "stopped", "malformed", "wrong count", "Docker failure", "foreign endpoint", "missing state", "missing config", "missing network"} {
		t.Run(label, func(t *testing.T) {
			run := func(ctx context.Context, args ...string) ([]byte, error) {
				switch label {
				case "Docker failure":
					return nil, errors.New("daemon")
				case "malformed":
					return []byte("not JSON"), nil
				case "wrong count":
					return []byte("[]"), nil
				}
				raw, err := inspect(m)(ctx, args...)
				if err != nil {
					return nil, err
				}
				var inspected []map[string]any
				if err := json.Unmarshal(raw, &inspected); err != nil {
					return nil, err
				}
				switch label {
				case "missing state":
					inspected[0]["State"] = nil
				case "missing config":
					inspected[0]["Config"] = nil
				case "missing network":
					inspected[0]["NetworkSettings"] = nil
				case "foreign endpoint":
					inspected[0]["NetworkSettings"] = map[string]any{"Ports": map[string]any{}}
				case "stopped":
					inspected[0]["State"].(map[string]any)["Running"] = false
				default:
					inspected[0]["Config"].(map[string]any)["Labels"].(map[string]any)[label] = "different-owner"
				}
				return json.Marshal(inspected)
			}
			if err := Verify(t.Context(), m, run); !errors.Is(err, ErrManifest) {
				t.Fatalf("foreign or unavailable dependency was accepted: %v", err)
			}
		})
	}
}

// A later capability profile of a run borrows the services the first was
// applied for: its manifest names itself, its services name the profile
// their containers are labelled with, and Verify holds the labels to the
// services' profile. A container labelled with any other profile, the
// manifest's own included, is still refused.
func TestUnitVerifyHoldsTheServicesToTheProfileTheyWereAppliedFor(t *testing.T) {
	m := local(t)
	m.CapabilityProfile, m.Services.CapabilityProfile = "aws/deployed-server-journeys", "aws/cross-cloud-workers"
	if err := Verify(t.Context(), m, inspect(m)); err != nil {
		t.Fatalf("a later profile's manifest refused the shared services: %v", err)
	}
	for _, label := range []string{"aws/deployed-server-journeys", "aws/vcs-provider-integration"} {
		labelled := *m
		services := *m.Services
		services.CapabilityProfile = label
		labelled.Services = &services
		if err := Verify(t.Context(), m, inspect(&labelled)); !errors.Is(err, ErrManifest) {
			t.Errorf("services labelled %s passed for services applied for %s: %v", label, m.Services.CapabilityProfile, err)
		}
	}
}

func TestUnitVerifyProvesDexIsTheOwnersWhenTheRunHasOne(t *testing.T) {
	m := local(t)
	m.Services.Dex = &Dex{Container: strings.Repeat("e", 64), Endpoint: "https://127.0.0.1:5556", Issuer: "https://dex:5556"}
	if err := Verify(t.Context(), m, inspect(m)); err != nil {
		t.Fatal(err)
	}
	foreign := func(ctx context.Context, args ...string) ([]byte, error) {
		raw, err := inspect(m)(ctx, args...)
		if err != nil || args[1] != m.Services.Dex.Container {
			return raw, err
		}
		var inspected []map[string]any
		if err := json.Unmarshal(raw, &inspected); err != nil {
			return nil, err
		}
		inspected[0]["Config"].(map[string]any)["Labels"].(map[string]any)[labelOwner] = "iw-lab-other"
		return json.Marshal(inspected)
	}
	if err := Verify(t.Context(), m, foreign); !errors.Is(err, ErrManifest) || !strings.Contains(err.Error(), "dex") {
		t.Fatalf("another owner's Dex: %v", err)
	}
}

// cluster adds to m a cluster served over TLS whose namespace carries
// owner's annotation, and writes its kubeconfig beside the Gitea CA.
func cluster(t *testing.T, m *Manifest, owner string) *httptest.Server {
	t.Helper()
	m.CapabilityProfile = "local-machine/kubernetes-worker-execution"
	m.Services.CapabilityProfile = m.CapabilityProfile
	m.Kubernetes = &Kubernetes{
		Container:  strings.Repeat("d", 64),
		Namespace:  KubernetesNamespace(m.Owner),
		Kubeconfig: filepath.Join(filepath.Dir(m.Services.Gitea.CAFile), "kubernetes.json"),
	}
	router := chi.NewRouter()
	router.Get("/readyz", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, "ok") })
	router.Get("/api/v1/nodes", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"items":[{"status":{"conditions":[{"type":"Ready","status":"True"}]}}]}`)
	})
	router.Get("/api/v1/namespaces/"+m.Kubernetes.Namespace, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"metadata": map[string]any{
			"name": m.Kubernetes.Namespace, "annotations": map[string]string{labelOwner: owner},
		}})
	})
	server := httptest.NewTLSServer(router)
	t.Cleanup(server.Close)
	m.Kubernetes.Endpoint = server.URL
	certificate := server.TLS.Certificates[0]
	key, err := x509.MarshalPKCS8PrivateKey(certificate.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	b64 := func(kind string, data []byte) string {
		return base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: data}))
	}
	raw, err := json.Marshal(map[string]any{
		"current-context": "default",
		"clusters": []any{
			map[string]any{"name": "default", "cluster": map[string]any{"server": server.URL, "certificate-authority-data": b64("CERTIFICATE", certificate.Certificate[0])}},
		},
		"users": []any{map[string]any{"name": "default", "user": map[string]any{
			"client-certificate-data": b64("CERTIFICATE", certificate.Certificate[0]), "client-key-data": b64("PRIVATE KEY", key),
		}}},
		"contexts": []any{map[string]any{"name": "default", "context": map[string]any{"cluster": "default", "user": "default", "namespace": m.Kubernetes.Namespace}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.Kubernetes.Kubeconfig, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return server
}

func TestUnitVerifyProvesTheClusterAndItsNamespaceOwner(t *testing.T) {
	m := local(t)
	server := cluster(t, m, m.Owner)
	if err := Verify(t.Context(), m, inspect(m)); err != nil {
		t.Fatal(err)
	}
	foreign := local(t)
	cluster(t, foreign, "iw-lab-other")
	if err := Verify(t.Context(), foreign, inspect(foreign)); !errors.Is(err, ErrManifest) || !strings.Contains(err.Error(), "namespace belongs to another owner") {
		t.Fatalf("a namespace of another owner was accepted: %v", err)
	}
	if err := os.WriteFile(m.Kubernetes.Kubeconfig, []byte("not-json-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Verify(t.Context(), m, inspect(m)); !errors.Is(err, ErrManifest) || !errors.Is(err, deps.ErrBorrowed) || strings.Contains(err.Error(), "secret") {
		t.Fatalf("an unreadable kubeconfig was accepted or echoed: %v", err)
	}
	server.Close()
	m = local(t)
	cluster(t, m, m.Owner).Close()
	if err := Verify(t.Context(), m, inspect(m)); !errors.Is(err, ErrManifest) || !strings.Contains(err.Error(), "manifest kubernetes:") {
		t.Fatalf("an unreachable cluster was accepted: %v", err)
	}
}

func TestUnitBorrowedNamesTheServicesAndTheOwnersNetwork(t *testing.T) {
	m := local(t)
	b := m.Borrowed()
	if b.PostgresContainer != m.Services.Postgres.Container || b.PostgresDSN != m.Services.Postgres.DSN ||
		b.ObjectStoreEndpoint != m.Services.ObjectStore.Endpoint || b.GiteaURL != m.Services.Gitea.URL ||
		b.GiteaCAFile != m.Services.Gitea.CAFile || b.Kubernetes != nil {
		t.Fatalf("Borrowed = %+v", b)
	}
	cluster(t, m, m.Owner)
	c := m.Borrowed().Kubernetes
	if c == nil || c.Endpoint != m.Kubernetes.Endpoint || c.Namespace != m.Kubernetes.Namespace ||
		c.Kubeconfig != m.Kubernetes.Kubeconfig || c.Container != m.Kubernetes.Container || c.Network != m.Owner {
		t.Fatalf("Borrowed cluster = %+v", c)
	}
}

func TestUnitBorrowLendsOnlyAVerifiedManifest(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows reports no owner-only file mode, so Read refuses every manifest")
	}
	m := local(t)
	file := filepath.Join(t.TempDir(), "acceptance.json")
	if err := Write(file, m); err != nil {
		t.Fatal(err)
	}
	d := &deps.Dependencies{}
	got, err := borrow(t.Context(), d, file, inspect(m))
	if err != nil || got.Owner != m.Owner {
		t.Fatalf("borrow = %+v, %v", got, err)
	}
	if store, err := d.ObjectStore(t.Context()); err != nil || store.Endpoint != m.Services.ObjectStore.Endpoint {
		t.Fatalf("the borrowed object store = %+v, %v", store, err)
	}
	refused := func(context.Context, ...string) ([]byte, error) { return nil, errors.New("daemon") }
	if _, err := borrow(t.Context(), &deps.Dependencies{}, file, refused); !errors.Is(err, ErrManifest) {
		t.Fatalf("an unverified manifest was lent: %v", err)
	}
	if _, err := Borrow(t.Context(), &deps.Dependencies{}, filepath.Join(t.TempDir(), "missing.json")); !errors.Is(err, ErrManifest) {
		t.Fatalf("a missing manifest was lent: %v", err)
	}
}
