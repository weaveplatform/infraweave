package managedcloudplatform

import (
	"bytes"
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
	"io"
	"io/fs"
	"log"
	"maps"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/inputs"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/stages"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/onboard"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

const (
	// workerRevision is the checkout's HEAD the release pins.
	workerRevision = "0123456789abcdef0123456789abcdef01234567"
	// controllerSecret is the onboarded worker-pool controller key's
	// secret, which only the management Secret's data may carry.
	controllerSecret = "iwk_m4nagement-s3cr3t"
	controllerID     = "01JCONTR0LLERKEY0000000000"
	accountID        = "01JACC0VNT0000000000000000"
	runSpaceID       = "01JRVNSPACE000000000000000"
)

// clusterAPI stands in for a worker cluster's API: a TLS listener on
// loopback under a self-signed certificate, which is its own CA.
type clusterAPI struct {
	endpoint string
	ca       string
}

// selfSigned is a certificate for 127.0.0.1 that is its own CA, and the
// certificate's PEM.
func selfSigned(t *testing.T) (tls.Certificate, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "cluster API"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

// newClusterAPI serves a cluster API for cloud, recording each handshake
// in e.
func newClusterAPI(t *testing.T, cloud string, e *events) *clusterAPI {
	t.Helper()
	cert, ca := selfSigned(t)
	r := chi.NewRouter()
	r.Get("/version", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	s := httptest.NewUnstartedServer(r)
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	// StartTLS would serve httptest's own certificate; the listener serves
	// this one alone.
	s.Listener = tls.NewListener(s.Listener, &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
		e.add("handshake " + cloud)
		return &cert, nil
	}})
	s.Start()
	t.Cleanup(s.Close)
	return &clusterAPI{endpoint: "https://" + s.Listener.Addr().String(), ca: ca}
}

// tamper is fake.Terraform with each root kind's printed output changed
// by its edit, recording every command in events.
type tamper struct {
	inner  *fake.Terraform
	events *events
	mu     sync.Mutex
	edit   map[string]func(map[string]any)
	args   [][]string
	// started, when set, receives the root kind and verb of each command
	// before it starts.
	started chan<- string
}

func (t *tamper) set(kind string, edit func(map[string]any)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.edit == nil {
		t.edit = map[string]func(map[string]any){}
	}
	t.edit[kind] = edit
}

func (t *tamper) Start(s command.Spec) (command.Process, error) {
	kind, verb := "", ""
	if len(s.Args) > 1 && strings.HasPrefix(s.Args[0], "-chdir=") {
		kind, verb = filepath.Base(strings.TrimPrefix(s.Args[0], "-chdir=")), s.Args[1]
	}
	t.mu.Lock()
	t.args = append(t.args, slices.Clone(s.Args))
	edit, started := t.edit[kind], t.started
	t.mu.Unlock()
	if started != nil {
		started <- kind + " " + verb
	}
	t.events.add("terraform " + kind + " " + verb)
	if edit == nil || verb != "output" {
		return t.inner.Start(s) //nolint:wrapcheck // the stand-in's answer
	}
	out := s.Stdout
	var buf bytes.Buffer
	s.Stdout = &buf
	p, err := t.inner.Start(s)
	if err != nil {
		return nil, err //nolint:wrapcheck // the stand-in's answer
	}
	if p.Wait() == nil {
		var value map[string]any
		if json.Unmarshal(buf.Bytes(), &value) == nil && value != nil {
			edit(value)
			raw, _ := json.Marshal(value)
			buf.Reset()
			buf.Write(raw)
		}
	}
	if out != nil {
		_, _ = out.Write(buf.Bytes())
	}
	return p, nil
}

// kubeCall is one kubectl command the recorder answered.
type kubeCall struct {
	args  []string
	stdin []byte
}

// kubeRecorder stands in for kubectl: it records each command and its
// standard input and answers 0, or the code answer returns for the n-th
// apply.
type kubeRecorder struct {
	mu      sync.Mutex
	events  *events
	calls   []kubeCall
	applies int
	answer  func(n int, call kubeCall) int
	getCode int
	// nodes answers the nth node listing; nil lists none.
	nodes    func(n int) string
	nodeGets int
}

func (k *kubeRecorder) Start(s command.Spec) (command.Process, error) {
	var stdin []byte
	if s.Stdin != nil {
		stdin, _ = io.ReadAll(s.Stdin)
	}
	call := kubeCall{args: slices.Clone(s.Args), stdin: stdin}
	k.mu.Lock()
	k.calls = append(k.calls, call)
	code := 0
	verb := ""
	if len(s.Args) > 2 {
		verb = s.Args[2]
	}
	switch verb {
	case "apply":
		k.applies++
		if k.answer != nil {
			code = k.answer(k.applies, call)
		}
	case "get":
		code = k.getCode
		if len(s.Args) > 3 && s.Args[3] == "nodes" {
			k.nodeGets++
			verb, code = "get nodes", 0
			listing := `{"items":[]}`
			if k.nodes != nil {
				listing = k.nodes(k.nodeGets)
			}
			_, _ = io.WriteString(s.Stdout, listing)
		}
	}
	k.mu.Unlock()
	k.events.add("kubectl " + verb)
	p := &process{done: make(chan struct{})}
	if code != 0 {
		p.err = &command.ExitError{Code: code}
	}
	close(p.done)
	return p, nil
}

func (k *kubeRecorder) recorded() []kubeCall {
	k.mu.Lock()
	defer k.mu.Unlock()
	return slices.Clone(k.calls)
}

// revisionRunner answers git rev-parse with workerRevision.
type revisionRunner struct{}

func (revisionRunner) Start(s command.Spec) (command.Process, error) {
	if slices.Contains(s.Args, "rev-parse") && s.Stdout != nil {
		_, _ = fmt.Fprintln(s.Stdout, workerRevision)
	}
	p := &process{done: make(chan struct{})}
	close(p.done)
	return p, nil
}

// attachment is a run of the aws hosting environment's managed cloud
// platform, its deployment hosted, attaching its worker pool clouds on
// the fake Terraform and the fixture roots, each cloud's API served on
// loopback and kubectl recorded.
type attachment struct {
	platform  *Platform
	engine    *stages.Engine
	terraform *fake.Terraform
	tamper    *tamper
	kube      *kubeRecorder
	events    *events
	inputs    map[string]inputs.Cloud
	apis      map[string]*clusterAPI
	hosted    hosted
	release   inputs.Release
	store     runstate.Directory
	owner     string
	directory string
}

// attachmentOption changes one cloud's inputs before they are parsed.
type attachmentOption func(cloud string, v map[string]any)

func newAttachment(t *testing.T, options ...attachmentOption) *attachment {
	t.Helper()
	c, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	env, err := c.Environment("aws")
	if err != nil {
		t.Fatal(err)
	}
	env = fake.Environment(env)
	clouds := env.ManagedCloudPlatform.WorkerPoolClouds
	a := &attachment{
		events: &events{}, inputs: map[string]inputs.Cloud{}, apis: map[string]*clusterAPI{},
		owner: journal.NewOwner(), directory: t.TempDir(), store: runstate.Directory(t.TempDir()),
	}
	stageList := make([]stages.Stage, 0, 1+2*len(clouds))
	stageList = append(stageList, stages.Stage{Role: capabilityprofile.RootHostingDeployment, Root: fake.Root(fake.RootHosting)})
	registry := &provider.Registry{}
	for _, cloud := range clouds {
		stageList = append(stageList,
			stages.Stage{Cloud: cloud, Role: capabilityprofile.RootWorkerCluster, Root: fake.Root(fake.RootCluster)},
			stages.Stage{Cloud: cloud, Role: capabilityprofile.RootWorkerPoolDeployment, Root: fake.Root(fake.RootPoolDeployment)})
		registry.Register(fake.New(cloud, &fake.Cloud{Directory: t.TempDir()}))
	}
	j, err := stages.Create(t.Context(), a.directory, &journal.Deployment{
		Owner: a.owner, HostingEnvironment: "aws", Terraform: "terraform", WorkflowRun: "local",
		ExpiresAt: time.Now().Add(time.Hour).UTC().Truncate(time.Second),
	}, stageList, a.store)
	if err != nil {
		t.Fatal(err)
	}
	a.terraform = &fake.Terraform{Cloud: &fake.Cloud{Directory: t.TempDir()}}
	a.tamper = &tamper{inner: a.terraform, events: a.events}
	a.kube = &kubeRecorder{events: a.events}
	redactor := &evidence.Redactor{}
	a.engine = &stages.Engine{
		Terraform: "terraform", Root: "repository", Directory: a.directory,
		Processes: command.NewProcesses(a.tamper), Journal: j, Store: a.store, Redactor: redactor,
		Progress: evidence.NewProgress(io.Discard, redactor),
		Bounds:   capabilityprofile.Bounds{Parallelism: 3, ProvisionSeconds: 60, PoolCapacity: 4},
	}
	a.platform = &Platform{
		Providers: registry, Kube: a.kube, ClusterReachBound: 2 * time.Second, Poll: 10 * time.Millisecond,
		Environment: func(string) (capabilityprofile.Environment, error) { return env, nil },
		Environ:     func() []string { return []string{"PATH=/bin"} },
	}
	name := ClusterNamePrefix + journal.ShortID(a.owner)
	for _, cloud := range clouds {
		api := newClusterAPI(t, cloud, a.events)
		a.apis[cloud] = api
		pr, _ := registry.Lookup(cloud)
		ids := provider.Identifiers{fake.AccountKey: "fake-" + cloud}
		v := map[string]any{
			"cloud": map[string]string{fake.AccountKey: "fake-" + cloud},
			"cluster": map[string]any{
				"cluster": map[string]any{"mode": "create"}, "cluster_id": pr.ClusterID(ids, name), "name": name,
				"endpoint": api.endpoint, "ca_certificate": api.ca,
			},
			"deployment": map[string]any{
				"cluster":                    map[string]any{"mode": "create"},
				"namespace":                  map[string]any{"name": "iw-workers", "setup_owned": true},
				"management_credentials_ref": map[string]any{"name": "management", "id_key": "id", "secret_key": "secret"},
				"pools": []any{map[string]any{
					"resource_name": "stable", "mode": "Managed", "capacity": 2, "credentials_ref": "stable-credentials",
				}},
			},
			"setup": map[string]any{},
		}
		for _, o := range options {
			o(cloud, v)
		}
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		in, err := inputs.Parse(raw, cloud, false, pr.IdentifierKeys())
		if err != nil {
			t.Fatal(err)
		}
		a.inputs[cloud] = in
	}
	keys := filepath.Join(a.directory, OnboardingDirectory)
	if err := os.Mkdir(keys, 0o700); err != nil {
		t.Fatal(err)
	}
	key, _ := json.Marshal(map[string]string{"id": controllerID, "secret": controllerSecret})
	if err := os.WriteFile(onboard.KeyFile(keys, onboard.WorkerPoolController), key, 0o600); err != nil {
		t.Fatal(err)
	}
	a.hosted = hosted{
		Platform: PlatformOutput{PublicURL: "https://" + inputs.DomainName(a.owner, labZone)},
		Record: onboard.Record{
			Status: onboard.StatusOnboarded, RootSpaceID: "01JR00TSPACE00000000000000", RunSpaceID: runSpaceID,
			Organizations: []onboard.Organization{{Slug: "iwlab-org", ID: "01JORGANIZATION00000000000", Accounts: []onboard.Account{{Slug: "main-account", ID: accountID}}}},
		},
	}
	artifacts, err := repofiles.Read(t, inputsTestdata+"/worker-artifacts.json")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "worker-artifacts.json")
	if err := os.WriteFile(path, artifacts, 0o600); err != nil {
		t.Fatal(err)
	}
	a.release, err = inputs.ReadRelease(t.Context(), acceptancerun.Lab{Commands: revisionRunner{}, Git: "git"}, a.directory, path, serverImage)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// inputsTestdata holds the inputs package's fixtures, relative to the
// repository.
const inputsTestdata = "internal/devtools/lab/managedcloudplatform/inputs/testdata"

func (a *attachment) provision(t *testing.T, cloud string) error {
	t.Helper()
	launcher, err := inputs.Clouds(a.inputs).Launcher(cloud)
	if err != nil {
		t.Fatal(err)
	}
	return a.platform.provision(t.Context(), a.engine, cloud, a.inputs[cloud], launcher, a.hosted, a.release)
}

func (a *attachment) attach(t *testing.T) error {
	t.Helper()
	return a.platform.attachPools(t.Context(), a.engine, a.inputs, a.hosted, a.release)
}

// variables are the variables the stage of cloud and role was applied
// with.
func (a *attachment) variables(t *testing.T, cloud string, role capabilityprofile.RootRole) map[string]json.RawMessage {
	t.Helper()
	st := stages.Stage{Cloud: cloud, Role: role}
	raw, err := repofiles.Read(t, filepath.Join(st.Directory(a.directory), terraform.VariablesFile))
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]json.RawMessage
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func (a *attachment) journal(t *testing.T) (*journal.Deployment, []byte) {
	t.Helper()
	d, err := journal.Read(a.directory)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := repofiles.Read(t, filepath.Join(a.directory, journal.File))
	if err != nil {
		t.Fatal(err)
	}
	return d, raw
}

func (a *attachment) setupRecord(t *testing.T, cloud string) SetupRecord {
	t.Helper()
	d, _ := a.journal(t)
	var s SetupRecord
	if err := json.Unmarshal(d.Clouds[cloud].Setup, &s); err != nil {
		t.Fatalf("the journal's setup %s: %v", d.Clouds[cloud].Setup, err)
	}
	return s
}

// ran counts the Terraform commands of the root kind and verb.
func (a *attachment) ran(kind, verb string) int {
	n := 0
	for _, r := range a.terraform.Ran() {
		if r == kind+" "+verb {
			n++
		}
	}
	return n
}

// secretOf decodes the Secret document named name the recorder applied.
func (a *attachment) secretOf(t *testing.T, name string) map[string][]byte {
	t.Helper()
	for _, c := range a.kube.recorded() {
		var doc struct {
			Kind     string            `json:"kind"`
			Metadata map[string]any    `json:"metadata"`
			Data     map[string][]byte `json:"data"`
		}
		if json.Unmarshal(c.stdin, &doc) == nil && doc.Kind == "Secret" && doc.Metadata["name"] == name {
			return doc.Data
		}
	}
	t.Fatalf("no Secret %s was applied", name)
	return nil
}

func TestUnitProvisionRunsClusterReachSetupThenPoolDeployment(t *testing.T) {
	a := newAttachment(t)
	if err := a.provision(t, "aws"); err != nil {
		t.Fatal(err)
	}
	order := []string{"terraform cluster apply", "handshake aws", "kubectl apply", "terraform pool-deployment apply"}
	for i := 1; i < len(order); i++ {
		if before, after := a.events.index(order[i-1]), a.events.index(order[i]); before < 0 || after < 0 || before > after {
			t.Errorf("%q (%d) does not come before %q (%d)", order[i-1], before, order[i], after)
		}
	}
	kubeconfig := filepath.Join(a.directory, "aws", KubeconfigFile)
	info, err := os.Stat(kubeconfig)
	if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Errorf("the kubeconfig %v, %v", info, err)
	}
	raw, err := repofiles.Read(t, kubeconfig)
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Clusters []struct {
			Cluster struct {
				Server string `json:"server"`
				CA     string `json:"certificate-authority-data"` //nolint:tagliatelle // kubeconfig's key
			} `json:"cluster"`
		} `json:"clusters"`
		Users []struct {
			User struct {
				Exec struct {
					Command string `json:"command"`
				} `json:"exec"`
			} `json:"user"`
		} `json:"users"`
	}
	if err := json.Unmarshal(raw, &config); err != nil || len(config.Clusters) != 1 || len(config.Users) != 1 {
		t.Fatalf("the kubeconfig %s: %v", raw, err)
	}
	if config.Clusters[0].Cluster.Server != a.apis["aws"].endpoint ||
		config.Clusters[0].Cluster.CA != base64.StdEncoding.EncodeToString([]byte(a.apis["aws"].ca)) ||
		config.Users[0].User.Exec.Command != "fake-cloud-token" {
		t.Errorf("the kubeconfig %s", raw)
	}
	for _, c := range a.kube.recorded() {
		if len(c.args) < 2 || c.args[0] != "--kubeconfig" || c.args[1] != kubeconfig {
			t.Errorf("kubectl %v does not name the cluster's kubeconfig", c.args)
		}
	}
	d, _ := a.journal(t)
	aws := d.Clouds["aws"]
	for _, role := range []capabilityprofile.RootRole{capabilityprofile.RootWorkerCluster, capabilityprofile.RootWorkerPoolDeployment} {
		if aws.Stages[string(role)] != stages.StatusApplied {
			t.Errorf("the %s stage is %q", role, aws.Stages[string(role)])
		}
	}
	entries := make([]stages.Entry, 0, len(aws.Inventory))
	for _, raw := range aws.Inventory {
		var entry stages.Entry
		_ = json.Unmarshal(raw, &entry)
		entries = append(entries, entry)
	}
	if len(entries) != 2 || entries[0].Lifecycle != "cluster" || entries[1].Kind != "namespace" {
		t.Errorf("the journal's inventory %s", aws.Inventory)
	}
	var cluster map[string]any
	if err := json.Unmarshal(aws.Cluster, &cluster); err != nil || cluster["endpoint"] != a.apis["aws"].endpoint || cluster["owned"] != true {
		t.Errorf("the journal's cluster %s: %v", aws.Cluster, err)
	}
}

