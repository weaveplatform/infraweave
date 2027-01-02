package managedcloudplatform

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/ciidentity"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// controlsRunner stands in for every command the controls start: the
// fixture roots go through the router to each cloud's fake Terraform,
// terraform version answers the pinned release, git answers a commit,
// and everything else, the runner services root and Docker, goes to the
// host stand-in.
type controlsRunner struct {
	router *router
	host   *host

	mu sync.Mutex
	// failShows is how many fixture-root shows still fail.
	failShows int
	// applied is called before each apply, with the base name of the
	// root it applies.
	applied func(stage string)
	// applyEnv is each apply's environment by the base name of its
	// root, the last apply of a root kept.
	applyEnv map[string][]string
}

func (c *controlsRunner) Start(s command.Spec) (command.Process, error) {
	done := func(code int, out string) (command.Process, error) {
		if s.Stdout != nil {
			_, _ = io.WriteString(s.Stdout, out)
		}
		p := &process{done: make(chan struct{})}
		if code != 0 {
			p.err = &command.ExitError{Code: code}
		}
		close(p.done)
		return p, nil
	}
	if filepath.Base(s.Path) == "terraform" && len(s.Args) > 1 && strings.HasPrefix(s.Args[0], "-chdir=") && s.Args[1] == "apply" {
		c.mu.Lock()
		applied := c.applied
		if c.applyEnv == nil {
			c.applyEnv = map[string][]string{}
		}
		c.applyEnv[filepath.Base(strings.TrimPrefix(s.Args[0], "-chdir="))] = slices.Clone(s.Env)
		c.mu.Unlock()
		if applied != nil {
			applied(filepath.Base(strings.TrimPrefix(s.Args[0], "-chdir=")))
		}
	}
	switch {
	case filepath.Base(s.Path) == "git":
		return done(0, workerRevision+"\n")
	case filepath.Base(s.Path) == "terraform" && len(s.Args) > 0 && s.Args[0] == "version":
		return done(0, fmt.Sprintf(`{"terraform_version":%q}`+"\n", deps.Terraform.Version))
	case len(s.Args) > 1 && strings.HasPrefix(s.Args[0], "-chdir=") && slices.Contains(fake.RootKinds, filepath.Base(strings.TrimPrefix(s.Args[0], "-chdir="))):
		c.mu.Lock()
		failShow := s.Args[1] == "show" && c.failShows > 0
		if failShow {
			c.failShows--
		}
		c.mu.Unlock()
		if failShow {
			return done(1, "")
		}
		return c.router.Start(s)
	}
	return c.host.Start(s)
}

// newControls returns the controls of the aws hosting environment on the
// fake Terraform and the host stand-in, in a new directory. The cleanup
// bound is one a runner under the race detector meets while three fake
// clouds are torn down. The left-behind bound is always waited out, so it is
// shorter, but the teardown must reach its readback within it.
func newControls(t *testing.T) (*Controls, *controlsRunner) {
	t.Helper()
	// The fake providers fetch a token when a job's token endpoint is set;
	// these tests never reach it.
	t.Setenv(ciidentity.RequestURLVariable, "")
	c, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	env, err := c.Environment("aws")
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	tf := map[string]*fake.Terraform{}
	for _, cloud := range env.ManagedCloudPlatform.WorkerPoolClouds {
		tf[cloud] = &fake.Terraform{Cloud: &fake.Cloud{Directory: filepath.Join(directory, "aws", "clouds", cloud)}}
	}
	runner := &controlsRunner{router: &router{hosting: "aws", clouds: tf, events: &events{}}, host: newHost(t, nil)}
	return &Controls{
		Root: repofiles.Root(t), Terraform: "terraform", Docker: "docker", Commands: runner,
		Directory: directory, Progress: evidence.NewProgress(io.Discard, &evidence.Redactor{}),
		Environments: []string{"aws"}, CleanupSeconds: 60, LeftBehindSeconds: 10, secrets: reusedSecrets,
	}, runner
}

// The controls pass on the fake provider, record every control of the
// environment passed and leave nothing behind on any cloud.
func TestUnitACloudRunAppliesVerifiesAndLeavesNothing(t *testing.T) {
	refusedOnWindows(t)
	c, runner := newControls(t)
	var fakes Fakes
	c.Break = func(_ string, f Fakes) { fakes = f }
	rec, err := c.Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !rec.Passed || len(rec.Environments["aws"].Controls) != len(ControlNames) {
		t.Fatalf("record %+v", rec)
	}
	for i, r := range rec.Environments["aws"].Controls {
		if r.Name != ControlNames[i] || !r.Passed || r.Error != "" {
			t.Errorf("control %d = %+v", i, r)
		}
	}
	var written ControlsRecord
	if err := journal.ReadJSON(filepath.Join(c.Directory, ControlsFile), &written); err != nil || !written.Passed || written.Schema != ControlsSchema {
		t.Errorf("controls.json = %+v, %v", written, err)
	}
	records, err := fakes.records()
	if err != nil || len(records) != 0 {
		t.Errorf("the clouds still hold %v, %v", records, err)
	}
	ran := runner.router.events.list
	for _, want := range []string{"hosting apply", "aws/cluster apply", "gcp/pool-deployment apply", "hosting destroy", "azure/cluster destroy"} {
		if !slices.Contains(ran, want) {
			t.Errorf("the controls never ran %q: %v", want, ran)
		}
	}
}

