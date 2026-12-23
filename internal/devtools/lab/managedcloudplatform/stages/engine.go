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
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/runstate"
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
	// ErrNoStore is returned for a run without a run-state store: a run
	// whose state lives only in its own directory cannot be cleaned up
	// from another process.
	ErrNoStore = errors.New("the run has no run-state store")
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

// Directory is the stage's private directory in the run directory run,
// at its runstate.StagePath.
func (s Stage) Directory(run string) string {
	return filepath.Join(run, filepath.FromSlash(runstate.StagePath(s.Cloud, string(s.Role))))
}

// Key is the prefix of the stage's files in the run-state store, below
// runs/<owner>/ in the same layout as Directory.
func (s Stage) Key(owner string) string { return runstate.StageKey(owner, s.Cloud, string(s.Role)) }

// Output is the name of the output the stage's root prints its result as,
// or empty for a role whose output this package does not know.
func (s Stage) Output() string {
	switch s.Role {
	case capabilityprofile.RootHostingDeployment:
		return "platform"
	case capabilityprofile.RootRunSources:
		return "sources"
	case capabilityprofile.RootWorkerCluster:
		return "cluster"
	case capabilityprofile.RootWorkerPoolDeployment:
		return "hosting"
	case capabilityprofile.RootCredentialFederation:
		return "relying_parties"
	case capabilityprofile.RootVersionControlProvider:
		return "repository"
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
	// Store keeps each stage's variables, its local state and the journal
	// outside the run directory, and gives each stage its backend. Create
	// took the same store.
	Store runstate.Store
	// Env returns what a stage's Terraform commands start with beyond
	// the providers' environments, such as a credential only one root
	// reads; nil adds nothing. Nothing it returns reaches the variables
	// file the store keeps.
	Env func(Stage) []string

	// heartbeat and refreshInterval are zero in a run, which takes
	// command.HeartbeatInterval and RefreshInterval.
	heartbeat, refreshInterval time.Duration
	// now and wait are the clock of the retries; nil is the system's.
	now  func() time.Time
	wait func(ctx context.Context, d time.Duration) error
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

// environment is st's process environment: the process's without its
// FIPS settings, passed through every provider's Environment, then what
// Env adds for st.
func (e *Engine) environment(st Stage) []string {
	env := WithoutFIPS(os.Environ())
	for _, p := range e.Providers {
		env = p.Environment(env)
	}
	if e.Env != nil {
		env = append(env, e.Env(st)...)
	}
	return env
}

// stage creates st's directory and returns the Terraform stage st applies
// and a teardown destroys, on the backend the store gives it, whose init
// refuses a root that declares another: backend "s3" for the S3 store's
// configuration and backend "local" for the directory store. A role whose
// state stays local is on the local backend on every store, which keeps a
// copy of its state.
func (e *Engine) stage(st Stage) (*terraform.Stage, error) {
	if e.Store == nil {
		return nil, ErrNoStore
	}
	ts := &terraform.Stage{
		Directory: st.Directory(e.Directory), Root: filepath.Join(e.Root, filepath.FromSlash(st.Root)),
		Terraform: e.Terraform, Name: e.name(st), Where: e.cloud(st), Runner: e.Processes,
		Progress: e.Progress, Redactor: e.Redactor, Env: e.environment(st), Heartbeat: e.heartbeat,
	}
	if err := os.MkdirAll(ts.Directory, 0o700); err != nil {
		return nil, err //nolint:wrapcheck // the caller names the stage
	}
	if st.Role.LocalBackend() {
		return ts, nil
	}
	backend, err := e.Store.Backend(st.Key(e.Journal.Owner()), ts.Directory)
	if err != nil {
		return nil, err //nolint:wrapcheck // the caller names the stage
	}
	ts.Backend = backend
	if backend != nil {
		ts.BackendType = runstate.BackendType
	}
	return ts, nil
}

// saveTimeout bounds each copy of a stage's file to the store.
const saveTimeout = 2 * time.Minute

// save copies the stage's file below the store's key. It outlives a
// cancelled run, whose teardown needs the copy, within saveTimeout.
func (e *Engine) save(ctx context.Context, key, directory, file string) error {
	data, err := os.ReadFile(filepath.Join(directory, file)) //nolint:gosec // the stage's own file
	if err != nil {
		return fmt.Errorf("save %s: %w", file, err)
	}
	return put(ctx, e.Store, path.Join(key, file), data)
}

// put writes data at key in store within saveTimeout, even once ctx is
// cancelled.
func put(ctx context.Context, store runstate.Store, key string, data []byte) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), saveTimeout)
	defer cancel()
	if err := store.Put(ctx, key, data); err != nil {
		return fmt.Errorf("save %s: %w", key, err)
	}
	return nil
}

