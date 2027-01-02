package harness

import (
	"context"
	"crypto"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/weaveplatform/infraweave/internal/platform/crypt/kek"
	"github.com/weaveplatform/infraweave/pkg/sdk"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// ErrStep is the failure of a step whose check does not hold, which each
// step wraps with what it found.
var ErrStep = errors.New("step failed")

// World is one scenario's state, shared by its step groups.
type World struct {
	Suite *Suite
	Name  string
	Tags  []string
	Dir   string
	// CoverDir is the GOCOVERDIR of every process the scenario starts: its
	// feature's on a recorded run, and otherwise the suite's.
	CoverDir string
	// Servers are the scenario's infraweave processes, each a replica on
	// the scenario's database, in the order they started.
	Servers []*Server
	db      *deps.Database
	// OwnPG is the scenario's own PostgreSQL container, when it has one.
	OwnPG *deps.OwnPostgres
	// API and Admin call the first server's two listeners through pkg/sdk;
	// APIs call each server's API listener, in the order of Servers.
	API, Admin *sdk.Client
	APIs       []*sdk.Client
	// APITokens are the API tokens APIs hold, for a request no client sends.
	APITokens []string
	// Sent holds every answer of the scenario, the last one last.
	Sent []Response
	// Tokens are the scenario's named API tokens, and IDs the names a
	// request's {name} resolves to: IDs, clone URLs and kept commits.
	Tokens, IDs map[string]string
	// Keys are the private keys of the scenario's certificate signing
	// requests, by the name each request is kept as: the pool keys its
	// workers register and open run specifications with.
	Keys map[string]crypto.Signer
	// Answers are the bodies of the answers to SendAs, by the request's
	// method and path.
	Answers map[string][][]byte
	// Jar is the scenario's browser.
	Jar *Jar
	// Vault is the Vault KEK the data keys are wrapped by after a rewrap;
	// nil while they are under the local KEK.
	Vault *kek.VaultConfig
	// Settings are the top-level sections every server of the scenario
	// starts with over ServerConfig's, by their key, such as secrets for
	// the KEK, auth, features, vendors, queue, worker and run.
	Settings map[string]map[string]any
	// Fakes are the stand-ins for the services the scenario's servers
	// reach, which the scenario's tags start, in the order their
	// certificates join vcs.ca_file.
	Fakes []Fake
	// Relay is the relay the scenario's launchers, and the runs they
	// start, reach the servers through, once a launcher starts; nil
	// before. The state steps hold and read the backend calls of a run a
	// launcher executes through it.
	Relay *Relay
	// Signed is the client a step reaches a URL a server signed with, when
	// the scenario's servers sign URLs only another network reaches; nil
	// is SignedClient's default.
	Signed *http.Client
	// Bucket is an @objectstore scenario's bucket in the shared RustFS,
	// which every server of the scenario keeps its objects in.
	Bucket string
	// storePort is an @objectstore scenario's port of the object store on
	// the host's loopback, which the URLs its servers sign name: its
	// storeRelay's under stress.
	storePort  string
	storeRelay *StoreRelay
	// relayStore asks for the store relay whatever the suite's stress, so a
	// step can stop and start the store as the servers reach it.
	relayStore bool
	// HostPorts are further ports on the host's loopback that the
	// scenario's run containers reach, such as the cloud token service
	// fakes' a run exchanges its OIDC federation token at; a step adds
	// them before the scenario's first launcher starts.
	HostPorts []string
	// env is what every process mode of the scenario runs with beyond
	// the test binary's environment: the object store's keys and what
	// Setenv adds.
	env []string
	// launcherEnv is what the scenario's launchers and worker controllers
	// run with beyond that: the AWS identity and STS endpoint a worker
	// assumes cloud roles with, which SetLauncherEnv adds.
	launcherEnv []string
	// client is how the scenario reaches a deployed server, recording what
	// it creates there; nil on the process target, whose servers listen on
	// loopback HTTP.
	client *http.Client
	// homeToken is the home key's token that API holds on a deployed
	// server.
	homeToken string
	// createdMu guards createdPaths, what the scenario created on a
	// deployed server, oldest first.
	createdMu    sync.Mutex
	createdPaths []createdResource
	// afterCleanup are the functions AfterCleanup holds, in the order it
	// was given them.
	afterCleanup []func()
}

// createdResource is the API path of a member a scenario created, and the
// bearer token the request that created it carried.
type createdResource struct {
	path, token string
}

// target is what the scenario's servers and tenants come from.
func (w *World) target() Target {
	if w.Suite == nil || w.Suite.target == nil {
		return Process
	}
	return w.Suite.target
}

// Deployed reports whether the scenario reaches a server the run did not
// start.
func (w *World) Deployed() bool { return w.target().Name() == capabilityprofile.TargetDeployed }

// Tenant is the named tenant, home, member, sibling or stranger, ready for
// its key to be exchanged on the scenario's servers: seeded in the
// scenario's database on the process target, onboarded on a deployed one.
func (w *World) Tenant(ctx context.Context, name string) (Tenant, error) {
	return w.target().tenant(ctx, w, name)
}

// Origin is the public URL a browser's page of the scenario's servers is
// served from.
func (w *World) Origin() string {
	if d, ok := w.target().(*Deployed); ok {
		return d.URL
	}
	return PublicURL
}

// processOnly is ErrProcessOnly naming what, on a deployed target.
func (w *World) processOnly(what string) error {
	if w.Deployed() {
		return fmt.Errorf("%w: %s", ErrProcessOnly, what)
	}
	return nil
}

// AfterCleanup has f run once the target has deleted what the scenario
// created, so that a name the scenario holds alone stays held while the
// target's deletes still address it.
func (w *World) AfterCleanup(f func()) { w.afterCleanup = append(w.afterCleanup, f) }

func (w *World) create(path, token string) {
	w.createdMu.Lock()
	defer w.createdMu.Unlock()
	w.createdPaths = append(w.createdPaths, createdResource{path: path, token: token})
}

func (w *World) created() []createdResource {
	w.createdMu.Lock()
	defer w.createdMu.Unlock()
	return slices.Clone(w.createdPaths)
}

// Ports are the ports on the host's loopback that the scenario's
// containers reach, which Launchers.Network forwards: the relay's, and an
// @objectstore scenario's object store's, which a runner uploads its log
// to through the URLs a server signs, and HostPorts.
func (w *World) Ports(relay string) []string {
	out := []string{relay}
	if w.storePort != "" {
		out = append(out, w.storePort)
	}
	return append(out, w.HostPorts...)
}

var nonWord = regexp.MustCompile(`[^a-z0-9]+`)

// Slug names a scenario's evidence directory.
func Slug(name string) string {
	return strings.Trim(nonWord.ReplaceAllString(strings.ToLower(name), "-"), "-")
}

// evidence writes what a failed scenario leaves for its reader to
// out/<scenario>/: each server's output and configuration, the first's at
// the top and each later one's in server-<n>/, for a scenario that
// took a database, a dump of it, and under stress, the store relay's
// calls.
//
// ref: decision 0016
func (w *World) evidence(ctx context.Context) error {
	dir := filepath.Join(w.Suite.Out, Slug(w.Name))
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("evidence: %w", err)
	}
	var err error
	for i, srv := range w.Servers {
		d := dir
		if i > 0 {
			d = filepath.Join(dir, fmt.Sprintf("server-%d", i+1))
			err = errors.Join(err, os.MkdirAll(d, 0o750))
		}
		err = errors.Join(err, srv.Evidence(d))
	}
	if w.db != nil {
		dump, dumpErr := w.db.Dump(ctx)
		err = errors.Join(
			err,
			dumpErr,
			os.WriteFile(filepath.Join(dir, "pg_dump.sql"), []byte(dump), 0o600),
		)
	}
	if w.storeRelay != nil {
		calls, jsonErr := json.MarshalIndent(w.storeRelay.Calls(), "", "  ")
		err = errors.Join(err, jsonErr,
			os.WriteFile(filepath.Join(dir, "store-calls.json"), calls, 0o600))
	}
	fmt.Printf("acceptance: evidence of %q is in %s\n", w.Name, dir)
	return err
}

