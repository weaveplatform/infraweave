package reap

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/stages"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// The files Reap writes in its directory.
const (
	ReportFile = "reap.json"
	ResultFile = journal.ResultFile
)

// ReportSchema is the schema of reap.json.
const ReportSchema = 1

// CapabilityProfile is the capability profile result.json names, which
// the issue a failed reap files is titled by.
const CapabilityProfile = "cloud-resource-reaper"

// The decisions Reap records for an owner. Reap is a dry run's: the owner
// would be taken.
const (
	DecisionReap             = "reap"
	DecisionReaped           = "reaped"
	DecisionFailed           = "failed"
	DecisionSkippedRunActive = "skipped-run-active"
	DecisionSkippedInsideTTL = "skipped-inside-ttl"
)

// afterTeardown is what one owner's direct deletes and readback may take
// once its teardown ends: little after a teardown that passed, and room
// for a provider's deletes in DeletionOrder after one that did not.
const afterTeardown = 10 * time.Minute

// DefaultBound is the time one owner's teardown, deletes and readback may
// take when --bound names none: the longest teardown the stages' sized
// destroy bounds allow, then afterTeardown. A shorter bound cancels a
// regional GKE cluster's destroy, which outlasts any other stage's, and
// leaves the owner for the next reap with what it held.
var DefaultBound = managedcloudplatform.LongestTeardown() + afterTeardown

// defaultRunStateRegion matches infraweave-lab's DefaultRunStateRegion,
// the state bucket's region.
const defaultRunStateRegion = "eu-north-1"

var (
	// ErrReap is returned for a reap that cannot start: settings,
	// identifiers, the directory, the revision or the store.
	ErrReap = errors.New("reap")
	// ErrRemaining is returned by the command when the report did not
	// pass: something of an infraweave-lab run may remain.
	ErrRemaining = errors.New("lab resources remain")
	// ErrExpiry is returned by ParseExpiry for a value that is no expiry.
	ErrExpiry = errors.New("not an expiry")
	// errUntouched ends an owner reap cannot prove is an infraweave-lab
	// run's and expired: it fails, and nothing of it is touched.
	errUntouched = errors.New("nothing is touched")
)

// Settings are reap's settings, the reap section of infraweave-lab's
// configuration.
type Settings struct {
	// CloudIdentifiers are <cloud>=<absolute path> arguments, one for
	// every registered provider, each a private JSON object of the cloud's
	// identifiers.
	CloudIdentifiers []string `mapstructure:"cloud-identifiers"`
	// RunState, RunStateRole and RunStateRegion name the run-state store.
	RunState       string `mapstructure:"run-state"`
	RunStateRole   string `mapstructure:"run-state-role"`
	RunStateRegion string `mapstructure:"run-state-region"`
	// Directory is the new or empty directory reap writes its records and
	// each resumed run's directory in.
	Directory string `mapstructure:"directory"`
	// Terraform is the executable each resumed teardown runs.
	Terraform string `mapstructure:"terraform"`
	// Bound is the time one owner's teardown, deletes and readback may
	// take.
	Bound time.Duration `mapstructure:"bound"`
	// DryRun decides and reports without changing anything.
	DryRun bool `mapstructure:"dry-run"`
}

// Tools are what Reap reads the clouds, GitHub, the store and the
// checkout through.
type Tools struct {
	// Providers are the clouds; nil registers none.
	Providers *provider.Registry
	// Commands runs gh, git and Terraform; nil is command.Exec.
	Commands command.Runner
	// GH and Git are the executables; empty is gh and git on the PATH.
	GH, Git string
	// Getenv reads GH_REPO and what a teardown reads; nil is os.Getenv.
	Getenv func(string) string
	// Now is the clock expiries are compared with; nil is time.Now.
	Now func() time.Time
	// Open opens the run-state store the settings name; nil is
	// runstate.Open with the process's environment.
	Open func(ctx context.Context, s Settings) (runstate.Store, error)
	// Root is the repository's root, which the teardown's roots are
	// relative to and whose HEAD result.json names.
	Root func() (string, error)
	// Environment returns a hosting environment's environment.yaml for a
	// teardown; nil reads the committed catalogue.
	Environment func(name string) (capabilityprofile.Environment, error)
	// Externals read back what a run owns outside the clouds for a
	// teardown; nil is the teardown's GitHub repository reader.
	Externals []managedcloudplatform.External
	// Sweepers find and delete what runs own outside the clouds.
	Sweepers []Sweeper
	// VCSSweeps delete the hosted VCS providers' stale run repositories.
	VCSSweeps []VCSSweep
}

