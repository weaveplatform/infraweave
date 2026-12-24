package managedcloudplatform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/github"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/inputs"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/tunnel"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/githubapp"
)

// ReviewFile is the review preflight writes in the run directory: what a
// reviewer reads before approving a billable run.
const ReviewFile = "review.json"

// ClusterNamePrefix starts every worker cluster a run creates.
const ClusterNamePrefix = "iw-workers-"

// ErrPreflight is returned when a cloud run has a problem before anything
// is applied.
var ErrPreflight = errors.New("managed cloud platform preflight failed; nothing was applied")

// OK is a check's verdict when it found no problem.
const OK = "ok"

// NotChecked is the verdict of a cloud's check that an earlier problem of
// the same cloud left without the input it needs.
const NotChecked = "not checked"

// Settings are what a run of the managed cloud platform starts from.
type Settings struct {
	// CloudInputs are the <cloud>=<absolute path> inputs files.
	CloudInputs []string
	// WorkerArtifacts and ServerImage are the release pins.
	WorkerArtifacts, ServerImage string
	// JobTimeoutMinutes is the CI job's timeout.
	JobTimeoutMinutes int
	// CapabilityProfiles is the run's selection; empty is every
	// capability profile the environment lists.
	CapabilityProfiles []string
	// Terraform and Docker are the executables New gives the Platform.
	Terraform, Docker string
	// RunState is the run-state store's URI, s3://<bucket> or
	// file:///<directory>, that New's Platform opens; RunStateRole the role
	// the S3 store assumes, and RunStateRegion its bucket's region.
	RunState, RunStateRole, RunStateRegion string
	// Coverage deploys the -cover server and worker images CoverImages
	// name, the images.json files their publications upload, and collects
	// the deployment's coverage after each capability profile.
	Coverage    bool
	CoverImages []string
	// FIPS deploys every server and worker controller with FIPSVariable
	// set to FIPSMode and, after the capability profiles, holds each to
	// that mode and the test binary's certified module; RunSuite sets it
	// from the run's --fips.
	FIPS bool
	// RunDeploysIntoClouds are the run-deploys-into clouds whose
	// credential federation roots a run of cloud-credential-federation
	// applies; empty is every one its file declares. RunSuite sets it from
	// the run's --run-deploys-into-cloud.
	RunDeploysIntoClouds []string
	// VersionControlProviders are the providers a run of
	// vcs-provider-integration reaches; empty is every one its file
	// declares. RunSuite sets it from the run's --version-control-provider.
	VersionControlProviders []string
}

// Resolver resolves the name servers of the hosting environment's DNS zone.
type Resolver interface {
	LookupNS(ctx context.Context, name string) ([]*net.NS, error)
}

// NoNameServerError is a resolver's answer that exists and holds no name
// server: a zone that is not delegated.
type NoNameServerError struct {
	Resolver, Status string
}

func (e *NoNameServerError) Error() string { return e.Resolver + " answered " + e.Status }

// PublicNameServers is the Resolver preflight asks by default: public
// DNS-over-HTTPS APIs, never the runner's own resolver, whose proxy may
// not forward an NS query. A zone resolves only when every resolver
// answers name servers for it, so one resolver's view does not decide.
type PublicNameServers struct {
	// Resolvers are asked in order; nil is tunnel.PublicDoH.
	Resolvers []tunnel.DoH
}

// LookupNS returns the name servers of every resolver's answer for name.
// It fails at the first resolver that cannot be asked or answers another
// status, naming it and the status,, and with a NoNameServerError at
// one that answers NOERROR with no name server.
func (r PublicNameServers) LookupNS(ctx context.Context, name string) ([]*net.NS, error) {
	resolvers := r.Resolvers
	if resolvers == nil {
		resolvers = tunnel.PublicDoH()
	}
	var out []*net.NS
	for _, d := range resolvers {
		servers, status, err := d.NameServers(ctx, name)
		switch {
		case err != nil:
			return nil, err //nolint:wrapcheck // the resolver names itself
		case len(servers) == 0 && strings.HasPrefix(status, "NOERROR"):
			return nil, &NoNameServerError{Resolver: d.Label, Status: status}
		case len(servers) == 0:
			return nil, fmt.Errorf("%s answered %s", d.Label, status) //nolint:err113 // the answer's status is the error
		}
		for _, s := range servers {
			out = append(out, &net.NS{Host: s})
		}
	}
	return out, nil
}

