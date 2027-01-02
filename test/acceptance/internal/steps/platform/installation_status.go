package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"syscall"
	"time"

	"github.com/cucumber/godog"
	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// silence is how long a process that ended may stay in the installation's
// status: a minute, and the time the next read takes.
const silence = 75 * time.Second

// statusSteps are the steps of the installation's status and of what makes a
// process unhealthy.
type statusSteps struct {
	w *harness.World
	// lock holds the jobs table, when a scenario took it.
	lock *pgx.Conn
}

func (s *statusSteps) register(sc *godog.ScenarioContext) {
	sc.After(func(ctx context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		return ctx, s.unlock(ctx)
	})
	harness.ProcessOnly(sc, `^infraweave serve as A and infraweave scheduler beside it on one database, with an operator key$`, s.modes)
	harness.ProcessOnly(sc, `^an infraweave server on a PostgreSQL of its own, with an operator key$`, s.ownPostgres)
	harness.ProcessOnly(sc, `^infraweave scheduler is killed$`, s.kill)
	harness.ProcessOnly(sc, `^another client locks the jobs table$`, s.hold)
	harness.ProcessOnly(sc, `^the jobs table is unlocked$`, s.unlock)
	sc.Step(`^the installation's status read through A with token "(\w+)" has the processes "([^"]+)" within 75 seconds, whose versions agree$`, s.processes)
	sc.Step(`^the installation's status read through A with token "(\w+)" eventually has "(\w+)" (FAILING|HEALTHY)(?: with the code "(\w+)")?$`, s.dependency)
	sc.Step(`^the installation's status read through A with token "(\w+)" has the queue "([a-z_]+)" and no worker pool$`, s.queue)
}

func (s *statusSteps) modes(ctx context.Context) error {
	s.w.Settings["auth"] = harness.OperatorAuth()
	for _, mode := range []string{"serve", "scheduler"} {
		if _, err := s.w.StartMode(ctx, mode); err != nil {
			return err //nolint:wrapcheck // names the process
		}
	}
	return nil
}

func (s *statusSteps) ownPostgres(ctx context.Context) error {
	pg, err := s.w.Suite.Deps.OwnPostgres(ctx)
	if err != nil {
		return err //nolint:wrapcheck // names the container
	}
	s.w.OwnPG = pg
	s.w.Settings["auth"] = harness.OperatorAuth()
	_, err = s.w.StartMode(ctx, "all")
	return err //nolint:wrapcheck // names the process
}

// kill ends the scheduler, which modes started second, before it can delete
// its heartbeat.
func (s *statusSteps) kill(ctx context.Context) error {
	scheduler := s.w.Servers[1]
	if err := scheduler.Signal(syscall.SIGKILL); err != nil {
		return err //nolint:wrapcheck // names the signal
	}
	_, err := scheduler.ExitCode(ctx)
	return err //nolint:wrapcheck // names the process
}

// hold keeps every claim of a job waiting.
func (s *statusSteps) hold(ctx context.Context) error {
	db, err := s.w.Database(ctx)
	if err != nil {
		return err //nolint:wrapcheck // names the database
	}
	if s.lock, err = pgx.Connect(ctx, db.DSN); err != nil {
		return fmt.Errorf("lock the jobs table: %w", err)
	}
	if _, err := s.lock.Exec(ctx, `BEGIN; LOCK TABLE jobs IN ACCESS EXCLUSIVE MODE`); err != nil {
		return fmt.Errorf("lock the jobs table: %w", err)
	}
	return nil
}

func (s *statusSteps) unlock(ctx context.Context) error {
	if s.lock == nil {
		return nil
	}
	err := s.lock.Close(ctx)
	s.lock = nil
	if err != nil {
		return fmt.Errorf("unlock the jobs table: %w", err)
	}
	return nil
}

// installationStatus is the answer, as a step reads it.
type installationStatus struct {
	Processes []struct {
		Mode    string `json:"mode"`
		Version string `json:"version"`
		SeenAt  int64  `json:"seenAt"`
		Checks  []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
		} `json:"checks"`
	} `json:"processes"`
	VersionsAgree bool `json:"versionsAgree"`
	Dependencies  []struct {
		Name      string `json:"name"`
		Status    string `json:"status"`
		LastError *struct {
			Code string `json:"code"`
		} `json:"lastError"`
	} `json:"dependencies"`
	Queues []struct {
		Name string `json:"name"`
	} `json:"queues"`
	WorkerPools []struct{} `json:"workerPools"`
}

func (s *statusSteps) read(ctx context.Context, token string) (installationStatus, error) {
	var got installationStatus
	resp, err := s.w.Do(ctx, "A", token, http.MethodGet, "/operator/v1/status", nil)
	if err != nil {
		return got, err //nolint:wrapcheck // names the request
	}
	if resp.Status != http.StatusOK {
		return got, fmt.Errorf("%w: the status answered %d %s", harness.ErrStep, resp.Status, resp.Body)
	}
	if err := json.Unmarshal(resp.Body, &got); err != nil {
		return got, fmt.Errorf("decode %s: %w", resp.Body, err)
	}
	return got, nil
}

// processes waits for a process of each mode of want, in order and each with
// passed checks, and for no other.
func (s *statusSteps) processes(ctx context.Context, token, want string) error {
	return deps.EventuallyWithin(ctx, silence, "the processes "+want, func(ctx context.Context) (bool, error) { //nolint:wrapcheck // names the wait
		got, err := s.read(ctx, token)
		if err != nil {
			return false, err
		}
		var modes []string
		for _, p := range got.Processes {
			modes = append(modes, p.Mode)
			if p.Version == "" || p.SeenAt == 0 || len(p.Checks) == 0 {
				return false, fmt.Errorf("%w: the process %+v", harness.ErrStep, p)
			}
			for _, c := range p.Checks {
				if c.Status != "ok" {
					return false, fmt.Errorf("%w: the check %s of %s is %s", harness.ErrStep, c.Name, p.Mode, c.Status)
				}
			}
		}
		if strings.Join(modes, " and ") != want || !got.VersionsAgree {
			return false, fmt.Errorf("%w: the processes %q, whose versions agree: %t", harness.ErrStep, modes, got.VersionsAgree)
		}
		return true, nil
	})
}

func (s *statusSteps) dependency(ctx context.Context, token, name, status, code string) error {
	return deps.Eventually(ctx, name+" to be "+status, func(ctx context.Context) (bool, error) { //nolint:wrapcheck // names the wait
		got, err := s.read(ctx, token)
		if err != nil {
			return false, err
		}
		for _, d := range got.Dependencies {
			if d.Name == name && d.Status == status && (code == "" || d.LastError != nil && d.LastError.Code == code) {
				return true, nil
			}
		}
		return false, fmt.Errorf("%w: the dependencies %+v", harness.ErrStep, got.Dependencies)
	})
}

func (s *statusSteps) queue(ctx context.Context, token, name string) error {
	got, err := s.read(ctx, token)
	if err != nil {
		return err
	}
	for _, q := range got.Queues {
		if q.Name == name && got.WorkerPools != nil && len(got.WorkerPools) == 0 {
			return nil
		}
	}
	return fmt.Errorf("%w: the queues %+v and %d worker pools", harness.ErrStep, got.Queues, len(got.WorkerPools))
}
