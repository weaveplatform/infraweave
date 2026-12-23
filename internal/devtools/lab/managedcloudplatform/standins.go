package managedcloudplatform

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"math/big"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/onboard"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/tunnel"
)

// The stand-ins below are what the controls put in place of everything a
// run reaches on the internet: the quick tunnel, each cluster's API, the
// GitHub API, DNS, the deployment's onboarding and kubectl. Each listens
// on loopback alone.

// errStandIn is returned when a stand-in cannot start.
var errStandIn = errors.New("a controls stand-in")

// loopbackCertificate is a certificate for 127.0.0.1 that is its own CA,
// and its PEM, which a client trusts as its only root.
type loopbackCertificate struct {
	cert tls.Certificate
	pem  []byte
}

func newLoopbackCertificate() (loopbackCertificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return loopbackCertificate{}, fmt.Errorf("%w: %w", errStandIn, err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		return loopbackCertificate{}, fmt.Errorf("%w: %w", errStandIn, err)
	}
	template := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: "infraweave-lab controls"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, IsCA: true, BasicConstraintsValid: true,
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return loopbackCertificate{}, fmt.Errorf("%w: %w", errStandIn, err)
	}
	return loopbackCertificate{
		cert: tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key},
		pem:  pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
	}, nil
}

// client trusts c alone.
func (c loopbackCertificate) client() *http.Client {
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(c.pem)
	return &http.Client{
		Timeout:   discoveryRequestBound,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}},
	}
}

// loopbackServer is an HTTP server on a free loopback port.
type loopbackServer struct {
	// URL is http:// or https://127.0.0.1:<port>.
	URL    string
	server *http.Server
}

// serveLoopback serves handler on loopback, under cert when it is set.
func serveLoopback(ctx context.Context, handler http.Handler, cert *loopbackCertificate) (*loopbackServer, error) {
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errStandIn, err)
	}
	s := &loopbackServer{URL: "http://" + ln.Addr().String(), server: &http.Server{
		Handler: handler, ReadHeaderTimeout: 30 * time.Second,
		// A client that hangs up mid-handshake is a client the controls
		// stopped, not a finding.
		ErrorLog: log.New(io.Discard, "", 0),
	}}
	if cert != nil {
		ln = tls.NewListener(ln, &tls.Config{Certificates: []tls.Certificate{cert.cert}, MinVersion: tls.VersionTLS12})
		s.URL = "https://" + ln.Addr().String()
	}
	go func() { _ = s.server.Serve(ln) }()
	return s, nil
}

func (s *loopbackServer) close() { _ = s.server.Close() }

// loopbackResolver stands in for the public resolvers: a stand-in
// tunnel's URL names a loopback address, which no public resolver knows.
type loopbackResolver struct{}

func (loopbackResolver) Name() string { return "loopback" }

func (loopbackResolver) Resolves(context.Context, string) (bool, string, error) {
	return true, "NOERROR", nil
}

// reachedOnLoopback proves a stand-in tunnel as tunnel.Reach proves a
// quick tunnel, sending the probe with client.
func reachedOnLoopback(client *http.Client) func(context.Context, string, func(http.Handler)) error {
	return tunnel.Reach{
		Resolvers: []tunnel.Resolver{loopbackResolver{}}, Client: client, Bound: 10 * time.Second, Poll: 10 * time.Millisecond,
	}.ProveServed
}

// loopbackTunnel stands in for the quick tunnel: each Open serves an
// HTTPS listener on loopback, under the controls' certificate, that
// forwards every request to the origin it was opened for, as cloudflared
// forwards to its origin.
type loopbackTunnel struct {
	cert loopbackCertificate

	mu     sync.Mutex
	opened []*loopbackServer
}