// Database returns the scenario's own database, creating it on first use.
func (w *World) Database(ctx context.Context) (*deps.Database, error) {
	if err := w.processOnly("the scenario's database"); err != nil {
		return nil, err
	}
	if w.db != nil {
		return w.db, nil
	}
	db, err := w.Suite.Deps.Postgres(ctx)
	if err != nil {
		return nil, err
	}
	w.db = db
	return db, nil
}

// Querier is the scenario's database: its own PostgreSQL's when it has
// one, else its database in the shared container.
func (w *World) Querier(ctx context.Context) (Querier, error) {
	if err := w.processOnly("the scenario's database"); err != nil {
		return nil, err
	}
	if w.OwnPG != nil {
		return w.OwnPG, nil
	}
	return w.Database(ctx)
}

// TakenQuerier is the scenario's database when it took one, its own
// PostgreSQL's or its database in the shared container, and nil otherwise,
// so failure evidence reads the database its servers used without creating
// one.
func (w *World) TakenQuerier() Querier {
	switch {
	case w.OwnPG != nil:
		return w.OwnPG
	case w.db != nil:
		return w.db
	default:
		return nil
	}
}

// SignedClient is the client a step reaches a URL a server signed with.
func (w *World) SignedClient() *http.Client {
	if w.Signed != nil {
		return w.Signed
	}
	return signed
}