func (t Tools) withDefaults() Tools {
	if t.Providers == nil {
		t.Providers = &provider.Registry{}
	}
	if t.Commands == nil {
		t.Commands = command.Exec{}
	}
	if t.GH == "" {
		t.GH = "gh"
	}
	if t.Git == "" {
		t.Git = "git"
	}
	if t.Getenv == nil {
		t.Getenv = os.Getenv
	}
	if t.Now == nil {
		t.Now = time.Now
	}
	if t.Open == nil {
		t.Open = func(ctx context.Context, s Settings) (runstate.Store, error) {
			return runstate.Open(ctx, s.RunState, s.RunStateRole, s.RunStateRegion, os.Environ()) //nolint:wrapcheck // runstate names the store
		}
	}
	return t
}

// Report is reap.json.
type Report struct {
	Schema     int       `json:"schema"`
	StartedAt  time.Time `json:"startedAt"`
	FinishedAt time.Time `json:"finishedAt"`
	DryRun     bool      `json:"dryRun"`
	Owners     []Owner   `json:"owners"`
	// Clouds is each registered cloud in registry order: whether the
	// resources of its runs were listed, how many, and why not. A cloud absent here was
	// not read, so a report that names fewer clouds than the registry holds
	// shows a gap.
	Clouds []CloudReport `json:"clouds"`
	// Sweepers is what each sweeper listed, or why it could not.
	Sweepers []SweeperReport `json:"sweepers"`
	// VCSProviders is each hosted VCS provider's sweep, in the order of
	// the sweeps.
	VCSProviders []VCSProviderReport `json:"vcsProviders"`
	// Passed is true when no owner failed, no reaped owner has anything
	// remaining, every listing, of the clouds and of the sweepers, was read,
	// no run left a custom role, and every principal and VCS provider sweep
	// that ran deleted what its rule admits.
	Passed bool `json:"passed"`
	// Error is why a listing of owners could not be read: a store or a
	// cloud that did not answer hides the owners only it holds.
	Error string `json:"error,omitempty"`
}

// Owner is what Reap found of one owner and did to it.
type Owner struct {
	Owner              string `json:"owner"`
	HostingEnvironment string `json:"hostingEnvironment,omitempty"`
	// ExpiresAt is empty for an owner without a readable expiry, which is
	// treated as expired.
	ExpiresAt   string `json:"expiresAt,omitempty"`
	WorkflowRun string `json:"workflowRun,omitempty"`
	Decision    string `json:"decision"`
	// StateDestroyed are the run-state keys of the stages the teardown
	// destroyed through their state.
	StateDestroyed []string `json:"stateDestroyed"`
	// Deleted are the resources deleted directly; Remaining what the last
	// readback found or could not read.
	Deleted   []Resource `json:"deleted"`
	Remaining []Resource `json:"remaining"`
	Error     string     `json:"error,omitempty"`
}

// Resource is one cloud resource of an owner. A remaining resource's
// Outcome is present, or unknown when its cloud could not be read.
type Resource struct {
	Cloud   string `json:"cloud"`
	Kind    string `json:"kind,omitempty"`
	ID      string `json:"id,omitempty"`
	Scope   string `json:"scope,omitempty"`
	Outcome string `json:"outcome,omitempty"`
}

func (r Resource) String() string {
	if r.Kind == "" {
		return r.Cloud + " (" + r.Outcome + ")"
	}
	return r.Cloud + " " + r.Kind + " " + r.ID
}