func TestUnitManagedPoolsOfEveryCloudHaveNamesOfTheirOwnInTheOneAccount(t *testing.T) {
	a := newAttachment(t)
	names := map[string]string{}
	for _, cloud := range []string{"aws", "azure", "gcp"} {
		if err := a.provision(t, cloud); err != nil {
			t.Fatal(err)
		}
		var pools []struct {
			ResourceName string `json:"resource_name"` //nolint:tagliatelle // the root's variable
			Account      string `json:"account"`
			Settings     struct {
				WorkerPoolName string `json:"workerPoolName"`
			} `json:"settings"`
		}
		v := a.variables(t, cloud, capabilityprofile.RootWorkerPoolDeployment)
		if err := json.Unmarshal(v["pools"], &pools); err != nil || len(pools) == 0 {
			t.Fatalf("%s pools %s: %v", cloud, v["pools"], err)
		}
		for _, p := range pools {
			name := p.Settings.WorkerPoolName
			if p.Account != accountID || name != cloud+"-"+p.ResourceName {
				t.Errorf("%s pool %s of account %s is named %q, want %s-%s", cloud, p.ResourceName, p.Account, name, cloud, p.ResourceName)
			}
			if other, taken := names[name]; taken {
				t.Errorf("%s and %s both name a pool %q in one account", other, cloud, name)
			}
			names[name] = cloud
		}
	}
}