var signed = &http.Client{Timeout: 30 * time.Second}

// RelayStore asks that the servers of the scenario reach the object store
// through the scenario's own relay, which StoreRelay returns once a server
// has started, whatever the suite's stress; it holds before the first
// server starts.
func (w *World) RelayStore() { w.relayStore = true }

// StoreRelay is the relay the scenario's servers reach the object store
// through, nil until a server has started with one.
func (w *World) StoreRelay() *StoreRelay { return w.storeRelay }

// Objects is the scenario's object storage root, which all its servers
// share.
func (w *World) Objects() string { return filepath.Join(w.Dir, "objects") }

// errNeedsPostgres is returned when a scenario without @postgres starts a
// server, which needs the scenario's database.
var errNeedsPostgres = errors.New("a scenario that starts infraweave needs @postgres")

// StartServer gives the scenario one more server from its target: on the
// process target, one more infraweave all on the scenario's database, with
// settings over ServerConfig's server settings; on a deployed target, the
// deployed server again.
func (w *World) StartServer(ctx context.Context, settings map[string]any) (*Server, error) {
	return w.target().server(ctx, w, settings)
}

// StartMode runs one more infraweave mode, such as scheduler, as StartServer
// runs infraweave all.
func (w *World) StartMode(ctx context.Context, mode string) (*Server, error) {
	return w.startProcess(ctx, mode, nil)
}

// startProcess runs one more infraweave mode on the scenario's database,
// with settings over ServerConfig's server settings.
func (w *World) startProcess(ctx context.Context, mode string, settings map[string]any) (*Server, error) {
	if !slices.Contains(w.Tags, "@postgres") {
		return nil, errNeedsPostgres
	}
	dsn, err := w.dsn(ctx)
	if err != nil {
		return nil, err
	}
	config, err := ServerConfig(dsn, w.Objects(), settings)
	if err != nil {
		return nil, err
	}
	for _, key := range slices.Sorted(maps.Keys(w.Settings)) {
		if config, err = withSection(config, key, w.Settings[key]); err != nil {
			return nil, err
		}
	}
	if config, err = w.vcs(ctx, config); err != nil {
		return nil, err
	}
	if config, err = w.objectStore(ctx, config); err != nil {
		return nil, err
	}
	return w.Launch(ctx, mode, config)
}

