package managedcloudplatform

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/coverflush"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// standInGo is the go executable the whole-run control's acceptance run names; the
// standInTests runner answers it.
const standInGo = "go"

// standInReport is the cucumber report of one passed
// gherkin feature scenario that standInTests writes for a passing capability profile.
const standInReport = `[{"uri":"features/workers/cross_cloud_workers.feature",` +
	`"elements":[{"type":"scenario","steps":[{"result":{"status":"passed"}}]}]}]`

// errStandInFailure is the go test failure standInTests reports.
var errStandInFailure = errors.New("the stand-in capability profile fails")

// standInTests stands in for a capability profile's go test in the
// whole-run control: go test fails for the capability profile failing
// names and otherwise writes standInReport where the run reads its
// cucumber report and, for the FederationProfile, whose environment names
// its evidence directory, the admissions the gherkin feature scenarios of
// the feature file federation record against its manifest's relying
// parties; go list answers a version; go tool, which merges a
// coverage run's coverage, runs the go on PATH; every other command goes
// to next.
type standInTests struct {
	failing    string
	federation string
	next       command.Runner
}

func (s standInTests) Start(spec command.Spec) (command.Process, error) {
	if spec.Path != standInGo {
		return s.next.Start(spec) //nolint:wrapcheck // the runner names the command
	}
	write := func(out string) {
		if spec.Stdout != nil {
			_, _ = io.WriteString(spec.Stdout, out)
		}
	}
	switch {
	case len(spec.Args) > 0 && spec.Args[0] == "list":
		write("v0.0.0-controls\n")
		return finishedProcess{}, nil
	case len(spec.Args) > 0 && spec.Args[0] == "tool":
		return command.Exec{}.Start(spec) //nolint:wrapcheck // the runner names the command
	case len(spec.Args) == 0 || spec.Args[0] != "test":
		return nil, fmt.Errorf("%w: the stand-in go answers no %v", errStandIn, spec.Args)
	}
	cucumber, admissions := "", ""
	for _, kv := range spec.Env {
		if v, ok := strings.CutPrefix(kv, acceptancerun.EnvCucumber+"="); ok {
			cucumber = v
		}
		if v, ok := strings.CutPrefix(kv, EnvFederationEvidence+"="); ok {
			admissions = v
		}
	}
	// The cucumber report is <run>/profiles/<name>/evidence/cucumber.json.
	if filepath.Base(filepath.Dir(filepath.Dir(cucumber))) == s.failing {
		write("--- FAIL: " + errStandInFailure.Error() + "\n")
		return exitedProcess{code: 1}, nil
	}
	if admissions != "" && s.federation != "" {
		if err := s.admit(admissions); err != nil {
			return nil, err
		}
	}
	if err := evidence.WritePrivate(cucumber, []byte(standInReport)); err != nil {
		return nil, fmt.Errorf("%w: %w", errStandIn, err)
	}
	return finishedProcess{}, nil
}

// exitedProcess is a command that has already exited with code.
type exitedProcess struct{ code int }

func (exitedProcess) Done() <-chan struct{}                        { return closedChannel }
func (p exitedProcess) Wait() error                                { return &command.ExitError{Code: p.code} }
func (exitedProcess) Terminate(time.Duration, time.Duration) error { return nil }

