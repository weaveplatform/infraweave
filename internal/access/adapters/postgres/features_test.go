package postgres_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/weaveplatform/infraweave/internal/access/adapters/postgres"
	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/access/core/apikey"
	"github.com/weaveplatform/infraweave/internal/access/core/port"
	"github.com/weaveplatform/infraweave/internal/access/core/user"
	featuresapi "github.com/weaveplatform/infraweave/internal/features/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// entitled is the features domain as a fake embeds it for the methods it
// does not record: every organization's entitlement is created, and any
// other call panics on the nil interface.
type entitled struct{ featuresapi.Entitlements }

func (entitled) CreateOrganization(context.Context, kernel.OrganizationID) error { return nil }

// features is the features domain's entitlement as the organization
// create sees it: it records each, whether it ran inside a transaction,
// and fails with createErr.
type features struct {
	entitled
	created   []kernel.OrganizationID
	createdTx bool
	createErr error
}

func (f *features) CreateOrganization(ctx context.Context, org kernel.OrganizationID) error {
	f.created = append(f.created, org)
	f.createdTx = tx.In(ctx)
	return f.createErr
}

// TestAccCreateOrganizationFeatures checks that creating an organization
// creates its entitlement in the same transaction, and that a failure
// there creates nothing.
func TestAccCreateOrganizationFeatures(t *testing.T) {
	ctx := t.Context()
	db := pool(t)
	f := &features{createErr: errors.New("features down")}
	s := postgres.New(db).WithFeatures(f)
	o, a := tenant(t, "hooli", "hooli")
	if err := s.CreateOrganization(ctx, o, a, nil, created(o)); !errors.Is(err, f.createErr) {
		t.Fatalf("a failed entitlement = %v", err)
	}
	if _, err := s.Organization(ctx, o.ID); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("the organization after a failed entitlement = %v", err)
	}
	f.createErr = nil
	if err := s.CreateOrganization(ctx, o, a, nil, created(o)); err != nil {
		t.Fatal(err)
	}
	if len(f.created) != 2 || f.created[1] != o.ID || !f.createdTx {
		t.Errorf("entitlements created = %v, in a transaction %t", f.created, f.createdTx)
	}
}

// TestAccDeleteOrganizationEvents checks that deleting an organization
// appends an accessapi.Deleted for each of its accounts in the same
// transaction, and that a failed append keeps the organization.
func TestAccDeleteOrganizationEvents(t *testing.T) {
	ctx := t.Context()
	db := pool(t)
	o, a := tenant(t, "pied", "pied")
	if err := postgres.New(db).CreateOrganization(ctx, o, a, nil, created(o)); err != nil {
		t.Fatal(err)
	}
	b := kernel.NewAccountID()
	if _, err := db.Exec(ctx, `INSERT INTO accounts (organization_id, id, slug, name)
		VALUES ($1, $2, 'pied-two', 'pied-two')`, o.ID, b); err != nil {
		t.Fatal(err)
	}
	if _, err := postgres.New(db).WithEvents(events(t, db, false)).
		DeleteOrganization(ctx, o.ID, created(o)); !errors.Is(err, outbox.ErrKind) {
		t.Fatalf("a failed append = %v", err)
	}
	if _, err := postgres.New(db).Organization(ctx, o.ID); err != nil {
		t.Errorf("the organization after a failed append = %v", err)
	}
	if _, err := postgres.New(db).WithEvents(events(t, db, true)).
		DeleteOrganization(ctx, o.ID, created(o)); err != nil {
		t.Fatal(err)
	}
	for _, acct := range []kernel.AccountID{a.ID, b} {
		want := []accessapi.Deleted{{
			Account: acct.ULID, Organization: o.ID.ULID, OrganizationDeleted: true,
		}}
		if got := deletedOf(t, db, acct); !slices.Equal(got, want) {
			t.Errorf("events of %s = %+v, want %+v", acct, got, want)
		}
	}
}

