package localk3scluster_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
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
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localk3scluster"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// host stands in for Terraform, the Docker CLI and kubectl. Terraform
// applies the services root of each run directory as a deployment of its
// own: its services answer over loopback, its cluster serves an API that
// requires the identity the cluster exports, and Docker lists, inspects,
// pauses and resumes its containers while it is applied.
type host struct {
	t  *testing.T
	mu sync.Mutex
	// deployments are keyed by run directory.
	deployments map[string]*fakeDeployment
	// calls are every command as its executable's base name and args.
	calls [][]string
	// fail names a command, such as "terraform show", that exits 1;
	// failAt is the call of it that does, counting from 1, or every one
	// when zero.
	fail   string
	failAt int
	seen   map[string]int
	// pauseIgnored keeps a paused cluster answering.
	pauseIgnored bool
	// remain keeps the cluster's container labelled after destroy.
	remain bool
	// notReady makes every cluster's node report NotReady.
	notReady bool
	// onCall, when set, runs before each command with its verb.
	onCall func(verb string)
}

// fakeDeployment is one run directory's applied root.
type fakeDeployment struct {
	directory  string
	variables  map[string]any
	applied    bool
	paused     bool
	identity   *identity
	ports      map[string]string
	containers map[string]string
}

func newHost(t *testing.T) *host {
	t.Helper()
	return &host{t: t, deployments: map[string]*fakeDeployment{}, seen: map[string]int{}}
}

// platform is the local-k3s-cluster infrastructure on h, with readiness bounds a test
// can wait out.
func (h *host) platform(t *testing.T) (*localdockerservices.Provisioner, *localk3scluster.Cluster) {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "main.tf"), []byte("# the services root\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := localk3scluster.New(localdockerservices.Settings{Root: root}, "/")
	p.Runner = h
	p.Environ = func() []string { return []string{"PATH=/bin", "DOCKER_HOST=unix:///var/run/docker.sock"} }
	p.Poll = time.Millisecond
	p.ReadyBound = 5 * time.Second
	c, _ := p.Cluster.(*localk3scluster.Cluster)
	c.Bound, c.Interval = 5*time.Second, time.Millisecond
	return p, c
}

func (h *host) Start(s command.Spec) (command.Process, error) {
	name := filepath.Base(s.Path)
	args := s.Args
	if len(args) > 0 && strings.HasPrefix(args[0], "-chdir=") {
		args = args[1:]
	}
	verb := name + " " + args[0]
	h.mu.Lock()
	h.calls = append(h.calls, append([]string{name}, args...))
	h.seen[verb]++
	failing := h.fail == verb && (h.failAt == 0 || h.failAt == h.seen[verb])
	onCall := h.onCall
	h.mu.Unlock()
	if onCall != nil {
		onCall(verb)
	}
	out := writer(s.Stdout)
	code := 0
	switch {
	case failing:
		code = 1
	case name == "terraform":
		code = h.terraform(s.Env, args, out)
	case name == "docker":
		code = h.docker(args, out)
	default:
		_, _ = io.WriteString(out, "kubectl "+strings.Join(args, " ")+"\n")
	}
	p := &process{done: make(chan struct{})}
	if code != 0 {
		p.err = &command.ExitError{Code: code}
	}
	close(p.done)
	return p, nil
}

func (h *host) terraform(env, args []string, out io.Writer) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	if args[0] == "version" {
		_, _ = fmt.Fprintf(out, `{"terraform_version": %q}`, deps.Terraform.Version)
		return 0
	}
	var directory string
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "TF_DATA_DIR="); ok {
			directory = filepath.Dir(v)
		}
	}
	d := h.deployments[directory]
	if d == nil {
		d = &fakeDeployment{directory: directory}
		h.deployments[directory] = d
	}
	switch args[0] {
	case "init":
		if err := recordBackend(args); err != nil {
			h.t.Error(err)
			return 1
		}
	case "plan":
		raw, err := repofiles.Read(h.t, flagValue(args, "var-file"))
		if err != nil || json.Unmarshal(raw, &d.variables) != nil {
			h.t.Errorf("plan read no variables: %v", err)
			return 1
		}
		if err := os.WriteFile(flagValue(args, "out"), []byte("plan"), 0o600); err != nil {
			h.t.Error(err)
			return 1
		}
	case "apply":
		d.applied = true
		if err := os.WriteFile(filepath.Join(directory, terraform.StateFile), []byte("{}"), 0o600); err != nil {
			h.t.Error(err)
		}
	case "output":
		_ = json.NewEncoder(out).Encode(h.output(d))
	case "state":
		if d.applied {
			_, _ = io.WriteString(out, "docker_container.kubernetes[0]\ndocker_network.suite\n")
		}
	case "show":
		_ = json.NewEncoder(out).Encode(map[string]any{"values": map[string]any{"root_module": map[string]any{
			"resources": []any{map[string]any{"mode": "managed", "type": "docker_network", "values": map[string]any{
				"labels": []any{map[string]any{"label": journal.OwnerLabel, "value": d.owner()}},
			}}},
		}}})
	case "destroy":
		d.applied, d.paused = false, false
	}
	return 0
}