// wholeRun requires a whole coverage run of the hosting environment's
// capability profiles on one deployment, the first failing, to record
// the first failed and the others passed, each with its own result.json
// and the coverage collected after it, each on the deployed target with
// an empty leftovers.json, and one teardown that passed and left nothing
// of the run on any cloud or in the store. Each capability profile is the
// first one's definition under its own name with the catalogue's target
// and dimensions, so every one reads the controls' fixture roots.
//
// The FederationProfile applies its run-deploys-into clouds' fixture
// relying-party roots after attach and fails naming exactly the
// combinations controlsUnproven lists, with one missing record each in
// its combinations.json, and the teardown leaves none of their records.
func (e *environmentControls) wholeRun(ctx context.Context) error {
	inv, err := e.deployment("whole")
	if err != nil {
		return err
	}
	e.owned = append(e.owned, inv)
	first := e.suite.Name
	profiles := e.env.ManagedCloudPlatform.CapabilityProfiles
	if len(profiles) < 2 {
		return fmt.Errorf("%w: %s lists %v; the whole-run control needs a capability profile after the failing first", errUnmet, e.name, profiles)
	}
	p := inv.platform
	var deployed []string
	p.Definition = func(hostingEnvironment, name string) (capabilityprofile.Definition, error) {
		d := e.suite
		d.Name = name
		listed, err := e.catalog.Definition(hostingEnvironment, name)
		if err != nil {
			return d, err //nolint:wrapcheck // the catalogue names the capability profile
		}
		d.Target, d.Dimensions = listed.Target, listed.Dimensions
		if d.Target == capabilityprofile.TargetDeployed && !slices.Contains(deployed, name) {
			deployed = append(deployed, name)
		}
		return d, nil
	}
	p.NewOwner = func() string { return inv.run.Owner }
	p.Settings.Coverage, p.Settings.CoverImages = true, e.coverImages
	next := e.Commands
	if next == nil {
		next = command.Exec{}
	}
	// The fake clouds keep no audit record of a proven combination, so the
	// run reads their audit logs once.
	p.AuditBound = time.Nanosecond
	federation, err := e.federationFeature()
	if err != nil {
		return err
	}
	l := acceptancerun.Lab{
		Commands: standInTests{failing: first, federation: federation, next: next}, Go: standInGo, Git: p.git(), Progress: e.Progress,
	}
	r, err := p.RunSuite(ctx, l, acceptancerun.Options{Suite: e.suite, Root: e.Root, Directory: inv.run.Directory})
	inv.cleaned = r.Cleanup != nil
	if !errors.Is(err, acceptancerun.ErrFailed) || r.Passed {
		return fmt.Errorf("%w: a whole run whose first capability profile fails did not fail by it: %w", errUnmet, err)
	}
	var got []string
	for _, ph := range r.Phases {
		got = append(got, fmt.Sprintf("%s:%t:%s", ph.Name, ph.Passed, ph.Skipped))
	}
	passes := func(name string) bool { return name != first && name != FederationProfile }
	var want []string
	for _, name := range profiles {
		want = append(want, fmt.Sprintf("%s:%t:", name, passes(name)))
	}
	if !slices.Equal(got, want) {
		return fmt.Errorf("%w: the whole run's capability profiles are %v, not %v", errUnmet, got, want)
	}
	for _, name := range profiles {
		var res journal.Result
		if err := journal.ReadJSON(filepath.Join(inv.run.Directory, ProfilesDirectory, name, journal.ResultFile), &res); err != nil {
			return err //nolint:wrapcheck // journal names the file
		}
		if res.Passed != passes(name) {
			return fmt.Errorf("%w: %s's result.json records passed %t", errUnmet, name, res.Passed)
		}
	}
	if r.Cleanup == nil || r.CleanupError != "" {
		return fmt.Errorf("%w: the whole run's teardown did not pass: %s", errUnmet, r.CleanupError)
	}
	if err := e.absent(inv.run.Owner); err != nil {
		return err
	}
	if owners, err := e.store.Owners(ctx); err != nil || slices.Contains(owners, inv.run.Owner) {
		return fmt.Errorf("%w: the run-state store still holds the whole run's state: %w", errUnmet, err)
	}
	if _, err := os.Stat(filepath.Join(inv.run.Directory, ProfilesFile)); err != nil {
		return fmt.Errorf("%w: the whole run wrote no %s: %w", errUnmet, ProfilesFile, err)
	}
	if err := leftoversRecorded(inv.run.Directory, deployed); err != nil {
		return err
	}
	if slices.Contains(profiles, FederationProfile) {
		if err := e.unprovenRecorded(inv.run.Directory); err != nil {
			return err
		}
	}
	return e.collected(inv.run.Directory, profiles)
}

// leftoversRecorded requires each deployed-target capability profile of
// the run in run to have recorded an empty leftovers.json: the stand-in
// onboarding's run space keeps nothing.
func leftoversRecorded(run string, profiles []string) error {
	if len(profiles) == 0 {
		return fmt.Errorf("%w: the whole run ran no capability profile on the deployed target", errUnmet)
	}
	for _, name := range profiles {
		var names []string
		if err := journal.ReadJSON(filepath.Join(run, evidence.Directory, name, LeftoversFile), &names); err != nil {
			return err //nolint:wrapcheck // journal names the file
		}
		if names == nil || len(names) > 0 {
			return fmt.Errorf("%w: %s recorded the leftovers %v, not an empty list", errUnmet, name, names)
		}
	}
	return nil
}

// collected requires the coverage run in run to have reviewed the -cover
// images as the ones it deploys, and to have collected each capability profile's coverage: the server's and every
// worker pool cloud's controller Pod's below its coverage/, merged into
// cover-<hosting-environment>-<capability-profile>.
func (e *environmentControls) collected(run string, profiles []string) error {
	var rv Review
	if err := journal.ReadJSON(filepath.Join(run, ReviewFile), &rv); err != nil {
		return err //nolint:wrapcheck // journal names the file
	}
	if !rv.Release.Coverage || rv.Release.ServerImage != controlsServerCoverImage || rv.Release.ControllerImage != controlsWorkerCoverImage {
		return fmt.Errorf("%w: the coverage run reviewed the release %+v, not the -cover images", errUnmet, rv.Release)
	}
	for _, name := range profiles {
		cover := filepath.Join(run, ProfilesDirectory, name, acceptancerun.CoverProvisioned)
		dirs := []string{filepath.Join(cover, ServerCoverage, fake.CoverageHost), filepath.Join(run, CoverArtifactPrefix+e.name+"-"+name)}
		for _, cloud := range e.env.ManagedCloudPlatform.WorkerPoolClouds {
			dirs = append(dirs, filepath.Join(cover, WorkerCoveragePrefix+cloud, standInControllerPod))
		}
		for _, dir := range dirs {
			if !holdsCoverage(dir) {
				return fmt.Errorf("%w: %s holds no meta and counters files after %s", errUnmet, dir, name)
			}
		}
	}
	return nil
}

