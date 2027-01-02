package postgres_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/crypt/kek"
	"github.com/weaveplatform/infraweave/internal/platform/sql/schema"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/schedules/adapters/postgres"
	"github.com/weaveplatform/infraweave/internal/schedules/core/schedule"
)

// TestMain migrates the platform stream and the schedules stream alone:
// no schedules table references another domain's.
func TestMain(m *testing.M) { os.Exit(sqltest.Main(m, schema.Stream(), postgres.Stream())) }

func pool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	p, err := pgxpool.New(t.Context(), sqltest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

func keyring(t *testing.T, db *pgxpool.Pool) *crypt.Keyring {
	t.Helper()
	p, err := kek.NewLocal(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	k, err := crypt.Load(t.Context(), db, p)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func at(s int64) *time.Time {
	t := time.Unix(s, 0).UTC()
	return &t
}

// TestAccStore writes, reads, replaces and deletes a schedule of each
// kind: a run's runtime variables are sealed to its row and opened by
// the keyring alone, kept by a replace that keeps them and cleared by one
// that does not; a stack's schedules list by creation, and a stack's
// delete removes its own alone.
func TestAccStore(t *testing.T) {
	ctx := t.Context()
	db := pool(t)
	keys := keyring(t, db)
	s := postgres.New(db, keys)
	acct, stack, other := kernel.NewAccountID(), kernel.NewULID(), kernel.NewULID()
	now := time.Now().UTC().Truncate(time.Microsecond)
	run := schedule.Schedule{
		Account: acct, ID: kernel.NewULID(), Stack: stack, Kind: schedule.Run, Name: "Nightly",
		Cron: []string{"0 2 * * *", "30 4 * * 1"}, Timezone: "Europe/London", NextFire: at(2_000_000_000),
		RuntimeConfig: json.RawMessage(`{"environment": [{"key": "A"}]}`),
		Environment:   []runsapi.Variable{{Name: "A", Value: "secret"}},
		CreatedAt:     now, UpdatedAt: now, Version: 1,
	}
	task := schedule.Schedule{
		Account: acct, ID: kernel.NewULID(), Stack: stack, Kind: schedule.Task, Command: "make",
		Timestamp: at(1), NextFire: at(1), CreatedAt: now.Add(time.Second), UpdatedAt: now, Version: 1,
	}
	del := schedule.Schedule{
		Account: acct, ID: kernel.NewULID(), Stack: other, Kind: schedule.Delete, DeleteResources: true,
		Timestamp: at(5), NextFire: at(5), CreatedAt: now, UpdatedAt: now, Version: 1,
	}
	for _, sc := range []schedule.Schedule{run, task, del} {
		if err := s.Create(ctx, sc); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Get(ctx, acct, run.ID, false)
	if err != nil || got.Name != "Nightly" || len(got.Cron) != 2 || got.Timezone != "Europe/London" ||
		got.Timestamp != nil || !got.NextFire.Equal(*run.NextFire) || got.Environment != nil ||
		!strings.Contains(string(got.RuntimeConfig), `"A"`) || !got.CreatedAt.Equal(now) {
		t.Errorf("run = %+v, %v", got, err)
	}
	opened := func() string {
		t.Helper()
		var sealed []byte
		if err := db.QueryRow(ctx, `SELECT runtime_environment_sealed FROM scheduled_jobs WHERE id = $1`,
			run.ID).Scan(&sealed); err != nil {
			t.Fatal(err)
		}
		if sealed == nil {
			return ""
		}
		v, err := keys.OpenColumn(ctx, postgres.SealedColumns()[0], []string{acct.UUID(), run.ID.UUID()}, sealed)
		if err != nil {
			t.Fatal(err)
		}
		return string(v.Reveal())
	}
	if got := opened(); got != `[{"key":"A","value":"secret"}]` {
		t.Errorf("sealed environment %s", got)
	}
	got, err = s.Get(ctx, acct, task.ID, true)
	if err != nil || got.Command != "make" || got.Cron != nil || got.Timezone != "" ||
		got.Timestamp.Unix() != 1 || got.RuntimeConfig != nil {
		t.Errorf("task = %+v, %v", got, err)
	}
	if _, err := s.Get(ctx, kernel.NewAccountID(), run.ID, false); !errors.Is(err, schedule.ErrNotFound) {
		t.Errorf("another account's read = %v", err)
	}

	run.Name, run.Version = "", 2
	if err := s.Write(ctx, run, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get(ctx, acct, run.ID, false); got.Name != "" || got.Version != 2 ||
		opened() != `[{"key":"A","value":"secret"}]` {
		t.Errorf("a kept environment: %+v, %s", got, opened())
	}
	run.RuntimeConfig, run.Environment, run.Version = nil, nil, 3
	if err := s.Write(ctx, run, false); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get(ctx, acct, run.ID, false); got.RuntimeConfig != nil || opened() != "" {
		t.Errorf("a cleared configuration: %+v, %s", got, opened())
	}

	all, err := s.ByStacks(ctx, acct, []kernel.ULID{stack, other})
	if err != nil || len(all[stack]) != 2 || all[stack][0].ID != run.ID || all[stack][1].ID != task.ID ||
		len(all[other]) != 1 || !all[other][0].DeleteResources {
		t.Errorf("by stacks = %v, %v", all, err)
	}
	if err := s.DeleteStack(ctx, acct, stack); err != nil {
		t.Fatal(err)
	}
	if all, _ := s.ByStacks(ctx, acct, []kernel.ULID{stack, other}); len(all[stack]) != 0 || len(all[other]) != 1 {
		t.Errorf("after the stack's delete: %v", all)
	}
	if err := s.Delete(ctx, acct, del.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, acct, del.ID, false); !errors.Is(err, schedule.ErrNotFound) {
		t.Errorf("a deleted schedule = %v", err)
	}
}

// TestAccChecks checks the table refuses each schedule the service never
// writes.
func TestAccChecks(t *testing.T) {
	ctx := t.Context()
	db := pool(t)
	for name, cols := range map[string]string{
		"run with both":          `'run', ARRAY['* * * * *'], 'UTC', now(), NULL`,
		"run with neither":       `'run', NULL, NULL, NULL, NULL`,
		"run with an empty list": `'run', ARRAY[]::text[], 'UTC', NULL, NULL`,
		"cron without a zone":    `'task', ARRAY['* * * * *'], NULL, NULL, 'make'`,
		"zone beside a time":     `'run', NULL, 'UTC', now(), NULL`,
		"task without a command": `'task', NULL, NULL, now(), NULL`,
		"run with a command":     `'run', NULL, NULL, now(), 'make'`,
		"delete with cron":       `'delete', ARRAY['* * * * *'], 'UTC', now(), NULL`,
		"delete without a time":  `'delete', NULL, NULL, NULL, NULL`,
		"unknown kind":           `'drift', NULL, NULL, now(), NULL`,
	} {
		_, err := db.Exec(ctx, `INSERT INTO scheduled_jobs (account_id, id, stack_id, kind,
			cron_schedule, timezone, timestamp_schedule, command)
			VALUES (gen_random_uuid(), gen_random_uuid(), gen_random_uuid(), `+cols+`)`)
		if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "23514" {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, stmt := range map[string]string{
		"task with a name": `INSERT INTO scheduled_jobs (account_id, id, stack_id, kind,
			timestamp_schedule, command, name) VALUES (gen_random_uuid(), gen_random_uuid(),
			gen_random_uuid(), 'task', now(), 'make', 'n')`,
		"run destroying resources": `INSERT INTO scheduled_jobs (account_id, id, stack_id, kind,
			timestamp_schedule, should_delete_resources) VALUES (gen_random_uuid(),
			gen_random_uuid(), gen_random_uuid(), 'run', now(), true)`,
	} {
		_, err := db.Exec(ctx, stmt)
		if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "23514" {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestAccPurgeAndAudit purges a deleted account's schedules a batch at a
// time, leaving another account's, and records an audit entry in the
// caller's transaction alone.
func TestAccPurgeAndAudit(t *testing.T) {
	ctx := t.Context()
	db := pool(t)
	s := postgres.New(db, keyring(t, db))
	gone, kept := kernel.NewAccountID(), kernel.NewAccountID()
	for i, acct := range []kernel.AccountID{gone, gone, gone, kept} {
		if err := s.Create(ctx, schedule.Schedule{
			Account: acct, ID: kernel.NewULID(), Stack: kernel.NewULID(), Kind: schedule.Delete,
			Timestamp: at(int64(i)), NextFire: at(int64(i)), Version: 1,
			CreatedAt: time.Now(), UpdatedAt: time.Now(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	rows := func(acct kernel.AccountID) int {
		var n int
		if err := db.QueryRow(ctx, `SELECT count(*) FROM scheduled_jobs WHERE account_id = $1`,
			acct).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, want := range []struct {
		done bool
		left int
	}{{false, 1}, {false, 0}, {true, 0}} {
		if done, err := s.Purge(ctx, gone, 2); err != nil || done != want.done || rows(gone) != want.left {
			t.Fatalf("a batch: done %t, %v, %d left, want %+v", done, err, rows(gone), want)
		}
	}
	if rows(kept) != 1 {
		t.Errorf("another account keeps %d", rows(kept))
	}

	e := kernel.AuditEntry{
		AccountID: kept.ULID, Actor: kernel.AuditActor{Username: "oidc::alice"}, Action: "scheduled_run.create",
		EventType: "CREATE", AffectedResource: kernel.AuditResource{Type: "SCHEDULED_RUN", ID: "x"},
	}
	if err := s.Audit(ctx, e); err == nil {
		t.Error("an audit entry outside a transaction was recorded")
	}
	if err := tx.Do(ctx, db, tx.Options{}, func(ctx context.Context) error { return s.Audit(ctx, e) }); err != nil {
		t.Fatal(err)
	}
}

// TestAccStoreUnavailable checks that every read and write on a closed
// pool fails, and not as a missing row.
func TestAccStoreUnavailable(t *testing.T) {
	db := pool(t)
	s := postgres.New(db, keyring(t, db))
	db.Close()
	ctx := context.Background()
	acct, id := kernel.NewAccountID(), kernel.NewULID()
	sc := schedule.Schedule{Account: acct, ID: id, Kind: schedule.Delete, Timestamp: at(1)}
	for name, err := range map[string]error{
		"Create":      s.Create(ctx, sc),
		"Write":       s.Write(ctx, sc, true),
		"Get":         func() error { _, err := s.Get(ctx, acct, id, true); return err }(),
		"Delete":      s.Delete(ctx, acct, id),
		"ByStacks":    func() error { _, err := s.ByStacks(ctx, acct, []kernel.ULID{id}); return err }(),
		"DeleteStack": s.DeleteStack(ctx, acct, id),
		"Purge":       func() error { _, err := s.Purge(ctx, acct, 1); return err }(),
	} {
		if err == nil || errors.Is(err, schedule.ErrNotFound) {
			t.Errorf("%s on a closed pool = %v", name, err)
		}
	}
}

// failing refuses every seal.
type failing struct{}

var errSeal = errors.New("no key")

func (failing) SealColumn(context.Context, crypt.Column, []string, []byte) ([]byte, error) {
	return nil, errSeal
}

func (failing) OpenColumn(context.Context, crypt.Column, []string, []byte) (crypt.Value, error) {
	return crypt.Value{}, errSeal
}

// TestAccSealFails checks that a run whose variables cannot be sealed is
// not written, and that the stream and its columns are named for the
// domain.
func TestAccSealFails(t *testing.T) {
	s := postgres.New(pool(t), failing{})
	sc := schedule.Schedule{
		Account: kernel.NewAccountID(), ID: kernel.NewULID(), Kind: schedule.Run,
		Environment: []runsapi.Variable{{Name: "A", Value: "b"}},
	}
	if err := s.Create(t.Context(), sc); !errors.Is(err, errSeal) {
		t.Errorf("create = %v", err)
	}
	if err := s.Write(t.Context(), sc, false); !errors.Is(err, errSeal) {
		t.Errorf("write = %v", err)
	}
	if postgres.Stream().Name != "schedules" || len(postgres.Held()) != 4 || postgres.SealedColumns()[0].Table != "scheduled_jobs" {
		t.Error("the stream or its columns are misnamed")
	}
}