func (d *fakeDeployment) owner() string {
	owner, _ := d.variables["owner"].(string)
	return owner
}

func (d *fakeDeployment) suite() string {
	s, _ := d.variables["capability_profile"].(string)
	return s
}

// output starts the deployment's services and cluster and returns the
// root's acceptance output for them.
func (h *host) output(d *fakeDeployment) map[string]any {
	pkiDirectory, _ := d.variables["pki_directory"].(string)
	d.identity = newIdentity(h.t)
	plain := httptest.NewServer(answering())
	h.t.Cleanup(plain.Close)
	cert, err := tls.LoadX509KeyPair(filepath.Join(pkiDirectory, pki.Certificate), filepath.Join(pkiDirectory, pki.Key))
	if err != nil {
		h.t.Fatal(err)
	}
	gitea := httptest.NewUnstartedServer(answering())
	gitea.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	gitea.StartTLS()
	h.t.Cleanup(gitea.Close)
	api := httptest.NewUnstartedServer(h.api(d))
	api.TLS = &tls.Config{
		Certificates: []tls.Certificate{d.identity.server}, ClientAuth: tls.RequireAndVerifyClientCert,
		ClientCAs: d.identity.pool, MinVersion: tls.VersionTLS12,
	}
	api.StartTLS()
	h.t.Cleanup(api.Close)
	d.ports = map[string]string{"postgres": "5432", "objectstore": port(plain.URL), "gitea": port(gitea.URL), "kubernetes": port(api.URL)}
	d.containers = map[string]string{}
	for service := range d.ports {
		sum := sha256.Sum256([]byte(d.owner() + "/" + service))
		d.containers[service] = hex.EncodeToString(sum[:])
	}
	return map[string]any{
		"schema": 1, "owner": d.owner(), "capabilityProfile": d.suite(),
		"postgres": map[string]any{
			"container": d.containers["postgres"], "dsn": "postgres://infraweave:infraweave@127.0.0.1:5432/infraweave?sslmode=disable",
		},
		"objectstore": map[string]any{"container": d.containers["objectstore"], "endpoint": "http://127.0.0.1:" + d.ports["objectstore"]},
		"gitea": map[string]any{
			"container": d.containers["gitea"], "url": "https://127.0.0.1:" + d.ports["gitea"], "caFile": filepath.Join(pkiDirectory, pki.CA),
		},
		"kubernetes": map[string]any{
			"container": d.containers["kubernetes"], "endpoint": "https://127.0.0.1:" + d.ports["kubernetes"],
			"namespace": deployment.KubernetesNamespace(d.owner()), "kubeconfig": filepath.Join(pkiDirectory, localk3scluster.KubeconfigFile),
		},
	}
}

func port(url string) string {
	_, p, _ := net.SplitHostPort(strings.TrimPrefix(strings.TrimPrefix(url, "https://"), "http://"))
	return p
}

func answering() http.Handler {
	r := chi.NewRouter()
	r.Get("/*", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	return r
}

// api is the deployment's cluster API: unavailable while it is paused.
func (h *host) api(d *fakeDeployment) http.Handler {
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			h.mu.Lock()
			paused := d.paused && !h.pauseIgnored
			h.mu.Unlock()
			if paused {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			next.ServeHTTP(w, req)
		})
	})
	r.Get("/readyz", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") })
	r.Get("/api/v1/nodes", func(w http.ResponseWriter, _ *http.Request) {
		h.mu.Lock()
		status := map[bool]string{true: "False", false: "True"}[h.notReady]
		h.mu.Unlock()
		_, _ = io.WriteString(w, `{"items":[{"status":{"conditions":[{"type":"Ready","status":"`+status+`"}]}}]}`)
	})
	r.Get("/api/v1/namespaces/{namespace}", func(w http.ResponseWriter, req *http.Request) {
		ns := chi.URLParam(req, "namespace")
		if ns != deployment.KubernetesNamespace(d.owner()) {
			http.NotFound(w, req)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"metadata": map[string]any{
			"name": ns, "annotations": map[string]string{journal.OwnerLabel: d.owner()},
		}})
	})
	return r
}

