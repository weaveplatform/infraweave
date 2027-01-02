package statetest

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// InTx is " in tx" when ctx carries a transaction, which a log of calls
// appends, and empty otherwise.
func InTx(ctx context.Context) string {
	if tx.In(ctx) {
		return " in tx"
	}
	return ""
}

type (
	DB     struct{}
	fakeTx struct{ pgx.Tx }
)

func (DB) BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error) { return fakeTx{}, nil }

func (fakeTx) Commit(context.Context) error { return nil }

func (fakeTx) Rollback(context.Context) error { return nil }

// InTransaction runs f with a context that carries a transaction, which
// commits and rolls back nothing.
func InTransaction(t *testing.T, f func(ctx context.Context) error) error {
	t.Helper()
	return tx.Do(t.Context(), DB{}, tx.Options{}, f) //nolint:wrapcheck // f names its error
}
