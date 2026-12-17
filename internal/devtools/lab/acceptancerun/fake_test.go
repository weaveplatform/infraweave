package acceptancerun_test

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// commands stands in for go and git: answer writes a command's output and
// returns its exit status.
type commands struct {
	mu     sync.Mutex
	specs  []command.Spec
	answer func(s command.Spec, stdout io.Writer) int
}

func (c *commands) Start(s command.Spec) (command.Process, error) {
	c.mu.Lock()
	c.specs = append(c.specs, s)
	c.mu.Unlock()
	out := s.Stdout
	if out == nil {
		out = io.Discard
	}
	p := &process{done: make(chan struct{})}
	if code := c.answer(s, out); code != 0 {
		p.err = &command.ExitError{Code: code}
	}
	close(p.done)
	return p, nil
}

// test is the go test command the fake ran, or nil.
func (c *commands) test() *command.Spec {
	c.mu.Lock()
	defer c.mu.Unlock()
	i := slices.IndexFunc(c.specs, func(s command.Spec) bool { return len(s.Args) > 0 && s.Args[0] == "test" })
	if i < 0 {
		return nil
	}
	return &c.specs[i]
}

type process struct {
	done chan struct{}
	err  error
}

func (p *process) Done() <-chan struct{}                        { return p.done }
func (p *process) Wait() error                                  { <-p.done; return p.err }
func (p *process) Terminate(time.Duration, time.Duration) error { return nil }

// env is the value of key in the spec's environment.
func env(s *command.Spec, key string) string {
	for _, kv := range s.Env {
		if v, ok := strings.CutPrefix(kv, key+"="); ok {
			return v
		}
	}
	return ""
}

// infrastructure is a provisioned test infrastructure that provisions a journal of
// owner and hands the gherkin feature scenarios manifest, failing the step
// fail names.
type infrastructure struct {
	manifest deployment.Manifest
	fail     string
	steps    []string
	owned    bool
	// terraform is the Terraform version Preflight reports.
	terraform string
}

var errStep = errors.New("the platform step failed")

func (l *infrastructure) step(name string) error {
	l.steps = append(l.steps, name)
	if l.fail == name {
		return errStep
	}
	return nil
}

func (l *infrastructure) Preflight(context.Context, testinfrastructure.Run) (testinfrastructure.Prerequisites, error) {
	return testinfrastructure.Prerequisites{TerraformVersion: l.terraform}, l.step("preflight")
}

func (l *infrastructure) Up(_ context.Context, r testinfrastructure.Run) (journal.Deployment, error) {
	j := journal.Deployment{Schema: journal.Schema, CapabilityProfile: r.Suite.Name}
	if l.owned {
		j.Owner = r.Owner
		l.manifest.Owner = r.Owner
	}
	return j, l.step("up")
}

func (l *infrastructure) Attach(context.Context, testinfrastructure.Run, journal.Deployment) (deployment.Manifest, error) {
	return l.manifest, l.step("attach")
}

func (l *infrastructure) Diagnostics(context.Context, testinfrastructure.Run) error {
	return l.step("diagnostics")
}

func (l *infrastructure) Down(_ context.Context, r testinfrastructure.Run) (journal.Cleanup, error) {
	return journal.Cleanup{Owner: r.Owner, Passed: l.fail != "down"}, l.step("down")
}

// finishing is a fake provisioned test infrastructure that finishes a run
// between its gherkin feature scenarios and Down,
// and checks that the run it finishes is the one Up provisioned.
type finishing struct {
	*infrastructure
	owner string
}

func (f *finishing) Up(ctx context.Context, r testinfrastructure.Run) (journal.Deployment, error) {
	f.owner = r.Owner
	return f.infrastructure.Up(ctx, r)
}

func (f *finishing) Finish(_ context.Context, r testinfrastructure.Run) error {
	if r.Owner != f.owner {
		return errors.New("finished another run")
	}
	return f.step("finish")
}
