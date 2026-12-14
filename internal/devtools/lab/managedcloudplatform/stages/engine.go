package stages

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// The statuses a stage has in the journal. Applying is written before the
// apply starts and stays after a failed or interrupted one, so a teardown
// treats the stage as one that may own resources.
const (
	StatusPending  = "pending"
	StatusApplying = "applying"
	StatusApplied  = "applied"
)

var (
	// ErrAdopt is returned for a run directory that already holds a
	// deployment journal: an earlier run is never adopted or cleaned.
	ErrAdopt = errors.New("the run directory already holds a deployment journal; an existing deployment is never adopted")
	// ErrInventory is returned for a stage inventory that is malformed or
	// claims a resource of another owner.
	ErrInventory = errors.New("invalid stage inventory")
	// ErrNoOutput is returned for a stage whose role has no output name.
	ErrNoOutput = errors.New("the stage's role has no output")
)

// Lifecycles are the lifecycles an inventory entry may name.
var Lifecycles = []string{"cluster", "deployment", "setup", "external"}

// Bounds are the bounds of the capability profile file a run applies.
type Bounds = capabilityprofile.Bounds

// RootRole is what a stage's root stands up.
type RootRole = capabilityprofile.RootRole

// Stage is one root of a run: its role, the worker pool cloud it belongs
// to, empty for a role without one, and its root directory relative to the
// engine's Root.
type Stage struct {
	Cloud string
	Role  RootRole
	Root  string
}

// relative is the stage's place in a run, as slash-separated path
// elements: hosting/ for the hosting deployment, <cloud>/cluster/ and
// <cloud>/pool-deployment/ for a worker pool cloud's stages, and the
// role's own name, below its cloud when it has one, for any other role.
func (s Stage) relative() string {
	switch s.Role {
	case capabilityprofile.RootHostingDeployment:
		return "hosting"
	case capabilityprofile.RootWorkerCluster:
		return path.Join(s.Cloud, "cluster")
	case capabilityprofile.RootWorkerPoolDeployment:
		return path.Join(s.Cloud, "pool-deployment")
	}
	return path.Join(s.Cloud, string(s.Role))
}

// Directory is the stage's private directory in the run directory run.
func (s Stage) Directory(run string) string {
	return filepath.Join(run, filepath.FromSlash(s.relative()))
}

// Key is the prefix of the stage's files in the run-state store, below
// runs/<owner>/ in the same layout as Directory.
func (s Stage) Key(owner string) string { return path.Join("runs", owner, s.relative()) }

// Output is the name of the output the stage's root prints its result as,
// or empty for a role whose output this package does not know.
func (s Stage) Output() string {
	switch s.Role {
	case capabilityprofile.RootHostingDeployment:
		return "platform"
	case capabilityprofile.RootWorkerCluster:
		return "cluster"
	case capabilityprofile.RootWorkerPoolDeployment:
		return "hosting"
	}
	return ""
}

// Engine applies a run's stages, each from its own directory below
// Directory, with every Terraform command started through Processes.
type Engine struct {
	// Terraform is the executable; Root the repository the stages' roots
	// are relative to; Directory the run directory.
	Terraform, Root, Directory string
	// Processes starts and, on Interrupt, stops every Terraform command.
	Processes *command.Processes
	// Journal is the run's journal, which Create wrote.
	Journal *journal.Journal
	// Providers are the run's clouds, whose credentials are renewed before
	// every stage and whose environments every Terraform command starts
	// with.
	Providers []provider.Provider
	// Bounds bound each apply by ProvisionSeconds.
	Bounds Bounds
	// Progress receives the stages' lines; Redactor redacts their failures.
	Progress *evidence.Progress
	Redactor *evidence.Redactor
	// Backend returns a stage's -backend-config values; nil keeps every
	// stage's state on the local backend in its own directory.
	Backend func(Stage) []string

	// heartbeat and refreshInterval are zero in a run, which takes
	// command.HeartbeatInterval and RefreshInterval.
	heartbeat, refreshInterval time.Duration
}

// cloud is the journal entry a stage is recorded under: its own cloud, or
// the hosting environment's for a stage without one.
func (e *Engine) cloud(st Stage) string {
	if st.Cloud != "" {
		return st.Cloud
	}
	return e.Journal.HostingEnvironment()
}

// name is how messages name the stage: its journal cloud and role.
func (e *Engine) name(st Stage) string { return e.cloud(st) + " " + string(st.Role) }

// environment is the process environment passed through every
// provider's Environment.
func (e *Engine) environment() []string {
	env := os.Environ()
	for _, p := range e.Providers {
		env = p.Environment(env)
	}
	return env
}

// stage is the Terraform stage st applies and a teardown destroys.
func (e *Engine) stage(st Stage) *terraform.Stage {
	ts := &terraform.Stage{
		Directory: st.Directory(e.Directory), Root: filepath.Join(e.Root, filepath.FromSlash(st.Root)),
		Terraform: e.Terraform, Name: e.name(st), Where: e.cloud(st), Runner: e.Processes,
		Progress: e.Progress, Redactor: e.Redactor, Env: e.environment(), Heartbeat: e.heartbeat,
	}
	if e.Backend != nil {
		ts.Backend = e.Backend(st)
	}
	return ts
}

// refresh renews every provider's credentials.
func (e *Engine) refresh(ctx context.Context) error {
	var errs []error
	for _, p := range e.Providers {
		if err := p.Refresh(ctx); err != nil {
			errs = append(errs, fmt.Errorf("refresh %s credentials: %w", p.ID(), err))
		}
	}
	return errors.Join(errs...)
}

