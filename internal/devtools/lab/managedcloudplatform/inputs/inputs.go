package inputs

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
)

// InputLimit is the largest inputs file Read accepts: 64 KiB holds every
// stage's variables for one cloud.
const InputLimit = 65536

// ErrInputs is returned for arguments or an inputs file that a run must
// not start from. Its text names the file, the key and the rule, never a
// value, since a value can name an account.
var ErrInputs = errors.New("cloud inputs")

// Top-level keys of an inputs file.
const (
	keyCloud      = "cloud"
	keyCluster    = "cluster"
	keyDeployment = "deployment"
	keySetup      = "setup"
	keyHosting    = "hosting"
)

// The variables the tool sets, which an inputs file may not.
var (
	// hostingReserved are the hosting deployment root's: the run's
	// ownership, the operator keys it generates, the server image it
	// pins, the domain it derives from the owner, coverage, which only a
	// coverage run sets, with the -cover server image, and the server's
	// identity, which the serverIdentity and serverTrust keys of the three
	// clouds' inputs compose.
	hostingReserved = []string{"ownership", "operator_keys", "image", "domain_name", "coverage", "task_role_name", "identity_id", "cloud_identity"}
	// clusterReserved are the worker cluster root's: the run's ownership
	// and the cloud identifiers, which the inputs' cloud key carries.
	clusterReserved = []string{"ownership", "cloud", "cluster_stage"}
	// deploymentReserved are the worker pool deployment root's: those of
	// the cluster root, the cluster stage's output, the hosting
	// deployment's origin, and what changes with each commit or publish,
	// so a fixed inputs file never pins it, and coverage, which only a
	// coverage run sets, with the -cover worker image.
	deploymentReserved = []string{"ownership", "cloud", "cluster_stage", "server", "module_revision", "artifacts", "coverage", "launcher"}
	// managedPoolReserved are a Managed pool's fields onboarding supplies:
	// the account the controller compares with its management key's, and
	// the run space the pool serves.
	managedPoolReserved = []string{"account", "space"}
)

// Pool modes.
const (
	PoolManaged  = "Managed"
	PoolExisting = "Existing"
	PoolPublic   = "Public"
)

// Cluster modes.
const (
	ClusterCreate   = "create"
	ClusterExisting = "existing"
)

