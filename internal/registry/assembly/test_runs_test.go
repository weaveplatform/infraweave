package assembly

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"gopkg.in/yaml.v3"

	configapi "github.com/weaveplatform/infraweave/internal/configuration/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/module"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// creator records each run it is asked to create and answers it a new
// ID, or err.
type creator struct {
	mu  sync.Mutex
	got []runsapi.CreateRequest
	ids []kernel.ULID
	err error
}

func (c *creator) Create(_ context.Context, r runsapi.CreateRequest) (runsapi.CreatedRun, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return runsapi.CreatedRun{}, c.err
	}
	id := kernel.NewULID()
	c.got, c.ids = append(c.got, r), append(c.ids, id)
	return runsapi.CreatedRun{ID: id, Created: true}, nil
}

// byTitle is the ID of the run created for the test case named title.
func (c *creator) byTitle(t *testing.T, title string) kernel.ULID {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, r := range c.got {
		if r.Title == title {
			return c.ids[i]
		}
	}
	t.Fatalf("no run was created for the test case %q", title)
	return kernel.ULID{}
}

func (c *creator) titles() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, 0, len(c.got))
	for _, r := range c.got {
		out = append(out, r.Title)
	}
	return out
}

// runtimeConfigs is the runs domain's check of a runtime configuration.
// runtimeConfigs checks a runtime configuration as the runs domain does in
// shape: its YAML decoded, stored as JSON, its environment the variables.
func runtimeConfigs() runsapi.RuntimeConfigs { return checks{} }

type checks struct{}

func (checks) Check(raw json.RawMessage, _ string) (runsapi.CheckedRuntimeConfig, error) {
	var in struct {
		YAML string `json:"yaml"`
	}
	var doc map[string]any
	if json.Unmarshal(raw, &in) != nil || yaml.Unmarshal([]byte(in.YAML), &doc) != nil {
		return runsapi.CheckedRuntimeConfig{}, &kernel.Invalid{Detail: "/runtimeConfig/yaml: not a runtime configuration"}
	}
	env, _ := doc["environment"].(map[string]any)
	delete(doc, "environment")
	stored, err := json.Marshal(doc)
	out := runsapi.CheckedRuntimeConfig{Stored: stored}
	for _, k := range slices.Sorted(maps.Keys(env)) {
		out.Environment = append(out.Environment, runsapi.Variable{Name: k, Value: fmt.Sprint(env[k])})
	}
	return out, err //nolint:wrapcheck // a map of decoded YAML encodes
}

func (checks) Public(stored json.RawMessage) (json.RawMessage, error) { return stored, nil }

// testRunHarness is an archive harness whose domain creates its test runs
// through runs, its module's elements resolved through env.
type testRunHarness struct {
	archiveHarness
	runs     *creator
	env      *environment
	triggers *releaseTriggers
}

// configFile is the module's configuration file at its project root,
// network.
const configFile = "network/.infraweave/config.yml"

func newTestRunHarness(t *testing.T, config string) testRunHarness {
	t.Helper()
	runs := &creator{}
	triggers := &releaseTriggers{}
	env := &environment{}
	files := fstest.MapFS{"network/main.tf": {Data: []byte("terraform {}\n")}}
	if config != "" {
		files[configFile] = &fstest.MapFile{Data: []byte(config)}
	}
	h := newArchiveHarness(t, "network", files, DefaultSettings(), func(d *Deps) {
		d.Runs, d.RuntimeConfigs, d.Contexts, d.Environment = runs, runtimeConfigs(), &attached{}, env
		d.Triggers = triggers
	})
	return testRunHarness{archiveHarness: h, runs: runs, env: env, triggers: triggers}
}

// archive runs the queued archive job.
func (h testRunHarness) archive(t *testing.T) {
	t.Helper()
	r := h.archiveJob(t)
	if err := r.Handler(t.Context(), h.claim(t, r)); err != nil {
		t.Fatalf("the archive job = %v", err)
	}
}

