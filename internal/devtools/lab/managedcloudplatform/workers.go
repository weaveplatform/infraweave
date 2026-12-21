package managedcloudplatform

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/inputs"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/stages"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// KubeconfigFile, in a worker pool cloud's directory of the run
// directory, is the kubeconfig of its worker cluster, readable by its
// owner alone.
const KubeconfigFile = "kubeconfig.json"

// ClusterReachBound bounds the wait for a verified TLS handshake with a
// worker cluster's API.
const ClusterReachBound = 60 * time.Second

// PoolNodeBound bounds the wait for a Ready node of a node pool that can
// stand empty once its cluster stage applies. A live gcp run's first node
// was Ready about 70 seconds after its pool's create returned; the bound
// leaves the autoscaler time to try another zone when one cannot supply
// the machine.
const PoolNodeBound = 10 * time.Minute

// clusterDialBound bounds one TCP connection and handshake with a worker
// cluster's API, so one silent attempt never uses the whole bound.
const clusterDialBound = 10 * time.Second

var (
	// ErrWorkers is returned when a worker pool cloud cannot be attached
	// to the deployment.
	ErrWorkers = errors.New("the worker pools")
	// ErrUntrustedCluster is returned for a worker cluster whose API
	// completes no TLS handshake that its cluster output's CA verifies:
	// the run never attaches pools to it.
	ErrUntrustedCluster = errors.New("untrusted cluster API")
)

var (
	// dnsLabel is a Kubernetes DNS label.
	dnsLabel = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)
	// ulidPattern is a ULID in Crockford base32.
	ulidPattern = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)
	// hex64 is a lowercase SHA-256 in hex.
	hex64 = regexp.MustCompile(`^[0-9a-f]{64}$`)
	// privateKeyBlock finds the start of a PEM private key of any type.
	privateKeyBlock = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)
)

// attachPools provisions every worker pool cloud of the run's hosting
// environment, at most Bounds.Parallelism at once. A cloud that fails
// stops alone: every other cloud runs to its end, so each one that may
// own resources reaches a state its teardown reads.
func (p *Platform) attachPools(ctx context.Context, e *stages.Engine, clouds map[string]inputs.Cloud, h hosted, rel inputs.Release) error {
	m, err := p.managedCloudPlatform(e.Journal.HostingEnvironment())
	if err != nil {
		return err
	}
	return stages.Each(ctx, e.Bounds.Parallelism, m.WorkerPoolClouds, func(ctx context.Context, cloud string) error { //nolint:wrapcheck // Each names every cloud
		in, ok := clouds[cloud]
		if !ok {
			return fmt.Errorf("%w: no inputs name %s", ErrWorkers, cloud)
		}
		launcher, err := inputs.Clouds(clouds).Launcher(cloud)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrWorkers, err)
		}
		return p.provision(ctx, e, cloud, in, launcher, h, rel)
	})
}

// managedCloudPlatform is the environment's managed cloud platform.
func (p *Platform) managedCloudPlatform(environment string) (*capabilityprofile.ManagedCloudPlatform, error) {
	env, err := p.environment(environment)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrWorkers, err)
	}
	if env.ManagedCloudPlatform == nil {
		return nil, fmt.Errorf("%w: %s has no managed cloud platform", ErrWorkers, environment)
	}
	return env.ManagedCloudPlatform, nil
}

// workerStages are cloud's worker cluster and worker pool deployment
// stages in the environment.
func (p *Platform) workerStages(environment, cloud string) (cluster, deployment stages.Stage, err error) {
	m, err := p.managedCloudPlatform(environment)
	if err != nil {
		return cluster, deployment, err
	}
	c, ok := m.Root(capabilityprofile.RootWorkerCluster, cloud)
	d, dok := m.Root(capabilityprofile.RootWorkerPoolDeployment, cloud)
	if !ok || !dok {
		return cluster, deployment, fmt.Errorf("%w: %s has no worker cluster and worker pool deployment roots for %s", ErrWorkers, environment, cloud)
	}
	return stages.Stage{Cloud: cloud, Role: c.Role, Root: c.Path}, stages.Stage{Cloud: cloud, Role: d.Role, Root: d.Path}, nil
}

// cloudVariable is the worker roots' cloud variable.
type cloudVariable struct {
	Provider    string            `json:"provider"`
	Identifiers map[string]string `json:"identifiers"`
}