// events is an outbox on db whose kinds hold accessapi.Deleted when
// registered is set, so that without it every append fails.
func events(t *testing.T, db *pgxpool.Pool, registered bool) *outbox.Outbox {
	t.Helper()
	kinds := outbox.NewKinds()
	if registered {
		if err := kinds.Register(
			accessapi.DeletedKind, accessapi.DeletedVersion, accessapi.DeletedSchema,
		); err != nil {
			t.Fatal(err)
		}
	}
	return outbox.New(db, queue.New(db), kinds)
}

// deletedOf reads the accessapi.Deleted documents appended for acct.
func deletedOf(t *testing.T, db *pgxpool.Pool, acct kernel.AccountID) []accessapi.Deleted {
	t.Helper()
	rows, err := db.Query(t.Context(), `SELECT document FROM events
		WHERE account_id = $1 AND kind = $2 AND subject_id = $3 ORDER BY id`,
		acct, accessapi.DeletedKind, acct.String())
	if err != nil {
		t.Fatal(err)
	}
	docs, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil {
		t.Fatal(err)
	}
	out := make([]accessapi.Deleted, 0, len(docs))
	for _, doc := range docs {
		var d accessapi.Deleted
		if err := json.Unmarshal(doc, &d); err != nil {
			t.Fatal(err)
		}
		out = append(out, d)
	}
	return out
}

// seats is the features domain's limit check as a key's first use sees
// it: it counts, records what it counted, how often it was called and
// whether it ran in a transaction, and refuses with refuse when set.
type seats struct {
	entitled
	usage  featuresapi.Usage
	calls  int
	inTx   bool
	refuse error
}

func (f *seats) CheckLimit(ctx context.Context, _ kernel.OrganizationID, _ kernel.AccountID, limit string, count func(context.Context) (featuresapi.Usage, error)) error {
	if limit != featuresapi.Seats {
		return errors.New("checked " + limit)
	}
	f.calls++
	f.inTx = tx.In(ctx)
	u, err := count(ctx)
	if err != nil {
		return err
	}
	f.usage = u
	return f.refuse
}