func TestUnitPoolDeploymentReceivesTheServerEndpointPinsAccountAndSpace(t *testing.T) {
	a := newAttachment(t)
	if err := a.provision(t, "aws"); err != nil {
		t.Fatal(err)
	}
	v := a.variables(t, "aws", capabilityprofile.RootWorkerPoolDeployment)
	var srv map[string]any
	if err := json.Unmarshal(v["server"], &srv); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"endpoint": a.hosted.Platform.PublicURL, "tls": map[string]any{"system_roots": true}}
	if fmt.Sprint(srv) != fmt.Sprint(want) {
		t.Errorf("server %v; want %v", srv, want)
	}
	var pools []map[string]any
	if err := json.Unmarshal(v["pools"], &pools); err != nil || len(pools) != 1 {
		t.Fatalf("pools %s: %v", v["pools"], err)
	}
	if pools[0]["account"] != accountID || pools[0]["space"] != runSpaceID || pools[0]["credentials_ref"] != "stable-credentials" {
		t.Errorf("the Managed pool %v serves another account or space", pools[0])
	}
	var revision string
	if err := json.Unmarshal(v["module_revision"], &revision); err != nil || revision != workerRevision {
		t.Errorf("module_revision %s", v["module_revision"])
	}
	pinned, _ := json.Marshal(a.release.Artifacts())
	var gotArtifacts, wantArtifacts any
	_ = json.Unmarshal(v["artifacts"], &gotArtifacts)
	_ = json.Unmarshal(pinned, &wantArtifacts)
	if fmt.Sprint(gotArtifacts) != fmt.Sprint(wantArtifacts) {
		t.Errorf("artifacts %s; want %s", v["artifacts"], pinned)
	}
	var stage, cloud map[string]any
	if err := json.Unmarshal(v["cluster_stage"], &stage); err != nil || stage["kind"] != "worker-cluster" || stage["ca_certificate"] != a.apis["aws"].ca ||
		stage["endpoint"] != a.apis["aws"].endpoint || len(stage) != len(clusterKeys) {
		t.Errorf("cluster_stage %s: %v", v["cluster_stage"], err)
	}
	if err := json.Unmarshal(v["cloud"], &cloud); err != nil || cloud["provider"] != "aws" || fmt.Sprint(cloud["identifiers"]) != "map[account:fake-aws]" {
		t.Errorf("cloud %s: %v", v["cloud"], err)
	}
	var ref map[string]string
	if err := json.Unmarshal(v["management_credentials_ref"], &ref); err != nil || ref["name"] != "management" {
		t.Errorf("management_credentials_ref %s: %v", v["management_credentials_ref"], err)
	}
	var ownership journal.Ownership
	if err := json.Unmarshal(v["ownership"], &ownership); err != nil || ownership.Owner != a.owner || ownership.HostingEnvironment != "aws" {
		t.Errorf("ownership %s: %v", v["ownership"], err)
	}
}

