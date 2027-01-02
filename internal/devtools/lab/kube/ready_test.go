package kube_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

const owner = "iw-lab-owned"

// identity is a cluster CA, the API server's certificate it signed and a
// client identity it signed, as k3s exports them.
type identity struct {
	ca, cert, key []byte
	server        tls.Certificate
	pool          *x509.CertPool
}

func newIdentity(t *testing.T) *identity {
	t.Helper()
	caKey := newKey(t)
	caTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "k3s-server-ca"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	issue := func(serial int64, template *x509.Certificate) ([]byte, []byte) {
		key := newKey(t)
		template.SerialNumber = big.NewInt(serial)
		template.NotBefore, template.NotAfter = time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
		der, err := x509.CreateCertificate(rand.Reader, template, ca, &key.PublicKey, caKey)
		if err != nil {
			t.Fatal(err)
		}
		keyDER, err := x509.MarshalECPrivateKey(key)
		if err != nil {
			t.Fatal(err)
		}
		return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
			pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	}
	serverCert, serverKey := issue(2, &x509.Certificate{
		Subject: pkix.Name{CommonName: "k3s"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, KeyUsage: x509.KeyUsageDigitalSignature,
	})
	clientCert, clientKey := issue(3, &x509.Certificate{
		Subject:     pkix.Name{CommonName: "system:admin", Organization: []string{"system:masters"}},
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, KeyUsage: x509.KeyUsageDigitalSignature,
	})
	server, err := tls.X509KeyPair(serverCert, serverKey)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	return &identity{
		ca: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), cert: clientCert, key: clientKey,
		server: server, pool: pool,
	}
}

func newKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// bootstrap is the kubeconfig k3s exports, naming an endpoint and a
// namespace the readiness must replace.
func (id *identity) bootstrap() map[string]any {
	encode := func(b []byte) string { return base64.StdEncoding.EncodeToString(b) }
	return map[string]any{
		"current-context": "default",
		"clusters": []any{map[string]any{"name": "default", "cluster": map[string]any{
			"server": "https://untrusted.invalid", "certificate-authority-data": encode(id.ca),
		}}},
		"contexts": []any{map[string]any{"name": "default", "context": map[string]any{
			"cluster": "default", "user": "default", "namespace": "untrusted",
		}}},
		"users": []any{map[string]any{"name": "default", "user": map[string]any{
			"client-certificate-data": encode(id.cert), "client-key-data": encode(id.key),
		}}},
	}
}

type malformed struct {
	name   string
	config any
}

// malformedConfigs are the exports of a cluster still writing its
// identity, and of one whose identity is broken.
func (id *identity) malformedConfigs() []malformed {
	cases := []malformed{
		{"null document", nil},
		{"array document", []any{}},
		{"string document", "partial"},
		{"empty document", map[string]any{}},
	}
	for _, cf := range [][2]string{{"clusters", "cluster"}, {"contexts", "context"}, {"users", "user"}} {
		collection, field := cf[0], cf[1]
		for _, v := range []malformed{
			{"null", nil},
			{"empty", []any{}},
			{"wrong type", "partial"},
			{"null entry", []any{nil}},
			{"wrong entry", []any{"partial"}},
			{"missing object", []any{map[string]any{}}},
			{"null object", []any{map[string]any{field: nil}}},
			{"wrong object", []any{map[string]any{field: []any{}}}},
		} {
			config := id.bootstrap()
			config[collection] = v.config
			cases = append(cases, malformed{collection + " " + v.name, config})
		}
	}
	for _, c := range [][3]string{
		{"clusters", "cluster", "certificate-authority-data"},
		{"users", "user", "client-certificate-data"},
		{"users", "user", "client-key-data"},
	} {
		for _, v := range []malformed{{"null", nil}, {"empty", ""}, {"wrong type", 7}, {"malformed base64", "not base64!"}} {
			config := id.bootstrap()
			entry(config, c[0])[c[1]].(map[string]any)[c[2]] = v.config
			cases = append(cases, malformed{c[2] + " " + v.name, config})
		}
	}
	for _, collection := range []string{"clusters", "contexts", "users"} {
		for _, v := range []any{nil, "", 7} {
			config := id.bootstrap()
			entry(config, collection)["name"] = v
			cases = append(cases, malformed{fmt.Sprintf("%s invalid name %#v", collection, v), config})
		}
	}
	for _, reference := range []string{"cluster", "user", "current-context"} {
		for _, v := range []any{nil, "foreign"} {
			config := id.bootstrap()
			if reference == "current-context" {
				config[reference] = v
			} else {
				entry(config, "contexts")["context"].(map[string]any)[reference] = v
			}
			cases = append(cases, malformed{fmt.Sprintf("%s unresolved reference %#v", reference, v), config})
		}
	}
	return cases
}