// Reap finds every owner the run-state store or a cloud holds anything
// for, decides on each in owner order, takes those the decision allows,
// and writes reap.json and result.json in s.Directory through the
// redactor of every cloud's identifiers. It returns an error only for a
// reap that cannot start, before anything is touched; a reap that leaves
// anything returns a report that did not pass.
func Reap(ctx context.Context, s Settings, t Tools) (Report, error) {
	t = t.withDefaults()
	if err := s.check(); err != nil {
		return Report{}, err
	}
	directory, err := filepath.Abs(s.Directory)
	if err != nil {
		return Report{}, fmt.Errorf("%w: --directory: %w", ErrReap, err)
	}
	ids, redactor, err := readIdentifiers(s.CloudIdentifiers, t.Providers)
	if err != nil {
		return Report{}, err
	}
	redactVCS(t.VCSSweeps, redactor)
	if t.Root == nil {
		return Report{}, fmt.Errorf("%w: no repository root", ErrReap)
	}
	root, err := t.Root()
	if err != nil {
		return Report{}, fmt.Errorf("%w: %w", ErrReap, err)
	}
	revision, err := headOf(ctx, t, root)
	if err != nil {
		return Report{}, err
	}
	store, err := t.Open(ctx, s)
	if err != nil {
		return Report{}, fmt.Errorf("%w: the run-state store: %w", ErrReap, err)
	}
	if err := newDirectory(directory); err != nil {
		return Report{}, err
	}
	r := &reaper{
		s: s, t: t, store: store, ids: ids, root: root, directory: directory, now: t.Now().UTC(),
		runs: ghRuns{commands: t.Commands, gh: t.GH, getenv: t.Getenv},
	}
	report := Report{
		Schema: ReportSchema, StartedAt: r.now, DryRun: s.DryRun, Owners: []Owner{}, Clouds: []CloudReport{}, Sweepers: []SweeperReport{},
		VCSProviders: []VCSProviderReport{},
	}
	owners, labelled, leftovers, listErr := r.candidates(ctx, &report)
	if listErr != nil {
		report.Error = redactor.Scrub(listErr.Error())
	}
	r.sweepPrincipals(ctx, &report)
	r.sweepVCS(ctx, &report)
	for _, owner := range owners {
		report.Owners = append(report.Owners, r.owner(ctx, owner, labelled[owner], leftovers[owner]))
	}
	r.reportRoles(ctx, &report)
	report.FinishedAt = t.Now().UTC()
	report.Passed = passed(report)
	return report, write(directory, report, revision, redactor)
}

// check refuses settings Reap cannot start from.
func (s Settings) check() error {
	switch {
	case s.Directory == "":
		return fmt.Errorf("%w: --directory is required", ErrReap)
	case s.RunState == "":
		return fmt.Errorf("%w: --run-state is required", ErrReap)
	case s.Bound <= 0:
		return fmt.Errorf("%w: --bound must be positive", ErrReap)
	}
	return nil
}

// newDirectory creates directory, refusing one that exists with anything
// in it: an earlier reap's records are never mixed with this one's.
func newDirectory(directory string) error {
	entries, err := os.ReadDir(directory)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if err := os.MkdirAll(directory, 0o700); err != nil {
			return fmt.Errorf("%w: --directory: %w", ErrReap, err)
		}
		return nil
	case err != nil:
		return fmt.Errorf("%w: --directory: %w", ErrReap, err)
	case len(entries) > 0:
		return fmt.Errorf("%w: --directory %s is not new or empty", ErrReap, directory)
	}
	return nil
}

// readIdentifiers reads one private identifiers file for every registered
// provider, refusing a cloud no provider is registered for, a cloud named
// twice, a relative path and identifiers the provider's keys refuse. A
// registered cloud without a file is refused too, so no cloud goes
// unread. The redactor replaces every value that names an account.
func readIdentifiers(args []string, providers *provider.Registry) (map[string]provider.Identifiers, *evidence.Redactor, error) {
	files := map[string]string{}
	for _, a := range args {
		cloud, path, ok := strings.Cut(a, "=")
		switch {
		case !ok || cloud == "":
			return nil, nil, fmt.Errorf("%w: --cloud-identifiers: an argument is not <cloud>=<absolute path>", ErrReap)
		case files[cloud] != "":
			return nil, nil, fmt.Errorf("%w: --cloud-identifiers: %s is named twice", ErrReap, cloud)
		case !filepath.IsAbs(path):
			return nil, nil, fmt.Errorf("%w: --cloud-identifiers: the file of %s is not an absolute path", ErrReap, cloud)
		}
		if _, err := providers.Lookup(cloud); err != nil {
			return nil, nil, fmt.Errorf("%w: --cloud-identifiers: %w", ErrReap, err)
		}
		files[cloud] = path
	}
	out := map[string]provider.Identifiers{}
	redactor := &evidence.Redactor{}
	for _, cloud := range providers.IDs() {
		path, ok := files[cloud]
		if !ok {
			return nil, nil, fmt.Errorf("%w: --cloud-identifiers: no file names %s, whose provider is registered", ErrReap, cloud)
		}
		pr, _ := providers.Lookup(cloud)
		v, err := evidence.ReadPrivate(path, "the identifiers file of "+cloud)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: %w", ErrReap, err)
		}
		ids := provider.Identifiers(v)
		if err := provider.CheckIdentifiers(pr.IdentifierKeys(), ids); err != nil {
			return nil, nil, fmt.Errorf("%w: %s: %w", ErrReap, cloud, err)
		}
		out[cloud] = ids
		redactor.Identifiers(ids)
		// A provider requires the identifier that names its account,
		// whatever its key, so every required value is replaced.
		for _, k := range pr.IdentifierKeys() {
			if !k.Optional && !slices.Contains(evidence.Redacted, k.Name) {
				redactor.Secret(ids[k.Name], "["+k.Name+"]")
			}
		}
	}
	return out, redactor, nil
}

