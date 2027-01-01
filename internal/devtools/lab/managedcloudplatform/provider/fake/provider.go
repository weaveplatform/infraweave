package fake

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/ciidentity"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
)

// The fake's resource kinds, in the order a reap deletes them: a
// namespace lives in a cluster, and the platform outlives both.
const (
	KindNamespace = "namespace"
	KindCluster   = "cluster"
	KindPlatform  = "platform"
)

// KindGitHubRepository is a repository of the test GitHub organization,
// which the run-sources fixture root keeps in the hosting cloud's
// directory without labels, so no owner search or reap of the cloud
// lists it: GitHub, not the cloud, reads it back.
const KindGitHubRepository = "github-repository"

// ClusterReadyState is the state of a cluster record that serves.
const ClusterReadyState = "ready"

// CloudDirectoriesVariable is the variable the fixture roots read each
// fake cloud's directory from: a map from a provider's ID to its Cloud's
// directory, to which each provider's Environment adds its own. A run's
// every Terraform command starts with every provider's environment, so
// one map lets each stage write its own cloud, and each provider read
// back only its own, as a real cloud's owner search is its account's.
const CloudDirectoriesVariable = "fake_cloud_directories"

// The identifiers of a fake cloud: the account its resources live in and
// an optional location.
const (
	AccountKey  = "account"
	LocationKey = "location"
)

var (
	// ErrIdentity is returned by VerifyIdentity for credentials that
	// resolve to another account.
	ErrIdentity = errors.New("credentials resolve to a different account than the identifiers")
	// ErrDeletionOrder is returned by Delete for a kind a reap never
	// deletes.
	ErrDeletionOrder = errors.New("the kind is outside the deletion order")
)

// Provider is the fake cloud's provider.Provider, provider.Reaper and
// provider.Unlabelled over a Cloud. Its faults are programmed by
// Unavailable, Lag, VCPUs and Hide, and its credentials by SignIn.
type Provider struct {
	id    string
	cloud *Cloud

	mu          sync.Mutex
	identity    provider.Identifiers
	unavailable map[string]int
	lag         map[string]int
	lagging     map[string]int
	hidden      map[string]bool
	available   int
	running     int
	refreshes   int
	renewals    []time.Time
	audit       []provider.AuditRecord
	noAudit     bool
	restarted   func()
}

var _ interface {
	provider.Provider
	provider.Reaper
	provider.Unlabelled
} = (*Provider)(nil)

// New returns the fake provider of the cloud id over c, whose credentials
// resolve to no account until SignIn.
func New(id string, c *Cloud) *Provider {
	return &Provider{
		id: id, cloud: c,
		unavailable: map[string]int{}, lag: map[string]int{}, lagging: map[string]int{}, hidden: map[string]bool{},
	}
}

// SignIn makes the caller's credentials resolve to ids.
func (p *Provider) SignIn(ids provider.Identifiers) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.identity = ids
}

// Unavailable makes the next call of the method called method, such as
// "Owned", return provider.ErrUnavailable.
func (p *Provider) Unavailable(method string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.unavailable[method]++
}

// Lag makes a removed resource of kind still returned by the next n calls
// of Owned, as a tag search that has not caught up with a delete.
func (p *Provider) Lag(kind string, n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lag[kind] = n
}

// VCPUs sets the quota headroom AvailableVCPUs returns and the vCPUs
// RunningVCPUs returns.
func (p *Provider) VCPUs(available, running int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.available, p.running = available, running
}

// Hide makes Owned and LabResources never return kind, which only Present
// reads back, as a cloud whose kind carries no labels.
func (p *Provider) Hide(kind string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.hidden[kind] = true
}

// Renewals are the times Refresh was called, in or outside a job that
// may mint tokens.
func (p *Provider) Renewals() []time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.renewals)
}

// Refreshes is how many tokens Refresh fetched.
func (p *Provider) Refreshes() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.refreshes
}

// fault returns provider.ErrUnavailable once for each Unavailable(method).
func (p *Provider) fault(method string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.unavailable[method] > 0 {
		p.unavailable[method]--
		return fmt.Errorf("%w: the fake cloud refused %s", provider.ErrUnavailable, method)
	}
	return nil
}

// ID is the id New was given.
func (p *Provider) ID() string { return p.id }

