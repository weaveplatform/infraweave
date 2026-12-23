package managedcloudplatform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/stages"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/onboard"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// The files of a whole run, below its run directory: each capability
// profile's own directory, and the list of their results.
const (
	ProfilesDirectory = "profiles"
	ProfilesFile      = "profiles.json"
)

// The reasons a whole run skips a capability profile. A skipped
// capability profile never passed.
const (
	SkippedPreflight    = "preflight failed"
	SkippedProvisioning = "provisioning failed"
	SkippedDeadline     = "the run's TTL leaves no time before cleanup"
	// SkippedUnhealthy is followed by the capability profile after which
	// the deployment was found unhealthy.
	SkippedUnhealthy = "deployment unhealthy after "
)

// HealthReadyBound bounds the health gate's wait for the deployment and
// Dex to answer after a capability profile failed.
const HealthReadyBound = 60 * time.Second

// ErrRun is returned for a whole run that did not pass, and for one
// refused before anything was provisioned.
var ErrRun = errors.New("managed cloud platform run")

// ProfileOutcome is one entry of profiles.json: a capability profile of
// the run, whether it passed or why it was skipped, and its result.json
// relative to the run directory.
type ProfileOutcome struct {
	CapabilityProfile string `json:"capabilityProfile"`
	Passed            bool   `json:"passed"`
	Skipped           string `json:"skipped,omitempty"`
	Error             string `json:"error,omitempty"`
	Result            string `json:"result"`
}

// RunSuite runs a whole hosting environment on one deployment: the
// capability profiles o.CapabilityProfiles names, in the order the
// hosting environment lists them, or every one it lists. It runs
// Preflight with the selection's prerequisites, then Up and Attach once;
// each capability profile in its own directory below profiles/, its Go
// test ending at the last moment a capability profile may start; and
// Down once on every path on which Up returned the run's journal. A
// failed capability profile does not stop the next unless the deployment
// it leaves fails the health gate. A --fips run deploys every root with
// FIPSVariable set to FIPSMode and, after the capability profiles and
// before Down, writes FIPSFile and fails naming each process that does
// not report that mode on the test binary's certified module. It writes
// each capability profile's result.json, profiles.json and the run's
// result.json, whose phases are the capability profiles, and fails
// unless every capability profile and the teardown passed.
func (p *Platform) RunSuite(ctx context.Context, l acceptancerun.Lab, o acceptancerun.Options) (journal.Result, error) {
	result := journal.Result{CapabilityProfile: o.Suite.HostingEnvironment}
	env, err := p.environment(o.Suite.HostingEnvironment)
	if err != nil || env.ManagedCloudPlatform == nil {
		return result, fmt.Errorf("%w: %s describes no managed cloud platform: %w", ErrRun, o.Suite.HostingEnvironment, err)
	}
	selection, err := selected(env, o)
	if err != nil {
		return result, err
	}
	profiles := make([]capabilityprofile.Definition, 0, len(selection))
	for _, name := range selection {
		d, err := p.definition(env.Name, name)
		if err != nil {
			return result, fmt.Errorf("%w: %w", ErrRun, err)
		}
		profiles = append(profiles, d)
	}
	revision, changed, err := l.Revision(ctx, o.Root)
	if err != nil {
		return result, fmt.Errorf("%w: %w", ErrRun, err)
	}
	result.Revision, result.Dirty = revision, len(changed) > 0
	w := &wholeRun{p: p, l: l, o: o, env: env, profiles: profiles, result: &result}
	w.r = testinfrastructure.Run{
		Suite: profiles[0], Platform: capabilityprofile.InfrastructureManagedCloudPlatform,
		Directory: o.Directory, Owner: p.newOwner(), Progress: l.Progress,
	}
	p.Settings.CapabilityProfiles = selection
	p.Settings.FIPS = o.FIPS
	p.Settings.RunDeploysIntoClouds = o.Dimensions[capabilityprofile.DimensionRunDeploysIntoCloud]
	p.Settings.VersionControlProviders = o.Dimensions[capabilityprofile.DimensionVersionControlProvider]
	err = w.public.ScrubError(w.run(ctx))
	err = errors.Join(err, w.write(err == nil))
	if err == nil && !result.Passed {
		err = fmt.Errorf("%w: %s did not pass; %s lists each capability profile", ErrRun, env.Name, ProfilesFile)
	}
	return result, err
}

