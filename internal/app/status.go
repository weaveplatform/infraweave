package app

import (
	"context"
	"math"

	"github.com/weaveplatform/infraweave/internal/kernel"
	operatorapi "github.com/weaveplatform/infraweave/internal/platform/gen/operator"
	"github.com/weaveplatform/infraweave/internal/platform/heartbeat"
	"github.com/weaveplatform/infraweave/internal/platform/outbound"
	"github.com/weaveplatform/infraweave/internal/platform/outbound/health"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	workersassembly "github.com/weaveplatform/infraweave/internal/workers/assembly"
)

// IntegrationHealth reads how the calls for integrations ended;
// *health.Store is one.
type IntegrationHealth interface {
	Of(ctx context.Context, account kernel.AccountID, kind string, ids ...kernel.ULID) (map[kernel.ULID]health.Health, error)
}

// InstallationStatus joins what the server processes, the systems they
// depend on, the queues and the worker pools last said.
//
// ref: decision 0017 § "The installation's status"
func (s operatorServer) InstallationStatus(ctx context.Context, _ operatorapi.InstallationStatusRequestObject) (operatorapi.InstallationStatusResponseObject, error) {
	processes, err := s.platform.Processes(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // marks an unreachable database
	}
	stats, err := s.platform.Queues.Stats(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	pools, err := s.platform.Pools(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	body := operatorapi.InstallationStatus{
		Processes:     make([]operatorapi.ServerProcess, len(processes)),
		VersionsAgree: agree(processes),
		Queues:        make([]operatorapi.QueueStatus, len(stats)),
		WorkerPools:   make([]operatorapi.WorkerPoolStatus, len(pools)),
	}
	for i, p := range processes {
		body.Processes[i] = processView(p)
	}
	for _, d := range []outbound.Dependency{outbound.ObjectStore, outbound.KEK, outbound.Signer} {
		of, err := s.platform.Dependencies.Of(ctx, kernel.AccountID{}, string(d), kernel.ULID{})
		if err != nil {
			return nil, err //nolint:wrapcheck // as above
		}
		body.Dependencies = append(body.Dependencies, dependencyView(d, of[kernel.ULID{}]))
	}
	for i, q := range stats {
		body.Queues[i] = queueView(q)
	}
	for i, p := range pools {
		body.WorkerPools[i] = poolView(p)
	}
	return operatorapi.InstallationStatus200JSONResponse{Body: body}, nil
}

// agree reports whether all of processes run one build.
func agree(processes []heartbeat.Process) bool {
	for _, p := range processes {
		if p.Version != processes[0].Version || p.Commit != processes[0].Commit {
			return false
		}
	}
	return true
}

func processView(p heartbeat.Process) operatorapi.ServerProcess {
	v := operatorapi.ServerProcess{
		Id: p.ID.String(), Mode: p.Mode, Version: p.Version, Commit: p.Commit,
		StartedAt: p.StartedAt.Unix(), SeenAt: p.SeenAt.Unix(), Checks: make([]operatorapi.HealthCheck, len(p.Checks)),
	}
	for i, c := range p.Checks {
		v.Checks[i] = operatorapi.HealthCheck{Name: c.Name, Status: operatorapi.HealthCheckStatus(c.Status)}
		if c.Error != "" {
			v.Checks[i].Error = &c.Error
		}
	}
	return v
}

func dependencyView(d outbound.Dependency, h health.Health) operatorapi.DependencyStatus {
	v := operatorapi.DependencyStatus{Name: string(d), Status: operatorapi.DependencyStatusStatus(h.Status)}
	if h.LastSuccess != nil {
		at := h.LastSuccess.Unix()
		v.LastSuccessAt = &at
	}
	if h.LastFailure != nil {
		at := h.LastFailure.Unix()
		v.LastFailureAt = &at
		v.LastError = &operatorapi.DependencyError{Code: h.Code, Message: h.Message}
	}
	return v
}

func queueView(q queue.Stat) operatorapi.QueueStatus {
	return operatorapi.QueueStatus{
		Name: string(q.Queue), Pending: count(q.Visible), Running: count(q.InFlight), Dead: count(q.Dead),
		OldestPendingSeconds: int64(math.Floor(q.Oldest.Seconds())),
	}
}

func poolView(p workersassembly.PoolStatus) operatorapi.WorkerPoolStatus {
	v := operatorapi.WorkerPoolStatus{
		Id: p.ID, Name: p.Name, Idle: count(p.Idle), Busy: count(p.Busy), Drained: count(p.Drained), Offline: count(p.Offline),
	}
	if !p.Public {
		a := p.Account.String()
		v.Account = &a
	}
	return v
}
