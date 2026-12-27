package assembly

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/crypt/kek"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/sql/schema"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/integration"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// TestMain migrates the platform stream, for the blob objects and jobs
// the domain writes, and the vcs stream.
func TestMain(m *testing.M) { os.Exit(sqltest.Main(m, schema.Stream(), pg.Stream())) }

// stackBook answers Settings with each stack's, by its ID.
type stackBook struct {
	stacksapi.Stacks
	settings map[kernel.ULID]stacksapi.Settings
}

func (s stackBook) Settings(_ context.Context, _ kernel.AccountID, id kernel.ULID) (stacksapi.Settings, error) {
	st, ok := s.settings[id]
	if !ok {
		return stacksapi.Settings{}, stacksapi.ErrNotFound
	}
	return st, nil
}

func (s stackBook) Get(_ context.Context, acct kernel.AccountID, id kernel.ULID) (stacksapi.Stack, error) {
	if _, ok := s.settings[id]; !ok {
		return stacksapi.Stack{}, stacksapi.ErrNotFound
	}
	return stacksapi.Stack{ID: id, Account: acct, Space: acct.ULID}, nil
}

// world is the domain over a database and every provider's fake, with
// one integration and one stack on each, logging into logged.
type world struct {
	t      *testing.T
	db     *pgxpool.Pool
	domain *Domain
	acct   kernel.AccountID
	stacks stackBook
	// modules are the registry's modules the domain reads, none when nil.
	modules registryapi.Modules
	store   *pg.Store
	keys    *crypt.Keyring
	logged  bytes.Buffer
	cas     [][]byte
	// events takes the failures the domain reports.
	events internalerror.Outbox
	// objects keep runs' source archives, none when nil.
	objects Objects
}

func newWorld(t *testing.T) *world {
	t.Helper()
	db, err := pgxpool.New(t.Context(), sqltest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	p, err := kek.NewLocal(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	keys, err := crypt.Load(t.Context(), db, p)
	if err != nil {
		t.Fatal(err)
	}
	return &world{
		t: t, db: db, acct: kernel.NewAccountID(), store: pg.New(db, keys), keys: keys,
		stacks: stackBook{settings: map[kernel.ULID]stacksapi.Settings{}},
	}
}

// integration keeps an integration of provider with token as its
// credential and a stack on namespace/name through it, and answers the
// stack's ID.
func (w *world) integration(provider string, set port.Settings, token []byte, path ...string) kernel.ULID {
	w.t.Helper()
	id := kernel.NewULID()
	in := integration.Integration{
		Account:  w.acct,
		ID:       id,
		Provider: provider,
		Slug:     "i-" + strconv.Itoa(len(w.stacks.settings)),
		Name:     provider,
		Space:    w.acct.ULID,
		Settings: set,
		Labels:   []string{},
		Checks:   integration.Checks{Mode: "INDIVIDUAL"},
	}
	if err := w.store.Create(w.t.Context(), in, integration.Secrets{
		Credential: token, WebhookSecret: []byte("hook"),
	}); err != nil {
		w.t.Fatal(err)
	}
	stack := kernel.NewULID()
	w.stacks.settings[stack] = stacksapi.Settings{
		Provider: provider, Namespace: path[0], Repository: path[1], Branch: "main",
		VCSIntegration: &id,
	}
	return stack
}

// start constructs the domain once every fake is up, trusting their
// certificates if there are any.
func (w *world) start(cloudAPI string) {
	w.t.Helper()
	ca := ""
	if len(w.cas) > 0 {
		ca = filepath.Join(w.t.TempDir(), "ca.pem")
		if err := os.WriteFile(ca, bytes.Join(w.cas, nil), 0o600); err != nil {
			w.t.Fatal(err)
		}
	}
	d, err := New(Deps{
		DB: w.db, Keys: w.keys, Stacks: w.stacks, Modules: w.modules, Objects: w.objects, Events: w.events,
		Settings: Settings{CAFile: ca, BitbucketCloud: BitbucketCloud{APIHost: cloudAPI}},
		Log:      slog.New(slog.NewTextHandler(&w.logged, nil)),
	})
	if err != nil {
		w.t.Fatal(err)
	}
	w.domain = d
}

// release releases run in a transaction, as the run's end does.
func (w *world) release(run kernel.ULID) {
	w.t.Helper()
	if err := tx.Do(w.t.Context(), w.db, tx.Options{}, func(ctx context.Context) error {
		return w.domain.Sources().Release(ctx, w.acct, run)
	}); err != nil {
		w.t.Fatal(err)
	}
}