// Apply renews every provider's credentials, then initializes, plans and
// applies st with variables within Bounds.ProvisionSeconds and returns
// its output. The journal records the stage as applying before the apply
// starts and as applied once it has passed; a stage that fails stays
// applying, so its teardown reads it back.
func (e *Engine) Apply(ctx context.Context, st Stage, variables any) (json.RawMessage, error) {
	name := e.name(st)
	output := st.Output()
	if output == "" {
		return nil, fmt.Errorf("%s: %w", name, ErrNoOutput)
	}
	if err := e.refresh(ctx); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	ts := e.stage(st)
	if err := os.MkdirAll(ts.Directory, 0o700); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	cloud, role := e.cloud(st), string(st.Role)
	raw, err := ts.Up(ctx, terraform.Up{
		Variables: variables,
		Bound:     time.Duration(e.Bounds.ProvisionSeconds) * time.Second,
		Output:    output,
		Applying:  func() error { return e.Journal.Stage(cloud, role, StatusApplying, nil) },
		Applied:   func() error { return e.Journal.Stage(cloud, role, StatusApplied, nil) },
	})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return raw, nil
}

// Interrupt refuses every later Terraform command with
// command.ErrInterrupted and stops every running one's process group,
// SIGTERM and then SIGKILL after its graces, returning once each has
// stopped or failed to; its error names a group that survived.
func (e *Engine) Interrupt() error {
	return e.Processes.Cancel() //nolint:wrapcheck // Cancel names each command
}

// Entry is one resource a stage's inventory lists.
type Entry struct {
	Kind      string `json:"kind"`
	ID        string `json:"id"`
	Scope     string `json:"scope"`
	Owned     bool   `json:"owned"`
	Owner     string `json:"owner"`
	Lifecycle string `json:"lifecycle"`
}

// entryKeys are the keys an inventory entry holds, all and only these.
var entryKeys = []string{"kind", "id", "scope", "owned", "owner", "lifecycle"}

// Inventory decodes a stage's inventory, a JSON list, and returns its
// entries and the raw entries the journal keeps. Each entry holds exactly
// kind, id, scope, owned, owner and lifecycle; kind and id are not empty,
// lifecycle is one of Lifecycles, and an owned entry's owner is the run's,
// so a teardown never takes another run's resource for this one's.
func (e *Engine) Inventory(raw json.RawMessage) ([]Entry, []json.RawMessage, error) {
	var list []json.RawMessage
	if err := json.Unmarshal(raw, &list); err != nil || list == nil {
		return nil, nil, fmt.Errorf("%w: it is not a list", ErrInventory)
	}
	owner := e.Journal.Owner()
	entries := make([]Entry, 0, len(list))
	for i, item := range list {
		entry, err := decodeEntry(item)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: entry %d: %w", ErrInventory, i, err)
		}
		if entry.Owned && entry.Owner != owner {
			return nil, nil, fmt.Errorf("%w: entry %d claims a resource of another owner", ErrInventory, i)
		}
		entries = append(entries, entry)
	}
	return entries, list, nil
}

var (
	errEntryKeys  = errors.New("its keys are not kind, id, scope, owned, owner and lifecycle")
	errEntryValue = errors.New("its kind or id is empty, or its lifecycle is unknown")
)

func decodeEntry(item json.RawMessage) (Entry, error) {
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(item, &keys); err != nil {
		return Entry{}, fmt.Errorf("not an object: %w", err)
	}
	if len(keys) != len(entryKeys) {
		return Entry{}, errEntryKeys
	}
	for _, k := range entryKeys {
		if _, ok := keys[k]; !ok {
			return Entry{}, errEntryKeys
		}
	}
	var entry Entry
	dec := json.NewDecoder(bytes.NewReader(item))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&entry); err != nil {
		return Entry{}, fmt.Errorf("a value has the wrong type: %w", err)
	}
	if entry.Kind == "" || entry.ID == "" || !slices.Contains(Lifecycles, entry.Lifecycle) {
		return Entry{}, errEntryValue
	}
	return entry, nil
}

// Create writes the journal of a new run in directory and returns it for
// the run's stages. It refuses a directory that already holds a journal,
// so an earlier run is never adopted or cleaned. The journal is d, which
// carries the owner, hosting environment, Terraform, definition digest,
// parallelism, cleanup bound, expiry, workflow run and each cloud's
// identifiers, with the schema, the managed cloud platform's kind and
// every one of stages pending under its cloud's entry; a stage without a
// cloud is journalled under the hosting environment's entry, as Apply
// records it.
func Create(directory string, d *journal.Deployment, stages []Stage) (*journal.Journal, error) {
	if _, err := os.Lstat(filepath.Join(directory, journal.File)); !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s", ErrAdopt, directory)
	}
	d.Schema, d.Kind = journal.Schema, journal.KindManagedCloudPlatform
	if d.Clouds == nil {
		d.Clouds = map[string]*journal.Cloud{}
	}
	for _, st := range stages {
		cloud := st.Cloud
		if cloud == "" {
			cloud = d.HostingEnvironment
		}
		c := d.Clouds[cloud]
		if c == nil {
			c = &journal.Cloud{}
			d.Clouds[cloud] = c
		}
		if c.Stages == nil {
			c.Stages = map[string]string{}
		}
		c.Stages[string(st.Role)] = StatusPending
	}
	j, err := journal.Create(directory, d)
	if err != nil {
		return nil, fmt.Errorf("deployment journal: %w", err)
	}
	return j, nil
}