// StateProbe proves the run state store accepts the run: it writes, reads
// and deletes runs/<owner>/preflight.
type StateProbe interface {
	Probe(ctx context.Context, owner string) error
}

// Bounds are the environment's bounds as review.json records them, what
// the run requests of them and every rule the request breaks.
type Bounds struct {
	Parallelism      int      `json:"parallelism"`
	TTLMinutes       int      `json:"ttlMinutes"`
	VCPUs            int      `json:"vcpus"`
	PoolCapacity     int      `json:"poolCapacity"`
	ProvisionSeconds int      `json:"provisionSeconds"`
	ReadinessSeconds int      `json:"readinessSeconds"`
	CleanupSeconds   int      `json:"cleanupSeconds"`
	Request          Request  `json:"request"`
	Problems         []string `json:"problems"`
}

// reviewBounds are b as review.json records them, before the request is
// checked.
func reviewBounds(b capabilityprofile.Bounds) Bounds {
	return Bounds{
		Parallelism: b.Parallelism, TTLMinutes: b.TTLMinutes, VCPUs: b.VCPUs, PoolCapacity: b.PoolCapacity,
		ProvisionSeconds: b.ProvisionSeconds, ReadinessSeconds: b.ReadinessSeconds, CleanupSeconds: b.CleanupSeconds,
		Problems: []string{},
	}
}

// ReleaseReview is what the run pins, and every problem reading it.
type ReleaseReview struct {
	Problems          []string `json:"problems"`
	ModuleRevision    string   `json:"moduleRevision,omitempty"`
	ArtifactsRevision string   `json:"artifactsRevision,omitempty"`
	ServerImage       string   `json:"serverImage,omitempty"`
	// Coverage is a run that deploys the -cover images and collects their
	// coverage; ServerImage and ControllerImage are then the -cover ones.
	Coverage        bool   `json:"coverage,omitempty"`
	ControllerImage string `json:"controllerImage,omitempty"`
}

// CloudReview is one cloud's checks, each OK, NotChecked or its problem,
// and its problems.
type CloudReview struct {
	Roots       string   `json:"roots"`
	Inputs      string   `json:"inputs"`
	Credentials string   `json:"credentials"`
	Quota       string   `json:"quota"`
	Cluster     string   `json:"cluster"`
	Problems    []string `json:"problems"`
}

// Review is review.json: every check of a cloud run and what it found.
type Review struct {
	Schema             int    `json:"schema"`
	HostingEnvironment string `json:"hostingEnvironment"`
	DefinitionSHA256   string `json:"definitionSha256"`
	Bounds             Bounds `json:"bounds"`
	// Problems are those of the hosting environment itself: no managed
	// cloud platform, no provider for its cloud, or unusable inputs
	// arguments.
	Problems      []string               `json:"problems"`
	Release       ReleaseReview          `json:"release"`
	Tools         []string               `json:"tools"`
	Clouds        map[string]CloudReview `json:"clouds"`
	RunState      string                 `json:"runState"`
	Zone          string                 `json:"zone"`
	Prerequisites map[string]string      `json:"prerequisites"`
	// VersionControlProviders are OK or why the deployment cannot run
	// against each provider a run of vcs-provider-integration reaches.
	VersionControlProviders map[string]string `json:"versionControlProviders,omitempty"`
	// ConcurrentTotal is what every cloud hosting environment holds when
	// they run at once, which each cloud's quotas must allow; it is never
	// a problem, since the bounds a run is refused on are per run.
	ConcurrentTotal ConcurrentTotal `json:"concurrentTotal"`
	Passed          bool            `json:"passed"`
}