// headOf is the commit the checkout at root has checked out.
func headOf(ctx context.Context, t Tools, root string) (string, error) {
	var out bytes.Buffer
	if err := command.Run(ctx, t.Commands, command.Spec{
		Path: t.Git, Args: []string{"-C", root, "rev-parse", "HEAD"}, Stdout: &out, Bound: runsBound, Label: "git rev-parse",
	}); err != nil {
		return "", fmt.Errorf("%w: the checked-out revision: %w", ErrReap, err)
	}
	return strings.TrimSpace(out.String()), nil
}

// reaper is one Reap's state.
type reaper struct {
	s         Settings
	t         Tools
	store     runstate.Store
	ids       map[string]provider.Identifiers
	root      string
	directory string
	runs      Runs
	now       time.Time
}

// found is a labelled resource and the cloud that listed it.
type found struct {
	cloud string
	provider.Resource
}

func (f found) resource(outcome string) Resource {
	return Resource{Cloud: f.cloud, Kind: f.Kind, ID: f.ID, Scope: f.Scope, Outcome: outcome}
}

// candidates are the owners the store holds anything for joined with the
// owners of every resource a Reaper lists, sorted, and each owner's
// labelled resources. A provider that is no Reaper contributes owners
// through the store alone. A listing that fails is returned as the error
// while the others still count.
func (r *reaper) candidates(ctx context.Context, report *Report) ([]string, map[string][]found, map[string][]swept, error) {
	var errs []error
	owners := map[string]bool{}
	stored, err := r.store.Owners(ctx)
	if err != nil {
		errs = append(errs, fmt.Errorf("the run-state store's owners: %w", err))
	}
	for _, o := range stored {
		owners[o] = true
	}
	labelled := map[string][]found{}
	for _, cloud := range r.t.Providers.IDs() {
		pr, _ := r.t.Providers.Lookup(cloud)
		rp, ok := pr.(provider.Reaper)
		if !ok {
			report.Clouds = append(report.Clouds, CloudReport{Cloud: cloud, Error: errNoLister.Error()})
			continue
		}
		listed, err := rp.LabResources(ctx, r.ids[cloud])
		entry := CloudReport{Cloud: cloud, Read: err == nil, Resources: len(listed)}
		if err != nil {
			entry.Resources, entry.Error = 0, err.Error()
			report.Clouds = append(report.Clouds, entry)
			errs = append(errs, fmt.Errorf("%s lab resources: %w", cloud, err))
			continue
		}
		report.Clouds = append(report.Clouds, entry)
		for _, res := range listed {
			if res.Owner == "" {
				continue
			}
			owners[res.Owner] = true
			labelled[res.Owner] = append(labelled[res.Owner], found{cloud: cloud, Resource: res})
		}
	}
	leftovers := r.sweep(ctx, report)
	for owner := range leftovers {
		owners[owner] = true
	}
	return slices.Sorted(maps.Keys(owners)), labelled, leftovers, errors.Join(errs...)
}

// sweep lists every sweeper's leftovers by owner. A sweeper that cannot list
// is recorded in the report, which then does not pass; the owners it would
// have named are not known, and its listing is never read as empty.
func (r *reaper) sweep(ctx context.Context, report *Report) map[string][]swept {
	out := map[string][]swept{}
	for _, sw := range r.t.Sweepers {
		listed, err := sw.Leftovers(ctx)
		entry := SweeperReport{Name: sw.Name(), Leftovers: len(listed)}
		if err != nil {
			entry.Leftovers, entry.Error = 0, err.Error()
			report.Sweepers = append(report.Sweepers, entry)
			continue
		}
		report.Sweepers = append(report.Sweepers, entry)
		for _, l := range listed {
			out[l.Owner] = append(out[l.Owner], swept{sweeper: sw, Leftover: l})
		}
	}
	return out
}