// dsn is the address of the scenario's database: its own PostgreSQL's when it
// has one.
func (w *World) dsn(ctx context.Context) (string, error) {
	if w.OwnPG != nil {
		return w.OwnPG.DSN, nil
	}
	db, err := w.Database(ctx)
	if err != nil {
		return "", err
	}
	return db.DSN, nil
}

// objectStore is config with, for an @objectstore scenario, the s3 driver
// on the scenario's Bucket, which it creates on first use, and the
// store's keys in the environment its servers start with, where the
// driver reads them; under a stress of the store, or when a step asked for
// one with RelayStore, the driver's endpoint is the scenario's store relay,
// which it starts on first use. Every
// other scenario keeps the fs driver under Objects.
//
// ref: decision 0016
func (w *World) objectStore(ctx context.Context, config []byte) ([]byte, error) {
	if !slices.Contains(w.Tags, "@objectstore") {
		return config, nil
	}
	store, err := w.Suite.Deps.ObjectStore(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // names @objectstore
	}
	endpoint := store.Endpoint
	if w.Suite.Stress.store() || w.relayStore {
		if w.storeRelay == nil {
			if w.storeRelay, err = StartStoreRelay(ctx, endpoint, w.Suite.Stress); err != nil {
				return nil, err
			}
		}
		endpoint = w.storeRelay.URL
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, fmt.Errorf("the object store's endpoint: %w", err)
	}
	w.storePort = u.Port()
	if w.Bucket == "" {
		name := "scenario-" + strconv.FormatInt(w.Suite.Deps.Serial(), 10)
		if err := store.Bucket(ctx, name); err != nil {
			return nil, err //nolint:wrapcheck // names @objectstore
		}
		w.Bucket = name
	}
	// Only the variables set here are replaced: a scenario's other AWS_
	// settings, such as the region and blanked configuration files of a
	// fake AWS STS, hold for the same processes.
	w.env = append(slices.DeleteFunc(w.env, func(kv string) bool {
		return strings.HasPrefix(kv, "AWS_ACCESS_KEY_ID=") || strings.HasPrefix(kv, "AWS_SECRET_ACCESS_KEY=") ||
			strings.HasPrefix(kv, "AWS_SESSION_TOKEN=") || strings.HasPrefix(kv, "AWS_EC2_METADATA_DISABLED=")
	}), "AWS_ACCESS_KEY_ID="+store.AccessKey, "AWS_SECRET_ACCESS_KEY="+store.SecretKey,
		"AWS_EC2_METADATA_DISABLED=true")
	return withSection(config, "objectstore", map[string]any{
		"driver": "s3",
		"s3": map[string]any{
			"bucket": w.Bucket, "endpoint": endpoint, "region": deps.ObjectStoreRegion,
			"path_style": true,
		},
	})
}

// Fake is a stand-in for a service the scenario's servers reach, which
// the scenario's tags start. VCS starts it on first use when the tags
// name it and returns the vcs settings and the certificates every server
// of the scenario needs, none when it is not running; Stop stops it.
type Fake interface {
	VCS(ctx context.Context, w *World) (map[string]any, []byte, error)
	Stop()
}

// vcs is config with the vcs settings the scenario's fakes give, under one
// vcs.ca_file holding every certificate they trust.
func (w *World) vcs(ctx context.Context, config []byte) ([]byte, error) {
	vcs := map[string]any{}
	maps.Copy(vcs, w.Settings["vcs"])
	var cas []byte
	for _, f := range w.Fakes {
		settings, ca, err := f.VCS(ctx, w)
		if err != nil {
			return nil, err
		}
		maps.Copy(vcs, settings)
		cas = append(cas, ca...)
	}
	if len(vcs) == 0 && len(cas) == 0 {
		return config, nil
	}
	if len(cas) > 0 {
		file := filepath.Join(w.Dir, caFile)
		if err := os.WriteFile(file, cas, 0o600); err != nil {
			return nil, fmt.Errorf("vcs CA: %w", err)
		}
		vcs["ca_file"] = file
	}
	return withSection(config, "vcs", vcs)
}