// selected is the run's selection: the names o gives, each one the
// hosting environment lists, or every one it lists, in its order.
func selected(env capabilityprofile.Environment, o acceptancerun.Options) ([]string, error) {
	listed := env.ManagedCloudPlatform.CapabilityProfiles
	if len(o.CapabilityProfiles) == 0 {
		if len(o.Dimensions) > 0 {
			return nil, fmt.Errorf("%w: a dimension selection narrows one capability profile's run, and no --capability-profile names one",
				ErrRun)
		}
		return slices.Clone(listed), nil
	}
	for _, name := range o.CapabilityProfiles {
		if !slices.Contains(listed, name) {
			return nil, fmt.Errorf("%w: hosting environment %s lists no capability profile %s; it lists %s",
				ErrRun, env.Name, name, strings.Join(listed, ", "))
		}
	}
	return slices.DeleteFunc(slices.Clone(listed), func(name string) bool { return !slices.Contains(o.CapabilityProfiles, name) }), nil
}

func (p *Platform) definition(hostingEnvironment, name string) (capabilityprofile.Definition, error) {
	if p.Definition != nil {
		return p.Definition(hostingEnvironment, name)
	}
	c, err := capabilityprofile.Load()
	if err != nil {
		return capabilityprofile.Definition{}, fmt.Errorf("the catalogue: %w", err)
	}
	return c.Definition(hostingEnvironment, name) //nolint:wrapcheck // the catalogue names the capability profile
}

func (p *Platform) newOwner() string {
	if p.NewOwner != nil {
		return p.NewOwner()
	}
	return journal.NewOwner()
}

func (p *Platform) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

// wholeRun is one RunSuite: its run, its capability profiles and what
// each came to.
type wholeRun struct {
	p        *Platform
	l        acceptancerun.Lab
	o        acceptancerun.Options
	env      capabilityprofile.Environment
	profiles []capabilityprofile.Definition
	r        testinfrastructure.Run
	result   *journal.Result
	outcomes []ProfileOutcome
	// manifest is the deployment manifest attach wrote, which each
	// capability profile reads under its own name.
	manifest deployment.Manifest
	// public redacts what the run prints and records of its tests and
	// failures once it has a journal, and nothing before.
	public *evidence.Redactor
}

func (w *wholeRun) line(message string) {
	if w.l.Progress != nil {
		w.l.Progress.Line(w.env.Name, message)
	}
}

// run is the whole run but its records.
func (w *wholeRun) run(ctx context.Context) error {
	pre, err := w.p.Preflight(ctx, w.r)
	if err != nil {
		w.skip(0, SkippedPreflight)
		return fmt.Errorf("%w: preflight: %w", ErrRun, err)
	}
	w.result.TerraformVersion = pre.TerraformVersion
	j, err := w.p.Up(ctx, w.r)
	owned := j.Owner != "" && j.Owner == w.r.Owner
	if owned {
		w.public = w.p.publicRedactor(w.r.Directory, &j)
		if w.l.Out != nil {
			out := &publicWriter{next: w.l.Out, redactor: w.public}
			defer out.flush()
			w.l.Out = out
		}
	}
	var manifest string
	if err == nil {
		manifest, err = w.attach(ctx, j)
	}
	if err != nil {
		err = fmt.Errorf("%w: provisioning: %w", ErrRun, err)
		w.result.Error = w.public.Scrub(err.Error())
		w.skip(0, SkippedProvisioning)
		if owned {
			err = errors.Join(err, w.p.Diagnostics(context.WithoutCancel(ctx), w.r))
		}
	} else {
		err = w.profilesOn(ctx, j, manifest)
		if w.o.FIPS {
			ferr := w.fips(context.WithoutCancel(ctx), j, manifest)
			if ferr != nil && w.result.Error == "" {
				w.result.Error = w.public.Scrub(ferr.Error())
			}
			err = errors.Join(err, ferr)
		}
	}
	if owned {
		err = errors.Join(err, w.down(ctx))
	}
	return err
}

// attach writes the deployment's manifest beside the journal.
func (w *wholeRun) attach(ctx context.Context, j journal.Deployment) (string, error) {
	m, err := w.p.Attach(ctx, w.r, j)
	if err != nil {
		return "", err
	}
	file := filepath.Join(w.o.Directory, acceptancerun.ManifestFile)
	if err := deployment.Write(file, &m); err != nil {
		return "", fmt.Errorf("attach: %w", err)
	}
	w.manifest = m
	return file, nil
}