// owner decides on one owner and, when the decision is to take it and
// this is no dry run, takes it.
func (r *reaper) owner(ctx context.Context, owner string, labelled []found, leftovers []swept) Owner {
	o := Owner{Owner: owner, StateDestroyed: []string{}, Deleted: []Resource{}, Remaining: []Resource{}}
	fail := func(err error) Owner {
		o.Decision, o.Error = DecisionFailed, err.Error()
		return o
	}
	if err := journal.CheckOwner(owner); err != nil {
		return fail(fmt.Errorf("a resource names an owner of another form; nothing is touched: %w", err))
	}
	d, err := r.journal(ctx, owner)
	if err != nil {
		return fail(err)
	}
	if d != nil {
		o.HostingEnvironment = d.HostingEnvironment
	}
	expiresAt, err := r.expiryOf(d, labelled, leftovers)
	if err != nil {
		return fail(err)
	}
	if !expiresAt.IsZero() {
		o.ExpiresAt = expiresAt.Format(time.RFC3339)
	}
	o.WorkflowRun, err = workflowRun(d, labelled)
	if err != nil {
		return fail(err)
	}
	o.Decision, err = r.decide(ctx, o.WorkflowRun, expiresAt)
	if err != nil {
		return fail(err)
	}
	if o.Decision != DecisionReap {
		return o
	}
	if r.s.DryRun {
		for _, f := range labelled {
			o.Remaining = append(o.Remaining, f.resource(managedcloudplatform.Present))
		}
		for _, l := range leftovers {
			o.Remaining = append(o.Remaining, l.resource(managedcloudplatform.Present))
		}
		return o
	}
	r.take(ctx, &o, d != nil, labelled, leftovers)
	return o
}

// journal reads owner's journal from the store: nil when it holds none.
// One that does not decode, or names another owner, is an error.
func (r *reaper) journal(ctx context.Context, owner string) (*journal.Deployment, error) {
	raw, ok, err := r.store.Get(ctx, runstate.JournalKey(owner))
	if err != nil {
		return nil, fmt.Errorf("the run-state journal; nothing is touched: %w", err)
	}
	if !ok {
		return nil, nil //nolint:nilnil // an owner without a journal is reaped through its labels alone
	}
	d, err := journal.Decode(raw)
	if err != nil {
		return nil, fmt.Errorf("the run-state journal; nothing is touched: %w", err)
	}
	if d.Owner != owner {
		return nil, fmt.Errorf("the run-state journal of %s names %s; %w", owner, d.Owner, errUntouched)
	}
	return d, nil
}

// expiry is the journal's expiry, else the latest readable expiry of the
// owner's resources; zero when none is readable.
func expiry(d *journal.Deployment, labelled []found) time.Time {
	if d != nil && !d.ExpiresAt.IsZero() {
		return d.ExpiresAt.UTC()
	}
	var latest time.Time
	for _, f := range labelled {
		if t, err := ParseExpiry(f.ExpiresAt); err == nil && t.After(latest) {
			latest = t
		}
	}
	return latest
}

// workflowRun is the workflow-run label the journal gives its stages,
// else the one the owner's resources carry. Resources that carry two
// different values are an error: which run to ask is not known.
func workflowRun(d *journal.Deployment, labelled []found) (string, error) {
	if d != nil {
		return d.Ownership().Labels[journal.WorkflowRunLabel], nil
	}
	var runs []string
	for _, f := range labelled {
		if f.WorkflowRun != "" && !slices.Contains(runs, f.WorkflowRun) {
			runs = append(runs, f.WorkflowRun)
		}
	}
	if len(runs) > 1 {
		slices.Sort(runs)
		return "", fmt.Errorf("the owner's resources name the workflow runs %s; %w", strings.Join(runs, ", "), errUntouched)
	}
	if len(runs) == 1 {
		return runs[0], nil
	}
	return "", nil
}

// decide applies the timing rule, first match first: a run whose workflow
// run is active is never taken; one whose workflow run ended is taken
// even inside its TTL; one whose workflow run GitHub cannot find is taken
// only past its TTL, since GitHub keeps a run far longer than any TTL and
// a missing one inside it means the wrong repository or no actions: read;
// and a run started outside a workflow waits for its TTL. An owner without
// a readable expiry is expired.
func (r *reaper) decide(ctx context.Context, run string, expiresAt time.Time) (string, error) {
	expired := expiresAt.IsZero() || !r.now.Before(expiresAt)
	if !InWorkflow(run) {
		if expired {
			return DecisionReap, nil
		}
		return DecisionSkippedInsideTTL, nil
	}
	status, err := r.runs.Status(ctx, run)
	switch {
	case err != nil:
		return "", fmt.Errorf("nothing is touched: %w", err)
	case status == RunActive:
		return DecisionSkippedRunActive, nil
	case status == RunEnded:
		return DecisionReap, nil
	case !expired:
		return "", fmt.Errorf(
			"GitHub has no workflow run %s inside the run's TTL, so the repository or the token's actions: read is wrong; %w", run, errUntouched)
	}
	return DecisionReap, nil
}