// workerCloud is the worker roots' cloud variable: the provider's
// Terraform name and its required identifiers. The optional ones, such as
// the hosting cloud's DNS zone or a federation project, are the hosting
// and federation roots'; the worker roots do not declare them, so
// Terraform would drop them from the hosting output's cloud, which
// checkHosting holds to this variable.
func workerCloud(pr provider.Provider, ids map[string]string) cloudVariable {
	required := map[string]string{}
	for _, k := range pr.IdentifierKeys() {
		if v, ok := ids[k.Name]; ok && !k.Optional {
			required[k.Name] = v
		}
	}
	return cloudVariable{Provider: pr.TerraformName(), Identifiers: required}
}

// provision attaches one worker pool cloud: it applies the worker cluster
// root, holds its cluster output to the run, completes a TLS handshake
// with the cluster's API that only the output's CA verifies, writes the
// cluster's kubeconfig, creates the setup the inputs ask for, applies the
// worker pool deployment root pointed at the deployment and holds its
// hosting output to the inputs, the cluster and the release.
func (p *Platform) provision(ctx context.Context, e *stages.Engine, cloud string, in inputs.Cloud, launcher map[string]string, h hosted, rel inputs.Release) error {
	pr, err := p.providers().Lookup(cloud)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrWorkers, err)
	}
	clusterStage, poolStage, err := p.workerStages(e.Journal.HostingEnvironment(), cloud)
	if err != nil {
		return err
	}
	owner, ownership := e.Journal.Owner(), e.Journal.Ownership()
	ids := provider.Identifiers(in.Identifiers)
	name := in.ClusterName(owner, ClusterNamePrefix)
	cv := workerCloud(pr, in.Identifiers)

	vars, err := clusterVariables(in, ownership, cv, name)
	if err != nil {
		return err
	}
	raw, err := e.Apply(ctx, clusterStage, vars)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrWorkers, err)
	}
	c, err := checkCluster(raw, clusterWant{
		owner: owner, environment: ownership.HostingEnvironment, provider: pr.TerraformName(),
		id: pr.ClusterID(ids, name), name: name, owned: !in.Existing(),
	})
	if err != nil {
		return err
	}
	_, clusterEntries, err := e.Inventory(c.Inventory)
	if err != nil {
		return fmt.Errorf("%w: the %s cluster output: %w", ErrWorkers, cloud, err)
	}
	// The CA certificate stays out of the journal: the cluster stage's
	// state holds it, and the journal holds no PEM block.
	summary, _ := json.Marshal(map[string]any{"id": c.ID, "name": c.Name, "endpoint": c.Endpoint, "owned": *c.Owned}) //nolint:errchkjson // strings and a bool always encode
	if err := e.Journal.Record(cloud, func(j *journal.Cloud) {
		j.Cluster = summary
		j.Inventory = clusterEntries
	}); err != nil {
		return fmt.Errorf("%w: %w", ErrWorkers, err)
	}

	poolLine(e, cloud, "cluster: verifying the API's TLS identity (bound "+evidence.Duration(p.clusterReachBound())+")")
	if err := p.reach(ctx, c.Endpoint, c.CACertificate); err != nil {
		return err
	}
	kubeconfig := filepath.Join(e.Directory, cloud, KubeconfigFile)
	if err := os.MkdirAll(filepath.Dir(kubeconfig), 0o700); err != nil {
		return fmt.Errorf("%w: %w", ErrWorkers, err)
	}
	if err := kube.WriteKubeconfig(kubeconfig, kube.Cluster{Endpoint: c.Endpoint, CACertificate: c.CACertificate}, pr.ClusterCredential(ids, name)); err != nil {
		return fmt.Errorf("%w: %w", ErrWorkers, err)
	}
	k := &kube.Kubectl{Kubeconfig: kubeconfig, Runner: p.kubeRunner(), Env: pr.Environment(p.environ())}
	if in.Setup != nil {
		poolLine(e, cloud, "setup: namespace and Secrets")
		if err := p.setup(ctx, e, cloud, in, k); err != nil {
			return err
		}
	}
	if err := p.waitForPoolNode(ctx, e, cloud, pr, in, k); err != nil {
		return err
	}

	vars, err = poolDeploymentVariables(in, ownership, cv, raw, name, launcher, h, rel)
	if err != nil {
		return err
	}
	p.withFIPS(vars)
	if err := p.withCoverage(vars, poolStage.Root); err != nil {
		return err
	}
	out, err := e.Apply(ctx, poolStage, vars)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrWorkers, err)
	}
	hostingInventory, err := checkHosting(out, hostingWant{
		ownership: ownership, cloud: cv, cluster: c, release: rel, pools: in.Pools, poolCapacity: e.Bounds.PoolCapacity,
	})
	if err != nil {
		return err
	}
	identity, err := e.Output(ctx, poolStage, "launcher_identity")
	if err != nil {
		return fmt.Errorf("%w: %w", ErrWorkers, err)
	}
	installation, err := hostingRecord(out, identity, cloud, len(launcher) > 0)
	if err != nil {
		return err
	}
	_, hostingEntries, err := e.Inventory(hostingInventory)
	if err != nil {
		return fmt.Errorf("%w: the %s hosting output: %w", ErrWorkers, cloud, err)
	}
	if err := e.Journal.Record(cloud, func(j *journal.Cloud) {
		j.Inventory = append(slices.Clone(clusterEntries), hostingEntries...)
		j.Hosting = installation
	}); err != nil {
		return fmt.Errorf("%w: %w", ErrWorkers, err)
	}
	poolLine(e, cloud, "pool deployment: hosting validated; workers attached")
	return nil
}