func (t *loopbackTunnel) Open(ctx context.Context, directory, origin string) (string, func(context.Context) error, error) {
	if info, err := os.Stat(directory); err != nil || !info.IsDir() {
		return "", nil, fmt.Errorf("%w: the tunnel's session directory: %w", errStandIn, err)
	}
	target, err := url.Parse(origin)
	if err != nil {
		return "", nil, fmt.Errorf("%w: the tunnel's origin: %w", errStandIn, err)
	}
	var stopped atomic.Bool
	forward := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(target) }}
	r := chi.NewRouter()
	r.Handle("/*", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if stopped.Load() {
			http.Error(w, "the tunnel is closed", http.StatusBadGateway)
			return
		}
		forward.ServeHTTP(w, req)
	}))
	s, err := serveLoopback(ctx, r, &t.cert)
	if err != nil {
		return "", nil, err
	}
	t.mu.Lock()
	t.opened = append(t.opened, s)
	t.mu.Unlock()
	return s.URL, func(context.Context) error {
		stopped.Store(true)
		s.close()
		return nil
	}, nil
}

func (t *loopbackTunnel) close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, s := range t.opened {
		s.close()
	}
}

// serveClusterAPI serves a worker cluster's /version under the controls'
// certificate, which the cluster output names as its CA.
func serveClusterAPI(ctx context.Context, cert loopbackCertificate) (*loopbackServer, error) {
	r := chi.NewRouter()
	r.Get("/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"major":"1","minor":"34"}`)
	})
	return serveLoopback(ctx, r, &cert)
}

// gitHubStandIn models what a run reads of GitHub as the hosting environment's GitHub App and as the
// organization's admin: the App's installation on the organization,
// for all its repositories; the App's webhook configuration, parked or,
// once a lease patches it, pointed elsewhere; and each repository, present while the
// hosting cloud holds the record the run-sources fixture root writes.
type gitHubStandIn struct {
	parked string
	// repositories is the hosting cloud, whose fake.KindGitHubRepository
	// records are the organization's repositories.
	repositories *fake.Cloud
	leased       atomic.Bool
	server       *loopbackServer
}

// leasedHookURL is where a leased App's webhook points, the one
// destination other than the parked URL a patch may set.
const leasedHookURL = "https://leased.zone.example.test/hooks/github"

func newGitHubStandIn(ctx context.Context, parked string, repositories *fake.Cloud) (*gitHubStandIn, error) {
	g := &gitHubStandIn{parked: parked, repositories: repositories}
	r := chi.NewRouter()
	r.Get("/orgs/{organization}/installation", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"id": 1, "repository_selection": "all"})
	})
	r.Get("/app/hook/config", func(w http.ResponseWriter, _ *http.Request) {
		hook := g.parked
		if g.leased.Load() {
			hook = leasedHookURL
		}
		writeJSON(w, map[string]string{"url": hook, "content_type": "json", "insecure_ssl": "0"})
	})
	r.Patch("/app/hook/config", func(w http.ResponseWriter, req *http.Request) {
		var hook struct {
			URL string `json:"url"`
		}
		if err := json.NewDecoder(req.Body).Decode(&hook); err != nil {
			http.Error(w, `{"message":"Problems parsing JSON"}`, http.StatusBadRequest)
			return
		}
		if hook.URL != g.parked && hook.URL != leasedHookURL {
			http.Error(w, `{"message":"Validation Failed"}`, http.StatusUnprocessableEntity)
			return
		}
		g.leased.Store(hook.URL == leasedHookURL)
		writeJSON(w, map[string]string{"url": hook.URL, "content_type": "json", "insecure_ssl": "0"})
	})
	r.Get("/repos/{owner}/{repository}", func(w http.ResponseWriter, req *http.Request) {
		id := chi.URLParam(req, "owner") + "/" + chi.URLParam(req, "repository")
		_, found, err := g.repositories.Get(fake.KindGitHubRepository, id)
		switch {
		case err != nil:
			http.Error(w, `{"message":"Server Error"}`, http.StatusInternalServerError)
		case !found:
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
		default:
			writeJSON(w, map[string]any{"full_name": id, "private": true})
		}
	})
	s, err := serveLoopback(ctx, r, nil)
	if err != nil {
		return nil, err
	}
	g.server = s
	return g, nil
}