var (
	// privateKey finds the start of a PEM private key of any type: an
	// inputs file references Secrets, never holds one.
	privateKey = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)
	// label is a Kubernetes DNS label.
	label = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)
	// clusterName is a cluster an existing-mode run adopts.
	clusterName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,62}$`)
)

// Cloud is one cloud's validated inputs.
type Cloud struct {
	// Cloud is the cloud the file was read for.
	Cloud string
	// Identifiers name the cloud's account and location, by the
	// provider's key names.
	Identifiers map[string]string
	// Cluster, Deployment and Hosting are the worker cluster root's, the
	// worker pool deployment root's and, for the hosting environment's
	// own cloud, the hosting deployment root's variables, less those the
	// tool sets.
	Cluster, Deployment, Hosting map[string]json.RawMessage
	// Pools are the deployment's worker pools, in the file's order.
	Pools []Pool
	// Setup names the private files of the Kubernetes Secrets the run
	// creates for its pools, or is nil when the inputs ask for none.
	Setup *Setup
	// ServerIdentity and ServerTrust are the cloud's serverIdentity and
	// serverTrust keys, empty where the file has none.
	ServerIdentity ServerIdentity
	ServerTrust    ServerTrust
	// LauncherIdentity is the cloud's launcherIdentity key, empty where
	// the file has none.
	LauncherIdentity LauncherIdentity
	// GrantPrincipal is the cloud's grantPrincipal key, empty where the
	// file has none.
	GrantPrincipal GrantPrincipal
	// SHA256 is the hexadecimal digest of the file's bytes.
	SHA256 string

	clusterMode, clusterName, zone string
}

// Pool is one worker pool of the deployment.
type Pool struct {
	Name, Mode string
	Capacity   int
}

// Setup is the Kubernetes setup the run performs before the pool
// deployment.
type Setup struct {
	// Namespace is the namespace the Secrets are created in.
	Namespace string
	// PoolCredentials maps each Existing and Public pool to the absolute
	// path of the private file its credentials Secret is made from.
	PoolCredentials map[string]string
}

// ParseArguments maps <cloud>=<absolute path> arguments to their files.
// Every cloud of clouds must be named once, and no other.
func ParseArguments(args, clouds []string) (map[string]string, error) {
	out := make(map[string]string, len(args))
	for _, a := range args {
		cloud, path, ok := strings.Cut(a, "=")
		switch {
		case !ok || cloud == "":
			return nil, fmt.Errorf("%w: an argument is not <cloud>=<absolute path>", ErrInputs)
		case !slices.Contains(clouds, cloud):
			return nil, fmt.Errorf("%w: %s is not one of %s", ErrInputs, cloud, strings.Join(clouds, ", "))
		case out[cloud] != "":
			return nil, fmt.Errorf("%w: %s is named twice", ErrInputs, cloud)
		case !filepath.IsAbs(path):
			return nil, fmt.Errorf("%w: the inputs file of %s is not an absolute path", ErrInputs, cloud)
		}
		out[cloud] = path
	}
	for _, c := range clouds {
		if out[c] == "" {
			return nil, fmt.Errorf("%w: no inputs file names %s", ErrInputs, c)
		}
	}
	return out, nil
}

// Read reads the inputs file of cloud at path: a regular file only its
// owner may read or write, of at most InputLimit bytes, with no private
// key, holding the keys cloud, cluster and deployment, optionally setup,
// and hosting, which it requires when cloud hosts the deployment and
// otherwise checks and leaves unused. keys are the
// provider's identifiers, which the cloud key must satisfy. Windows
// reports no owner-only mode, so there every file is refused.
func Read(path, cloud string, hosting bool, keys []provider.Key) (Cloud, error) {
	raw, err := readPrivate(path, "the inputs file of "+cloud, InputLimit)
	if err != nil {
		return Cloud{}, err
	}
	return Parse(raw, cloud, hosting, keys)
}

// readPrivate reads a regular file only its owner may read or write, of at
// most limit bytes.
func readPrivate(path, where string, limit int64) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("%w: %s is unreadable", ErrInputs, where)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || info.Size() > limit {
		return nil, fmt.Errorf("%w: %s must be a private (0600) regular file of at most %d bytes", ErrInputs, where, limit)
	}
	raw, err := os.ReadFile(path) //nolint:gosec // the operator names their own private input
	if err != nil {
		return nil, fmt.Errorf("%w: %s is unreadable", ErrInputs, where)
	}
	return raw, nil
}

// Parse checks raw, the bytes of cloud's inputs file, as Read does once
// the file is known to be private.
func Parse(raw []byte, cloud string, hosting bool, keys []provider.Key) (Cloud, error) {
	where := "the inputs file of " + cloud
	if privateKey.Match(raw) {
		return Cloud{}, fmt.Errorf("%w: %s holds private key material; reference a Secret instead", ErrInputs, where)
	}
	var top map[string]json.RawMessage
	// JSON null decodes into a map without error and leaves it nil.
	if err := decodeObject(raw, &top); err != nil || top == nil {
		return Cloud{}, fmt.Errorf("%w: %s is not a JSON object", ErrInputs, where)
	}
	if err := topKeys(top, hosting, where); err != nil {
		return Cloud{}, err
	}
	sum := sha256.Sum256(raw)
	c := Cloud{Cloud: cloud, SHA256: hex.EncodeToString(sum[:])}
	if err := json.Unmarshal(top[keyCloud], &c.Identifiers); err != nil || c.Identifiers == nil {
		return Cloud{}, fmt.Errorf("%w: %s: cloud must be an object of identifier strings", ErrInputs, where)
	}
	if err := provider.CheckIdentifiers(keys, c.Identifiers); err != nil {
		return Cloud{}, fmt.Errorf("%w: %s: cloud: %w", ErrInputs, where, err)
	}
	if err := c.identities(top, where); err != nil {
		return Cloud{}, err
	}
	var err error
	// Every cloud's hosting section is held to the hosting rules, so one
	// file per cloud serves any hosting environment; only the hosting
	// cloud's is kept.
	if _, ok := top[keyHosting]; ok {
		vars, err := variables(top, keyHosting, hostingReserved, where)
		if err != nil {
			return Cloud{}, err
		}
		zone, err := hostingZone(vars, where)
		if err != nil {
			return Cloud{}, err
		}
		if hosting {
			// No hosting root declares zone_name: the tool reads it and
			// passes the root the domain inside the zone.
			delete(vars, "zone_name")
			c.Hosting, c.zone = vars, zone
		}
	}
	if c.Cluster, err = variables(top, keyCluster, clusterReserved, where); err != nil {
		return Cloud{}, err
	}
	if c.Deployment, err = variables(top, keyDeployment, deploymentReserved, where); err != nil {
		return Cloud{}, err
	}
	if err := c.cluster(where); err != nil {
		return Cloud{}, err
	}
	pools, err := c.pools(where)
	if err != nil {
		return Cloud{}, err
	}
	if setup, ok := top[keySetup]; ok {
		if c.Setup, err = c.setup(setup, pools, where); err != nil {
			return Cloud{}, err
		}
	}
	return c, nil
}

// errTrailingData is a JSON value followed by more data.
var errTrailingData = errors.New("trailing data")

// invalid is problem of the inputs file where names, which Parse returns
// as it is.
func invalid(where, problem string) error {
	return fmt.Errorf("%w: %s: %s", ErrInputs, where, problem)
}

// decodeObject decodes raw, a JSON object, into v, refusing trailing data.
func decodeObject(raw []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(v); err != nil {
		return err //nolint:wrapcheck // the caller names the file
	}
	if dec.More() {
		return errTrailingData
	}
	return nil
}

// topKeys holds the file to cloud, cluster and deployment, optionally
// setup, the identities and hosting, which hosting requires.
func topKeys(top map[string]json.RawMessage, hosting bool, where string) error {
	required := []string{keyCloud, keyCluster, keyDeployment}
	if hosting {
		required = append(required, keyHosting)
	}
	var problems []string
	for _, k := range required {
		if _, ok := top[k]; !ok {
			problems = append(problems, k+" is missing")
		}
	}
	for _, k := range slices.Sorted(maps.Keys(top)) {
		switch {
		case slices.Contains(required, k), k == keySetup, k == keyServerIdentity, k == keyServerTrust, k == keyLauncherIdentity, k == keyGrantPrincipal,
			k == keyHosting:
		default:
			problems = append(problems, k+" is not a key of an inputs file")
		}
	}
	if len(problems) > 0 {
		return invalid(
			where,
			"it must have exactly cloud, cluster and deployment, optionally setup, serverIdentity, serverTrust, launcherIdentity and grantPrincipal, and hosting, which the hosting cloud's requires: "+
				strings.Join(
					problems,
					"; ",
				),
		)
	}
	return nil
}

// variables decodes top's key as an object of a root's variables, none of
// them in reserved.
func variables(top map[string]json.RawMessage, key string, reserved []string, where string) (map[string]json.RawMessage, error) {
	var v map[string]json.RawMessage
	if err := json.Unmarshal(top[key], &v); err != nil || v == nil {
		return nil, invalid(where, fmt.Sprintf("%s must be an object of the root's variables", key))
	}
	var set []string
	for _, r := range reserved {
		if _, ok := v[r]; ok {
			set = append(set, r)
		}
	}
	if len(set) > 0 {
		return nil, invalid(where, fmt.Sprintf("%s may not set %s, which the tool sets", key, strings.Join(set, ", ")))
	}
	return v, nil
}

// stageCluster is a stage's cluster variable as the inputs give it.
type stageCluster struct {
	Mode       *string `json:"mode"`
	Name       *string `json:"name"`
	ExistingID *string `json:"existing_id"` //nolint:tagliatelle // the Terraform variable's name
}

// cluster checks the cluster variable of the worker cluster and worker
// pool deployment stages: create mode derives the name, so it is refused;
// existing mode adopts the cluster its name and existing_id name. Both
// stages describe one cluster, so they agree.
func (c *Cloud) cluster(where string) error {
	var seen []string
	for _, stage := range []struct {
		key  string
		vars map[string]json.RawMessage
	}{{keyCluster, c.Cluster}, {keyDeployment, c.Deployment}} {
		raw, ok := stage.vars["cluster"]
		if !ok {
			return invalid(where, fmt.Sprintf("%s.cluster is missing", stage.key))
		}
		var sc stageCluster
		if err := json.Unmarshal(raw, &sc); err != nil {
			return invalid(where, fmt.Sprintf("%s.cluster must be an object", stage.key))
		}
		mode := ""
		if sc.Mode != nil {
			mode = *sc.Mode
		}
		switch mode {
		case ClusterCreate:
			if sc.Name != nil {
				return invalid(where, fmt.Sprintf("%s.cluster.name is derived from the run's owner in create mode; remove it", stage.key))
			}
			if sc.ExistingID != nil {
				return invalid(where, fmt.Sprintf("%s.cluster.existing_id is for existing mode alone", stage.key))
			}
		case ClusterExisting:
			if sc.Name == nil || !clusterName.MatchString(*sc.Name) {
				return invalid(where, fmt.Sprintf("%s.cluster.name is missing or malformed; existing mode requires it", stage.key))
			}
			if sc.ExistingID == nil || *sc.ExistingID == "" {
				return invalid(where, fmt.Sprintf("%s.cluster.existing_id is missing; existing mode requires it", stage.key))
			}
		default:
			return invalid(where, fmt.Sprintf("%s.cluster.mode must be create or existing", stage.key))
		}
		name := ""
		if sc.Name != nil {
			name = *sc.Name
		}
		seen = append(seen, mode+"\x00"+name)
	}
	if seen[0] != seen[1] {
		return invalid(where, "cluster.cluster and deployment.cluster describe different clusters")
	}
	c.clusterMode, c.clusterName, _ = strings.Cut(seen[0], "\x00")
	return nil
}

// stagePool is one pool of the deployment's pools variable.
type stagePool struct {
	ResourceName   string          `json:"resource_name"` //nolint:tagliatelle // the Terraform variable's name
	Mode           string          `json:"mode"`
	Capacity       json.RawMessage `json:"capacity"`
	CredentialsRef *string         `json:"credentials_ref"` //nolint:tagliatelle // the Terraform variable's name
}

// pools checks deployment.pools: a non-empty list of pools, each with a
// whole capacity of at least 1 and a known mode; a Managed pool sets
// neither account nor space, which onboarding supplies.
func (c *Cloud) pools(where string) ([]stagePool, error) {
	var raws []map[string]json.RawMessage
	if err := json.Unmarshal(c.Deployment["pools"], &raws); err != nil || len(raws) == 0 {
		return nil, invalid(where, "deployment.pools must list the pools, each with an explicit capacity")
	}
	out := make([]stagePool, 0, len(raws))
	for i, raw := range raws {
		pool := fmt.Sprintf("deployment.pools[%d]", i)
		if raw == nil {
			return nil, invalid(where, fmt.Sprintf("%s must be an object", pool))
		}
		b, _ := json.Marshal(raw) //nolint:errchkjson // a map of raw messages always marshals
		var p stagePool
		if err := json.Unmarshal(b, &p); err != nil {
			return nil, invalid(where, fmt.Sprintf("%s has a field of the wrong type", pool))
		}
		var capacity int
		if err := json.Unmarshal(p.Capacity, &capacity); err != nil || capacity < 1 || bytes.ContainsAny(p.Capacity, ".eE") {
			return nil, invalid(where, fmt.Sprintf("%s.capacity must be a whole number of at least 1", pool))
		}
		if !slices.Contains([]string{PoolManaged, PoolExisting, PoolPublic}, p.Mode) {
			return nil, invalid(where, fmt.Sprintf("%s.mode must be Managed, Existing or Public", pool))
		}
		if p.Mode == PoolManaged {
			var set []string
			for _, r := range managedPoolReserved {
				if _, ok := raw[r]; ok {
					set = append(set, r)
				}
			}
			if len(set) > 0 {
				return nil, invalid(where, fmt.Sprintf("%s: a Managed pool may not set %s; onboarding supplies them", pool, strings.Join(set, ", ")))
			}
		}
		c.Pools = append(c.Pools, Pool{Name: p.ResourceName, Mode: p.Mode, Capacity: capacity})
		out = append(out, p)
	}
	return out, nil
}

// PoolCapacity is the sum of the pools' capacities.
func (c Cloud) PoolCapacity() int {
	total := 0
	for _, p := range c.Pools {
		total += p.Capacity
	}
	return total
}

// setup checks the setup key: only pool_credentials, naming by absolute
// path a file for exactly the Existing and Public pools, each of which
// names its credentials Secret; and the deployment's namespace, which the
// Secrets are created in.
func (c *Cloud) setup(raw json.RawMessage, pools []stagePool, where string) (*Setup, error) {
	var s map[string]json.RawMessage
	if err := json.Unmarshal(raw, &s); err != nil || s == nil {
		return nil, invalid(where, "setup must be an object")
	}
	for k := range s {
		if k != "pool_credentials" {
			return nil, invalid(where, "setup takes only pool_credentials; onboarding mints the controller's key")
		}
	}
	var ns struct {
		Name       *string `json:"name"`
		SetupOwned *bool   `json:"setup_owned"` //nolint:tagliatelle // the Terraform variable's name
	}
	if err := json.Unmarshal(c.Deployment["namespace"], &ns); err != nil || ns.SetupOwned == nil {
		return nil, invalid(where, "setup needs deployment.namespace with setup_owned")
	}
	if ns.Name == nil || !label.MatchString(*ns.Name) {
		return nil, invalid(where, "deployment.namespace.name is missing or not a DNS label")
	}
	files := map[string]string{}
	if v, ok := s["pool_credentials"]; ok && string(v) != "null" {
		if err := json.Unmarshal(v, &files); err != nil {
			return nil, invalid(where, "setup.pool_credentials must map pool names to paths")
		}
	}
	for i, p := range pools {
		if p.CredentialsRef == nil || !label.MatchString(*p.CredentialsRef) {
			return nil, invalid(where, fmt.Sprintf("deployment.pools[%d].credentials_ref is missing or not a DNS label", i))
		}
		_, named := files[p.ResourceName]
		if (p.Mode != PoolManaged) != named {
			return nil, invalid(where, "setup.pool_credentials names exactly the Existing and Public pools")
		}
	}
	for name, path := range files {
		if !filepath.IsAbs(path) {
			return nil, invalid(where, fmt.Sprintf("setup.pool_credentials.%s is not an absolute path", name))
		}
	}
	return &Setup{Namespace: *ns.Name, PoolCredentials: files}, nil
}

// ReadSetup reads each pool's credentials file that s names: a private
// regular file of at most evidence.PrivateFileLimit bytes mapping names to
// nonempty strings. It returns them by pool.
func ReadSetup(s *Setup) (map[string]map[string]string, error) {
	out := make(map[string]map[string]string, len(s.PoolCredentials))
	for _, pool := range slices.Sorted(maps.Keys(s.PoolCredentials)) {
		path := s.PoolCredentials[pool]
		if !filepath.IsAbs(path) {
			return nil, fmt.Errorf("%w: setup.pool_credentials.%s is not an absolute path", ErrInputs, pool)
		}
		v, err := evidence.ReadPrivate(path, "the credentials file of pool "+pool)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInputs, err)
		}
		out[pool] = v
	}
	return out, nil
}

// ClusterName is the worker cluster's name: in existing mode the cluster
// the inputs adopt, and in create mode prefix and the owner's short ID, so
// a cleanup that knows only the owner finds it and two runs never share
// one.
func (c Cloud) ClusterName(owner, prefix string) string {
	if c.clusterMode == ClusterExisting {
		return c.clusterName
	}
	return prefix + journal.ShortID(owner)
}

// DomainName is the hosting deployment's public name: the owner's short ID
// in zone, so each run's certificate and records are its own.
func DomainName(owner, zone string) string {
	return journal.ShortID(owner) + "." + strings.TrimSuffix(zone, ".")
}

// dnsZone is a hosting root's DNS zone variable that is an object naming
// the zone.
type dnsZone struct {
	Name string `json:"name"`
}

// Zone is the name of the DNS zone the hosting deployment's domain lives
// in, or an error for a cloud that does not host the deployment.
func (c Cloud) Zone() (string, error) {
	if c.zone == "" {
		return "", fmt.Errorf("%w: %s does not host the deployment", ErrInputs, c.Cloud)
	}
	return c.zone, nil
}

// hostingZone reads the zone's name from hosting.zone_name, for a root
// whose zone variable holds an ID, or from hosting.dns_zone's name, for one
// whose zone variable is an object.
func hostingZone(hosting map[string]json.RawMessage, where string) (string, error) {
	var name string
	if raw, ok := hosting["zone_name"]; ok {
		if err := json.Unmarshal(raw, &name); err != nil {
			name = ""
		}
	} else if raw, ok := hosting["dns_zone"]; ok {
		var z dnsZone
		if err := json.Unmarshal(raw, &z); err == nil {
			name = z.Name
		}
	}
	name = strings.TrimSuffix(name, ".")
	if !dnsName.MatchString(name) {
		return "", invalid(where, "hosting names no DNS zone: set zone_name, or dns_zone.name where the root takes the zone as an object")
	}
	return name, nil
}

// dnsName is a lowercase DNS name of at least two labels.
var dnsName = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

// Existing reports whether the inputs adopt an existing worker cluster
// rather than create one.
func (c Cloud) Existing() bool { return c.clusterMode == ClusterExisting }