func (p *Platform) clusterReachBound() time.Duration {
	if p.ClusterReachBound > 0 {
		return p.ClusterReachBound
	}
	return ClusterReachBound
}

func (p *Platform) kubeRunner() command.Runner {
	if p.Kube != nil {
		return p.Kube
	}
	return p.commands()
}

// environ is the environment kubectl and the clouds' CLIs start from:
// Environ's, or the process's, without its FIPS settings.
func (p *Platform) environ() []string {
	if p.Environ != nil {
		return stages.WithoutFIPS(p.Environ())
	}
	return stages.WithoutFIPS(os.Environ())
}

// poolLine prints a progress line under cloud.
func poolLine(e *stages.Engine, cloud, message string) {
	if e.Progress != nil {
		e.Progress.Line(cloud, "worker pools: "+message)
	}
}

// withClusterName is a stage's cluster variable with its name set to
// name: create mode derives it from the owner, and existing mode names
// the cluster the inputs adopt, which is the same name.
func withClusterName(vars map[string]json.RawMessage, name string) (json.RawMessage, error) {
	var c map[string]json.RawMessage
	if err := json.Unmarshal(vars["cluster"], &c); err != nil || c == nil {
		return nil, fmt.Errorf("%w: the cluster variable is not an object", ErrWorkers)
	}
	c["name"], _ = json.Marshal(name) //nolint:errchkjson // a string always encodes
	raw, _ := json.Marshal(c)         //nolint:errchkjson // a map of raw messages always encodes
	return raw, nil
}

// clusterVariables are the worker cluster root's variables: the inputs'
// cluster object, the run's ownership, the cloud and the cluster's name.
func clusterVariables(in inputs.Cloud, ownership journal.Ownership, cv cloudVariable, name string) (map[string]any, error) {
	v := make(map[string]any, len(in.Cluster)+2)
	for k, value := range in.Cluster {
		v[k] = value
	}
	cluster, err := withClusterName(in.Cluster, name)
	if err != nil {
		return nil, err
	}
	v["cluster"] = cluster
	v["ownership"] = ownership
	v["cloud"] = cv
	return v, nil
}

// server is the worker pool deployment root's server variable.
type server struct {
	Endpoint string    `json:"endpoint"`
	TLS      serverTLS `json:"tls"`
}

type serverTLS struct {
	SystemRoots bool `json:"system_roots"` //nolint:tagliatelle // the root's variable
}