// TestAccSeats checks Spacelift's seat rule at a key's use: a key takes a
// seat on its first use in 30 days, which is checked, and holds it without
// a check while used; the count is each active member once however many
// accounts admit it, and each other live key that is not personal and was
// used in the window.
func TestAccSeats(t *testing.T) {
	ctx := t.Context()
	db := pool(t)
	x := seed(t, db, "hooli")
	f := &seats{}
	s := postgres.New(db).WithFeatures(f)
	now := time.Now().UTC()
	old := now.Add(-postgres.SeatWindow - time.Hour)
	other := kernel.NewAccountID()
	retired := kernel.NewMemberID()
	personal, fresh := kernel.NewULID(), kernel.NewULID()
	h, _ := apikey.Hash(apikey.NewSecret())
	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{
			`INSERT INTO accounts (organization_id, id, slug, name) VALUES ($1, $2, 'hooli-xyz', 'XYZ')`,
			[]any{x.org, other},
		},
		{`INSERT INTO members (organization_id, id, login, name, email, status)
			VALUES ($1, $2, 'gavin', 'Gavin', 'gavin@example.com', 'deactivated')`, []any{x.org, retired}},
		{`INSERT INTO account_users (account_id, organization_id, member_id)
			VALUES ($1, $3, $4), ($2, $3, $4), ($1, $3, $5)`, []any{x.acct, other, x.org, x.member, retired}},
		// Used lately: counts, here and in the other account.
		{`INSERT INTO api_keys (account_id, id, name, type, secret_hash, creator, last_used_at)
			VALUES ($1, $2, 'xyz', 'SECRET', $3, 'test', $4)`, []any{other, kernel.NewULID(), h, now}},
		{`INSERT INTO api_keys (account_id, id, name, type, secret_hash, creator, created_at, last_used_at)
			VALUES ($1, $2, 'used', 'SECRET', $3, 'test', $4, $5)`, []any{x.acct, kernel.NewULID(), h, old, now}},
		// Used, but not in the window; never used; gone: none counts.
		{`INSERT INTO api_keys (account_id, id, name, type, secret_hash, creator, last_used_at)
			VALUES ($1, $2, 'idle', 'SECRET', $3, 'test', $4)`, []any{x.acct, kernel.NewULID(), h, old}},
		{`INSERT INTO api_keys (account_id, id, name, type, secret_hash, creator)
			VALUES ($1, $2, 'fresh', 'SECRET', $3, 'test')`, []any{x.acct, fresh, h}},
		{`INSERT INTO api_keys (account_id, id, name, type, secret_hash, creator, last_used_at, deleted_at)
			VALUES ($1, $2, 'deleted', 'SECRET', $3, 'test', $4, $4)`, []any{x.acct, kernel.NewULID(), h, now}},
		{`INSERT INTO api_keys (account_id, id, name, type, secret_hash, creator, last_used_at, disabled_at)
			VALUES ($1, $2, 'disabled', 'SECRET', $3, 'test', $4, $4)`, []any{x.acct, kernel.NewULID(), h, now}},
		// Expired a window ago, not at now: the seats query compares with
		// the database's clock, which may run behind this process's.
		{`INSERT INTO api_keys (account_id, id, name, type, secret_hash, creator, last_used_at, expires_at)
			VALUES ($1, $2, 'expired', 'SECRET', $3, 'test', $4, $5)`, []any{x.acct, kernel.NewULID(), h, now, old}},
		{
			`INSERT INTO api_keys (account_id, id, name, type, secret_hash, creator, is_personal,
			owner_user_id, last_used_at) VALUES ($1, $2, 'mine', 'SECRET', $3, 'test', true, $4, $5)`,
			[]any{x.acct, personal, h, x.member, now},
		},
	} {
		if _, err := db.Exec(ctx, stmt.sql, stmt.args...); err != nil {
			t.Fatal(err)
		}
	}
	used := func(id kernel.ULID) bool {
		t.Helper()
		var at *time.Time
		if err := db.QueryRow(ctx, `SELECT last_used_at FROM api_keys WHERE id = $1`, id).
			Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at != nil
	}

	// seed's key, never used, takes a seat on its first use.
	if err := s.TouchAPIKey(ctx, x.key); err != nil || !used(x.key) {
		t.Fatalf("the first use = %v", err)
	}
	// One member in two accounts; the other account's key and the used one.
	if want := (featuresapi.Usage{Organization: 3, Account: 2}); f.calls != 1 || f.usage != want ||
		!f.inTx {
		t.Errorf(
			"checked %d times, counted %+v, in a transaction %t; want once, %+v",
			f.calls,
			f.usage,
			f.inTx,
			want,
		)
	}
	// The seats read leaves no key out, so seed's key now counts too.
	if u, err := s.Seats(ctx, x.org, x.acct); err != nil ||
		u != (featuresapi.Usage{Organization: 4, Account: 3}) {
		t.Errorf("Seats = %+v, %v", u, err)
	}
	// A key that holds its seat, and a personal key, are not checked.
	for _, id := range []kernel.ULID{x.key, personal} {
		if err := s.TouchAPIKey(ctx, id); err != nil || f.calls != 1 {
			t.Errorf("a later use of %v = %v, %d checks", id, err, f.calls)
		}
	}

	f.refuse = &featuresapi.LimitError{
		Limit: featuresapi.Seats,
		Scope: featuresapi.ScopeOrganization,
		Value: 4,
	}
	if err := s.TouchAPIKey(ctx, fresh); !errors.Is(err, f.refuse) || used(fresh) {
		t.Errorf("a refused first use = %v, recorded %t", err, used(fresh))
	}
	if err := s.TouchAPIKey(ctx, kernel.NewULID()); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("an unknown key = %v", err)
	}
	if err := postgres.New(db).TouchAPIKey(ctx, fresh); err != nil || !used(fresh) {
		t.Errorf("a use without the features domain = %v", err)
	}
}