// take reaps one owner within the bound: the teardown through its run
// state when the store holds its journal, then a direct delete of every
// resource still labelled with the owner, then the readback. Only an
// owner whose every step passed and whose readback found nothing loses
// its run state.
func (r *reaper) take(ctx context.Context, o *Owner, stored bool, labelled []found, leftovers []swept) {
	bounded, cancel := context.WithTimeout(ctx, r.s.Bound)
	defer cancel()
	var errs []error
	if stored {
		destroyed, err := r.teardown(bounded, o.Owner)
		o.StateDestroyed = destroyed
		errs = append(errs, err)
	}
	known := map[string][]found{}
	for _, f := range labelled {
		known[f.cloud] = append(known[f.cloud], f)
	}
	deleted, err := r.deleteOwned(bounded, o.Owner, known)
	errs = append(errs, err)
	more, err := r.deleteLeftovers(bounded, o.Owner, leftovers)
	o.Deleted = slices.Concat(deleted, more)
	errs = append(errs, err)
	remaining, err := r.readback(bounded, o.Owner, known, leftovers)
	o.Remaining = remaining
	errs = append(errs, err)
	if err := errors.Join(errs...); err != nil {
		o.Decision, o.Error = DecisionFailed, err.Error()
		return
	}
	if len(remaining) > 0 {
		o.Decision, o.Error = DecisionFailed, fmt.Sprintf("%d resources remain: %s", len(remaining), remaining[0])
		return
	}
	if err := r.store.Delete(context.WithoutCancel(ctx), o.Owner); err != nil {
		o.Decision, o.Error = DecisionFailed, fmt.Sprintf("delete the run state: %v", err)
		return
	}
	o.Decision = DecisionReaped
}

// teardown rebuilds the owner's run directory from the store into
// <directory>/<owner> and tears it down from there as a resumed cleanup,
// which never offboards, and abandons a setup whose removal cannot be
// verified with its cluster. It returns the keys of the stages it
// destroyed through their state.
func (r *reaper) teardown(ctx context.Context, owner string) ([]string, error) {
	directory := filepath.Join(r.directory, owner)
	if _, err := runstate.Resume(ctx, r.store, owner, directory); err != nil {
		return []string{}, fmt.Errorf("resume the run: %w", err)
	}
	p := &managedcloudplatform.Platform{
		Root: r.root, Terraform: r.s.Terraform, Commands: r.t.Commands, Providers: r.t.Providers, RunState: keepState{r.store},
		Environment: r.t.Environment, Externals: r.t.Externals, Getenv: r.t.Getenv,
	}
	c, err := p.DownWith(ctx, testinfrastructure.Run{
		Platform: capabilityprofile.InfrastructureManagedCloudPlatform, Directory: directory, Owner: owner,
	}, managedcloudplatform.DownOptions{Resumed: true, AbandonSetup: true})
	destroyed := []string{}
	for _, cloud := range slices.Sorted(maps.Keys(c.Clouds)) {
		var cc managedcloudplatform.CloudCleanup
		if json.Unmarshal(c.Clouds[cloud], &cc) != nil {
			continue
		}
		for _, role := range slices.Sorted(maps.Keys(cc.Stages)) {
			if cc.Stages[role].State == stages.Destroyed {
				destroyed = append(destroyed, runstate.StageKey(owner, cloud, role))
			}
		}
	}
	if err != nil {
		return destroyed, fmt.Errorf("the teardown through the run state: %w", err)
	}
	return destroyed, nil
}