// poolDeploymentVariables are the worker pool deployment root's
// variables: the inputs' deployment object, the run's ownership, the
// cloud, the cluster output as it was printed, the deployment's public
// origin, whose certificate a public CA issues, the release's module
// revision and artifacts, for each Managed pool the onboarded account and
// the run space, and launcher, the launchers' identity, when the inputs
// complete it.
func poolDeploymentVariables(
	in inputs.Cloud,
	ownership journal.Ownership,
	cv cloudVariable,
	cluster json.RawMessage,
	name string,
	launcher map[string]string,
	h hosted,
	rel inputs.Release,
) (map[string]any, error) {
	v := make(map[string]any, len(in.Deployment)+6)
	for k, value := range in.Deployment {
		v[k] = value
	}
	c, err := withClusterName(in.Deployment, name)
	if err != nil {
		return nil, err
	}
	pools, err := managedPools(in.Deployment["pools"], in.Cloud, h)
	if err != nil {
		return nil, err
	}
	v["cluster"], v["pools"] = c, pools
	v["ownership"] = ownership
	v["cloud"] = cv
	v["cluster_stage"] = cluster
	v["server"] = server{Endpoint: h.Platform.PublicURL, TLS: serverTLS{SystemRoots: true}}
	v["module_revision"] = rel.ModuleRevision
	v["artifacts"] = rel.Artifacts()
	if len(launcher) > 0 {
		v["launcher"] = launcher
	}
	return v, nil
}

// managedPools is the pools variable with each Managed pool's account and
// space set to the onboarded account and the run space, and its pool name,
// unless its settings name one, set to cloud-resource_name. Every cloud's
// pools join the one onboarded account, whose pool names are unique, and
// each cloud's inputs name a pool stable: under the resource name alone
// the second cloud's creation is refused with 409.
func managedPools(raw json.RawMessage, cloud string, h hosted) ([]map[string]json.RawMessage, error) {
	var pools []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &pools); err != nil {
		return nil, fmt.Errorf("%w: the pools variable is not a list of objects", ErrWorkers)
	}
	account := h.Record.Evidence().AccountID
	for _, pool := range pools {
		var mode string
		_ = json.Unmarshal(pool["mode"], &mode)
		if mode != inputs.PoolManaged {
			continue
		}
		if account == "" || h.Record.RunSpaceID == "" {
			return nil, fmt.Errorf("%w: a Managed pool needs the onboarded account and run space, and onboarding recorded neither", ErrWorkers)
		}
		pool["account"], _ = json.Marshal(account)           //nolint:errchkjson // a string always encodes
		pool["space"], _ = json.Marshal(h.Record.RunSpaceID) //nolint:errchkjson // a string always encodes
		settings := map[string]json.RawMessage{}
		if s, ok := pool["settings"]; ok {
			if err := json.Unmarshal(s, &settings); err != nil || settings == nil {
				return nil, fmt.Errorf("%w: a pool's settings are not an object", ErrWorkers)
			}
		}
		if _, named := settings["workerPoolName"]; !named {
			var resource string
			_ = json.Unmarshal(pool["resource_name"], &resource)
			settings["workerPoolName"], _ = json.Marshal(cloud + "-" + resource) //nolint:errchkjson // a string always encodes
			pool["settings"], _ = json.Marshal(settings)                         //nolint:errchkjson // a map of raw messages always encodes
		}
	}
	return pools, nil
}

// exactKeys decodes raw, a JSON object, and refuses one whose keys are not
// exactly keys.
func exactKeys(raw json.RawMessage, where string, keys ...string) (map[string]json.RawMessage, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return nil, fmt.Errorf("%w: %s is not an object", ErrWorkers, where)
	}
	got := slices.Sorted(maps.Keys(m))
	want := slices.Sorted(slices.Values(keys))
	if !slices.Equal(got, want) {
		return nil, fmt.Errorf("%w: %s must have exactly the keys %s", ErrWorkers, where, strings.Join(want, ", "))
	}
	return m, nil
}

// strict decodes raw into out, refusing unknown fields.
func strict(raw json.RawMessage, out any, where string) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("%w: %s has a value of the wrong type", ErrWorkers, where)
	}
	return nil
}

// clusterOutput is the worker cluster root's cluster output.
type clusterOutput struct {
	Schema             int             `json:"schema"`
	Kind               string          `json:"kind"`
	Owner              string          `json:"owner"`
	HostingEnvironment string          `json:"hosting_environment"` //nolint:tagliatelle // the root's output
	Provider           string          `json:"provider"`
	ID                 string          `json:"id"`
	Name               string          `json:"name"`
	Endpoint           string          `json:"endpoint"`
	CACertificate      string          `json:"ca_certificate"` //nolint:tagliatelle // the root's output
	Owned              *bool           `json:"owned"`
	Inventory          json.RawMessage `json:"inventory"`
}

// clusterWant is what a run's cluster output must say.
type clusterWant struct {
	owner, environment, provider, id, name string
	owned                                  bool
}

