package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// ErrUnavailable is returned when a cloud could not answer. It is never
// read as "absent": a cleanup that cannot read a resource back keeps it
// as remaining.
var ErrUnavailable = errors.New("cloud unavailable")

// ErrIdentifiers is returned by CheckIdentifiers for identifiers that miss
// a required key, carry an unknown one or hold a value its pattern refuses.
var ErrIdentifiers = errors.New("the cloud identifiers are invalid")

// CommandBound bounds one cloud CLI command.
const CommandBound = 60 * time.Second

// Key is one identifier a cloud's run inputs carry, such as the account
// or the region every resource lives in.
type Key struct {
	Name string
	// Pattern matches a whole valid value: it is anchored at both ends.
	Pattern *regexp.Regexp
	// Optional keys may be absent; a present one must still match.
	Optional bool
}

// Identifiers are a cloud's identifier values by key name.
type Identifiers map[string]string

// ClusterState is what a readback of one exact cluster found.
type ClusterState int

const (
	// ClusterAbsent is a cluster the cloud reports does not exist.
	ClusterAbsent ClusterState = iota
	// ClusterNotReady is a cluster that exists but does not serve yet, or
	// any more.
	ClusterNotReady
	// ClusterReady is a cluster that exists and serves.
	ClusterReady
)

func (s ClusterState) String() string {
	switch s {
	case ClusterAbsent:
		return "absent"
	case ClusterNotReady:
		return "not ready"
	case ClusterReady:
		return "ready"
	}
	return fmt.Sprintf("ClusterState(%d)", int(s))
}

// Resource is one cloud resource an infraweave-lab run owns or left.
type Resource struct {
	// Kind is the cloud's own kind, such as service:type; ID the cloud's
	// identifier and Scope where it lives: a region, global, or the
	// cluster a Kubernetes object belongs to.
	Kind, ID, Scope string
	// Owner, ExpiresAt and WorkflowRun come from the resource's tags or
	// labels; empty when it carries none.
	Owner, ExpiresAt, WorkflowRun string
}

// Provider is what the managed cloud platform needs from one cloud: its
// tools and identifiers, the environment its children start with, and
// the readbacks preflight, the run and cleanup take decisions on. A
// readback that cannot reach the cloud returns ErrUnavailable and never a
// guess.
type Provider interface {
	// ID is the cloud ID, the name of its hosting environment directory.
	ID() string
	// TerraformName is the cloud.provider variable value this cloud's
	// roots validate.
	TerraformName() string
	// Tools are the executables preflight requires on PATH.
	Tools() []string
	// IdentifierKeys are the identifiers the cloud's run inputs carry.
	IdentifierKeys() []Key
	// Environment is base as Terraform and the cloud's CLIs start with it.
	Environment(base []string) []string
	// Refresh renews the cloud's credentials from GitHub's token
	// endpoint; outside a job that may mint tokens it does nothing.
	Refresh(ctx context.Context) error
	// VerifyIdentity fails unless the caller's credentials resolve to ids.
	VerifyIdentity(ctx context.Context, ids Identifiers) error
	// AvailableVCPUs is the regional vCPU quota's headroom.
	AvailableVCPUs(ctx context.Context, ids Identifiers) (int, error)
	// DeclaredVCPUs is the vCPU count the inputs' cluster object, the
	// variables of the worker cluster stage, declares; preflight reads it
	// before anything is applied. declared is false for a cloud whose
	// clusters declare none, which is never a guess.
	DeclaredVCPUs(ctx context.Context, ids Identifiers, cluster map[string]json.RawMessage) (vcpus int, declared bool, err error)
	// RunningVCPUs is the vCPUs of the instances owner's resources run.
	RunningVCPUs(ctx context.Context, ids Identifiers, owner string) (int, error)
	// Cluster reads back the one cluster called name.
	Cluster(ctx context.Context, ids Identifiers, name string) (ClusterState, error)
	// ClusterID is the cloud's identifier of the cluster called name.
	ClusterID(ids Identifiers, name string) string
	// ClusterCredential is the plugin kubectl runs for a token to the
	// cluster called name.
	ClusterCredential(ids Identifiers, name string) kube.Credential
	// Owned are the resources whose tags or labels name owner.
	Owned(ctx context.Context, ids Identifiers, owner string) ([]Resource, error)
	// Present reads r back by its kind and ID: what an owner search cannot
	// see, or still lists after a delete.
	Present(ctx context.Context, ids Identifiers, r Resource) (bool, error)
	// FlushCoverage makes every server instance of the hosting deployment
	// d exit, writing its coverage to the deployment's object store under
	// coverage/, and be replaced, and returns once the deployment is
	// steady again. A zero Deployment only asks whether the cloud collects
	// coverage: nil, or ErrCoverageNotWired, without reaching the cloud.
	FlushCoverage(ctx context.Context, d Deployment) error
	// FetchCoverage downloads every object under d's object store prefix
	// coverage/ into dir, at its key below that prefix, then deletes those
	// objects, so a second fetch finds only what a later flush wrote.
	FetchCoverage(ctx context.Context, d Deployment, dir string) error
	// ServerLog reads the log of the hosting deployment d's server
	// processes from the cloud's log service, one entry a line as the
	// server wrote it, oldest first: every entry since since or, for a
	// zero since, every entry that holds ServerStartMessage, and perhaps
	// others. A log service keeps an entry some time after it is written,
	// so the newest may be missing. A cloud that cannot answer is
	// ErrUnavailable.
	ServerLog(ctx context.Context, d Deployment, since time.Time) (io.ReadCloser, error)
	// ServerPrincipal is the principal the server of the hosting
	// deployment d presents to targetCloud's relying parties; asked of
	// the hosting cloud's provider. A value it needs that d lacks is an
	// error naming it, never an empty principal.
	ServerPrincipal(ctx context.Context, d Deployment, targetCloud string) (TrustedPrincipal, error)
	// WorkerPrincipal is the principal the launchers of the worker
	// installation w present to target's relying parties; asked of the
	// provider of w's cloud. A missing identity or value is an error
	// naming it.
	WorkerPrincipal(ctx context.Context, w deployment.WorkerHosting, target Target) (TrustedPrincipal, error)
	// AuditRecords are the records the cloud of ids keeps since since of
	// the relying parties' use by any of runs, each matched to its run. A
	// cloud that keeps none returns ErrNoAuditSource; one that cannot
	// answer, ErrUnavailable.
	AuditRecords(ctx context.Context, ids Identifiers, since time.Time, runs []string) ([]AuditRecord, error)
}

