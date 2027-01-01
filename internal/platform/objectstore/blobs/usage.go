package blobs

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// Usage is what one store's live objects come to.
type Usage struct {
	Objects, Bytes int64
}

// Stored is every logical store's Usage, zero for an empty one, by its
// rows' declared sizes: no bucket is listed.
func Stored(ctx context.Context, db queue.DB) (map[objectstore.Name]Usage, error) {
	rows, err := tx.Q(ctx, db).Query(ctx,
		`SELECT store, count(*), sum(size)::bigint FROM blob_objects WHERE state = 'live' GROUP BY store`)
	if err != nil {
		return nil, fmt.Errorf("stored objects: %w", sql.Unavailable(err))
	}
	out := map[objectstore.Name]Usage{}
	for _, n := range objectstore.Names() {
		out[n] = Usage{}
	}
	var (
		name string
		u    Usage
	)
	if _, err := pgx.ForEachRow(rows, []any{&name, &u.Objects, &u.Bytes}, func() error {
		out[objectstore.Name(name)] = u
		return nil
	}); err != nil {
		return nil, fmt.Errorf("stored objects: %w", sql.Unavailable(err))
	}
	return out, nil
}