func (h *host) docker(args []string, out io.Writer) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch args[0] {
	case "version":
		_, _ = io.WriteString(out, "29.0.0\n")
	case "ps", "volume", "network":
		owner := strings.TrimPrefix(args[len(args)-1], "label="+journal.OwnerLabel+"=")
		for _, d := range h.deployments {
			if d.owner() != owner {
				continue
			}
			switch {
			case d.applied && args[0] == "ps":
				for _, id := range d.containers {
					_, _ = io.WriteString(out, id[:12]+"\n")
				}
			case d.applied:
				_, _ = io.WriteString(out, args[0]+"-"+owner+"\n")
			case h.remain && args[0] == "ps":
				_, _ = io.WriteString(out, d.containers["kubernetes"][:12]+"\n")
			}
		}
	case "inspect":
		d, service := h.container(args[1])
		if d == nil {
			_, _ = io.WriteString(out, "[]\n")
			return 1
		}
		_ = json.NewEncoder(out).Encode([]any{map[string]any{
			"Id": args[1], "State": map[string]any{"Running": d.applied, "Paused": d.paused},
			"Config": map[string]any{"Labels": map[string]string{
				journal.OwnerLabel: d.owner(), journal.CapabilityProfileLabel: d.suite(),
				"io.infraweave.lab.managed-by": "terraform", "io.infraweave.lab.service": service,
			}},
			"NetworkSettings": map[string]any{"Ports": map[string]any{
				map[string]string{"postgres": "5432/tcp", "objectstore": "9000/tcp", "gitea": "3000/tcp", "kubernetes": "6443/tcp"}[service]: []any{
					map[string]string{"HostIp": "127.0.0.1", "HostPort": d.ports[service]},
				},
			}},
		}})
	case "pause", "unpause":
		d, _ := h.container(args[1])
		if d == nil {
			return 1
		}
		d.paused = args[0] == "pause"
	case "exec":
		if slices.Contains(args, "kubectl") {
			d, _ := h.container(args[1])
			if d == nil {
				return 1
			}
			_ = json.NewEncoder(out).Encode(d.identity.bootstrap())
		}
	}
	return 0
}

// container is the applied deployment and service of the container id.
func (h *host) container(id string) (*fakeDeployment, string) {
	for _, d := range h.deployments {
		for service, cid := range d.containers {
			if cid == id && d.applied {
				return d, service
			}
		}
	}
	return nil, ""
}

// verbs are the commands that ran, each its executable and first
// argument.
func (h *host) verbs() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]string, 0, len(h.calls))
	for _, c := range h.calls {
		out = append(out, c[0]+" "+c[1])
	}
	return out
}

// labelled reports whether Docker still lists a container of any owner.
func (h *host) labelled() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, d := range h.deployments {
		if d.applied || h.remain {
			return true
		}
	}
	return false
}

func writer(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}

// recordBackend records, for an init, the local backend at the path its
// -backend-config names in the stage's data directory, as Terraform does
// for the services root, which declares backend "local".
func recordBackend(args []string) error {
	path := flagValue(args, "backend-config=path")
	data := filepath.Join(filepath.Dir(path), terraform.DataDirectory)
	if err := os.MkdirAll(data, 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(map[string]any{"backend": map[string]any{"type": "local", "config": map[string]string{"path": path}}})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(data, terraform.BackendFile), raw, 0o600)
}

func flagValue(args []string, name string) string {
	for _, a := range args {
		if v, ok := strings.CutPrefix(a, "-"+name+"="); ok {
			return v
		}
	}
	return ""
}

type process struct {
	done chan struct{}
	err  error
}

func (p *process) Done() <-chan struct{}                        { return p.done }
func (p *process) Wait() error                                  { <-p.done; return p.err }
func (p *process) Terminate(time.Duration, time.Duration) error { return nil }

// identity is a cluster CA, the API server's certificate it signed and
// the client identity it signed, as k3s exports them.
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
// namespace the readiness replaces.
func (id *identity) bootstrap() map[string]any {
	encode := func(b []byte) string { return base64.StdEncoding.EncodeToString(b) }
	return map[string]any{
		"current-context": "default",
		"clusters": []any{map[string]any{"name": "default", "cluster": map[string]any{
			"server": "https://127.0.0.1:6443", "certificate-authority-data": encode(id.ca),
		}}},
		"contexts": []any{map[string]any{"name": "default", "context": map[string]any{"cluster": "default", "user": "default"}}},
		"users": []any{map[string]any{"name": "default", "user": map[string]any{
			"client-certificate-data": encode(id.cert), "client-key-data": encode(id.key),
		}}},
	}
}