// profilesOn runs each capability profile against the deployment of j,
// gating each on the deadline and each after the first on the health of
// the deployment the one before left, and renews every worker pool
// cloud's credentials while they run.
func (w *wholeRun) profilesOn(ctx context.Context, j journal.Deployment, manifest string) error {
	stop := w.keepFresh(ctx)
	defer stop()
	lastStart := j.ExpiresAt.Add(-time.Duration(j.CleanupSeconds) * time.Second)
	var failed []string
	var unhealthy error
	for i, d := range w.profiles {
		if !w.p.now().Before(lastStart) {
			w.skip(i, SkippedDeadline)
			for _, later := range w.profiles[i:] {
				failed = append(failed, later.Name)
			}
			break
		}
		passed := w.profile(ctx, j, d, manifest, lastStart)
		if !passed {
			failed = append(failed, d.Name)
		}
		if !w.p.now().Before(lastStart) {
			continue
		}
		if err := w.healthy(ctx, j, passed); err != nil {
			w.line("the deployment is unhealthy after " + d.Name + ": " + err.Error())
			unhealthy = fmt.Errorf("%w: the deployment is unhealthy after %s: %w", ErrRun, d.Name, err)
			w.skip(i+1, SkippedUnhealthy+d.Name)
			for _, later := range w.profiles[i+1:] {
				failed = append(failed, later.Name)
			}
			break
		}
	}
	if len(failed) > 0 {
		return errors.Join(fmt.Errorf("%w: %s failed: %s; each capability profile's records are in its directory below %s",
			acceptancerun.ErrFailed, w.env.Name, strings.Join(failed, ", "), ProfilesDirectory), unhealthy)
	}
	return unhealthy
}

// profile runs one capability profile into its own directory, its Go
// test started with the run's environment, against the manifest under
// the capability profile's own
// name, and ending at lastStart; on a coverage run, collects the
// deployment's coverage once the test ends, whatever its outcome, which
// fails the capability profile when it cannot be collected; on a
// deployed target, fails it when its gherkin feature scenarios left a
// space behind; and writes its result.json and, when its tests failed,
// RefusalsFile and, when it failed at all, the run's diagnostics into its
// evidence. It reports whether it passed.
func (w *wholeRun) profile(ctx context.Context, j journal.Deployment, d capabilityprofile.Definition, manifest string, lastStart time.Time) bool {
	directory := filepath.Join(w.o.Directory, ProfilesDirectory, d.Name)
	res := journal.Result{
		CapabilityProfile: d.ID(), Revision: w.result.Revision, Dirty: w.result.Dirty, TerraformVersion: w.result.TerraformVersion,
		Narrowed: w.o.Narrowed(),
	}
	err := os.MkdirAll(directory, 0o700)
	own := manifest
	if err == nil {
		own, err = w.profileManifest(manifest, d, directory)
	}
	if err == nil {
		o := w.o
		o.Suite, o.Platform, o.Directory, o.Manifest = d, capabilityprofile.InfrastructureManagedCloudPlatform, directory, own
		o.Environ = w.testEnviron(slices.Clone(w.o.Environ))
		federation := d.Name == FederationProfile
		if federation {
			o.Environ = append(o.Environ, EnvFederationEvidence+"="+directory)
		}
		since := w.p.now()
		pctx, cancel := context.WithTimeout(ctx, lastStart.Sub(w.p.now()))
		if d.Name == VCSProfile {
			err = w.versionControlProviders(pctx, o, &res)
		} else {
			err = w.l.Profile(pctx, o, &res)
		}
		cancel()
		// Collecting coverage restarts the controllers, whose logs start anew.
		if err != nil {
			err = errors.Join(err, w.refusals(context.WithoutCancel(ctx), directory, since))
		}
		if federation {
			notes, ferr := w.federationEvidence(ctx, j, d, directory, since)
			res.Notes = notes
			err = errors.Join(err, ferr)
		}
		if w.p.Settings.Coverage {
			err = errors.Join(err, w.coverage(ctx, j, manifest, directory, d.Name))
		}
		if d.Target == capabilityprofile.TargetDeployed {
			err = errors.Join(err, w.leftovers(ctx, d.Name))
		}
	}
	if err != nil {
		res.Error = w.public.Scrub(err.Error())
		err = errors.Join(err, w.p.diagnostics(context.WithoutCancel(ctx), w.r, directory))
	}
	res.Passed = err == nil
	if werr := journal.WriteJSON(filepath.Join(directory, journal.ResultFile), res); werr != nil {
		res.Passed = false
		res.Error = w.public.Scrub(errors.Join(err, werr).Error())
	}
	w.record(d.Name, res, "")
	return res.Passed
}