// clusterKeys are the keys a cluster output holds, all and only these.
var clusterKeys = []string{
	"schema", "kind", "owner", "hosting_environment", "provider", "id", "name", "endpoint", "ca_certificate", "owned", "inventory",
}

// checkCluster decodes a cluster output and holds it to w: exactly
// clusterKeys; schema 1 of kind worker-cluster; the run's owner, hosting
// environment and provider; the cluster ID the provider derives from the
// name, which cloud IDs compare case-insensitively; an https origin; a PEM
// certificate as its CA; and owned exactly when the run creates it.
func checkCluster(raw json.RawMessage, w clusterWant) (clusterOutput, error) {
	var c clusterOutput
	if _, err := exactKeys(raw, "the cluster output", clusterKeys...); err != nil {
		return c, err
	}
	if err := strict(raw, &c, "the cluster output"); err != nil {
		return c, err
	}
	switch {
	case c.Schema != 1 || c.Kind != "worker-cluster":
		return c, fmt.Errorf("%w: the cluster output is not schema 1 of kind worker-cluster", ErrWorkers)
	case c.Owner != w.owner || c.HostingEnvironment != w.environment || c.Provider != w.provider:
		return c, fmt.Errorf("%w: the cluster output belongs to another owner, hosting environment or provider", ErrWorkers)
	case c.Name != w.name || !strings.EqualFold(c.ID, w.id):
		return c, fmt.Errorf("%w: the cluster output names a cluster other than %s", ErrWorkers, w.name)
	case c.Owned == nil || *c.Owned != w.owned:
		return c, fmt.Errorf("%w: the cluster output's owned contradicts the cluster's mode", ErrWorkers)
	}
	if !httpsOrigin(c.Endpoint) {
		return c, fmt.Errorf("%w: the cluster output's endpoint is not an https origin", ErrWorkers)
	}
	if block, _ := pem.Decode([]byte(c.CACertificate)); block == nil || block.Type != "CERTIFICATE" {
		return c, fmt.Errorf("%w: the cluster output's ca_certificate is not a PEM certificate", ErrWorkers)
	}
	return c, nil
}

// httpsOrigin reports whether s is https:// and a host, optionally a
// port and a final slash, with no credentials, query or fragment.
func httpsOrigin(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil &&
		(u.Path == "" || u.Path == "/") && u.RawQuery == "" && !u.ForceQuery && u.Fragment == ""
}

// reach completes a TLS handshake with endpoint that verifies the server
// against caPEM alone, within the cluster reach bound. A certificate that
// does not verify fails at once; a connection that fails is tried again
// until the bound. Either is ErrUntrustedCluster.
func (p *Platform) reach(ctx context.Context, endpoint, caPEM string) error {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(caPEM)) {
		return fmt.Errorf("%w: the cluster output's CA is not a usable certificate", ErrUntrustedCluster)
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUntrustedCluster, err)
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	address := net.JoinHostPort(u.Hostname(), port)
	bound := p.clusterReachBound()
	deadline, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	dialer := &tls.Dialer{
		NetDialer: &net.Dialer{Timeout: clusterDialBound},
		Config:    &tls.Config{RootCAs: pool, ServerName: u.Hostname(), MinVersion: tls.VersionTLS12},
	}
	for {
		conn, err := dialer.DialContext(deadline, "tcp", address)
		if err == nil {
			_ = conn.Close()
			return nil
		}
		if verification := (*tls.CertificateVerificationError)(nil); errors.As(err, &verification) {
			return fmt.Errorf("%w: %s presents a certificate the cluster output's CA does not verify", ErrUntrustedCluster, endpoint)
		}
		if ctx.Err() != nil {
			return fmt.Errorf("%w: %w", ErrUntrustedCluster, context.Cause(ctx))
		}
		if err := sleepUntil(deadline, p.poll()); err != nil {
			return fmt.Errorf("%w: no TLS handshake with %s within %s", ErrUntrustedCluster, endpoint, evidence.Duration(bound))
		}
	}
}

// sleepUntil waits d, or returns ctx's error once it is done.
func sleepUntil(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err() //nolint:wrapcheck // the caller names the wait
	}
}

// hostingWant is what a run's hosting output must say.
type hostingWant struct {
	ownership    journal.Ownership
	cloud        cloudVariable
	cluster      clusterOutput
	release      inputs.Release
	pools        []inputs.Pool
	poolCapacity int
}