// checked is what the runs domain's check answers for yaml, a runtime
// configuration's text.
func checked(t *testing.T, yaml string) runsapi.CheckedRuntimeConfig {
	t.Helper()
	raw, err := json.Marshal(map[string]string{"yaml": yaml})
	if err != nil {
		t.Fatal(err)
	}
	c, err := runtimeConfigs().Check(raw, "terraform")
	if err != nil {
		t.Fatalf("Check(%s) = %v", yaml, err)
	}
	return c
}

// TestAccAModuleVersionStartsATestRunForEachTestCase checks that a version
// whose configuration file names test cases stays PENDING once its
// archive is built and starts one TESTING run per case, each carrying the
// module, the version's commit, the module's elements and the case's
// settings, with no confirmation; that a version with no test case is
// ACTIVE with none; and that a file whose cases do not hold refuses the
// release.
//
// ref: decision 0014 § "Module versions"; report 15 § 4, § 6.1
// ref: Spacelift as observed, 2026-12-19: one TESTING run per test case, titled by its name, QUEUED
func TestAccAModuleVersionStartsATestRunForEachTestCase(t *testing.T) {
	t.Run("test cases", func(t *testing.T) {
		h := newTestRunHarness(t, `
module_version: 0.1.0
test_defaults:
  environment:
    TF_VAR_region: eu
tests:
  - name: plain
  - name: broken
    negative: true
    project_root: examples/broken
    terraform_version: 1.5.5
`)
		own := configapi.Element{Name: "TF_VAR_own", Value: secret("1"), Checksum: "own"}
		if err := h.d.ContextAttachments().SetElement(t.Context(), h.acct, h.module, own); err != nil {
			t.Fatal(err)
		}
		shared := kernel.NewULID()
		if err := h.d.ContextAttachments().AttachContext(t.Context(), configapi.ModuleContextAttachment{
			Account: h.acct, ID: kernel.NewULID(), Module: h.module, Context: shared, Priority: 1,
		}); err != nil {
			t.Fatal(err)
		}
		h.env.out = []configapi.Element{
			{Name: "TF_VAR_own", Value: secret("1"), Checksum: "own"},
			{Name: "TF_VAR_shared", Value: secret("2"), Checksum: "shared"},
		}
		v, err := h.d.Modules().CreateVersion(t.Context(), registryapi.NewVersion{Account: h.acct, Module: h.module})
		if err != nil {
			t.Fatal(err)
		}
		h.archive(t)
		got := h.state(t, v.ID)
		if got.State != version.StatePending || got.ArchiveKey == "" {
			t.Errorf("the version is %s with archive %q, want PENDING with its archive", got.State, got.ArchiveKey)
		}
		if len(h.runs.got) != 2 {
			t.Fatalf("the runs domain was asked for %d runs, want 2", len(h.runs.got))
		}
		m, err := h.d.svc.Module(t.Context(), h.acct, "terraform-aws-vpc")
		if err != nil {
			t.Fatal(err)
		}
		wantModule := runsapi.Module{
			ID: m.ID, Slug: m.Slug, Name: m.Name, TerraformProvider: m.TerraformProvider, Provider: m.Provider, Space: m.Space,
			Labels: []string{}, Repository: m.Repository, Branch: "main", ProjectRoot: "network",
			WorkflowTool: module.DefaultWorkflowTool,
		}
		// A module's run carries no Environment: the case's variables join
		// its elements, as the file's variables outrank a context's.
		region := sha256.Sum256([]byte("eu"))
		wantElements := []runsapi.ConfigElement{
			{Name: "TF_VAR_own", Checksum: "own", Value: []byte("1")},
			{Name: "TF_VAR_shared", Checksum: "shared", Value: []byte("2")},
			{Name: "TF_VAR_region", Checksum: hex.EncodeToString(region[:]), Value: []byte("eu")},
		}
		settings := map[string]string{
			"plain":  "environment:\n  TF_VAR_region: eu\n",
			"broken": "environment:\n  TF_VAR_region: eu\nproject_root: examples/broken\nterraform_version: 1.5.5\n",
		}
		for i, r := range h.runs.got {
			name := []string{"plain", "broken"}[i]
			if r.Title != name {
				t.Errorf("run %d is titled %q, want %q", i, r.Title, name)
			}
			if negative := name == "broken"; r.ExpectFailure == nil || *r.ExpectFailure != negative {
				t.Errorf("run %s expects failure %v, want %v", name, r.ExpectFailure, negative)
			}
			if r.Type != kernel.RunTypeTesting || r.Mode != runsapi.None || r.Commit.Hash != v.Commit.Hash || !r.Stack.IsZero() {
				t.Errorf("run %s is %s, mode %s, on %s; want TESTING, none, on %s", name, r.Type, r.Mode, r.Commit.Hash, v.Commit.Hash)
			}
			if r.Module == nil {
				t.Fatalf("run %s names no module", name)
			}
			if !r.Module.TrackedCommit.Timestamp.IsZero() || r.Module.TrackedCommit.Hash != "" {
				t.Errorf("run %s's module tracks %+v, want none", name, r.Module.TrackedCommit)
			}
			if !reflect.DeepEqual(*r.Module, wantModule) {
				t.Errorf("run %s's module = %+v\nwant %+v", name, *r.Module, wantModule)
			}
			if !reflect.DeepEqual(r.ConfigElements, wantElements) {
				t.Errorf("run %s's elements = %+v, want %+v", name, r.ConfigElements, wantElements)
			}
			want := checked(t, settings[name])
			if string(r.RuntimeConfig) != string(want.Stored) || len(r.Environment) != 0 ||
				!reflect.DeepEqual(want.Environment, []runsapi.Variable{{Name: "TF_VAR_region", Value: "eu"}}) {
				t.Errorf("run %s's runtime configuration = %s %v\nwant %s and the variables %v among its elements",
					name, r.RuntimeConfig, r.Environment, want.Stored, want.Environment)
			}
		}
		if len(h.env.in) == 0 || len(h.env.in[0].Elements) != 1 || h.env.in[0].Elements[0].Name != "TF_VAR_own" ||
			len(h.env.in[0].Contexts) != 1 || h.env.in[0].Contexts[0].Context != shared {
			t.Errorf("the environment resolved %+v, want the module's own element and its context", h.env.in)
		}
		runs, err := h.d.ver.TestRuns(t.Context(), h.acct, h.module, v.ID)
		if err != nil {
			t.Fatal(err)
		}
		if want := []kernel.ULID{h.runs.ids[0], h.runs.ids[1]}; !reflect.DeepEqual(runs, want) {
			t.Errorf("the version's runs are %v, want %v", runs, want)
		}
		if got.VersionCount != 2 {
			t.Errorf("the version's versionCount is %d, want 2", got.VersionCount)
		}
	})
	// ref: Spacelift as observed, 2026-12-22 (C349): three test cases asking for 1.5.7, 1.5.7 and 1.5.5 count 3
	t.Run("versionCount counts the test cases", func(t *testing.T) {
		h := newTestRunHarness(t, `
module_version: 0.1.0
tests:
  - name: a
    terraform_version: 1.5.7
  - name: b
    terraform_version: 1.5.7
  - name: c
    terraform_version: 1.5.5
`)
		v, err := h.d.Modules().CreateVersion(t.Context(), registryapi.NewVersion{Account: h.acct, Module: h.module})
		if err != nil {
			t.Fatal(err)
		}
		if got := h.state(t, v.ID).VersionCount; got != 3 {
			t.Errorf("the version's versionCount is %d, want 3", got)
		}
	})
	t.Run("no test case", func(t *testing.T) {
		h := newTestRunHarness(t, "module_version: 0.1.0\n")
		v, err := h.d.Modules().CreateVersion(t.Context(), registryapi.NewVersion{Account: h.acct, Module: h.module})
		if err != nil {
			t.Fatal(err)
		}
		h.archive(t)
		if got := h.state(t, v.ID).State; got != version.StateActive || len(h.runs.got) != 0 {
			t.Errorf("the version is %s after %d runs, want ACTIVE after none", got, len(h.runs.got))
		}
	})
	t.Run("cases that do not hold", func(t *testing.T) {
		h := newTestRunHarness(t, "tests:\n  - {name: x, id: a}\n  - {name: y, id: a}\n")
		for _, n := range []string{"", "0.2.0"} {
			_, err := h.d.Modules().CreateVersion(t.Context(), registryapi.NewVersion{Account: h.acct, Module: h.module, Number: n})
			inv, ok := errors.AsType[*kernel.Invalid](err)
			if !ok || !strings.HasPrefix(inv.Detail, "tests") {
				t.Errorf("CreateVersion(%q) = %v, want a *kernel.Invalid naming tests", n, err)
			}
		}
		vs, _, err := h.d.ver.Versions(t.Context(), h.acct, h.module, version.Page{IncludeFailed: true, Limit: 10})
		if err != nil || len(vs) != 0 {
			t.Errorf("Versions = %v, %v; want none", vs, err)
		}
	})
}