func entry(config map[string]any, collection string) map[string]any {
	return config[collection].([]any)[0].(map[string]any)
}

// api is the cluster's API: it requires the exported client identity and
// answers /readyz, the nodes and the run's namespace.
type api struct {
	mu        sync.Mutex
	paths     []string
	nodes     []string
	annotated string
	redirect  string
}

func (a *api) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	a.paths = append(a.paths, r.URL.Path)
	nodes := `{"items":[{"status":{"conditions":[{"type":"Ready","status":"True"}]}}]}`
	if r.URL.Path == "/api/v1/nodes" && len(a.nodes) > 0 {
		nodes, a.nodes = a.nodes[0], a.nodes[1:]
	}
	a.mu.Unlock()
	if a.redirect != "" {
		http.Redirect(w, r, a.redirect+r.URL.Path, http.StatusTemporaryRedirect)
		return
	}
	switch r.URL.Path {
	case "/readyz":
		_, _ = w.Write([]byte("ok"))
	case "/api/v1/nodes":
		_, _ = w.Write([]byte(nodes))
	case "/api/v1/namespaces/owned":
		_, _ = fmt.Fprintf(w, `{"metadata":{"annotations":{%q:%q}}}`, journal.OwnerLabel, a.annotated)
	default:
		http.NotFound(w, r)
	}
}

func (a *api) requests() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.paths...)
}

func serve(t *testing.T, id *identity, h http.Handler) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(h)
	srv.TLS = &tls.Config{
		Certificates: []tls.Certificate{id.server}, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: id.pool,
		MinVersion: tls.VersionTLS12,
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
}

// docker answers inspect with the container's labels and each exec with
// the next export, the last one repeated.
type docker struct {
	labels  map[string]string
	exports [][]byte
	execs   int
	mu      sync.Mutex
}

func (d *docker) answer(c call) reply {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch c.args[0] {
	case "inspect":
		raw, _ := json.Marshal([]any{map[string]any{"Config": map[string]any{"Labels": d.labels}}})
		return reply{stdout: string(raw)}
	case "exec":
		export := d.exports[min(d.execs, len(d.exports)-1)]
		d.execs++
		return reply{stdout: string(export)}
	}
	return reply{code: 1}
}

func ownedLabels() map[string]string {
	return map[string]string{
		journal.OwnerLabel: owner, journal.CapabilityProfileLabel: "local-machine/kubernetes-worker-execution",
		"io.infraweave.lab.managed-by": "terraform", "io.infraweave.lab.service": "kubernetes",
	}
}

func documents(t *testing.T, values ...any) [][]byte {
	t.Helper()
	out := make([][]byte, len(values))
	for i, v := range values {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		out[i] = raw
	}
	return out
}