// deleteOwned deletes, on every cloud whose provider is a Reaper, each
// resource its owner search lists that names exactly owner, kind by kind
// in the provider's DeletionOrder. A kind outside the order is left for
// the readback to report. What each search lists is added to known.
func (r *reaper) deleteOwned(ctx context.Context, owner string, known map[string][]found) ([]Resource, error) {
	deleted := []Resource{}
	var errs []error
	for _, cloud := range r.t.Providers.IDs() {
		pr, _ := r.t.Providers.Lookup(cloud)
		listed, err := pr.Owned(ctx, r.ids[cloud], owner)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s owner search: %w", cloud, err))
			continue
		}
		for _, res := range listed {
			known[cloud] = append(known[cloud], found{cloud: cloud, Resource: res})
		}
		rp, ok := pr.(provider.Reaper)
		if !ok {
			continue
		}
		for _, kind := range rp.DeletionOrder() {
			for _, res := range listed {
				if res.Kind != kind || res.Owner != owner {
					continue
				}
				if err := rp.Delete(ctx, r.ids[cloud], res); err != nil {
					errs = append(errs, fmt.Errorf("%s delete %s %s: %w", cloud, res.Kind, res.ID, err))
					continue
				}
				deleted = append(deleted, found{cloud: cloud, Resource: res}.resource(""))
			}
		}
	}
	return deleted, errors.Join(errs...)
}

// readback searches every cloud for owner every ReadbackInterval until
// nothing names owner or the bound ends. A cloud that cannot answer ends
// it at once: what that cloud last listed of owner is unknown, and an
// error says so, since an answer not read is never absent.
func (r *reaper) readback(ctx context.Context, owner string, known map[string][]found, leftovers []swept) ([]Resource, error) {
	for {
		var remaining []Resource
		var errs []error
		for _, cloud := range r.t.Providers.IDs() {
			pr, _ := r.t.Providers.Lookup(cloud)
			listed, err := pr.Owned(ctx, r.ids[cloud], owner)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s readback: %w", cloud, err))
				remaining = append(remaining, unknown(cloud, owner, known[cloud])...)
				continue
			}
			for _, res := range listed {
				if res.Owner == owner {
					remaining = append(remaining, found{cloud: cloud, Resource: res}.resource(managedcloudplatform.Present))
				}
			}
		}
		for _, l := range leftovers {
			present, err := l.sweeper.Present(ctx, l.Leftover)
			switch {
			case err != nil:
				errs = append(errs, fmt.Errorf("%s readback of %s: %w", l.sweeper.Name(), l.ID, err))
				remaining = append(remaining, l.resource(managedcloudplatform.Unknown))
			case present:
				remaining = append(remaining, l.resource(managedcloudplatform.Present))
			}
		}
		if remaining == nil {
			remaining = []Resource{}
		}
		if len(errs) > 0 || len(remaining) == 0 {
			return remaining, errors.Join(errs...)
		}
		deadline, _ := ctx.Deadline()
		wait := time.Until(deadline)
		if wait <= 0 {
			return remaining, nil
		}
		timer := time.NewTimer(min(managedcloudplatform.ReadbackInterval, wait))
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
		// The bound's end leaves what the last read found; any other end
		// of the context is an interruption, and what remains is unread.
		if err := ctx.Err(); errors.Is(err, context.DeadlineExceeded) {
			return remaining, nil
		} else if err != nil {
			return remaining, fmt.Errorf("readback: %w", context.Cause(ctx))
		}
	}
}

// unknown is what a cloud that could not be read leaves of owner: every
// resource of owner it last listed, each unknown, or the cloud itself
// when it never listed one.
func unknown(cloud, owner string, last []found) []Resource {
	var out []Resource
	seen := map[string]bool{}
	for _, f := range last {
		key := f.Kind + "\x00" + f.ID
		if f.Owner != owner || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, f.resource(managedcloudplatform.Unknown))
	}
	if len(out) == 0 {
		out = append(out, Resource{Cloud: cloud, Outcome: managedcloudplatform.Unknown})
	}
	return out
}

// passed reports whether no owner failed, no reaped owner has anything
// remaining, every listing was read, no run left a custom role and every
// principal sweep deleted what its filter admits.
func passed(r Report) bool {
	if r.Error != "" || !principalsPassed(r) || !rolesPassed(r) || !vcsPassed(r) {
		return false
	}
	for _, s := range r.Sweepers {
		if s.Error != "" {
			return false
		}
	}
	// A cloud the reaper did not read may still hold leaked resources, so
	// the report never passes it as clean.
	for _, c := range r.Clouds {
		if !c.Read {
			return false
		}
	}
	for _, o := range r.Owners {
		if o.Decision == DecisionFailed || o.Decision == DecisionReaped && len(o.Remaining) > 0 {
			return false
		}
	}
	return true
}