func TestUnitSetupCreatesTheNamespaceAndSecretsBetweenTheStages(t *testing.T) {
	a := newAttachment(t)
	if err := a.provision(t, "aws"); err != nil {
		t.Fatal(err)
	}
	clusterApplied, poolApplied := a.events.index("terraform cluster apply"), a.events.index("terraform pool-deployment apply")
	var applies []kubeCall
	for _, c := range a.kube.recorded() {
		if slices.Contains(c.args, "apply") {
			applies = append(applies, c)
		}
	}
	if len(applies) != 3 {
		t.Fatalf("kubectl applied %d documents; want the namespace and two Secrets", len(applies))
	}
	for i, list := range a.events.list {
		if strings.HasPrefix(list, "kubectl") && (i < clusterApplied || i > poolApplied) {
			t.Errorf("kubectl ran outside the two stages, at %d of %v", i, a.events.list)
		}
	}
	var ns struct {
		Kind     string `json:"kind"`
		Metadata struct {
			Name   string            `json:"name"`
			Labels map[string]string `json:"labels"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(applies[0].stdin, &ns); err != nil || ns.Kind != "Namespace" || ns.Metadata.Name != "iw-workers" ||
		ns.Metadata.Labels[journal.OwnerLabel] != a.owner || ns.Metadata.Labels[journal.HostingEnvironmentLabel] != "aws" {
		t.Errorf("the namespace %s: %v", applies[0].stdin, err)
	}
	for _, c := range applies {
		if !slices.Contains(c.args, "--server-side") || !slices.Contains(c.args, "--field-manager=infraweave-lab") ||
			c.args[len(c.args)-2] != "-f" || c.args[len(c.args)-1] != "-" {
			t.Errorf("kubectl %v is not a server-side apply from standard input", c.args)
		}
	}
	management := a.secretOf(t, "management")
	if string(management["id"]) != controllerID || string(management["secret"]) != controllerSecret || len(management) != 2 {
		t.Errorf("the management Secret holds %v", management)
	}
	block, _ := pem.Decode(a.secretOf(t, "stable-credentials")["privateKey"])
	if block == nil || block.Type != "PRIVATE KEY" {
		t.Fatalf("the pool Secret's privateKey is not a PKCS#8 PEM block")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if ec, ok := key.(*ecdsa.PrivateKey); err != nil || !ok || ec.Curve != elliptic.P256() {
		t.Errorf("the pool key is %T, %v; want a P-256 key", key, err)
	}
	if got := a.setupRecord(t, "aws"); got.Namespace != "iw-workers" || !got.NamespaceOwned || got.Status != SetupCreated ||
		!slices.Equal(got.Secrets, []string{"management", "stable-credentials"}) {
		t.Errorf("the journal's setup %+v", got)
	}
}

func TestUnitSetupJournalsBeforeItCreates(t *testing.T) {
	a := newAttachment(t)
	var seen []SetupRecord
	a.kube.answer = func(n int, _ kubeCall) int {
		d, err := journal.Read(a.directory)
		if err != nil {
			t.Error(err)
			return 1
		}
		var s SetupRecord
		_ = json.Unmarshal(d.Clouds["aws"].Setup, &s)
		seen = append(seen, s)
		if n == 2 {
			return 1
		}
		return 0
	}
	err := a.provision(t, "aws")
	if !errors.Is(err, ErrWorkers) || !strings.Contains(err.Error(), "kubectl refused to apply Secret management") {
		t.Fatalf("a refused Secret: %v", err)
	}
	if len(seen) != 2 {
		t.Fatalf("kubectl applied %d documents", len(seen))
	}
	for i, s := range seen {
		if s.Status != SetupCreating || !slices.Equal(s.Secrets, []string{"management", "stable-credentials"}) || s.Namespace != "iw-workers" {
			t.Errorf("apply %d saw the setup journalled as %+v", i+1, s)
		}
	}
	if got := a.setupRecord(t, "aws"); got.Status != SetupCreating {
		t.Errorf("a half-made setup is journalled as %+v", got)
	}
	if a.ran(fake.RootPoolDeployment, "apply") != 0 {
		t.Error("the pool deployment applied after a failed setup")
	}
}

func TestUnitSecretsReachKubectlOnStandardInputOnly(t *testing.T) {
	a := newAttachment(t)
	if err := a.attach(t); err != nil {
		t.Fatal(err)
	}
	pools := map[string][]byte{}
	var documents strings.Builder
	for _, c := range a.kube.recorded() {
		args := strings.Join(c.args, " ")
		if strings.Contains(args, "-----BEGIN") || strings.Contains(args, controllerSecret) || strings.Contains(args, "PRIVATE KEY") {
			t.Errorf("kubectl's arguments %q carry key material", args)
		}
		documents.Write(c.stdin)
		var doc struct {
			Kind     string            `json:"kind"`
			Metadata map[string]any    `json:"metadata"`
			Data     map[string][]byte `json:"data"`
		}
		if json.Unmarshal(c.stdin, &doc) == nil && doc.Kind == "Secret" && doc.Metadata["name"] == "stable-credentials" {
			pools[c.args[1]] = doc.Data["privateKey"]
		}
	}
	if !strings.Contains(documents.String(), base64.StdEncoding.EncodeToString([]byte(controllerSecret))) {
		t.Error("the management Secret's value never reached kubectl's standard input")
	}
	if len(pools) != 3 {
		t.Fatalf("%d clouds received a pool key; want 3", len(pools))
	}
	distinct := map[string]bool{}
	for _, key := range pools {
		distinct[string(key)] = true
	}
	if len(distinct) != 3 {
		t.Error("two pools share a generated key")
	}
	for _, args := range a.tamper.args {
		if strings.Contains(strings.Join(args, " "), "-----BEGIN") {
			t.Errorf("terraform's arguments %v carry a PEM block", args)
		}
	}
	_, recorded := a.journal(t)
	mirrored, err := repofiles.Read(t, filepath.Join(string(a.store), filepath.FromSlash(runstate.JournalKey(a.owner))))
	if err != nil {
		t.Fatal(err)
	}
	for where, text := range map[string][]byte{"the journal": recorded, "the mirrored journal": mirrored} {
		if bytes.Contains(text, []byte("-----BEGIN")) || bytes.Contains(text, []byte(controllerSecret)) {
			t.Errorf("%s holds a PEM block or the controller's secret", where)
		}
	}
	// No generated key is written to any file: neither the run directory
	// nor the run-state store holds a private key.
	for _, root := range []string{a.directory, string(a.store)} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			raw, err := repofiles.Read(t, path)
			if err != nil {
				return err
			}
			for _, key := range pools {
				if bytes.Contains(raw, key) || bytes.Contains(raw, []byte("PRIVATE KEY")) {
					t.Errorf("%s holds a private key", path)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestUnitAnUntrustedClusterAPIIsNeverAttached(t *testing.T) {
	_, other := selfSigned(t)
	a := newAttachment(t, func(cloud string, v map[string]any) {
		if cloud == "aws" {
			v["cluster"].(map[string]any)["ca_certificate"] = other
		}
	})
	if err := a.platform.reach(t.Context(), a.apis["azure"].endpoint, a.apis["azure"].ca); err != nil {
		t.Errorf("the API its own CA verifies: %v", err)
	}
	err := a.provision(t, "aws")
	if !errors.Is(err, ErrUntrustedCluster) || !strings.Contains(err.Error(), "does not verify") {
		t.Fatalf("an API under another CA: %v", err)
	}
	if a.events.index("handshake aws") < 0 {
		t.Error("no handshake was attempted")
	}
	if calls := a.kube.recorded(); len(calls) != 0 || a.ran(fake.RootPoolDeployment, "apply") != 0 {
		t.Errorf("an untrusted cluster was attached: kubectl %v", calls)
	}
	if _, err := os.Stat(filepath.Join(a.directory, "aws", KubeconfigFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an untrusted cluster's kubeconfig was written: %v", err)
	}
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := "https://" + listener.Addr().String()
	_ = listener.Close()
	a.platform.ClusterReachBound = 100 * time.Millisecond
	if err := a.platform.reach(t.Context(), closed, a.apis["aws"].ca); !errors.Is(err, ErrUntrustedCluster) || !strings.Contains(err.Error(), "within") {
		t.Errorf("an API that never answers: %v", err)
	}
	if err := a.platform.reach(t.Context(), a.apis["aws"].endpoint, "not a certificate"); !errors.Is(err, ErrUntrustedCluster) {
		t.Errorf("a CA that is no certificate: %v", err)
	}
}

func TestUnitAClusterOutputOfAnotherOwnerIsRefused(t *testing.T) {
	a := newAttachment(t)
	a.tamper.set(fake.RootCluster, func(out map[string]any) { out["owner"] = "iw-lab-another-owner" })
	err := a.provision(t, "aws")
	if !errors.Is(err, ErrWorkers) || !strings.Contains(err.Error(), "another owner") {
		t.Fatalf("a cluster output of another owner: %v", err)
	}
	if a.events.index("handshake aws") >= 0 || len(a.kube.recorded()) != 0 || a.ran(fake.RootPoolDeployment, "apply") != 0 {
		t.Error("a cluster of another owner was reached or attached")
	}
	if d, _ := a.journal(t); len(d.Clouds["aws"].Inventory) != 0 {
		t.Errorf("another owner's cluster inventory was journalled: %s", d.Clouds["aws"].Inventory)
	}
}

func TestUnitAHostingOutputMismatchFailsBeforeAnyTest(t *testing.T) {
	section := func(out map[string]any, key string) map[string]any { return out[key].(map[string]any) }
	for name, c := range map[string]struct {
		edit    func(map[string]any)
		problem string
	}{
		"owner":         {func(out map[string]any) { out["owner"] = "iw-lab-another-owner" }, "ownership differs"},
		"cluster ID":    {func(out map[string]any) { section(out, "cluster")["id"] = "accounts/fake-aws/clusters/another" }, "a cluster other than the cluster stage's"},
		"pool capacity": {func(out map[string]any) { out["pools"].([]any)[0].(map[string]any)["capacity"] = 3 }, "differs from the requested mode or capacity"},
		"artifact digest": {func(out map[string]any) {
			section(out, "artifacts")["controller_image"] = "ghcr.io/weaveplatform/fixture@sha256:" + strings.Repeat("e", 64)
		}, "artifacts differ"},
	} {
		t.Run(name, func(t *testing.T) {
			a := newAttachment(t)
			a.tamper.set(fake.RootPoolDeployment, c.edit)
			err := a.attach(t)
			if !errors.Is(err, ErrWorkers) {
				t.Fatalf("a hosting output whose %s differs: %v", name, err)
			}
			d, _ := a.journal(t)
			for _, cloud := range []string{"aws", "azure", "gcp"} {
				if !strings.Contains(err.Error(), cloud+": ") || !strings.Contains(err.Error(), c.problem) {
					t.Errorf("the error names no %s problem %q: %v", cloud, c.problem, err)
				}
				if len(d.Clouds[cloud].Inventory) != 1 {
					t.Errorf("%s's mismatched hosting inventory was journalled: %s", cloud, d.Clouds[cloud].Inventory)
				}
			}
		})
	}
}

func TestUnitClusterNameDerivesFromTheOwnerInCreateMode(t *testing.T) {
	a := newAttachment(t)
	if err := a.provision(t, "aws"); err != nil {
		t.Fatal(err)
	}
	want := "iw-workers-" + journal.ShortID(a.owner)
	for _, role := range []capabilityprofile.RootRole{capabilityprofile.RootWorkerCluster, capabilityprofile.RootWorkerPoolDeployment} {
		var cluster map[string]string
		if err := json.Unmarshal(a.variables(t, "aws", role)["cluster"], &cluster); err != nil || cluster["name"] != want || cluster["mode"] != "create" {
			t.Errorf("the %s stage's cluster %v: %v; want the name %s", role, cluster, err, want)
		}
	}
	d, _ := a.journal(t)
	var cluster map[string]any
	if err := json.Unmarshal(d.Clouds["aws"].Cluster, &cluster); err != nil || cluster["name"] != want ||
		cluster["id"] != "accounts/fake-aws/clusters/"+want {
		t.Errorf("the journal's cluster %s: %v", d.Clouds["aws"].Cluster, err)
	}
}

func TestUnitAttachPoolsRunsAtMostParallelismCloudsAtOnce(t *testing.T) {
	a := newAttachment(t)
	a.engine.Bounds.Parallelism = 2
	clusterApplies := make(chan string, 64)
	commands := make(chan string, 64)
	go func() {
		for c := range commands {
			if c == fake.RootCluster+" apply" {
				clusterApplies <- c
			}
		}
	}()
	a.tamper.started = commands
	release := a.terraform.BlockApply(fake.RootCluster)
	done := make(chan error, 1)
	go func() { done <- a.attach(t) }()
	<-clusterApplies
	<-clusterApplies
	// Both slots are held by blocked applies, so a third cloud that starts
	// shows within this wait.
	select {
	case <-clusterApplies:
		t.Error("a third cloud applied its cluster while two held the parallelism of 2")
	case <-time.After(200 * time.Millisecond):
	}
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	close(commands)
	if n := a.ran(fake.RootPoolDeployment, "apply"); n != 3 {
		t.Errorf("%d clouds attached their pools; want 3", n)
	}
}

func TestUnitOneCloudsFailureDoesNotStopTheOthersProvisioning(t *testing.T) {
	_, other := selfSigned(t)
	a := newAttachment(t, func(cloud string, v map[string]any) {
		if cloud == "azure" {
			v["cluster"].(map[string]any)["ca_certificate"] = other
		}
	})
	a.engine.Bounds.Parallelism = 1
	err := a.attach(t)
	if !errors.Is(err, ErrUntrustedCluster) || !strings.Contains(err.Error(), "azure: ") || strings.Contains(err.Error(), "aws: ") || strings.Contains(err.Error(), "gcp: ") {
		t.Fatalf("one untrusted cloud: %v", err)
	}
	d, _ := a.journal(t)
	pool := string(capabilityprofile.RootWorkerPoolDeployment)
	for cloud, want := range map[string]string{"aws": stages.StatusApplied, "azure": stages.StatusPending, "gcp": stages.StatusApplied} {
		if got := d.Clouds[cloud].Stages[pool]; got != want {
			t.Errorf("%s's pool deployment is %q; want %q", cloud, got, want)
		}
	}
}

func TestUnitSetupVerifiesADelegatedNamespace(t *testing.T) {
	a := newAttachment(t, func(_ string, v map[string]any) {
		v["deployment"].(map[string]any)["namespace"] = map[string]any{"name": "iw-workers", "setup_owned": false}
	})
	if err := a.provision(t, "aws"); err != nil {
		t.Fatal(err)
	}
	calls := a.kube.recorded()
	if len(calls) == 0 || !slices.Equal(calls[0].args[2:], []string{"get", "namespace", "iw-workers", "-o", "name"}) {
		t.Fatalf("kubectl %v", calls)
	}
	for _, c := range calls {
		if bytes.Contains(c.stdin, []byte(`"Namespace"`)) {
			t.Error("setup applied a delegated namespace")
		}
	}
	if got := a.setupRecord(t, "aws"); got.NamespaceOwned || got.Status != SetupCreated {
		t.Errorf("the journal's setup %+v", got)
	}
	a.kube.getCode = 1
	if err := a.provision(t, "gcp"); !errors.Is(err, ErrWorkers) || !strings.Contains(err.Error(), "delegated namespace iw-workers is not readable") {
		t.Errorf("an unreadable delegated namespace: %v", err)
	}
}

func TestUnitSetupMakesExistingPoolSecretsFromTheirPrivateFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "public.json")
	creds, _ := json.Marshal(map[string]string{"token": "iwp_t0ken", "privateKey": "pool-key"})
	if err := os.WriteFile(path, creds, 0o600); err != nil {
		t.Fatal(err)
	}
	a := newAttachment(t, func(_ string, v map[string]any) {
		d := v["deployment"].(map[string]any)
		d["pools"] = append(d["pools"].([]any), map[string]any{
			"resource_name": "public", "mode": "Existing", "pool_id": "01JP00K0000000000000000000", "capacity": 1, "credentials_ref": "public-credentials",
		})
		v["setup"] = map[string]any{"pool_credentials": map[string]string{"public": path}}
	})
	err := a.provision(t, "aws")
	if runtime.GOOS == "windows" {
		// Windows reports no owner-only mode, so every private file is
		// refused there.
		if !errors.Is(err, ErrWorkers) {
			t.Errorf("Windows read a pool's credentials: %v", err)
		}
		return
	}
	// The fixture root reports every pool as Managed, so the hosting
	// output differs from the Existing pool requested after setup ran.
	if !errors.Is(err, ErrWorkers) || !strings.Contains(err.Error(), "pool public differs from the requested mode") {
		t.Fatalf("provision: %v", err)
	}
	if got := a.secretOf(t, "public-credentials"); string(got["token"]) != "iwp_t0ken" || string(got["privateKey"]) != "pool-key" || len(got) != 2 {
		t.Errorf("the Existing pool's Secret holds %v", got)
	}
	if got := a.setupRecord(t, "aws"); !slices.Equal(got.Secrets, []string{"management", "stable-credentials", "public-credentials"}) || got.Status != SetupCreated {
		t.Errorf("the journal's setup %+v", got)
	}
	extra, _ := json.Marshal(map[string]string{"token": "iwp_t0ken", "privateKey": "pool-key", "other": "x"})
	if err := os.WriteFile(path, extra, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.provision(t, "gcp"); !errors.Is(err, ErrWorkers) || !strings.Contains(err.Error(), "exactly token and privateKey") {
		t.Errorf("credentials with another key: %v", err)
	}
}

func TestUnitProvisionJournalsTheHostingTheManifestNames(t *testing.T) {
	a := newAttachment(t)
	if err := a.provision(t, "aws"); err != nil {
		t.Fatal(err)
	}
	d, _ := a.journal(t)
	var got HostingRecord
	if err := json.Unmarshal(d.Clouds["aws"].Hosting, &got); err != nil {
		t.Fatalf("the journal's hosting %s: %v", d.Clouds["aws"].Hosting, err)
	}
	if got.Namespace != "iw-workers" || got.NamespaceUID == "" || !slices.Equal(got.Pools, []string{"stable"}) {
		t.Errorf("hosting %+v", got)
	}
	if d.Clouds["azure"].Hosting != nil {
		t.Error("a cloud that was not attached has a hosting record")
	}
}

// poolNodes is a fake cloud whose worker cluster stage can apply with a
// node pool that has no node yet, as GKE's autoscaled pools do.
type poolNodes struct{ *fake.Provider }

func (poolNodes) PoolNodeSelector(map[string]json.RawMessage) (string, error) {
	return "pool=workers", nil
}

// withPoolNodes makes aws a cloud whose node pool can stand empty.
func withPoolNodes(t *testing.T, a *attachment) {
	t.Helper()
	pr, err := a.platform.Providers.Lookup("aws")
	if err != nil {
		t.Fatal(err)
	}
	a.platform.Providers.Register(poolNodes{pr.(*fake.Provider)})
	a.platform.PoolNodePoll = time.Millisecond
}

const readyPoolNode = `{"items":[{"metadata":{"name":"node-a"},"status":{"conditions":[{"type":"Ready","status":"True"}]}}]}`

func TestUnitAPoolDeploymentWaitsForAReadyPoolNode(t *testing.T) {
	a := newAttachment(t)
	withPoolNodes(t, a)
	a.kube.nodes = func(n int) string {
		if n < 3 {
			return `{"items":[]}`
		}
		return readyPoolNode
	}
	if err := a.provision(t, "aws"); err != nil {
		t.Fatal(err)
	}
	order := []string{"kubectl apply", "kubectl get nodes", "terraform pool-deployment apply"}
	for i := 1; i < len(order); i++ {
		if before, after := a.events.index(order[i-1]), a.events.index(order[i]); before < 0 || after < 0 || before > after {
			t.Errorf("%q (%d) does not come before %q (%d)", order[i-1], before, order[i], after)
		}
	}
	if a.kube.nodeGets != 3 {
		t.Errorf("the nodes were listed %d times, want until the third listing's Ready node", a.kube.nodeGets)
	}
	for _, c := range a.kube.recorded() {
		if slices.Contains(c.args, "nodes") && !slices.Equal(c.args[2:], []string{"get", "nodes", "-l", "pool=workers", "-o", "json"}) {
			t.Errorf("kubectl %q, want the pool's selector", c.args[2:])
		}
	}
}

func TestUnitAPoolWithoutAReadyNodeFailsBeforeThePoolDeployment(t *testing.T) {
	a := newAttachment(t)
	withPoolNodes(t, a)
	a.platform.PoolNodeBound = 20 * time.Millisecond
	err := a.provision(t, "aws")
	if !errors.Is(err, ErrWorkers) || !errors.Is(err, kube.ErrNoReadyNode) ||
		!strings.Contains(err.Error(), "aws has no Ready node labelled pool=workers within") {
		t.Fatalf("provision = %v, want ErrWorkers naming the pool without a Ready node", err)
	}
	if a.events.index("terraform pool-deployment apply") >= 0 {
		t.Error("the pool deployment was applied to a pool without a Ready node")
	}
}

func TestUnitACloudWhosePoolsStartWithNodesNeverListsThem(t *testing.T) {
	a := newAttachment(t)
	if err := a.provision(t, "aws"); err != nil {
		t.Fatal(err)
	}
	if a.kube.nodeGets != 0 {
		t.Errorf("the nodes were listed %d times on a cloud that is no PoolNodeWaiter", a.kube.nodeGets)
	}
}

// An optional identifier, such as the hosting cloud's DNS zone, is the
// hosting deployment's alone: the worker roots declare only the required
// ones, and Terraform would drop the rest from the hosting output's cloud.
func TestUnitTheWorkerRootsReceiveTheRequiredIdentifiersOnly(t *testing.T) {
	a := newAttachment(t, func(cloud string, v map[string]any) {
		v["cloud"] = map[string]string{fake.AccountKey: "fake-" + cloud, fake.LocationKey: "north-2"}
	})
	if err := a.provision(t, "aws"); err != nil {
		t.Fatal(err)
	}
	for _, role := range []capabilityprofile.RootRole{capabilityprofile.RootWorkerCluster, capabilityprofile.RootWorkerPoolDeployment} {
		var cv cloudVariable
		if err := json.Unmarshal(a.variables(t, "aws", role)["cloud"], &cv); err != nil {
			t.Fatal(err)
		}
		if want := map[string]string{fake.AccountKey: "fake-aws"}; !maps.Equal(cv.Identifiers, want) {
			t.Errorf("the %s stage's cloud identifiers = %v, want %v", role, cv.Identifiers, want)
		}
	}
}