// caFile holds every certificate the scenario's fakes give, in w.Dir.
const caFile = "vcs-ca.pem"

// CAFile is the file vcs.ca_file names, holding every certificate the
// scenario's fakes give, for a launcher to trust as well; empty when they
// give none or no server has started.
func (w *World) CAFile() string {
	f := filepath.Join(w.Dir, caFile)
	if _, err := os.Stat(f); err != nil {
		return ""
	}
	return f
}

// KEK is the secrets.kek settings the scenario's servers and commands
// run with; nil is the local KEK.
func (w *World) KEK() map[string]any {
	k, _ := w.Settings["secrets"]["kek"].(map[string]any)
	return k
}

// SetKEK makes kek the secrets.kek settings of the servers the scenario
// starts from now on and of its commands.
func (w *World) SetKEK(kek map[string]any) { w.Settings["secrets"] = SecretsWith(kek) }

// Setenv sets key to value in the environment of the process modes the
// scenario starts from now on, where a setting's variable overrides its
// file.
func (w *World) Setenv(key, value string) {
	w.env = append(slices.DeleteFunc(w.env, func(kv string) bool {
		return strings.HasPrefix(kv, key+"=")
	}), key+"="+value)
}

// Environment returns a copy of this scenario's process overrides.
func (w *World) Environment() []string { return slices.Clone(w.env) }

// SetLauncherEnv sets key to value in the environment of the launchers and
// worker controllers the scenario starts from now on, after Setenv's.
func (w *World) SetLauncherEnv(key, value string) {
	w.launcherEnv = append(slices.DeleteFunc(w.launcherEnv, func(kv string) bool {
		return strings.HasPrefix(kv, key+"=")
	}), key+"="+value)
}

// LauncherEnvironment returns a copy of what SetLauncherEnv set.
func (w *World) LauncherEnvironment() []string { return slices.Clone(w.launcherEnv) }

// Launch runs one more infraweave process mode with config and gives the
// scenario SDK clients for its listeners.
func (w *World) Launch(ctx context.Context, mode string, config []byte) (*Server, error) {
	if err := w.processOnly("infraweave " + mode + " of the scenario's own configuration"); err != nil {
		return nil, err
	}
	bin, err := Binary(ctx)
	if err != nil {
		return nil, err
	}
	dir := w.Dir
	if len(w.Servers) > 0 {
		dir = filepath.Join(w.Dir, fmt.Sprintf("server-%d", len(w.Servers)+1))
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return nil, fmt.Errorf("server dir: %w", err)
		}
	}
	srv, err := start(ctx, bin, dir, w.CoverDir, mode, config, w.env)
	if err != nil {
		return nil, err
	}
	w.Servers = append(w.Servers, srv)
	if len(w.Servers) == 1 {
		if w.Admin, err = sdk.New("http://"+srv.Admin, sdk.WithRetry(sdk.NoRetry)); err != nil {
			return nil, fmt.Errorf("sdk: %w", err)
		}
	}
	if srv.API == "" {
		return srv, nil
	}
	// Every route but a few needs a credential, so the scenario's clients
	// hold a token of the accountAdmin tenant's key.
	// ref: decision 0006
	db, err := w.Querier(ctx)
	if err != nil {
		return nil, err
	}
	api, tok, err := Authenticated(ctx, db, "http://"+srv.API, AccountAdmin)
	if err != nil {
		return nil, fmt.Errorf("API client: %w", err)
	}
	w.APIs, w.APITokens = append(w.APIs, api), append(w.APITokens, tok)
	if len(w.Servers) == 1 {
		w.API = api
	}
	return srv, nil
}