// saveState copies a local backend's state file after an apply. A stage
// whose apply left no state file is recorded with runstate.NoStateObject
// instead, so a resumed run tells it from a stage whose copy never
// arrived. A stage on a remote backend has its state kept by Terraform.
func (e *Engine) saveState(ctx context.Context, key string, ts *terraform.Stage) error {
	if ts.Backend != nil {
		return nil
	}
	if _, err := os.Stat(filepath.Join(ts.Directory, terraform.StateFile)); errors.Is(err, os.ErrNotExist) {
		return put(ctx, e.Store, path.Join(key, runstate.NoStateObject), []byte{})
	}
	return e.save(ctx, key, ts.Directory, terraform.StateFile)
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
// its output, all of it again within the same bound while
// terraform.Retryable says a later attempt can pass. The store receives
// the stage's variables before init and, on the local backend, its state
// after each apply, passed or failed; a copy that fails fails the stage,
// which then stops while its directory still holds what a teardown needs. The journal records the stage as
// applying before the apply starts and as applied once it has passed; a
// stage that fails stays applying, so its teardown reads it back.
func (e *Engine) Apply(ctx context.Context, st Stage, variables any) (json.RawMessage, error) {
	name := e.name(st)
	output := st.Output()
	if output == "" {
		return nil, fmt.Errorf("%s: %w", name, ErrNoOutput)
	}
	cloud, role, key := e.cloud(st), string(st.Role), st.Key(e.Journal.Owner())
	var (
		raw   json.RawMessage
		saved error
	)
	err := e.retry(ctx, st, time.Duration(e.Bounds.ProvisionSeconds)*time.Second, func(left time.Duration) error {
		if err := e.refresh(ctx); err != nil {
			return err
		}
		ts, err := e.stage(st)
		if err != nil {
			return err
		}
		raw, err = ts.Up(ctx, terraform.Up{
			Variables: variables,
			Bound:     left,
			Output:    output,
			Written: func() error {
				if variables == nil {
					return nil
				}
				return e.save(ctx, key, ts.Directory, terraform.VariablesFile)
			},
			Applying:  func() error { return e.Journal.Stage(cloud, role, StatusApplying, nil) },
			Applied:   func() error { return e.Journal.Stage(cloud, role, StatusApplied, nil) },
			Attempted: func() error { saved = e.saveState(ctx, key, ts); return saved },
		})
		return unsaved(err, saved)
	})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return raw, nil
}

// reading is st's stage once every provider's credentials are renewed:
// Terraform reads a remote backend with them, and a read may come long
// after the last apply renewed them.
func (e *Engine) reading(ctx context.Context, st Stage) (*terraform.Stage, error) {
	ts, err := e.stage(st)
	if err != nil {
		return nil, err
	}
	if err := e.refresh(ctx); err != nil {
		return nil, err
	}
	return ts, nil
}

// Output returns the output name of st, a stage Apply applied, read from
// the stage's state on its backend.
func (e *Engine) Output(ctx context.Context, st Stage, name string) (json.RawMessage, error) {
	ts, err := e.reading(ctx, st)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", e.name(st), err)
	}
	raw, err := ts.Output(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", e.name(st), err)
	}
	return raw, nil
}

// Outputs returns every output of st read from the stage's state on its
// backend, the value of each output Terraform marks sensitive replaced by
// terraform.SensitiveMarker, so the result may be published.
func (e *Engine) Outputs(ctx context.Context, st Stage) (map[string]json.RawMessage, error) {
	ts, err := e.reading(ctx, st)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", e.name(st), err)
	}
	values, err := ts.OutputsWithoutSensitive(ctx)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", e.name(st), err)
	}
	return values, nil
}

// Values returns every output of st read from the stage's state on its
// backend, sensitive ones included, for the run's own use: the result is
// never published.
func (e *Engine) Values(ctx context.Context, st Stage) (map[string]json.RawMessage, error) {
	ts, err := e.reading(ctx, st)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", e.name(st), err)
	}
	values, err := ts.Outputs(ctx)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", e.name(st), err)
	}
	return values, nil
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
// records it. The journal is mirrored to store at runs/<owner>/journal.json
// now, before any apply, and at every later write.
func Create(ctx context.Context, directory string, d *journal.Deployment, stages []Stage, store runstate.Store) (*journal.Journal, error) {
	if store == nil {
		return nil, ErrNoStore
	}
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
	key := runstate.JournalKey(d.Owner)
	if err := j.Mirror(func(data []byte) error { return put(ctx, store, key, data) }); err != nil {
		return nil, fmt.Errorf("deployment journal: %w", err)
	}
	return j, nil
}
