package assembly

import (
	"os"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql/schema"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
)

func TestMain(m *testing.M) { os.Exit(sqltest.Main(m, schema.Stream(), Stream())) }

func TestAccPoolStatuses(t *testing.T) {
	ctx, db := t.Context(), sqltest.Open(t).Primary()
	acct, org := kernel.NewAccountID(), kernel.NewULID()
	builders, empty := kernel.NewULID(), kernel.NewULID()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	for id, name := range map[kernel.ULID]string{builders: "builders", empty: "empty"} {
		exec(`INSERT INTO worker_pools (account_id, organization_id, id, name, space_id, certificate, serial) VALUES ($1, $2, $3, $4, $3, '', 1)`,
			acct, org, id, name)
	}
	register := func(account, organization any, pool kernel.ULID, busy, drained, offline bool) {
		t.Helper()
		exec(`INSERT INTO workers (account_id, organization_id, id, pool_id, serial, busy, drained, offline) VALUES ($1, $2, $3, $4, 1, $5, $6, $7)`,
			account, organization, kernel.NewULID(), pool, busy, drained, offline)
	}
	register(acct, org, builders, false, false, false)
	register(acct, org, builders, true, false, false)
	register(acct, org, builders, true, false, false)
	register(acct, org, builders, false, true, false)
	register(acct, org, builders, false, false, true)
	register(acct, org, kernel.NewULID(), false, false, false)
	register(nil, nil, kernel.NewULID(), false, false, false)
	register(nil, nil, kernel.NewULID(), true, false, false)

	d := New(Deps{DB: db})
	got, err := d.PoolStatuses(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[2] != (PoolStatus{ID: "public", Name: "public", Public: true, Idle: 1, Busy: 1}) {
		t.Fatalf("pools %+v", got)
	}
	for _, want := range []PoolStatus{
		{Account: acct, ID: builders.String(), Name: "builders", Idle: 1, Busy: 2, Drained: 1, Offline: 1},
		{Account: acct, ID: empty.String(), Name: "empty"},
	} {
		if !slices.Contains(got, want) {
			t.Errorf("pools %+v lack %+v", got, want)
		}
	}
	db.Close()
	if _, err := d.PoolStatuses(ctx); err == nil {
		t.Error("a closed database counts workers")
	}
}