// TerraformName is the ID: the fixture roots accept any provider name.
func (p *Provider) TerraformName() string { return p.id }

// Tools are none: the fake runs no command line tool.
func (p *Provider) Tools() []string { return []string{} }

// IdentifierKeys are the account, an optional location and an optional
// federation project number, which a gcp target's worker audience
// names, so a fake cloud can stand in for the gcp relying parties.
func (p *Provider) IdentifierKeys() []provider.Key {
	return []provider.Key{
		{Name: AccountKey, Pattern: regexp.MustCompile(`^[a-z0-9][a-z0-9-]{2,39}$`)},
		{Name: LocationKey, Pattern: regexp.MustCompile(`^[a-z0-9-]{2,30}$`), Optional: true},
		{Name: provider.GCPFederationProjectNumberKey, Pattern: regexp.MustCompile(`^[0-9]+$`), Optional: true},
	}
}

// Environment is base with the fake cloud's directory added under the ID
// to the fixture roots' fake_cloud_directories variable, which base may
// already hold for other clouds.
func (p *Provider) Environment(base []string) []string {
	name := "TF_VAR_" + CloudDirectoriesVariable
	directories := map[string]string{}
	out := make([]string, 0, len(base)+1)
	for _, kv := range base {
		k, v, _ := strings.Cut(kv, "=")
		if k != name {
			out = append(out, kv)
			continue
		}
		_ = json.Unmarshal([]byte(v), &directories)
	}
	directories[p.id] = p.cloud.Directory
	raw, _ := json.Marshal(directories) //nolint:errchkjson // a map of strings always encodes
	return append(out, name+"="+string(raw))
}