// Each control, broken in turn through the fakes' faults, fails the
// controls naming it, records every later control as not run, and the
// controls still write their record.
func TestUnitControlsFailNamingTheFirstFailedControl(t *testing.T) {
	refusedOnWindows(t)
	persistently := func(p *fake.Provider, method string) {
		for range 1000 {
			p.Unavailable(method)
		}
	}
	for _, tc := range []struct {
		control string
		brk     func(f Fakes, r *controlsRunner)
		// waits is whether the teardowns after the break wait their bound out.
		waits bool
	}{
		{ControlPreflight, func(f Fakes, _ *controlsRunner) { f.Providers["aws"].Unavailable("VerifyIdentity") }, false},
		{ControlAttached, func(f Fakes, _ *controlsRunner) { f.Providers["gcp"].VCPUs(16, 99) }, false},
		{ControlForeignJournal, func(_ Fakes, r *controlsRunner) { r.mu.Lock(); r.failShows = 1000; r.mu.Unlock() }, true},
		{ControlFailedUp, func(f Fakes, _ *controlsRunner) {
			for _, p := range f.Providers {
				p.Lag(fake.KindCluster, 1000)
			}
		}, true},
		{ControlResumed, func(f Fakes, _ *controlsRunner) { persistently(f.Providers["azure"], "Owned") }, false},
		{ControlLeftBehind, func(f Fakes, _ *controlsRunner) { persistently(f.Providers["aws"], "Owned") }, false},
		{ControlWholeRun, func(f Fakes, _ *controlsRunner) { f.Providers["aws"].Unavailable("VerifyIdentity") }, false},
	} {
		t.Run(tc.control, func(t *testing.T) {
			c, runner := newControls(t)
			c.Break = func(control string, f Fakes) {
				if control == tc.control {
					if tc.waits {
						shortenTeardowns(t, c)
					}
					tc.brk(f, runner)
				}
			}
			rec, err := c.Run(t.Context())
			if !errors.Is(err, ErrControls) || !strings.Contains(err.Error(), "aws: "+tc.control) {
				t.Fatalf("Run = %v; want it to name %q", err, tc.control)
			}
			if rec.Passed {
				t.Error("the record of failed controls passed")
			}
			at := slices.Index(ControlNames, tc.control)
			got := rec.Environments["aws"].Controls
			if len(got) != len(ControlNames) {
				t.Fatalf("controls %+v", got)
			}
			for i, r := range got {
				switch {
				case i < at && (!r.Passed || r.Error != ""):
					t.Errorf("control %d before the broken one = %+v", i, r)
				case i == at && (r.Passed || !strings.Contains(r.Error, tc.control)):
					t.Errorf("the broken control = %+v", r)
				case i > at && (r.Passed || !strings.HasPrefix(r.Error, "not run: ")):
					t.Errorf("control %d after the broken one = %+v", i, r)
				}
			}
			var written ControlsRecord
			if err := journal.ReadJSON(filepath.Join(c.Directory, ControlsFile), &written); err != nil || written.Passed {
				t.Errorf("controls.json = %+v, %v", written, err)
			}
		})
	}
}

// shortenTeardowns gives the teardowns from here on the bound of one that is
// to fail: the first deployment's, whose journal holds its bound, and those of
// the deployments to come. The controls before keep the time a slow runner
// needs to pass them.
func shortenTeardowns(t *testing.T, c *Controls) {
	t.Helper()
	c.CleanupSeconds = c.LeftBehindSeconds
	directory := filepath.Join(c.Directory, "aws", "a")
	d, err := journal.Read(directory)
	if err != nil {
		t.Fatal(err)
	}
	d.CleanupSeconds = c.CleanupSeconds
	if err := journal.Write(directory, d); err != nil {
		t.Fatal(err)
	}
}

// The controls refuse an environment without a managed cloud platform
// and fail when they cannot write their record.
func TestUnitControlsRefuseWhatTheyCannotRun(t *testing.T) {
	c, _ := newControls(t)
	c.Environments = []string{capabilityprofile.HostingEnvironmentLocalMachine}
	rec, err := c.Run(t.Context())
	if !errors.Is(err, ErrControls) || !strings.Contains(err.Error(), "describes no managed cloud platform") || rec.Passed {
		t.Errorf("Run of local-machine = %+v, %v", rec, err)
	}
	c.Directory = filepath.Join(t.TempDir(), "missing", "directory")
	if _, err := c.Run(context.WithoutCancel(t.Context())); err == nil {
		t.Error("controls that cannot write their record passed")
	}
	all := (&Controls{}).environments(mustCatalog(t))
	if !slices.Equal(all, []string{"aws", "azure", "gcp"}) {
		t.Errorf("the controls prove %v", all)
	}
	if (&Controls{}).cleanupSeconds() != ControlsCleanupSeconds || (&Controls{}).leftBehindSeconds() != ControlsLeftBehindSeconds {
		t.Error("the zero controls' bounds are not the defaults")
	}
}

func mustCatalog(t *testing.T) *capabilityprofile.Catalog {
	t.Helper()
	c, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	return c
}
