package assembly

import (
	"context"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/sql/integrity"
	"github.com/weaveplatform/infraweave/internal/platform/sql/migrate"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/schedules/internal/core"
	"github.com/weaveplatform/infraweave/internal/schedules/internal/http"
	"github.com/weaveplatform/infraweave/internal/schedules/internal/pg"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// Stream is the schedules domain's migration stream.
func Stream() migrate.Stream { return pg.Stream() }

// Held are the schedules columns that hold other domains' rows, for the
// nightly orphan count.
func Held() []integrity.Held { return pg.Held() }

// SealedColumns are the schedules domain's sealed columns.
func SealedColumns() []crypt.Column { return pg.SealedColumns() }

// Deps are what the schedules domain takes from the platform and the
// domains below it: the database, the keys a scheduled run's runtime
// variables are sealed under, the stacks a schedule names and holds, the
// authorizer that decides a custom runtime configuration's extra action,
// the runs domain's check of that configuration, and the clock a cron
// schedule's next time is computed from, time.Now when nil.
type Deps struct {
	DB      pg.DB
	Keys    pg.Sealer
	Stacks  stacksapi.Stacks
	Authz   accessapi.Authorizer
	Runtime runsapi.RuntimeConfigs
	Now     func() time.Time
}

// Domain is the schedules domain, constructed once per process.
type Domain struct {
	svc   *core.Service
	store *pg.Store
	api   http.Server
}

// New constructs the domain on d.
func New(d Deps) *Domain {
	store := pg.New(d.DB, d.Keys)
	svc := core.New(core.Deps{
		Store: store, DB: d.DB, Stacks: d.Stacks, Authz: d.Authz, Runtime: d.Runtime, Now: d.Now,
	})
	return &Domain{svc: svc, store: store, api: http.New(svc)}
}

// PurgeBatch is how many rows one statement of Purge deletes, so no
// transaction holds an account's every schedule at once.
const PurgeBatch = 500

// Purge deletes the deleted account acct's schedules, PurgeBatch rows at a
// time. internal/app runs it for each accessapi.Deleted; a purge stopped
// part way keeps what it deleted, and running it again finishes.
func (d *Domain) Purge(ctx context.Context, acct kernel.AccountID) error {
	for {
		done, err := d.store.Purge(ctx, acct, PurgeBatch)
		if err != nil || done {
			return err //nolint:wrapcheck // the store names the purge
		}
	}
}

// StackGuard is the domain's say in the stacks domain's stack deletes and
// moves, which internal/app registers there.
func (d *Domain) StackGuard() stacksapi.StackGuard { return d.svc }

// Schedules is the stack view's reader of each stack's schedules, the
// back edge internal/app binds in the stacks domain.
func (d *Domain) Schedules() stacksapi.StackSchedules { return d.svc }

// SchedulesAPI is the domain's partial of the API's strict server, which
// internal/app embeds under this alias.
type SchedulesAPI = http.Server

// API is the domain's partial of the API's strict server; a nil domain's
// is the zero partial, for tests that construct none.
func (d *Domain) API() SchedulesAPI {
	if d == nil {
		return SchedulesAPI{}
	}
	return d.api
}