// Refresh fetches a token for the cloud's ID from the job's token
// endpoint, and does nothing outside a job that may mint tokens.
func (p *Provider) Refresh(ctx context.Context) error {
	p.mu.Lock()
	p.renewals = append(p.renewals, time.Now())
	p.mu.Unlock()
	if err := p.fault("Refresh"); err != nil {
		return err
	}
	src, err := ciidentity.FromEnviron(os.Environ())
	if errors.Is(err, ciidentity.ErrNoTokenEndpoint) {
		return nil
	}
	if _, err := src.Token(ctx, p.id); err != nil {
		return fmt.Errorf("%w: %w", provider.ErrUnavailable, err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.refreshes++
	return nil
}

// VerifyIdentity fails unless ids are valid and name the account SignIn
// made the credentials resolve to.
func (p *Provider) VerifyIdentity(_ context.Context, ids provider.Identifiers) error {
	if err := provider.CheckIdentifiers(p.IdentifierKeys(), ids); err != nil {
		return fmt.Errorf("verify identity: %w", err)
	}
	if err := p.fault("VerifyIdentity"); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.identity == nil || p.identity[AccountKey] != ids[AccountKey] {
		return ErrIdentity
	}
	return nil
}

// AvailableVCPUs is the headroom VCPUs set.
func (p *Provider) AvailableVCPUs(context.Context, provider.Identifiers) (int, error) {
	if err := p.fault("AvailableVCPUs"); err != nil {
		return 0, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.available, nil
}

// DeclaredVCPUs reads the cluster inputs' vcpus, which the fixture
// inputs do not declare.
func (p *Provider) DeclaredVCPUs(_ context.Context, _ provider.Identifiers, cluster map[string]json.RawMessage) (int, bool, error) {
	if err := p.fault("DeclaredVCPUs"); err != nil {
		return 0, false, err
	}
	raw, ok := cluster["vcpus"]
	if !ok {
		return 0, false, nil
	}
	var n int
	if err := json.Unmarshal(raw, &n); err != nil {
		return 0, false, fmt.Errorf("the cluster inputs' vcpus is not a number: %w", err)
	}
	return n, true, nil
}

// RunningVCPUs is the running count VCPUs set.
func (p *Provider) RunningVCPUs(context.Context, provider.Identifiers, string) (int, error) {
	if err := p.fault("RunningVCPUs"); err != nil {
		return 0, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.running, nil
}

// Cluster reads the cluster record ClusterID names: ready when its state
// is ready.
func (p *Provider) Cluster(_ context.Context, ids provider.Identifiers, name string) (provider.ClusterState, error) {
	if err := p.fault("Cluster"); err != nil {
		return provider.ClusterAbsent, err
	}
	r, ok, err := p.cloud.Get(KindCluster, p.ClusterID(ids, name))
	switch {
	case err != nil:
		return provider.ClusterAbsent, fmt.Errorf("%w: %w", provider.ErrUnavailable, err)
	case !ok:
		return provider.ClusterAbsent, nil
	case r.State == ClusterReadyState:
		return provider.ClusterReady, nil
	}
	return provider.ClusterNotReady, nil
}

// ClusterID is accounts/<account>/clusters/<name>.
func (p *Provider) ClusterID(ids provider.Identifiers, name string) string {
	return "accounts/" + ids[AccountKey] + "/clusters/" + name
}

// ClusterCredential is a token command that names the cluster.
func (p *Provider) ClusterCredential(_ provider.Identifiers, name string) kube.Credential {
	return kube.Credential{Command: "fake-cloud-token", Args: []string{"--cluster", name}}
}

// Owned returns the resources labelled with owner, without the hidden
// kinds, and the removed resources of a lagging kind that its searches
// still return.
func (p *Provider) Owned(_ context.Context, _ provider.Identifiers, owner string) ([]provider.Resource, error) {
	if err := p.fault("Owned"); err != nil {
		return nil, err
	}
	records, err := p.cloud.List()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", provider.ErrUnavailable, err)
	}
	lagging, err := p.lagged()
	if err != nil {
		return nil, err
	}
	var out []provider.Resource
	for _, r := range append(records, lagging...) {
		if r.Labels[OwnerLabel] == owner && !p.isHidden(r.Kind) {
			out = append(out, r.Resource())
		}
	}
	return out, nil
}

// lagged returns the removed records a lagging search still lists, and
// counts this search against each.
func (p *Provider) lagged() ([]Record, error) {
	removed, err := p.cloud.removed()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", provider.ErrUnavailable, err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []Record
	for _, r := range removed {
		key := r.Kind + "\x00" + r.ID
		left, ok := p.lagging[key]
		if !ok {
			left = p.lag[r.Kind]
		}
		if left <= 0 {
			delete(p.lagging, key)
			p.cloud.forget(r)
			continue
		}
		p.lagging[key] = left - 1
		out = append(out, r)
	}
	return out, nil
}

// UnlabelledKinds are the kinds Hide hid, sorted: a readback asks Present
// about them, as about a cloud kind that carries no labels.
func (p *Provider) UnlabelledKinds() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	kinds := make([]string, 0, len(p.hidden))
	for k := range p.hidden {
		kinds = append(kinds, k)
	}
	slices.Sort(kinds)
	return kinds
}

func (p *Provider) isHidden(kind string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.hidden[kind]
}

// Present reads r's record back by its kind and ID.
func (p *Provider) Present(_ context.Context, _ provider.Identifiers, r provider.Resource) (bool, error) {
	if err := p.fault("Present"); err != nil {
		return false, err
	}
	_, ok, err := p.cloud.Get(r.Kind, r.ID)
	if err != nil {
		return false, fmt.Errorf("%w: %w", provider.ErrUnavailable, err)
	}
	return ok, nil
}

// LabResources returns every labelled resource of a kind that is not
// hidden, whatever its owner.
func (p *Provider) LabResources(context.Context, provider.Identifiers) ([]provider.Resource, error) {
	if err := p.fault("LabResources"); err != nil {
		return nil, err
	}
	records, err := p.cloud.List()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", provider.ErrUnavailable, err)
	}
	var out []provider.Resource
	for _, r := range records {
		if r.Labels[OwnerLabel] != "" && !p.isHidden(r.Kind) {
			out = append(out, r.Resource())
		}
	}
	return out, nil
}

// DeletionOrder is namespace, cluster, platform.
func (p *Provider) DeletionOrder() []string {
	return []string{KindNamespace, KindCluster, KindPlatform}
}

// Delete removes r's record.
func (p *Provider) Delete(_ context.Context, _ provider.Identifiers, r provider.Resource) error {
	if !slices.Contains(p.DeletionOrder(), r.Kind) {
		return fmt.Errorf("%w: %s", ErrDeletionOrder, r.Kind)
	}
	if err := p.fault("Delete"); err != nil {
		return err
	}
	if err := p.cloud.Remove(r.Kind, r.ID); err != nil {
		return fmt.Errorf("%w: %w", provider.ErrUnavailable, err)
	}
	return nil
}
