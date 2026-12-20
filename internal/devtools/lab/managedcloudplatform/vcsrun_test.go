package managedcloudplatform

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// fakeProviders are version control providers that pass, or fail when
// failing names them, recording what each run was handed.
type fakeProviders struct {
	mu      sync.Mutex
	failing []string
	ran     []string
	// problems are what a run was handed that it should not have been.
	problems []string
}

func (*fakeProviders) Admit(string, string, func(string) string) error { return nil }

func (*fakeProviders) Environment(name string, _ func(string) string) (map[string]string, error) {
	return map[string]string{"PROVIDER": name}, nil
}

func (*fakeProviders) Secrets(string, func(string) string) []string {
	return []string{"provider-secret"}
}

func (f *fakeProviders) Run(ctx context.Context, _ acceptancerun.Lab, o acceptancerun.Options, name string, m *deployment.Manifest,
	st hostedvcsproviders.Stage,
) (journal.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ran = append(f.ran, name)
	if filepath.Base(o.Directory) != name || m.Platform == nil ||
		!strings.HasSuffix(st.Directory(), filepath.Join(name, string(capabilityprofile.RootVersionControlProvider))) {
		f.problems = append(f.problems, name+": directory "+o.Directory+", stage "+st.Directory())
	}
	if listed, err := st.StateList(ctx, nil); err != nil || listed != nil {
		f.problems = append(f.problems, name+": a stage never applied lists state")
	}
	res := journal.Result{Passed: !slices.Contains(f.failing, name), Census: &journal.Census{GherkinFeatureScenarios: 2, Steps: 5}}
	if !res.Passed {
		res.Error = name + " failed"
		return res, errors.New(res.Error)
	}
	return res, nil
}

// newVCSRun is a whole run of cross-cloud-workers and
// vcs-provider-integration, the latter reaching the three cloud providers.
func newVCSRun(t *testing.T, f *fakeProviders) *wholeRunHarness {
	t.Helper()
	h := newWholeRun(t, nil)
	m := *h.env.env.ManagedCloudPlatform
	m.CapabilityProfiles = []string{first, VCSProfile}
	h.env.env.ManagedCloudPlatform = &m
	p := h.inv.platform
	definition := p.Definition
	p.Definition = func(env, name string) (capabilityprofile.Definition, error) {
		d, err := definition(env, name)
		if name == VCSProfile {
			d.Dimensions = map[string][]string{capabilityprofile.DimensionVersionControlProvider: {"github", "bitbucket-cloud", "azure-devops"}}
		}
		return d, err
	}
	p.VersionControlProviders = f
	return h
}

func TestUnitEachProviderIsAPhaseOfTheProfileResult(t *testing.T) {
	f := &fakeProviders{failing: []string{"bitbucket-cloud"}}
	h := newVCSRun(t, f)
	r, err := h.run(t)
	if err == nil || r.Passed {
		t.Fatalf("a run whose provider failed passed: %v %v %v", err, phases(r), f.ran)
	}
	if !slices.Equal(f.ran, []string{"github", "bitbucket-cloud", "azure-devops"}) || len(f.problems) > 0 {
		t.Errorf("ran %v: %v", f.ran, f.problems)
	}
	if got := phases(r); !slices.Equal(got, []string{first + " passed", VCSProfile + " failed"}) {
		t.Errorf("the run's phases %v", got)
	}
	var res journal.Result
	if err := journal.ReadJSON(filepath.Join(h.inv.run.Directory, ProfilesDirectory, VCSProfile, journal.ResultFile), &res); err != nil {
		t.Fatal(err)
	}
	if got := phases(res); !slices.Equal(got, []string{"github passed", "bitbucket-cloud failed", "azure-devops passed"}) {
		t.Errorf("the profile's phases %v", got)
	}
	for _, ph := range res.Phases {
		if ph.Directory != ph.Name {
			t.Errorf("%s's directory is %s", ph.Name, ph.Directory)
		}
	}
	if res.Census == nil || res.GherkinFeatureScenarios != 6 || !strings.Contains(res.Error, "bitbucket-cloud") {
		t.Errorf("the profile's result %+v", res)
	}
	if r.Cleanup == nil || !strings.Contains(string(*r.Cleanup), `"github":{"stages":{"version-control-provider"`) {
		t.Errorf("the teardown left the providers' stages: %v", r.CleanupError)
	}
	h.absent(t)

	// --version-control-provider narrows the profile to one provider.
	f = &fakeProviders{}
	h = newVCSRun(t, f)
	h.inv.platform.Settings.CapabilityProfiles = nil
	r, err = h.inv.platform.RunSuite(t.Context(), h.lab, acceptancerun.Options{
		Suite: h.env.suite, Root: h.env.Root, Directory: h.inv.run.Directory, CapabilityProfiles: []string{VCSProfile},
		Dimensions: map[string][]string{capabilityprofile.DimensionVersionControlProvider: {"azure-devops"}},
	})
	if err != nil || !r.Passed || !slices.Equal(f.ran, []string{"azure-devops"}) {
		t.Errorf("a run narrowed to azure-devops ran %v: %+v, %v", f.ran, r, err)
	}
}

func TestUnitAProfileWithoutItsProvidersFails(t *testing.T) {
	h := newVCSRun(t, &fakeProviders{})
	h.inv.platform.VersionControlProviders = nil
	r, err := h.run(t, VCSProfile)
	if err == nil || r.Passed {
		t.Fatalf("a run without version control providers passed: %v", err)
	}
	if !strings.Contains(err.Error(), "preflight") {
		t.Errorf("the run failed %v; want its preflight", err)
	}
}