// The hosting output and its sections.
type (
	hostingOutput struct {
		Schema             int             `json:"schema"`
		Kind               string          `json:"kind"`
		Owner              string          `json:"owner"`
		HostingEnvironment string          `json:"hosting_environment"` //nolint:tagliatelle // the root's output
		ExpiresAt          string          `json:"expires_at"`          //nolint:tagliatelle // the root's output
		Cloud              cloudVariable   `json:"cloud"`
		Cluster            json.RawMessage `json:"cluster"`
		Namespace          json.RawMessage `json:"namespace"`
		Installation       json.RawMessage `json:"installation"`
		Artifacts          json.RawMessage `json:"artifacts"`
		Pools              json.RawMessage `json:"pools"`
		Resources          json.RawMessage `json:"resources"`
		Inventory          json.RawMessage `json:"inventory"`
	}
	hostingCluster struct {
		ID                string   `json:"id"`
		Name              string   `json:"name"`
		ClusterID         string   `json:"cluster_id"`         //nolint:tagliatelle // the root's output
		KubernetesVersion string   `json:"kubernetes_version"` //nolint:tagliatelle // the root's output
		ManagedProfile    string   `json:"managed_profile"`    //nolint:tagliatelle // the root's output
		Owned             *bool    `json:"owned"`
		NetworkIDs        []string `json:"network_ids"` //nolint:tagliatelle // the root's output
	}
	hostingNamespace struct {
		Name  string `json:"name"`
		UID   string `json:"uid"`
		Owned *bool  `json:"owned"`
	}
	hostingInstallation struct {
		ReleaseName              string `json:"release_name"`               //nolint:tagliatelle // the root's output
		ChartVersion             string `json:"chart_version"`              //nolint:tagliatelle // the root's output
		ChartSHA256              string `json:"chart_sha256"`               //nolint:tagliatelle // the root's output
		ControllerServiceAccount string `json:"controller_service_account"` //nolint:tagliatelle // the root's output
		RunServiceAccount        string `json:"run_service_account"`        //nolint:tagliatelle // the root's output
		CRDsOwned                *bool  `json:"crds_owned"`                 //nolint:tagliatelle // the root's output
	}
	hostingArtifacts struct {
		ModuleRevision  string            `json:"module_revision"`  //nolint:tagliatelle // the root's output
		ControllerImage string            `json:"controller_image"` //nolint:tagliatelle // the root's output
		BootstrapImage  string            `json:"bootstrap_image"`  //nolint:tagliatelle // the root's output
		RunnerImages    map[string]string `json:"runner_images"`    //nolint:tagliatelle // the root's output
	}
	hostingPool struct {
		ResourceName    string  `json:"resource_name"` //nolint:tagliatelle // the root's output
		ResourceUID     string  `json:"resource_uid"`  //nolint:tagliatelle // the root's output
		Mode            string  `json:"mode"`
		RequestedPoolID *string `json:"requested_pool_id"` //nolint:tagliatelle // the root's output
		Capacity        int     `json:"capacity"`
		CredentialsRef  string  `json:"credentials_ref"` //nolint:tagliatelle // the root's output
	}
)

// The keys of the hosting output and of each of its sections, all and
// only these.
var (
	hostingKeys = []string{
		"schema", "kind", "owner", "hosting_environment", "expires_at", "cloud", "cluster", "namespace",
		"installation", "artifacts", "pools", "resources", "inventory",
	}
	hostingClusterKeys      = []string{"id", "name", "cluster_id", "kubernetes_version", "managed_profile", "owned", "network_ids"}
	hostingNamespaceKeys    = []string{"name", "uid", "owned"}
	hostingInstallationKeys = []string{
		"release_name", "chart_version", "chart_sha256", "controller_service_account", "run_service_account", "crds_owned",
	}
	hostingArtifactsKeys = []string{"module_revision", "controller_image", "bootstrap_image", "runner_images"}
	hostingPoolKeys      = []string{"resource_name", "resource_uid", "mode", "requested_pool_id", "capacity", "credentials_ref"}
)

// hostingError is the hosting output's problem.
func hostingError(problem string) error {
	return fmt.Errorf("%w: the hosting output %s", ErrWorkers, problem)
}