// ServerStartMessage is the message of the line a server process logs as
// it starts, whose attributes name its commit and its FIPS 140-3 mode and
// module.
const ServerStartMessage = "server starting"

// ErrCoverageNotWired is returned by FlushCoverage and FetchCoverage of a
// cloud whose server runtime does not write its coverage to the object
// store; a coverage run on it is refused in preflight.
var ErrCoverageNotWired = errors.New("the cloud's server runtime collects no coverage")

// CoveragePrefix is the object store prefix a hosting deployment's server
// instances write their coverage under, each below its host name.
const CoveragePrefix = "coverage"

// Deployment is one hosting deployment as the run's journal records it:
// the run's owner, the hosting cloud's identifiers, and the hosting
// root's platform and inventory outputs. ServerPrincipalARN is the AWS
// role the server's sessions come from, which the run's inputs name for
// its hosting environment; empty when they name none.
type Deployment struct {
	Owner              string
	Identifiers        Identifiers
	Platform           json.RawMessage
	Inventory          []json.RawMessage
	ServerPrincipalARN string
}

// IsZero reports whether d is the zero Deployment FlushCoverage is asked
// about wiring with.
func (d Deployment) IsZero() bool {
	return d.Owner == "" && d.Identifiers == nil && d.Platform == nil && d.Inventory == nil && d.ServerPrincipalARN == ""
}

// Reaper is what infraweave-lab reap needs beyond Provider: every
// resource of infraweave-lab's runs whatever its owner, and the deletes that remove those an
// interrupted run left.
type Reaper interface {
	// LabResources are the resources of every run owner, Owner filled.
	LabResources(ctx context.Context, ids Identifiers) ([]Resource, error)
	// DeletionOrder are the kinds Delete removes, in the order a reap
	// deletes them: what depends on another kind comes first.
	DeletionOrder() []string
	// Delete removes r; a resource already gone is not an error, and a
	// kind outside DeletionOrder is refused.
	Delete(ctx context.Context, ids Identifiers, r Resource) error
}

// RoleReporter is what a cloud adds when a run defines custom roles in it
// that carry no label. They are reported and never deleted: a role that
// could delete them could also widen its own rights.
type RoleReporter interface {
	// CustomRoles lists the custom roles whose name is one the hosting
	// deployment gives a run's, each with the owner it names. A listing that
	// fails is an error, never an empty list.
	CustomRoles(ctx context.Context, ids Identifiers) ([]CustomRole, error)
}

// CustomRole is one custom role of a run. CreatedAt is zero when the cloud
// names no time.
type CustomRole struct {
	ID, Name, Owner string
	CreatedAt       time.Time
}