// profileManifest is the manifest capability profile d reads: shared,
// when it names d, or a copy in d's directory that names d in its
// envelope and its workers entries. The acceptance harness takes its
// target from the capability profile its manifest names, so a profile
// that reads another's manifest would run on that profile's target. The
// harness decodes and validates the copy as it borrows it.
func (w *wholeRun) profileManifest(shared string, d capabilityprofile.Definition, directory string) (string, error) {
	if w.manifest.CapabilityProfile == d.ID() {
		return shared, nil
	}
	m := w.manifest
	m.CapabilityProfile = d.ID()
	m.Workers = slices.Clone(w.manifest.Workers)
	for i := range m.Workers {
		m.Workers[i].CapabilityProfile = d.ID()
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return "", fmt.Errorf("%w: the manifest of %s: %w", ErrRun, d.Name, err)
	}
	file := filepath.Join(directory, acceptancerun.ManifestFile)
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // the capability profile's own directory
	if err == nil {
		_, err = f.Write(append(raw, '\n'))
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}
	if err != nil {
		return "", fmt.Errorf("%w: the manifest of %s: %w", ErrRun, d.Name, err)
	}
	return file, nil
}

// LeftoversFile is where, below the run's evidence directory and a
// directory named for the capability profile, a deployed target's
// leftover check records the spaces, stacks and contexts it found.
const LeftoversFile = "leftovers.json"

// ErrLeftovers fails a capability profile whose gherkin feature scenarios
// left a space, a stack, a context or an integration in the run space.
var ErrLeftovers = errors.New("gherkin feature scenarios left spaces, stacks, contexts or integrations behind")

// leftovers lists, with the accountAdmin key, the spaces below the run
// space, and the stacks, contexts and integrations in or below it, whose names carry
// the prefix of a gherkin feature scenario's names: what a cleanup did
// not delete, which offboarding's deletion of the run space would
// otherwise refuse only at teardown, naming no capability profile. It
// records each as its kind and name, an empty list when there are none, in <evidence>/<name>/leftovers.json and fails when it found
// any or could not look.
func (w *wholeRun) leftovers(ctx context.Context, name string) error {
	v, ok := w.p.hosted.Load(w.r.Owner)
	if !ok || w.manifest.Platform == nil {
		return fmt.Errorf("%w: the leftover check: the run holds no onboarded deployment", ErrRun)
	}
	keyFile := w.manifest.Platform.KeyFiles[onboard.AccountAdmin]
	names, err := w.p.onboarder().Leftovers(ctx, v.(onboard.Config), keyFile, w.manifest.Platform.RunSpace) //nolint:forcetypeassert // only Up stores
	if err != nil {
		return fmt.Errorf("%w: the leftover check: %w", ErrRun, err)
	}
	if names == nil {
		names = []string{}
	}
	dir := filepath.Join(w.o.Directory, evidence.Directory, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("%w: the leftover check: %w", ErrRun, err)
	}
	if err := journal.WriteJSON(filepath.Join(dir, LeftoversFile), names); err != nil {
		return fmt.Errorf("%w: the leftover check: %w", ErrRun, err)
	}
	if len(names) > 0 {
		w.line(name + " left " + strconv.Itoa(len(names)) + " spaces, stacks, contexts or integrations in the run space")
		return fmt.Errorf("%w: %s left %s in the run space; %s/%s/%s lists them",
			ErrLeftovers, name, strings.Join(names, ", "), evidence.Directory, name, LeftoversFile)
	}
	return nil
}

// healthy is the gate after a capability profile: after a failure, the
// deployment and Dex ready within HealthReadyBound, and the running vCPUs within the bound; after a pass,
// the running vCPUs alone.
func (w *wholeRun) healthy(ctx context.Context, j journal.Deployment, passed bool) error {
	if !passed {
		if v, ok := w.p.hosted.Load(w.r.Owner); ok {
			if err := w.p.onboarder().WaitReady(ctx, v.(onboard.Config), w.p.now().Add(HealthReadyBound)); err != nil { //nolint:forcetypeassert // only Up stores
				return fmt.Errorf("the deployment is not ready: %w", err)
			}
		}
	}
	identifiers := map[string]provider.Identifiers{}
	for cloud, c := range j.Clouds {
		if slices.Contains(w.env.ManagedCloudPlatform.WorkerPoolClouds, cloud) {
			identifiers[cloud] = provider.Identifiers(c.Identifiers)
		}
	}
	return CheckRunning(ctx, w.p.providers(), identifiers, w.r.Owner, w.env.ManagedCloudPlatform.Bounds)
}

// skip records every capability profile from the one at index from on as
// skipped for reason.
func (w *wholeRun) skip(from int, reason string) {
	for _, d := range w.profiles[from:] {
		w.record(d.Name, journal.Result{CapabilityProfile: d.ID(), Revision: w.result.Revision, Dirty: w.result.Dirty, Skipped: reason}, reason)
		w.line(d.Name + " skipped: " + reason)
	}
}