// twoCases is a configuration file naming a plain case and a negative one.
const twoCases = `module_version: 0.1.0
tests:
  - name: plain
  - name: broken
    negative: true
`

// end tells the domain's test hook, in a transaction as the runs domain
// does, that run ended in state.
func (h testRunHarness) end(t *testing.T, run kernel.ULID, state, failedIn kernel.RunState, destroyed bool) {
	t.Helper()
	err := tx.Do(t.Context(), h.db, tx.Options{}, func(ctx context.Context) error {
		return h.d.TestHook().Ended(ctx, runsapi.TestEnded{
			Account: h.acct, Module: h.module, Run: run, State: state, FailedIn: failedIn, Destroyed: destroyed,
		})
	})
	if err != nil {
		t.Fatalf("Ended(%s, %s) = %v", run, state, err)
	}
}

// released creates the harness's module's version from its file and
// builds its archive.
func (h testRunHarness) released(t *testing.T) registryapi.Version {
	t.Helper()
	v, err := h.d.Modules().CreateVersion(t.Context(), registryapi.NewVersion{Account: h.acct, Module: h.module})
	if err != nil {
		t.Fatal(err)
	}
	h.archive(t)
	return v
}

// TestAccAModuleVersionFollowsItsTestRuns checks that a version becomes
// ACTIVE once every test case passed and FAILED at the first that did
// not, leaving its other runs to end on their own, and that an ending no
// version names, or one heard twice, changes nothing.
//
// ref: decision 0014 § "Module versions", "Test outcome"
// ref: Spacelift as observed, 2026-12-19: the version FAILED as soon as the first test run failed; that run carried on to its own end
func TestAccAModuleVersionFollowsItsTestRuns(t *testing.T) {
	t.Run("every case passes", func(t *testing.T) {
		h := newTestRunHarness(t, twoCases)
		v := h.released(t)
		plain, broken := h.runs.byTitle(t, "plain"), h.runs.byTitle(t, "broken")
		h.end(t, plain, kernel.RunStateFinished, "", true)
		if got := h.state(t, v.ID).State; got != version.StatePending {
			t.Errorf("after the plain case passed the version is %s, want PENDING", got)
		}
		h.end(t, plain, kernel.RunStateFinished, "", true)
		if got := h.state(t, v.ID).State; got != version.StatePending {
			t.Errorf("after the same ending twice the version is %s, want PENDING", got)
		}
		h.end(t, broken, kernel.RunStateFailed, kernel.RunStateInitializing, false)
		if got := h.state(t, v.ID).State; got != version.StateActive {
			t.Errorf("after the negative case failed in INITIALIZING the version is %s, want ACTIVE", got)
		}
	})
	t.Run("the first failed case fails the version", func(t *testing.T) {
		h := newTestRunHarness(t, twoCases)
		v := h.released(t)
		plain, broken := h.runs.byTitle(t, "plain"), h.runs.byTitle(t, "broken")
		h.end(t, broken, kernel.RunStateFinished, "", true)
		if got := h.state(t, v.ID).State; got != version.StateFailed {
			t.Errorf("after the negative case finished the version is %s, want FAILED", got)
		}
		if len(h.runs.got) != 2 {
			t.Errorf("the runs domain was asked for %d runs, want the 2 of the cases", len(h.runs.got))
		}
		h.end(t, plain, kernel.RunStateFinished, "", true)
		if got := h.state(t, v.ID).State; got != version.StateFailed {
			t.Errorf("after the plain case's later ending the version is %s, want FAILED", got)
		}
		if _, err := h.d.Modules().CreateVersion(t.Context(), registryapi.NewVersion{
			Account: h.acct, Module: h.module, Number: "0.1.0",
		}); err != nil {
			t.Errorf("releasing 0.1.0 again = %v", err)
		}
	})
	t.Run("a canceled run fails the version", func(t *testing.T) {
		h := newTestRunHarness(t, twoCases)
		v := h.released(t)
		h.end(t, h.runs.byTitle(t, "plain"), kernel.RunStateCanceled, "", false)
		if got := h.state(t, v.ID).State; got != version.StateFailed {
			t.Errorf("after the plain case was canceled the version is %s, want FAILED", got)
		}
	})
	t.Run("an ending no version names", func(t *testing.T) {
		h := newTestRunHarness(t, twoCases)
		v := h.released(t)
		h.end(t, kernel.NewULID(), kernel.RunStateFailed, kernel.RunStateApplying, true)
		if got := h.state(t, v.ID).State; got != version.StatePending {
			t.Errorf("after another run's ending the version is %s, want PENDING", got)
		}
	})
}