// write writes the report as reap.json and its result as result.json,
// both through redactor.
func write(directory string, r Report, revision string, redactor *evidence.Redactor) error {
	result := journal.Result{CapabilityProfile: CapabilityProfile, Revision: revision, Passed: r.Passed, Error: r.Error}
	for _, o := range r.Owners {
		if o.Decision == DecisionSkippedRunActive || o.Decision == DecisionSkippedInsideTTL {
			continue
		}
		p := journal.Phase{Name: o.Owner, Passed: o.Decision != DecisionFailed, Error: o.Error}
		if p.Error == "" && !p.Passed && len(o.Remaining) > 0 {
			p.Error = o.Remaining[0].String()
		}
		// A resumed teardown leaves the run directory, with its
		// cleanup.json, below the owner's name.
		if info, err := os.Stat(filepath.Join(directory, o.Owner)); err == nil && info.IsDir() {
			p.Directory = o.Owner
		}
		result.Phases = append(result.Phases, p)
	}
	for _, c := range r.Clouds {
		if c.CustomRoles != nil {
			result.Phases = append(result.Phases, rolesPhase(c))
		}
	}
	for _, v := range r.VCSProviders {
		result.Phases = append(result.Phases, vcsPhase(v, r.DryRun))
	}
	var errs []error
	for name, value := range map[string]any{ReportFile: r, ResultFile: result} {
		text, err := redactor.RedactJSON(value)
		if err == nil {
			err = journal.WriteJSON(filepath.Join(directory, name), json.RawMessage(text))
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("write %s: %w", name, err))
		}
	}
	return errors.Join(errs...)
}

// ParseExpiry reads an expiry label: RFC 3339, or the form a cloud whose
// label values admit only lowercase letters, digits, underscores and
// hyphens stores it in, 2026-12-07t18_00_00z, which is read back upper
// cased with every underscore after the T a colon again.
func ParseExpiry(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC(), nil
	}
	upper := strings.ToUpper(s)
	if date, clock, ok := strings.Cut(upper, "T"); ok {
		upper = date + "T" + strings.ReplaceAll(clock, "_", ":")
	}
	t, err := time.Parse(time.RFC3339, upper)
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: %q is neither RFC 3339 nor its label form", ErrExpiry, s)
	}
	return t.UTC(), nil
}

// expiryOf is the owner's expiry: the journal's or the latest one its
// resources carry, and for an owner only a sweeper's leftovers name, the
// latest creation plus MaxTTL.
func (r *reaper) expiryOf(d *journal.Deployment, labelled []found, leftovers []swept) (time.Time, error) {
	if d == nil && len(labelled) == 0 && len(leftovers) > 0 {
		return leftoverExpiry(leftovers)
	}
	return expiry(d, labelled), nil
}

// deleteLeftovers deletes, through its sweeper, each leftover whose owner
// is exactly owner.
func (r *reaper) deleteLeftovers(ctx context.Context, owner string, leftovers []swept) ([]Resource, error) {
	var deleted []Resource
	var errs []error
	for _, l := range leftovers {
		if l.Owner != owner {
			continue
		}
		if err := l.sweeper.Delete(ctx, l.Leftover); err != nil {
			errs = append(errs, fmt.Errorf("%s delete %s: %w", l.sweeper.Name(), l.ID, err))
			continue
		}
		deleted = append(deleted, l.resource(""))
	}
	return deleted, errors.Join(errs...)
}

// keepState is the store a resumed teardown deletes through: its Delete
// leaves the run state, so that it goes only when take has read back every
// resource of the owner, including what the sweepers found, as absent.
type keepState struct{ runstate.Store }

func (keepState) Delete(context.Context, string) error { return nil }

// errNoLister is the error recorded for a cloud whose provider cannot list
// the resources of its runs: nothing was read of it.
var errNoLister = errors.New("the provider lists no lab resources")

// CloudReport is what Reap read of one cloud: whether the resources of its
// runs were listed, how many, and why they could not be.
type CloudReport struct {
	Cloud     string `json:"cloud"`
	Read      bool   `json:"read"`
	Resources int    `json:"resources"`
	Error     string `json:"error,omitempty"`
	// Principals is the sweep of the cloud's integration principals;
	// absent for a cloud whose provider sweeps none.
	Principals *PrincipalReport `json:"principals,omitempty"`
	// CustomRoles are the custom roles runs left in the cloud; absent for a
	// cloud whose provider reports none.
	CustomRoles *RoleReport `json:"customRoles,omitempty"`
}
