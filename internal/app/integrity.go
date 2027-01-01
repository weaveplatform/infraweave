package app

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"go.opentelemetry.io/otel/attribute"

	accessassembly "github.com/weaveplatform/infraweave/internal/access/assembly"
	cloudassembly "github.com/weaveplatform/infraweave/internal/cloud/assembly"
	configurationassembly "github.com/weaveplatform/infraweave/internal/configuration/assembly"
	eventsassembly "github.com/weaveplatform/infraweave/internal/events/assembly"
	featuresassembly "github.com/weaveplatform/infraweave/internal/features/assembly"
	"github.com/weaveplatform/infraweave/internal/platform/cron"
	"github.com/weaveplatform/infraweave/internal/platform/observe"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql/integrity"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	policiesassembly "github.com/weaveplatform/infraweave/internal/policies/assembly"
	registryassembly "github.com/weaveplatform/infraweave/internal/registry/assembly"
	runsassembly "github.com/weaveplatform/infraweave/internal/runs/assembly"
	schedulesassembly "github.com/weaveplatform/infraweave/internal/schedules/assembly"
	stacksassembly "github.com/weaveplatform/infraweave/internal/stacks/assembly"
	stateassembly "github.com/weaveplatform/infraweave/internal/state/assembly"
	vcsassembly "github.com/weaveplatform/infraweave/internal/vcs/assembly"
	workersassembly "github.com/weaveplatform/infraweave/internal/workers/assembly"
)

// CountOrphans is integrity.orphans, the nightly count of IDs a domain
// holds whose row another domain has deleted. It runs on the maintenance
// queue with policy Ignore, so a slow count never overlaps the next.
//
// ref: decision 0004
var CountOrphans = queue.Kind{
	Name: "integrity.orphans", Queue: queue.Maintenance, Policy: queue.Ignore,
}

// orphansEvery is how often integrity.orphans runs.
const orphansEvery = 24 * time.Hour

// held are the columns of every domain that hold another domain's rows.
// Only internal/app sees every domain, so only it can pair them with
// their owners' keys.
func held() []integrity.Held {
	return slices.Concat(
		featuresassembly.Held(),
		stacksassembly.Held(),
		configurationassembly.Held(),
		policiesassembly.Held(),
		runsassembly.Held(),
		stateassembly.Held(),
		cloudassembly.Held(),
		vcsassembly.Held(),
		schedulesassembly.Held(),
		eventsassembly.Held(),
		workersassembly.Held(),
		registryassembly.Held(),
	)
}

// keys are the key columns of every domain whose rows another domain's
// columns hold, which held's columns name.
func keys() []integrity.Key {
	return slices.Concat(
		accessassembly.Keys(),
		stacksassembly.Keys(),
		configurationassembly.Keys(),
		policiesassembly.Keys(),
		runsassembly.Keys(),
		workersassembly.Keys(),
		cloudassembly.Keys(),
		vcsassembly.Keys(),
		registryassembly.Keys(),
	)
}

// orphansTask counts, through q, each held column's IDs whose row is gone,
// shows the counts in orphans, and logs each column that has any at warn. A purge removes a deleted
// account's rows soon after the deletion, so a count that stays above zero
// from one night to the next names a purge that failed for good, or rows
// deleted outside one.
func orphansTask(q tx.Querier, log *slog.Logger, orphans *observe.Gauge) cron.Task {
	return cron.Task{
		Kind:  CountOrphans,
		Every: orphansEvery,
		Handler: func(ctx context.Context, _ queue.Job) error {
			counts, err := integrity.Count(ctx, q, keys(), held())
			if err != nil {
				return err //nolint:wrapcheck // names the column
			}
			readings := make([]observe.Reading, len(counts))
			for i, c := range counts {
				readings[i] = observe.Reading{
					Value: float64(c.Count), Attributes: []attribute.KeyValue{attribute.String("column", c.Held.String())},
				}
				if c.Count > 0 {
					log.Warn("held IDs whose row is gone",
						"held", c.Held.String(), "entity", c.Held.Entity, "ids", c.Count)
				}
			}
			orphans.Set(readings)
			return nil
		},
	}
}