// TestAccATestRunCarriesTheModulesTrackedCommit checks that a version's
// test runs carry the head of the module's tracked branch, also when the
// version is of an older commit, and none when the repository no longer
// answers it.
//
// ref: capture C384
func TestAccATestRunCarriesTheModulesTrackedCommit(t *testing.T) {
	const older = "fedcba9876543210fedcba9876543210fedcba98"
	for name, tt := range map[string]struct {
		commit, want string
		gone         bool
	}{
		"a version of the head":         {want: head},
		"a version of an older commit":  {commit: older, want: head},
		"a tracked commit that is gone": {commit: older, gone: true},
	} {
		t.Run(name, func(t *testing.T) {
			h := newTestRunHarness(t, "module_version: 0.1.0\ntests:\n  - name: plain\n")
			if err := h.d.Modules().Pushed(t.Context(), registryapi.Push{
				Account: h.acct, Module: h.module, Branch: "main", Commit: head, Outcome: registryapi.PushIgnore,
			}); err != nil {
				t.Fatal(err)
			}
			v, err := h.d.Modules().CreateVersion(t.Context(), registryapi.NewVersion{Account: h.acct, Module: h.module, CommitSHA: tt.commit})
			if err != nil {
				t.Fatal(err)
			}
			if tt.gone {
				h.src.resolveErr = registryapi.ErrRefNotFound
			}
			h.archive(t)
			if len(h.runs.got) != 1 || h.runs.got[0].Commit.Hash != v.Commit.Hash {
				t.Fatalf("the runs created are %+v, want one on %s", h.runs.got, v.Commit.Hash)
			}
			got := h.runs.got[0].Module.TrackedCommit
			if got.Hash != tt.want || (tt.want != "") == got.Timestamp.IsZero() {
				t.Errorf("the run's module tracks %+v, want %q with its time", got, tt.want)
			}
		})
	}
}