// checkHosting decodes a hosting output, holds it to w and returns its
// inventory. It holds exactly hostingKeys, is schema 1 of kind
// worker-hosting, carries the run's owner, hosting environment and expiry
// and the cloud the stage was given, names the cluster stage's cluster,
// the release's module revision and images, which ReadRelease holds to
// digest references, so equality pins them too, and exactly the requested
// pools, each with its requested mode and capacity, within the pool
// capacity bound. It never holds private key material.
func checkHosting(raw json.RawMessage, w hostingWant) (json.RawMessage, error) {
	if privateKeyBlock.Match(raw) {
		return nil, hostingError("carries private key material")
	}
	if _, err := exactKeys(raw, "the hosting output", hostingKeys...); err != nil {
		return nil, err
	}
	var h hostingOutput
	if err := strict(raw, &h, "the hosting output"); err != nil {
		return nil, err
	}
	switch {
	case h.Schema != 1 || h.Kind != "worker-hosting":
		return nil, hostingError("is not schema 1 of kind worker-hosting")
	case h.Owner != w.ownership.Owner || h.HostingEnvironment != w.ownership.HostingEnvironment || h.ExpiresAt != w.ownership.ExpiresAt:
		return nil, hostingError("belongs to another owner, hosting environment or expiry: its ownership differs from this run's")
	case h.Cloud.Provider != w.cloud.Provider || !maps.Equal(h.Cloud.Identifiers, w.cloud.Identifiers):
		return nil, hostingError("names cloud identifiers other than the inputs'")
	}
	for _, check := range []func(hostingOutput, hostingWant) error{checkHostingCluster, checkHostingNamespace, checkHostingInstallation, checkHostingArtifacts, checkHostingPools} {
		if err := check(h, w); err != nil {
			return nil, err
		}
	}
	var resources map[string]json.RawMessage
	if err := json.Unmarshal(h.Resources, &resources); err != nil || resources == nil {
		return nil, hostingError("resources are not an object")
	}
	return h.Inventory, nil
}

func checkHostingCluster(h hostingOutput, w hostingWant) error {
	var c hostingCluster
	if _, err := exactKeys(h.Cluster, "the hosting output's cluster", hostingClusterKeys...); err != nil {
		return err
	}
	if err := strict(h.Cluster, &c, "the hosting output's cluster"); err != nil {
		return err
	}
	if c.ID != w.cluster.ID || c.Name != w.cluster.Name || c.Owned == nil || *c.Owned != *w.cluster.Owned {
		return hostingError("names a cluster other than the cluster stage's")
	}
	if !dnsLabel.MatchString(c.ClusterID) || c.KubernetesVersion == "" || c.ManagedProfile == "" {
		return hostingError("cluster's cluster_id, kubernetes_version or managed_profile is malformed")
	}
	if c.NetworkIDs == nil || slices.Contains(c.NetworkIDs, "") {
		return hostingError("cluster's network_ids are malformed")
	}
	return nil
}

func checkHostingNamespace(h hostingOutput, _ hostingWant) error {
	var n hostingNamespace
	if _, err := exactKeys(h.Namespace, "the hosting output's namespace", hostingNamespaceKeys...); err != nil {
		return err
	}
	if err := strict(h.Namespace, &n, "the hosting output's namespace"); err != nil {
		return err
	}
	if !dnsLabel.MatchString(n.Name) || n.UID == "" || n.Owned == nil {
		return hostingError("namespace is malformed")
	}
	return nil
}

func checkHostingInstallation(h hostingOutput, _ hostingWant) error {
	var i hostingInstallation
	if _, err := exactKeys(h.Installation, "the hosting output's installation", hostingInstallationKeys...); err != nil {
		return err
	}
	if err := strict(h.Installation, &i, "the hosting output's installation"); err != nil {
		return err
	}
	if !hex64.MatchString(i.ChartSHA256) || i.ReleaseName == "" || i.ChartVersion == "" ||
		i.ControllerServiceAccount == "" || i.RunServiceAccount == "" || i.CRDsOwned == nil {
		return hostingError("installation is malformed")
	}
	return nil
}

// releaseImages are the images the release pins, as its artifacts give
// them.
type releaseImages struct {
	ControllerImage string            `json:"controller_image"` //nolint:tagliatelle // worker-artifacts.json's field
	BootstrapImage  string            `json:"bootstrap_image"`  //nolint:tagliatelle // worker-artifacts.json's field
	RunnerImages    map[string]string `json:"runner_images"`    //nolint:tagliatelle // worker-artifacts.json's field
}