// record adds a capability profile's outcome to the run's phases and to
// profiles.json; a skipped one's result.json is written here, since it
// never ran.
func (w *wholeRun) record(name string, res journal.Result, skipped string) {
	dir := path.Join(ProfilesDirectory, name)
	ph := journal.Phase{Name: name, Directory: dir, Passed: res.Passed, Census: res.Census, Error: res.Error, Skipped: skipped, Note: strings.Join(res.Notes, "; ")}
	w.result.Phases = append(w.result.Phases, ph)
	w.outcomes = append(w.outcomes, ProfileOutcome{
		CapabilityProfile: name, Passed: res.Passed, Skipped: skipped, Error: res.Error, Result: path.Join(dir, journal.ResultFile),
	})
	if skipped != "" {
		directory := filepath.Join(w.o.Directory, filepath.FromSlash(dir))
		if err := os.MkdirAll(directory, 0o700); err == nil {
			_ = journal.WriteJSON(filepath.Join(directory, journal.ResultFile), res)
		}
	}
}

// down tears the deployment down once and records its cleanup; a failed
// teardown keeps diagnostics and leaves the capability profiles' results
// as they are.
func (w *wholeRun) down(ctx context.Context) error {
	cleanup, err := w.p.Down(context.WithoutCancel(ctx), w.r)
	raw, merr := json.Marshal(cleanup)
	if err = errors.Join(err, merr); err == nil {
		record := json.RawMessage(raw)
		w.result.Cleanup = &record
		return nil
	}
	w.result.CleanupError = w.public.Scrub(err.Error())
	return errors.Join(fmt.Errorf("%w: teardown: %w", ErrRun, err), w.p.Diagnostics(context.WithoutCancel(ctx), w.r))
}

// write writes profiles.json and the run's result.json, which passes only
// when the run ran clean and every capability profile and the teardown
// passed.
func (w *wholeRun) write(clean bool) error {
	w.result.Passed = clean && w.result.CleanupError == "" && len(w.outcomes) == len(w.profiles) &&
		!slices.ContainsFunc(w.outcomes, func(o ProfileOutcome) bool { return !o.Passed })
	if w.result.Passed && w.result.Cleanup == nil {
		w.result.Passed = false
	}
	var census journal.Census
	for _, ph := range w.result.Phases {
		if ph.Census != nil {
			census.GherkinFeatureScenarios += ph.GherkinFeatureScenarios
			census.Steps += ph.Steps
		}
	}
	if w.result.Passed {
		w.result.Census = &census
	}
	errs := []error{
		journal.WriteJSON(filepath.Join(w.o.Directory, ProfilesFile), w.outcomes),
		journal.WriteJSON(filepath.Join(w.o.Directory, journal.ResultFile), w.result),
	}
	if err := errors.Join(errs...); err != nil {
		w.result.Passed = false
		return fmt.Errorf("%w: %w", ErrRun, err)
	}
	return nil
}

// providers are the run's worker pool clouds' providers, each that the
// registry holds.
func (w *wholeRun) providers() []provider.Provider {
	var out []provider.Provider
	for _, cloud := range w.env.ManagedCloudPlatform.WorkerPoolClouds {
		if pr, err := w.p.providers().Lookup(cloud); err == nil {
			out = append(out, pr)
		}
	}
	return out
}

// keepFresh renews every worker pool cloud's credentials now and then
// every stages.RefreshInterval until stop is called: a capability
// profile's go test reads the token files the providers keep, whose
// tokens last minutes. A failed renewal is reported and retried, as
// during provisioning.
func (w *wholeRun) keepFresh(ctx context.Context) (stop func()) {
	e := &stages.Engine{Providers: w.providers(), Progress: w.l.Progress}
	for _, pr := range e.Providers {
		if err := pr.Refresh(ctx); err != nil && w.l.Progress != nil {
			w.l.Progress.Line(pr.ID(), "credential refresh failed, retried at the next refresh: "+err.Error())
		}
	}
	return e.KeepFresh(ctx)
}

// testEnviron is environ with every worker pool cloud's provider
// environment. The go test reaches each cluster through its kubeconfig,
// whose credential plugin runs with the test's environment: the aws CLI
// assumes AWS_ROLE_ARN only with the web identity token file the aws
// provider names, and kubelogin reads the federated token file the azure
// provider names, as a grant step does to sign in to Entra ID.
func (w *wholeRun) testEnviron(environ []string) []string {
	for _, pr := range w.providers() {
		environ = pr.Environment(environ)
	}
	return environ
}