// readiness is a Readiness of the run's cluster at endpoint with a private
// pki directory, and the fake docker it runs.
func readiness(t *testing.T, endpoint string, d *docker) (*kube.Readiness, *fake) {
	t.Helper()
	directory := t.TempDir()
	if err := os.Mkdir(filepath.Join(directory, kube.PKIDirectory), 0o700); err != nil {
		t.Fatal(err)
	}
	f := &fake{answer: d.answer}
	return &kube.Readiness{
		Owner: owner, Suite: "local-machine/kubernetes-worker-execution", Directory: directory, Runner: f, Interval: time.Millisecond,
		Cluster: kube.Local{
			Container: "cluster", Endpoint: endpoint, Namespace: "owned",
			Kubeconfig: filepath.Join(directory, kube.PKIDirectory, "kubernetes.json"),
		},
	}, f
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestUnitPartialBootstrapRecoversWithThePinnedEndpointAndExactIdentity(t *testing.T) {
	id := newIdentity(t)
	a := &api{annotated: owner}
	srv := serve(t, id, a)
	malformed := id.malformedConfigs()
	values := make([]any, 0, len(malformed)+1)
	for _, m := range malformed {
		values = append(values, m.config)
	}
	d := &docker{labels: ownedLabels(), exports: documents(t, append(values, id.bootstrap())...)}
	r, f := readiness(t, srv.URL, d)
	if err := r.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	if d.execs != len(d.exports) {
		t.Errorf("%d exports, want %d", d.execs, len(d.exports))
	}
	if f.calls[0].String() != "inspect cluster" || f.calls[1].String() != "exec cluster kubectl config view --raw -o json" {
		t.Errorf("docker calls = %q, %q", f.calls[0], f.calls[1])
	}
	if got := strings.Join(a.requests(), " "); got != "/readyz /api/v1/nodes /api/v1/namespaces/owned" {
		t.Errorf("requests = %s", got)
	}
	raw, err := repofiles.Read(t, r.Cluster.Kubeconfig)
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if err := json.Unmarshal(raw, &config); err != nil {
		t.Fatal(err)
	}
	if server := entry(config, "clusters")["cluster"].(map[string]any)["server"]; server != srv.URL {
		t.Errorf("server = %v, want %s", server, srv.URL)
	}
	if ns := entry(config, "contexts")["context"].(map[string]any)["namespace"]; ns != "owned" {
		t.Errorf("namespace = %v", ns)
	}
	assertPrivate(t, r.Cluster.Kubeconfig)
	for name, want := range map[string][]byte{"ca": id.ca, "cert": id.cert, "key": id.key} {
		path := filepath.Join(r.Directory, kube.PKIDirectory, "kubernetes-"+name+".pem")
		if got, err := repofiles.Read(t, path); err != nil || string(got) != string(want) {
			t.Errorf("%s = %q, %v", name, got, err)
		}
		assertPrivate(t, path)
	}
}

func TestUnitMalformedBootstrapFailsAtTheBoundWithoutExport(t *testing.T) {
	id := newIdentity(t)
	for _, m := range id.malformedConfigs() {
		t.Run(m.name, func(t *testing.T) {
			d := &docker{labels: ownedLabels(), exports: documents(t, m.config)}
			r, _ := readiness(t, "https://127.0.0.1:1", d)
			r.Interval = 0
			synctest.Test(t, func(t *testing.T) {
				err := r.Wait(t.Context())
				if !errors.Is(err, kube.ErrNotReady) || !errors.Is(err, kube.ErrIncomplete) ||
					!strings.HasPrefix(err.Error(), "Terraform Kubernetes did not become ready within 180 seconds; the last check failed: ") {
					t.Errorf("Wait = %v", err)
				}
			})
			if entries, err := os.ReadDir(filepath.Join(r.Directory, kube.PKIDirectory)); err != nil || len(entries) != 0 {
				t.Errorf("pki holds %v, %v", entries, err)
			}
		})
	}
}

func TestUnitNamespaceOwnershipIsStillRequiredAfterValidCredentials(t *testing.T) {
	id := newIdentity(t)
	srv := serve(t, id, &api{annotated: "iw-lab-foreign"})
	d := &docker{labels: ownedLabels(), exports: documents(t, id.bootstrap())}
	r, _ := readiness(t, srv.URL, d)
	if err := r.Wait(t.Context()); !errors.Is(err, kube.ErrNamespaceOwner) {
		t.Fatalf("Wait = %v", err)
	}
	if d.execs != 1 || exists(r.Cluster.Kubeconfig) {
		t.Errorf("%d exports; kubeconfig written: %t", d.execs, exists(r.Cluster.Kubeconfig))
	}
}

func TestUnitANonReadyNodeIsNotExportedAsAReadyCluster(t *testing.T) {
	id := newIdentity(t)
	a := &api{annotated: owner, nodes: []string{`{"items":[]}`}}
	srv := serve(t, id, a)
	d := &docker{labels: ownedLabels(), exports: documents(t, id.bootstrap())}
	r, _ := readiness(t, srv.URL, d)
	if err := r.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	if d.execs != 2 || len(a.requests()) != 5 {
		t.Errorf("%d exports and %d requests, want 2 and 5", d.execs, len(a.requests()))
	}
}

func TestUnitAClusterThatNeverBecomesReadyNamesTheFailedCheck(t *testing.T) {
	id := newIdentity(t)
	notReady := `{"items":[{"status":{"conditions":[{"type":"Ready","status":"False"}]}}]}`
	srv := serve(t, id, &api{annotated: owner, nodes: slices.Repeat([]string{notReady}, 1000)})
	r, _ := readiness(t, srv.URL, &docker{labels: ownedLabels(), exports: documents(t, id.bootstrap())})
	r.Bound = 50 * time.Millisecond
	err := r.Wait(t.Context())
	if !errors.Is(err, kube.ErrNotReady) || !strings.Contains(err.Error(), "the last check failed: kubernetes probe: Kubernetes node is not Ready") {
		t.Errorf("Wait = %v", err)
	}
}

func TestUnitAnOversizedKubeconfigRetainsItsHardLimit(t *testing.T) {
	if _, _, err := kube.Credentials([]byte(strings.Repeat(" ", 65537)), kube.Local{}); !errors.Is(err, kube.ErrOversized) ||
		err.Error() != "Kubernetes kubeconfig exceeds 64 KiB" {
		t.Errorf("Credentials = %v", err)
	}
	d := &docker{labels: ownedLabels(), exports: [][]byte{[]byte(strings.Repeat(" ", 65537))}}
	r, _ := readiness(t, "https://127.0.0.1:1", d)
	if err := r.Wait(t.Context()); !errors.Is(err, kube.ErrOversized) || d.execs != 1 {
		t.Errorf("Wait = %v after %d exports", err, d.execs)
	}
}

func TestUnitAnInvalidTLSIdentityCannotExportAReadyConfig(t *testing.T) {
	id := newIdentity(t)
	a := &api{annotated: owner}
	srv := serve(t, id, a)
	for name, change := range map[string]func(map[string]any){
		"client key": func(c map[string]any) {
			entry(c, "users")["user"].(map[string]any)["client-key-data"] = base64.StdEncoding.EncodeToString([]byte("invalid test identity"))
		},
		"cluster CA": func(c map[string]any) {
			entry(c, "clusters")["cluster"].(map[string]any)["certificate-authority-data"] = base64.StdEncoding.EncodeToString([]byte("test-ca"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			config := id.bootstrap()
			change(config)
			r, _ := readiness(t, srv.URL, &docker{labels: ownedLabels(), exports: documents(t, config)})
			r.Bound = 50 * time.Millisecond
			if err := r.Wait(t.Context()); !errors.Is(err, kube.ErrNotReady) ||
				!strings.HasPrefix(err.Error(), "Terraform Kubernetes did not become ready within 0.05 seconds; the last check failed: ") {
				t.Errorf("Wait = %v", err)
			}
			if len(a.requests()) != 0 || exists(r.Cluster.Kubeconfig) {
				t.Errorf("%d requests; kubeconfig written: %t", len(a.requests()), exists(r.Cluster.Kubeconfig))
			}
		})
	}
}

func TestUnitARedirectedAPIEndpointIsRefusedAndReceivesNoCredential(t *testing.T) {
	id := newIdentity(t)
	var (
		mu       sync.Mutex
		received int
	)
	elsewhere := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	elsewhere.TLS = &tls.Config{
		Certificates: []tls.Certificate{id.server}, ClientAuth: tls.RequestClientCert, MinVersion: tls.VersionTLS12,
	}
	elsewhere.Config.ConnState = func(net.Conn, http.ConnState) {
		mu.Lock()
		received++
		mu.Unlock()
	}
	elsewhere.StartTLS()
	t.Cleanup(elsewhere.Close)
	a := &api{annotated: owner, redirect: elsewhere.URL}
	srv := serve(t, id, a)
	r, _ := readiness(t, srv.URL, &docker{labels: ownedLabels(), exports: documents(t, id.bootstrap())})
	r.Bound = 50 * time.Millisecond
	if err := r.Wait(t.Context()); !errors.Is(err, kube.ErrNotReady) {
		t.Fatalf("Wait = %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if received != 0 {
		t.Errorf("the redirect target saw %d connection events", received)
	}
	if len(a.requests()) == 0 || exists(r.Cluster.Kubeconfig) {
		t.Errorf("%d requests to the API; kubeconfig written: %t", len(a.requests()), exists(r.Cluster.Kubeconfig))
	}
}

func TestUnitAContainerOfAnotherOwnerIsRefusedBeforeExport(t *testing.T) {
	for _, key := range []string{journal.OwnerLabel, journal.CapabilityProfileLabel, "io.infraweave.lab.managed-by", "io.infraweave.lab.service"} {
		for name, value := range map[string]*string{"foreign": new("foreign"), "missing": nil} {
			t.Run(key+" "+name, func(t *testing.T) {
				labels := ownedLabels()
				if value == nil {
					delete(labels, key)
				} else {
					labels[key] = *value
				}
				d := &docker{labels: labels, exports: documents(t, map[string]any{})}
				r, _ := readiness(t, "https://127.0.0.1:1", d)
				if err := r.Wait(t.Context()); !errors.Is(err, kube.ErrContainerOwner) || d.execs != 0 {
					t.Errorf("Wait = %v after %d exports", err, d.execs)
				}
			})
		}
	}
}

func TestUnitAContainerInspectionThatIsNotOneContainerIsRefused(t *testing.T) {
	for name, tc := range map[string]struct {
		r    reply
		want error
	}{
		"none":      {reply{stdout: "[]"}, kube.ErrInspection},
		"two":       {reply{stdout: `[{"Config":{}},{"Config":{}}]`}, kube.ErrInspection},
		"not JSON":  {reply{stdout: "Error: No such object: cluster"}, kube.ErrInspection},
		"no labels": {reply{stdout: `[{"Config":{"Labels":null}}]`}, kube.ErrContainerOwner},
		"docker":    {reply{stderr: "Cannot connect to the Docker daemon", code: 1}, nil},
		"no binary": {reply{start: errors.New("exec: \"docker\": executable file not found in $PATH")}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			r := &kube.Readiness{
				Owner: owner, Suite: "local-machine/kubernetes-worker-execution", Cluster: kube.Local{Container: "cluster"},
				Runner: &fake{answer: func(call) reply { return tc.r }},
			}
			err := r.Wait(t.Context())
			if err == nil || tc.want != nil && !errors.Is(err, tc.want) {
				t.Errorf("Wait = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestUnitReadinessRetriesWhatIsNotYetReady(t *testing.T) {
	id := newIdentity(t)
	var mu sync.Mutex
	answers := map[string][]func(http.ResponseWriter){
		"/readyz":                  {func(w http.ResponseWriter) { w.WriteHeader(http.StatusServiceUnavailable) }},
		"/api/v1/nodes":            {func(w http.ResponseWriter) { _, _ = w.Write([]byte("not JSON")) }},
		"/api/v1/namespaces/owned": {func(w http.ResponseWriter) { w.WriteHeader(http.StatusNotFound) }},
	}
	ready := &api{annotated: owner}
	srv := serve(t, id, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		pending := answers[r.URL.Path]
		if len(pending) > 0 {
			answers[r.URL.Path] = pending[1:]
		}
		mu.Unlock()
		if len(pending) > 0 {
			pending[0](w)
			return
		}
		ready.ServeHTTP(w, r)
	}))
	d := &docker{labels: ownedLabels(), exports: documents(t, id.bootstrap())}
	r, _ := readiness(t, srv.URL, d)
	if err := r.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	if d.execs != 4 {
		t.Errorf("%d exports, want one per refusal and one more", d.execs)
	}
}

func TestUnitReadinessWithoutItsPKIDirectoryIsNeverReady(t *testing.T) {
	id := newIdentity(t)
	r, _ := readiness(t, "https://127.0.0.1:1", &docker{labels: ownedLabels(), exports: documents(t, id.bootstrap())})
	r.Directory, r.Bound = filepath.Join(r.Directory, "missing"), 20*time.Millisecond
	if err := r.Wait(t.Context()); !errors.Is(err, kube.ErrNotReady) {
		t.Errorf("Wait = %v", err)
	}
}

func TestUnitACancelledReadinessStops(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	d := &docker{labels: ownedLabels(), exports: documents(t, map[string]any{})}
	r, f := readiness(t, "https://127.0.0.1:1", d)
	f.answer = func(c call) reply {
		if c.args[0] == "exec" {
			cancel()
		}
		return d.answer(c)
	}
	if err := r.Wait(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("Wait = %v", err)
	}
	r.Interval = time.Hour
	ctx, cancel = context.WithCancel(t.Context())
	f.answer = func(c call) reply {
		if c.args[0] == "exec" {
			time.AfterFunc(10*time.Millisecond, cancel)
		}
		return d.answer(c)
	}
	if err := r.Wait(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("Wait while sleeping = %v", err)
	}
}

// TestUnitNotReadyNamesWhatDockerAndTheClusterSaid checks that a cluster that
// never answers fails with docker's own message and the end of its log.
func TestUnitNotReadyNamesWhatDockerAndTheClusterSaid(t *testing.T) {
	d := &docker{labels: ownedLabels()}
	r, f := readiness(t, "https://127.0.0.1:1", d)
	r.Interval = 0
	logs := reply{stdout: "starting k3s\n", stderr: "level=fatal msg=\"no space left on device\"\n"}
	f.answer = func(c call) reply {
		switch c.args[0] {
		case "exec":
			return reply{code: 1, stderr: "The connection to the server was refused\n"}
		case "logs":
			return logs
		}
		return d.answer(c)
	}
	const refused = "the last check failed: docker exec: exit status 1: The connection to the server was refused\n"
	for _, want := range []string{
		refused + "the cluster's log ends:\nstarting k3s\nlevel=fatal msg=\"no space left on device\"",
		refused + "the cluster's log cannot be read: exit status 1",
	} {
		synctest.Test(t, func(t *testing.T) {
			if err := r.Wait(t.Context()); !errors.Is(err, kube.ErrNotReady) || !strings.HasSuffix(err.Error(), want) {
				t.Errorf("Wait = %v, want it to end %q", err, want)
			}
		})
		logs = reply{code: 1}
	}
}