// gitLabStandIn is gitlab.com's group API for the gitlab-token
// prerequisite: the group answers for token alone, as a token gitlab.com
// refuses answers 401.
func gitLabStandIn(group, token string) http.Handler {
	r := chi.NewRouter()
	r.Get("/api/v4/groups/{group}", func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Header.Get("PRIVATE-TOKEN") != token:
			http.Error(w, `{"message":"401 Unauthorized"}`, http.StatusUnauthorized)
		case chi.URLParam(req, "group") != group:
			http.Error(w, `{"message":"404 Group Not Found"}`, http.StatusNotFound)
		default:
			writeJSON(w, map[string]any{"id": 1, "full_path": group})
		}
	})
	return r
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// appKey is a new RSA private key in PKCS#8 PEM, the GitHub App's key the
// GitHub API stand-in accepts.
func appKey() ([]byte, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, fmt.Errorf("%w: the App key: %w", errStandIn, err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("%w: the App key: %w", errStandIn, err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

// staticResolver answers every DNS zone with one name server.
type staticResolver struct{}

func (staticResolver) LookupNS(context.Context, string) ([]*net.NS, error) {
	return []*net.NS{{Host: "ns.zone.example.test."}}, nil
}

// The onboarded IDs the recording onboarder reports, each a ULID.
const (
	standInOrganizationID = "01JC0NTR0LS0RGAN1ZAT10N000"
	standInAccountID      = "01JC0NTR0LSACC0VNT00000000"
	standInRootSpaceID    = "01JC0NTR0LSR00TSPACE000000"
	standInRunSpaceID     = "01JC0NTR0LSRVNSPACE0000000"
)

// controlsOnboarder stands in for onboarding: the deployment is ready at
// once, Onboard journals a creating and then a complete record of the
// organizations onboarding creates, with the entitlements onboarding
// records for the Config's PrivateWorkers, and writes the key file of
// every key onboarding mints,
// and Offboard removes the organizations it onboarded. It counts the
// Offboards it answered.
type controlsOnboarder struct {
	offboards atomic.Int32
}

func (*controlsOnboarder) WaitReady(context.Context, onboard.Config, time.Time) error { return nil }

func (*controlsOnboarder) Onboard(_ context.Context, c onboard.Config, owner, directory string, j func(onboard.Record) error) (onboard.Record, error) {
	org := onboard.Organization{Slug: "iwlab-" + journal.ShortID(owner)}
	record := onboard.Record{Status: onboard.StatusCreating, Organizations: []onboard.Organization{org}}
	if err := j(record); err != nil {
		return record, err
	}
	for name, file := range onboard.KeyFiles(directory) {
		if name == onboard.BusinessAdmin && c.PrivateWorkers == 0 {
			continue
		}
		key, _ := json.Marshal(map[string]string{"id": standInKeyIDs[name], "secret": "iwk_controls-" + name}) //nolint:errchkjson // strings always encode
		f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)                                  //nolint:gosec // the run's own onboarding directory
		if err != nil {
			return record, fmt.Errorf("%w: %w", errStandIn, err)
		}
		_, err = f.Write(key)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return record, fmt.Errorf("%w: %w", errStandIn, err)
		}
	}
	org.ID, org.Accounts = standInOrganizationID, []onboard.Account{{Slug: onboard.AccountSlug, ID: standInAccountID}}
	other := onboard.Organization{Slug: onboard.OtherOrganizationSlug(owner)}
	if c.PrivateWorkers > 0 {
		org.Entitlement = &onboard.Entitlement{
			Limit: onboard.PrivateWorkersLimit, Granted: c.PrivateWorkers, Tier: onboard.EntitledTier, Billing: true,
		}
		other.Entitlement = &onboard.Entitlement{Tier: onboard.EntitledTier, Billing: true}
	}
	orgs := []onboard.Organization{org, other}
	if c.PrivateWorkers > 0 {
		orgs = append(orgs, onboard.Organization{
			Slug:        onboard.BusinessOrganizationSlug(owner),
			Accounts:    []onboard.Account{{Slug: onboard.BusinessAccount, Keys: map[string]string{onboard.BusinessAdmin: standInKeyIDs[onboard.BusinessAdmin]}}},
			Entitlement: &onboard.Entitlement{Tier: onboard.BusinessTier, Billing: true},
		})
	}
	record = onboard.Record{
		Status: onboard.StatusOnboarded, Organizations: orgs,
		RootSpaceID: standInRootSpaceID, RunSpaceID: standInRunSpaceID,
	}
	return record, j(record)
}

func (o *controlsOnboarder) Offboard(_ context.Context, _ onboard.Config, record onboard.Record) (onboard.Offboarded, error) {
	o.offboards.Add(1)
	var done onboard.Offboarded
	for _, org := range record.Organizations {
		done.Absent = append(done.Absent, "organization "+org.Slug)
	}
	return done, nil
}

// Leftovers answers none: the stand-in deployment keeps nothing
// a gherkin feature scenario creates.
func (*controlsOnboarder) Leftovers(context.Context, onboard.Config, string, string) ([]string, error) {
	return nil, nil
}

// standInKeyIDs are the IDs of the keys the controls' onboarding writes,
// each a ULID, by key file name.
var standInKeyIDs = map[string]string{
	onboard.AccountAdmin:         "01JC0NTR0LSKEYADM1N0000000",
	onboard.NoRole:               "01JC0NTR0LSKEYN0R0LE000000",
	onboard.OtherAccount:         "01JC0NTR0LSKEY0THERACC0000",
	onboard.OtherOrg:             "01JC0NTR0LSKEY0THER0RG0000",
	onboard.BusinessAdmin:        "01JC0NTR0LSKEYBVS1NESS0000",
	onboard.WorkerPoolController: "01JC0NTR0LSKEYC0NTR0LLER00",
}

// kubeStandIn stands in for kubectl against a cluster API that keeps
// nothing: every command succeeds and lists nothing, so what a setup
// applies is accepted and what a teardown deletes reads back gone. The
// exceptions are the worker controller Pods a coverage run archives:
// get pods of the controller's label answers standInControllerPod; exec
// in its coverage sidecar answers a tar of the fake cloud's coverage
// fixture, as archive writes it, and counts a restart of the controller,
// as the kubelet's restart of what archive stopped; and get pod of its
// restart count answers that count.
type kubeStandIn struct {
	restarts atomic.Int64
}

// standInControllerPod is the one worker controller Pod kubeStandIn
// lists.
const standInControllerPod = "infraweave-workers-0"

func (k *kubeStandIn) Start(s command.Spec) (command.Process, error) {
	if s.Stdin != nil {
		_, _ = io.Copy(io.Discard, s.Stdin)
	}
	switch {
	case slices.Contains(s.Args, "pods") && slices.Contains(s.Args, controllerSelector):
		writeTo(s.Stdout, []byte(standInControllerPod))
	case slices.Contains(s.Args, "pod") && slices.ContainsFunc(s.Args, func(a string) bool { return strings.Contains(a, "restartCount") }):
		writeTo(s.Stdout, []byte(strconv.FormatInt(k.restarts.Load(), 10)))
	case slices.Contains(s.Args, "exec") && slices.Contains(s.Args, "archive"):
		var archive bytes.Buffer
		tw := tar.NewWriter(&archive)
		fixture := fake.CoverageFixture()
		for _, name := range slices.Sorted(maps.Keys(fixture)) {
			_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(fixture[name])), Typeflag: tar.TypeReg})
			_, _ = tw.Write(fixture[name])
		}
		_ = tw.Close()
		writeTo(s.Stdout, archive.Bytes())
		k.restarts.Add(1)
	}
	return finishedProcess{}, nil
}

func writeTo(w io.Writer, b []byte) {
	if w != nil {
		_, _ = w.Write(b)
	}
}

// finishedProcess is a command that has already exited 0.
type finishedProcess struct{}

var closedChannel = func() chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}()

func (finishedProcess) Done() <-chan struct{}                        { return closedChannel }
func (finishedProcess) Wait() error                                  { return nil }
func (finishedProcess) Terminate(time.Duration, time.Duration) error { return nil }