// PoolNodeWaiter is what a cloud adds when its worker cluster stage can
// apply with a node pool that has no node yet: GKE creates an autoscaled
// pool without one and its autoscaler adds the first after the create
// returns, while the worker pool deployment's plan refuses a pool with
// no node. The lab waits for a Ready node of the pool between the setup
// and the pool deployment.
type PoolNodeWaiter interface {
	// PoolNodeSelector is the label selector of the nodes of the pool the
	// worker pool deployment root's variables, the inputs' deployment
	// object, name, or an error when they name none.
	PoolNodeSelector(deployment map[string]json.RawMessage) (string, error)
}

// NodePoolDrainer is what a cloud adds when a node pool's delete waits on
// instance groups that are still trying to reach their size: a group whose
// zone cannot supply its machines stays unstable, and the delete of its
// pool fails or hangs until the group is scaled to zero. A teardown drains
// before it destroys a worker cluster stage, within that stage's bound.
type NodePoolDrainer interface {
	// DrainNodePools scales every instance group of the node pools of the
	// clusters whose labels name owner to zero and returns once each is
	// stable or gone. A group still unstable when ctx ends is an error
	// naming it; a cluster labelled with no owner is never touched.
	DrainNodePools(ctx context.Context, ids Identifiers, owner string) error
}

// PrincipalSweeper is what a cloud adds when the product creates
// principals in it for integrations. They carry no run's owner, so a run
// that dies before its teardown leaves them behind, and reap deletes each
// one the cloud's filter admits once it is older than reap's age bound.
type PrincipalSweeper interface {
	// Principals lists every principal the sweep reads, each with Keep set
	// when the filter keeps it. cutoff is the latest creation time a
	// deleted principal may have. A listing that fails is an error, never
	// an empty list.
	Principals(ctx context.Context, ids Identifiers, cutoff time.Time) ([]Principal, error)
	// DeletePrincipal checks p against the filter again, deletes it only
	// when the filter still admits it, and reads it back until it is
	// absent. A principal already gone is not an error.
	DeletePrincipal(ctx context.Context, ids Identifiers, p Principal, cutoff time.Time) error
}

// Principal is one principal a PrincipalSweeper lists: its kind, the
// cloud's ID and name for it, and when it was created, zero when the
// cloud names no time.
type Principal struct {
	Kind, ID, Name string
	CreatedAt      time.Time
	// Keep is why the filter keeps the principal, one of the Keep
	// reasons; empty when the filter admits it.
	Keep string
	// Deletion is what a delete leaves of the principal, when the cloud
	// keeps something; empty when nothing stays.
	Deletion string
}

// The reasons a PrincipalSweeper's filter keeps a principal.
const (
	// KeepName is a principal whose name is not one the product gives an
	// integration's principal.
	KeepName = "not named as an integration's principal"
	// KeepOwner is a principal that another principal than the one the
	// product creates integrations' principals as owns.
	KeepOwner = "not owned by the principal that creates integrations"
	// KeepRecent is a principal created inside the age bound.
	KeepRecent = "created inside the age bound"
	// KeepUndated is a principal whose creation time the cloud does not
	// name, whose age is therefore unknown.
	KeepUndated = "no creation time"
)

// Unlabelled is what a cloud adds when it cannot label some kinds of
// resource: an owner search never lists them, so a readback asks Present
// about each inventory resource of these kinds.
type Unlabelled interface {
	// UnlabelledKinds are the kinds, as Resource.Kind names them.
	UnlabelledKinds() []string
}

// CheckIdentifiers returns ErrIdentifiers unless every required key of
// keys is in ids, every present key matches its pattern and ids holds no
// other key. The error names the keys and never a value, since a value
// names an account.
func CheckIdentifiers(keys []Key, ids Identifiers) error {
	var problems []string
	known := make(map[string]bool, len(keys))
	for _, k := range keys {
		known[k.Name] = true
		v, ok := ids[k.Name]
		switch {
		case !ok && !k.Optional:
			problems = append(problems, k.Name+" is missing")
		case ok && (k.Pattern == nil || !k.Pattern.MatchString(v)):
			problems = append(problems, k.Name+" is malformed")
		}
	}
	var unknown []string
	for name := range ids {
		if !known[name] {
			unknown = append(unknown, name+" is not an identifier of this cloud")
		}
	}
	slices.Sort(unknown)
	problems = append(problems, unknown...)
	if len(problems) > 0 {
		return fmt.Errorf("%w: %s", ErrIdentifiers, strings.Join(problems, "; "))
	}
	return nil
}