// TestAccSeatsUnavailable checks that a seat check the database fails is
// the use's error.
func TestAccSeatsUnavailable(t *testing.T) {
	ctx := t.Context()
	db := pool(t)
	x := seed(t, db, "raviga")
	s := postgres.New(db).WithFeatures(&seats{})
	for name, store := range map[string]*postgres.Store{"checked": s, "unchecked": postgres.New(db)} {
		err := tx.Do(ctx, db, tx.Options{}, func(ctx context.Context) error {
			_, _ = tx.Q(ctx, db).Exec(ctx, `SELECT 1/0`)
			return store.TouchAPIKey(ctx, x.key)
		})
		if err == nil || errors.Is(err, port.ErrNotFound) {
			t.Errorf("a %s use in an aborted transaction = %v", name, err)
		}
	}
	err := tx.Do(ctx, db, tx.Options{}, func(ctx context.Context) error {
		_, _ = tx.Q(ctx, db).Exec(ctx, `SELECT 1/0`)
		_, err := s.Seats(ctx, x.org, x.acct)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "count seats") {
		t.Errorf("a seats read in an aborted transaction = %v", err)
	}
	// The key is read, then the count fails.
	s = postgres.New(db).WithFeatures(failingCount{db: db})
	if err := s.TouchAPIKey(
		ctx,
		x.key,
	); err == nil ||
		!strings.Contains(err.Error(), "count seats") {
		t.Errorf("a failed count = %v", err)
	}
}

// failingCount aborts the use's transaction before it counts.
type failingCount struct {
	entitled
	db *pgxpool.Pool
}

func (f failingCount) CheckLimit(ctx context.Context, _ kernel.OrganizationID, _ kernel.AccountID, _ string, count func(context.Context) (featuresapi.Usage, error)) error {
	_, _ = tx.Q(ctx, f.db).Exec(ctx, `SELECT 1/0`)
	_, err := count(ctx)
	return err
}

// previews is the features domain as a member's removal sees it: it
// records each removed member's feature preview setting, whether it ran
// inside a transaction, and fails with removeErr.
type previews struct {
	entitled
	removed   [][2]kernel.ULID
	removedTx bool
	removeErr error
}

func (p *previews) RemoveMember(ctx context.Context, acct kernel.AccountID, member kernel.MemberID) error {
	p.removed = append(p.removed, [2]kernel.ULID{acct.ULID, member.ULID})
	p.removedTx = tx.In(ctx)
	return p.removeErr
}

// TestAccRemoveMemberFeaturePreviews checks that removing a member from an
// account removes their feature preview setting in the same transaction,
// and that a failure there keeps the admission.
//
// ref: decision 0021
func TestAccRemoveMemberFeaturePreviews(t *testing.T) {
	ctx := t.Context()
	db := pool(t)
	x := seed(t, db, "raviga")
	p := &previews{removeErr: errors.New("features down")}
	s := x.s.WithFeatures(p)
	if _, err := db.Exec(ctx, `INSERT INTO account_users (account_id, organization_id, member_id)
		VALUES ($1, $2, $3)`, x.acct, x.org, x.member); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Remove(ctx, x.acct, x.member, kernel.Expect{},
		onTrail(x, user.ActionDelete)); !errors.Is(err, p.removeErr) {
		t.Fatalf("a failed removal of the setting = %v", err)
	}
	if _, err := s.User(ctx, x.acct, x.member); err != nil {
		t.Errorf("the member after a failed removal of the setting: %v", err)
	}
	p.removeErr = nil
	if _, err := s.Remove(ctx, x.acct, x.member, kernel.Expect{},
		onTrail(x, user.ActionDelete)); err != nil {
		t.Fatal(err)
	}
	want := [2]kernel.ULID{x.acct.ULID, x.member.ULID}
	if len(p.removed) != 2 || p.removed[1] != want || !p.removedTx {
		t.Errorf("settings removed = %v, in a transaction %t", p.removed, p.removedTx)
	}
}