// holdsCoverage reports whether dir holds a meta and a counters file.
func holdsCoverage(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	var meta, counters bool
	for _, e := range entries {
		meta = meta || strings.HasPrefix(e.Name(), coverflush.MetaPrefix)
		counters = counters || strings.HasPrefix(e.Name(), coverflush.CountersPrefix)
	}
	return meta && counters
}

// federationFeature is the FederationProfile's feature file, whose
// gherkin feature scenarios the stand-in go test records the admissions
// of; empty when the environment does not list the profile.
func (e *environmentControls) federationFeature() (string, error) {
	if !slices.Contains(e.env.ManagedCloudPlatform.CapabilityProfiles, FederationProfile) {
		return "", nil
	}
	d, err := e.catalog.Definition(e.name, FederationProfile)
	if err != nil {
		return "", err //nolint:wrapcheck // the catalogue names the capability profile
	}
	return filepath.Join(e.Root, "test", "acceptance", filepath.FromSlash(d.GherkinFeaturePath)), nil
}

// unprovenRecorded requires the FederationProfile of the whole run in run
// to have read a manifest with relying parties of every run-deploys-into
// cloud, and to have recorded in its combinations.json each combination
// its feature holds a granted and a refused gherkin feature scenario of
// as proven, from the admissions the stand-in go test recorded against
// the fixture relying parties' value hashes, and every other as missing,
// the controlsUnproven it failed naming exactly.
func (e *environmentControls) unprovenRecorded(run string) error {
	d, err := e.catalog.Definition(e.name, FederationProfile)
	if err != nil {
		return err //nolint:wrapcheck // the catalogue names the capability profile
	}
	feature, err := e.federationFeature()
	if err != nil {
		return err
	}
	scenarios, err := federationScenarios(feature)
	if err != nil {
		return err
	}
	var want, controlsUnproven []CombinationRecord
	for _, c := range d.Combinations(nil) {
		r := record(c)
		granted := slices.ContainsFunc(scenarios, func(s featureScenario) bool {
			return s.combination == r && s.expect == deployment.ExpectGranted
		})
		refused := slices.ContainsFunc(scenarios, func(s featureScenario) bool {
			return s.combination == r && s.expect == deployment.ExpectRefused
		})
		r.Outcome = OutcomeMissing
		if granted && refused {
			r.Outcome = OutcomeProven
		} else {
			controlsUnproven = append(controlsUnproven, r)
		}
		want = append(want, r)
	}
	directory := filepath.Join(run, ProfilesDirectory, FederationProfile)
	m, err := deployment.Read(filepath.Join(directory, acceptancerun.ManifestFile))
	if err != nil {
		return fmt.Errorf("%w: %s read no manifest: %w", errUnmet, FederationProfile, err)
	}
	for _, cloud := range d.Dimensions[capabilityprofile.DimensionRunDeploysIntoCloud] {
		if !slices.ContainsFunc(m.RelyingParties, func(rp deployment.RelyingParty) bool { return rp.Cloud == cloud }) {
			return fmt.Errorf("%w: %s's manifest names no relying party of %s", errUnmet, FederationProfile, cloud)
		}
	}
	var got []CombinationRecord
	if err := journal.ReadJSON(filepath.Join(directory, CombinationsFile), &got); err != nil {
		return err //nolint:wrapcheck // journal names the file
	}
	if !slices.Equal(got, want) {
		return fmt.Errorf("%w: %s's %s lists %v, not %v", errUnmet, FederationProfile, CombinationsFile, got, want)
	}
	var res journal.Result
	if err := journal.ReadJSON(filepath.Join(directory, journal.ResultFile), &res); err != nil {
		return err //nolint:wrapcheck // journal names the file
	}
	missing := fmt.Sprintf("%d of %d are missing", len(controlsUnproven), len(want))
	if !strings.Contains(res.Error, ErrCombinationsMissing.Error()) || !strings.Contains(res.Error, missing) {
		return fmt.Errorf("%w: %s failed by %q, not by its %s", errUnmet, FederationProfile, res.Error, missing)
	}
	for _, r := range controlsUnproven {
		if !strings.Contains(res.Error, r.String()) {
			return fmt.Errorf("%w: %s failed without naming %s", errUnmet, FederationProfile, r)
		}
	}
	return nil
}

// admit writes the admissions the federation feature's gherkin feature
// scenarios record against the relying parties of the manifest in
// directory to its admissions.json.
func (s standInTests) admit(directory string) error {
	m, err := deployment.Read(filepath.Join(directory, acceptancerun.ManifestFile))
	if err != nil {
		return fmt.Errorf("%w: %w", errStandIn, err)
	}
	admissions, err := standInAdmissions(s.federation, m.RelyingParties)
	if err != nil {
		return err
	}
	if err := journal.WriteJSON(filepath.Join(directory, AdmissionsFile), admissions); err != nil {
		return fmt.Errorf("%w: %w", errStandIn, err)
	}
	return nil
}