// checkHostingArtifacts holds the artifacts to the release's.
func checkHostingArtifacts(h hostingOutput, w hostingWant) error {
	var a hostingArtifacts
	if _, err := exactKeys(h.Artifacts, "the hosting output's artifacts", hostingArtifactsKeys...); err != nil {
		return err
	}
	if err := strict(h.Artifacts, &a, "the hosting output's artifacts"); err != nil {
		return err
	}
	var pinned releaseImages
	art := w.release.Artifacts()
	for k, v := range map[string]any{
		"controller_image": &pinned.ControllerImage, "bootstrap_image": &pinned.BootstrapImage, "runner_images": &pinned.RunnerImages,
	} {
		_ = json.Unmarshal(art[k], v)
	}
	if a.ModuleRevision != w.release.ModuleRevision || a.ControllerImage != pinned.ControllerImage ||
		a.BootstrapImage != pinned.BootstrapImage || !maps.Equal(a.RunnerImages, pinned.RunnerImages) {
		return hostingError("artifacts differ from the module revision and worker artifacts this run pins")
	}
	return nil
}

func checkHostingPools(h hostingOutput, w hostingWant) error {
	var raws []json.RawMessage
	if err := json.Unmarshal(h.Pools, &raws); err != nil || len(raws) != len(w.pools) {
		return hostingError("does not list exactly the requested pools")
	}
	requested := make(map[string]inputs.Pool, len(w.pools))
	for _, p := range w.pools {
		requested[p.Name] = p
	}
	seen := map[string]bool{}
	total := 0
	for i, raw := range raws {
		where := fmt.Sprintf("the hosting output's pools[%d]", i)
		if _, err := exactKeys(raw, where, hostingPoolKeys...); err != nil {
			return err
		}
		var p hostingPool
		if err := strict(raw, &p, where); err != nil {
			return err
		}
		want, ok := requested[p.ResourceName]
		switch {
		case !ok || seen[p.ResourceName]:
			return hostingError("does not list exactly the requested pools")
		case p.Mode != want.Mode || p.Capacity != want.Capacity:
			return hostingError("pool " + p.ResourceName + " differs from the requested mode or capacity")
		case !dnsLabel.MatchString(p.ResourceName) || p.ResourceUID == "" || !dnsLabel.MatchString(p.CredentialsRef):
			return hostingError("pool " + p.ResourceName + " is malformed")
		case (p.Mode == inputs.PoolManaged) != (p.RequestedPoolID == nil):
			return hostingError("pool " + p.ResourceName + ": only Managed pools omit their requested pool ID")
		case p.RequestedPoolID != nil && !ulidPattern.MatchString(*p.RequestedPoolID):
			return hostingError("pool " + p.ResourceName + "'s requested pool ID is not a ULID")
		}
		seen[p.ResourceName] = true
		total += p.Capacity
	}
	if total > w.poolCapacity {
		return hostingError(fmt.Sprintf("pools request a capacity of %d; the bound allows at most %d", total, w.poolCapacity))
	}
	return nil
}

// waitForPoolNode waits, within PoolNodeBound, for a Ready node of the
// pool the inputs' deployment names on a cloud whose node pool can stand
// empty once its cluster stage applies; any other cloud passes at once.
func (p *Platform) waitForPoolNode(ctx context.Context, e *stages.Engine, cloud string, pr provider.Provider, in inputs.Cloud, k *kube.Kubectl) error {
	w, ok := pr.(provider.PoolNodeWaiter)
	if !ok {
		return nil
	}
	selector, err := w.PoolNodeSelector(in.Deployment)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrWorkers, err)
	}
	bound := p.PoolNodeBound
	if bound <= 0 {
		bound = PoolNodeBound
	}
	poolLine(e, cloud, "cluster: waiting for a Ready node labelled "+selector+" (bound "+evidence.Duration(bound)+")")
	if err := k.WaitForReadyNode(ctx, kube.NodeWait{
		Where: cloud, Selector: selector, Bound: bound, Interval: p.PoolNodePoll, Progress: e.Progress,
	}); err != nil {
		return fmt.Errorf("%w: %w", ErrWorkers, err)
	}
	return nil
}