// Lines are r's problems, each prefixed by where it was found, in a
// stable order.
func (r Review) Lines() []string {
	var out []string
	add := func(where string, problems ...string) {
		for _, p := range problems {
			out = append(out, where+": "+p)
		}
	}
	add(r.HostingEnvironment, r.Problems...)
	add("bounds", r.Bounds.Problems...)
	add("release", r.Release.Problems...)
	add("tools", r.Tools...)
	for _, cloud := range slices.Sorted(maps.Keys(r.Clouds)) {
		add(cloud, r.Clouds[cloud].Problems...)
	}
	if r.RunState != OK {
		add("run state", r.RunState)
	}
	if r.Zone != OK {
		add("zone", r.Zone)
	}
	for _, name := range slices.Sorted(maps.Keys(r.Prerequisites)) {
		if v := r.Prerequisites[name]; v != OK {
			add(name, v)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(r.VersionControlProviders)) {
		if v := r.VersionControlProviders[name]; v != OK {
			add(name, v)
		}
	}
	return out
}

// found is what a review read on its way: the inputs of every cloud whose
// file passed, which name what review.json must redact, and the Terraform
// version.
type found struct {
	inputs    map[string]inputs.Cloud
	terraform string
}

// Review runs every check of a cloud run of r's hosting environment and
// reports every problem: it never stops at the first, and never skips a
// cloud.
func (p *Platform) Review(ctx context.Context, r testinfrastructure.Run) (Review, error) {
	rv, _ := p.review(ctx, r)
	return rv, nil
}

func (p *Platform) review(ctx context.Context, r testinfrastructure.Run) (Review, found) {
	rv := Review{
		Schema: 1, HostingEnvironment: r.Suite.HostingEnvironment, Problems: []string{}, Tools: []string{},
		Release: ReleaseReview{Problems: []string{}}, Clouds: map[string]CloudReview{}, Prerequisites: map[string]string{},
		RunState: NotChecked, Zone: NotChecked, Bounds: Bounds{Problems: []string{}}, ConcurrentTotal: p.concurrentTotal(),
	}
	f := found{inputs: map[string]inputs.Cloud{}}
	env, err := p.environment(r.Suite.HostingEnvironment)
	if err != nil || env.ManagedCloudPlatform == nil {
		rv.Problems = append(rv.Problems, "the hosting environment describes no managed cloud platform")
		return rv, f
	}
	m := env.ManagedCloudPlatform
	rv.DefinitionSHA256 = env.Digest
	rv.Bounds = reviewBounds(m.Bounds)
	if _, err := p.providers().Lookup(r.Suite.HostingEnvironment); err != nil {
		rv.Problems = append(rv.Problems, "no provider is registered for the hosting environment's cloud")
	}
	if problem := p.coverageWired(ctx, r.Suite.HostingEnvironment); problem != "" {
		rv.Problems = append(rv.Problems, problem)
	}
	f.terraform = p.tools(ctx, &rv)
	p.release(ctx, &rv)
	declared := p.clouds(ctx, r, m, &rv, f.inputs)
	p.bounds(m, declared, f.inputs, &rv)
	p.runState(ctx, r, &rv)
	p.zone(ctx, r, f.inputs, &rv)
	p.prerequisites(ctx, r.Suite.HostingEnvironment, m, f.inputs, &rv)
	p.reviewVersionControlProviders(r.Suite.HostingEnvironment, m, &rv)
	rv.Passed = len(rv.Lines()) == 0
	return rv, f
}

// environment returns the environment.yaml of the hosting environment
// name.
func (p *Platform) environment(name string) (capabilityprofile.Environment, error) {
	if p.Environment != nil {
		return p.Environment(name)
	}
	c, err := capabilityprofile.Load()
	if err != nil {
		return capabilityprofile.Environment{}, fmt.Errorf("the catalogue: %w", err)
	}
	return c.Environment(name) //nolint:wrapcheck // the catalogue names the environment
}

func (p *Platform) providers() *provider.Registry {
	if p.Providers != nil {
		return p.Providers
	}
	return &provider.Registry{}
}

func (p *Platform) commands() command.Runner {
	if p.Commands != nil {
		return p.Commands
	}
	return command.Exec{}
}

func (p *Platform) terraformPath() string {
	if p.Terraform != "" {
		return p.Terraform
	}
	return "terraform"
}

func (p *Platform) getenv() func(string) string {
	if p.Getenv != nil {
		return p.Getenv
	}
	return os.Getenv
}

// tools checks the pinned Terraform and every provider's executables on
// PATH, and returns the Terraform version it found.
func (p *Platform) tools(ctx context.Context, rv *Review) string {
	version, err := terraform.Version(ctx, p.commands(), p.terraformPath())
	switch {
	case err != nil:
		rv.Tools = append(rv.Tools, fmt.Sprintf("Terraform %s, the release test/deps pins, could not be run: %v", deps.Terraform.Version, err))
	case version != deps.Terraform.Version:
		rv.Tools = append(rv.Tools, fmt.Sprintf("Terraform %s is on PATH; test/deps pins %s", version, deps.Terraform.Version))
	}
	lookup := p.Lookup
	if lookup == nil {
		lookup = exec.LookPath
	}
	seen := map[string]bool{}
	for _, id := range p.providers().IDs() {
		pr, err := p.providers().Lookup(id)
		if err != nil {
			continue
		}
		for _, tool := range pr.Tools() {
			if seen[tool] {
				continue
			}
			seen[tool] = true
			if _, err := lookup(tool); err != nil {
				rv.Tools = append(rv.Tools, fmt.Sprintf("%s, which the %s provider runs, is not on PATH", tool, id))
			}
		}
	}
	return version
}

// release reads the run's release pins.
func (p *Platform) release(ctx context.Context, rv *Review) {
	rel, err := p.readRelease(ctx)
	if err != nil {
		rv.Release.Problems = append(rv.Release.Problems, err.Error())
		return
	}
	var revision string
	if err := json.Unmarshal(rel.Artifacts()["revision"], &revision); err != nil {
		rv.Release.Problems = append(rv.Release.Problems, "the worker artifacts name no revision")
	}
	rv.Release.ModuleRevision, rv.Release.ArtifactsRevision, rv.Release.ServerImage = rel.ModuleRevision, revision, rel.ServerImage
	rv.Release.Coverage = p.Settings.Coverage
	_ = json.Unmarshal(rel.Artifacts()["controller_image"], &rv.Release.ControllerImage)
}

// readInputs reads one cloud's inputs file.
func (p *Platform) readInputs(path, cloud string, hosting bool, keys []provider.Key) (inputs.Cloud, error) {
	if p.ReadInputs != nil {
		return p.ReadInputs(path, cloud, hosting, keys)
	}
	return inputs.Read(path, cloud, hosting, keys) //nolint:wrapcheck // inputs names the file's problem
}

// declaredVCPUs are the vCPUs the cluster inputs of each worker pool cloud
// declare, and every problem reading them.
type declaredVCPUs struct {
	vcpus    map[string]int
	problems []string
}

// clouds checks every worker pool cloud, the hosting environment's own
// among them, records in read the inputs of each whose file passed, and
// returns the vCPUs their clusters declare.
func (p *Platform) clouds(ctx context.Context, r testinfrastructure.Run, m *capabilityprofile.ManagedCloudPlatform, rv *Review, read map[string]inputs.Cloud) declaredVCPUs {
	declared := declaredVCPUs{vcpus: map[string]int{}}
	files, outside, err := cloudFiles(p.Settings.CloudInputs, m.WorkerPoolClouds)
	if err != nil {
		rv.Problems = append(rv.Problems, err.Error())
	}
	for _, cloud := range outside {
		rv.Clouds[cloud] = CloudReview{
			Roots: NotChecked, Inputs: NotChecked, Credentials: NotChecked, Quota: NotChecked, Cluster: NotChecked,
			Problems: []string{"inputs name a cloud the hosting environment does not use"},
		}
	}
	for _, cloud := range m.WorkerPoolClouds {
		c := CloudReview{Roots: OK, Inputs: NotChecked, Credentials: NotChecked, Quota: NotChecked, Cluster: NotChecked, Problems: []string{}}
		hosting := cloud == r.Suite.HostingEnvironment
		if missing := p.missingLocks(m, cloud, hosting); len(missing) > 0 {
			c.fail(&c.Roots, "the committed roots lack "+strings.Join(missing, ", "))
		}
		if in, ok := p.cloud(ctx, r.Owner, cloud, files[cloud], hosting, m.Bounds, &c, &declared); ok {
			read[cloud] = in
		}
		rv.Clouds[cloud] = c
	}
	return declared
}

// fail records problem as field's verdict and among c's problems.
func (c *CloudReview) fail(field *string, problem string) {
	*field = problem
	c.Problems = append(c.Problems, problem)
}

// familyQuota is a provider whose clouds also refuse a cluster on the
// quota of each node size's virtual machine family, which azure's AKS
// does even when the region's total headroom suffices. FamilyQuota's
// error names the family that is short.
type familyQuota interface {
	FamilyQuota(ctx context.Context, ids provider.Identifiers, cluster map[string]json.RawMessage) error
}

// awsVCPUs is the most vCPUs a run's worker cluster uses on aws, two
// 2-vCPU nodes, which EKS Auto Mode starts only as Pods need them.
const awsVCPUs = 4

// vcpusNeeded is the vCPU quota headroom a run needs in cloud before it
// starts: the bound where the cluster declares its nodes, and on aws, which
// declares none, what its nodes use.
func vcpusNeeded(cloud string, b capabilityprofile.Bounds) int {
	if cloud == "aws" {
		return min(awsVCPUs, b.VCPUs)
	}
	return b.VCPUs
}

// cloud checks one worker pool cloud's inputs, then its credentials, then
// its quota, the quota of its node sizes' families where its provider
// reads them, its cluster and the vCPUs its cluster inputs declare,
// recorded in d, and reports whether its inputs file passed.
func (p *Platform) cloud(ctx context.Context, owner, cloud, path string, hosting bool, b capabilityprofile.Bounds, c *CloudReview, d *declaredVCPUs) (inputs.Cloud, bool) {
	pr, err := p.providers().Lookup(cloud)
	switch {
	case err != nil:
		c.fail(&c.Inputs, "no provider is registered for the cloud")
		return inputs.Cloud{}, false
	case path == "":
		c.fail(&c.Inputs, "no private inputs file was supplied")
		return inputs.Cloud{}, false
	}
	in, err := p.readInputs(path, cloud, hosting, pr.IdentifierKeys())
	if err != nil {
		c.fail(&c.Inputs, err.Error())
		return inputs.Cloud{}, false
	}
	c.Inputs = OK
	ids := provider.Identifiers(in.Identifiers)
	if err := pr.Refresh(ctx); err != nil {
		c.fail(&c.Credentials, "the credentials could not be renewed: "+err.Error())
		return in, true
	}
	if err := pr.VerifyIdentity(ctx, ids); err != nil {
		c.fail(&c.Credentials, "the credentials are missing or resolve to another account: "+err.Error())
		return in, true
	}
	c.Credentials = OK
	switch n, ok, err := pr.DeclaredVCPUs(ctx, ids, in.Cluster); {
	case err != nil:
		d.problems = append(d.problems, fmt.Sprintf("vcpus: %s's declared vCPUs could not be read: %v", cloud, err))
	case ok:
		d.vcpus[cloud] = n
	}
	available, err := pr.AvailableVCPUs(ctx, ids)
	switch {
	case err != nil:
		c.fail(&c.Quota, "the vCPU quota could not be read: "+err.Error())
	case available < vcpusNeeded(cloud, b):
		c.fail(&c.Quota, fmt.Sprintf("the vCPU quota headroom is %d, below the %d a run needs", available, vcpusNeeded(cloud, b)))
	default:
		c.Quota = OK
	}
	if fq, ok := pr.(familyQuota); ok && c.Quota == OK {
		if err := fq.FamilyQuota(ctx, ids, in.Cluster); err != nil {
			c.fail(&c.Quota, err.Error())
		}
	}
	state, err := pr.Cluster(ctx, ids, in.ClusterName(owner, ClusterNamePrefix))
	switch {
	case err != nil:
		c.fail(&c.Cluster, "the cluster could not be read: "+err.Error())
	case in.Existing() && state != provider.ClusterReady:
		c.fail(&c.Cluster, "the existing cluster the inputs name is not accessible and ready")
	case !in.Existing() && state != provider.ClusterAbsent:
		c.fail(&c.Cluster, "a cluster of the run's derived name already exists")
	default:
		c.Cluster = OK
	}
	return in, true
}

// cloudFiles maps the inputs arguments of clouds to their files, checked
// by inputs.ParseArguments, and returns apart the clouds outside clouds an
// argument names. A cloud no argument names has no file, which its own
// review reports.
func cloudFiles(args, clouds []string) (map[string]string, []string, error) {
	var in, named, outside []string
	for _, a := range args {
		cloud, _, _ := strings.Cut(a, "=")
		if cloud != "" && !slices.Contains(clouds, cloud) {
			if !slices.Contains(outside, cloud) {
				outside = append(outside, cloud)
			}
			continue
		}
		in = append(in, a)
		if !slices.Contains(named, cloud) {
			named = append(named, cloud)
		}
	}
	files, err := inputs.ParseArguments(in, named)
	if err != nil {
		return map[string]string{}, outside, err //nolint:wrapcheck // inputs names the argument at fault
	}
	return files, outside, nil
}

// EnvGitHubActions is true in a GitHub Actions job.
const EnvGitHubActions = "GITHUB_ACTIONS"

// bounds records what the run requests of m's bounds, from the inputs
// read and the vCPUs their clusters declare, and every rule it breaks.
func (p *Platform) bounds(m *capabilityprofile.ManagedCloudPlatform, declared declaredVCPUs, read map[string]inputs.Cloud, rv *Review) {
	req := Request{
		WorkerPoolClouds: slices.Clone(m.WorkerPoolClouds), PoolCapacity: map[string]int{}, DeclaredVCPUs: declared.vcpus,
		JobTimeoutMinutes: p.Settings.JobTimeoutMinutes, InWorkflow: p.getenv()(EnvGitHubActions) == "true",
	}
	for cloud, in := range read {
		req.PoolCapacity[cloud] = in.PoolCapacity()
	}
	rv.Bounds.Request = req
	rv.Bounds.Problems = append(rv.Bounds.Problems, declared.problems...)
	rv.Bounds.Problems = append(rv.Bounds.Problems, CheckBounds(m.Bounds, req)...)
}

// concurrentTotal is Concurrent of every hosting environment whose
// environment.yaml can be read; one that cannot has no managed cloud
// platform to add.
func (p *Platform) concurrentTotal() ConcurrentTotal {
	var envs []capabilityprofile.Environment
	for _, name := range capabilityprofile.HostingEnvironments {
		if e, err := p.environment(name); err == nil {
			envs = append(envs, e)
		}
	}
	return Concurrent(envs)
}

// missingLocks names the files of cloud's roots, and on the hosting cloud
// of the roots of no cloud, that are not committed: versions.tf and
// .terraform.lock.hcl pin what every apply installs.
func (p *Platform) missingLocks(m *capabilityprofile.ManagedCloudPlatform, cloud string, hosting bool) []string {
	var missing []string
	for _, root := range m.Roots {
		if root.WorkerPoolCloud != cloud && (root.WorkerPoolCloud != "" || !hosting) {
			continue
		}
		for _, name := range []string{"versions.tf", ".terraform.lock.hcl"} {
			info, err := os.Stat(filepath.Join(p.Root, filepath.FromSlash(root.Path), name))
			if err != nil || !info.Mode().IsRegular() {
				missing = append(missing, root.Path+"/"+name)
			}
		}
	}
	return missing
}

// runState probes the run state store. A platform with no store
// configured has nothing to probe.
func (p *Platform) runState(ctx context.Context, r testinfrastructure.Run, rv *Review) {
	if p.Store == nil {
		rv.RunState = OK
		return
	}
	store, err := p.Store(ctx)
	if err != nil {
		rv.RunState = "the run state store could not be opened: " + err.Error()
		return
	}
	if err := store.Probe(ctx, r.Owner); err != nil {
		rv.RunState = "the run state store refused runs/<owner>/preflight: " + err.Error()
		return
	}
	rv.RunState = OK
}

// zone resolves the DNS zone the hosting cloud's inputs name.
func (p *Platform) zone(ctx context.Context, r testinfrastructure.Run, read map[string]inputs.Cloud, rv *Review) {
	hosting, ok := read[r.Suite.HostingEnvironment]
	if !ok {
		rv.Zone = "the DNS zone is unknown until the hosting cloud's inputs pass"
		return
	}
	zone, err := hosting.Zone()
	if err != nil {
		rv.Zone = err.Error()
		return
	}
	var resolver Resolver = PublicNameServers{}
	if p.Resolver != nil {
		resolver = p.Resolver
	}
	ns, err := resolver.LookupNS(ctx, zone)
	var none *NoNameServerError
	switch {
	case errors.As(err, &none):
		rv.Zone = "the DNS zone " + zone + " has no name server: " + none.Error()
	case err != nil:
		rv.Zone = "the DNS zone " + zone + " does not resolve: " + err.Error()
	case len(ns) == 0:
		rv.Zone = "the DNS zone " + zone + " has no name server"
	default:
		rv.Zone = OK
	}
}

// prerequisites checks every prerequisite the selection requires; a name
// with no implementation is a problem, never a pass. A RunPrerequisite
// reads the hosting environment and the inputs read, the clouds' whose
// files passed.
func (p *Platform) prerequisites(ctx context.Context, hosting string, m *capabilityprofile.ManagedCloudPlatform, read map[string]inputs.Cloud, rv *Review) {
	registered := p.Prerequisites
	if registered == nil {
		registered = Registered()
	}
	for _, name := range m.Required(p.Settings.CapabilityProfiles) {
		pre, ok := registered[name]
		if !ok {
			rv.Prerequisites[name] = "no check is registered for it"
			continue
		}
		err := pre.Check(ctx, p.getenv())
		if run, ok := pre.(RunPrerequisite); ok {
			err = run.CheckRun(ctx, PrerequisiteRun{Getenv: p.getenv(), HostingEnvironment: hosting, Inputs: read, WorkerPoolClouds: m.WorkerPoolClouds})
		}
		if err != nil {
			rv.Prerequisites[name] = err.Error()
			continue
		}
		rv.Prerequisites[name] = OK
	}
}

// redactedNames are the variables whose values review.json never shows:
// the GitHub organization's login, the GitLab group's path and the parked
// hook URL.
var redactedNames = []string{github.EnvOrganization, EnvGitLabGroup, githubapp.EnvParkedURL}

// redactor replaces, for every cloud whose inputs were read, the
// identifiers evidence redacts and the value of each identifier its
// provider requires: a provider requires the identifier that names the
// account, whatever its key. It also replaces the values of redactedNames.
func (p *Platform) redactor(f found) *evidence.Redactor {
	red := &evidence.Redactor{}
	for _, cloud := range slices.Sorted(maps.Keys(f.inputs)) {
		ids := f.inputs[cloud].Identifiers
		red.Identifiers(ids)
		pr, err := p.providers().Lookup(cloud)
		if err != nil {
			continue
		}
		for _, k := range pr.IdentifierKeys() {
			if !k.Optional && !slices.Contains(evidence.Redacted, k.Name) {
				red.Secret(ids[k.Name], "["+k.Name+"]")
			}
		}
	}
	for _, name := range redactedNames {
		red.Secret(p.getenv()(name), "["+name+"]")
	}
	return red
}

// Preflight reviews r, writes the redacted review.json to r's directory,
// prints each problem, and fails with ErrPreflight, stating their number,
// when there is any.
func (p *Platform) Preflight(ctx context.Context, r testinfrastructure.Run) (testinfrastructure.Prerequisites, error) {
	rv, f := p.review(ctx, r)
	red := p.redactor(f)
	text, err := red.RedactJSON(rv)
	if err != nil {
		return testinfrastructure.Prerequisites{}, fmt.Errorf("render %s: %w", ReviewFile, err)
	}
	if err := journal.WriteJSON(filepath.Join(r.Directory, ReviewFile), json.RawMessage(text)); err != nil {
		return testinfrastructure.Prerequisites{}, err //nolint:wrapcheck // journal names the file
	}
	lines := rv.Lines()
	if r.Progress != nil {
		for _, line := range lines {
			r.Progress.Line("preflight", red.Redact(line))
		}
	}
	if !rv.Passed {
		return testinfrastructure.Prerequisites{}, fmt.Errorf("%w: %d problems", ErrPreflight, len(lines))
	}
	return testinfrastructure.Prerequisites{TerraformVersion: f.terraform}, nil
}
