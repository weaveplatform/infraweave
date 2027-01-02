// Package postgres is the registry's PostgreSQL adapter: the registry stream's
// migrations and the Store of port, which keeps an account's modules.
//
// # Input and output
//
// Stream is the stream internal/app registers after state's. Store reads
// and writes the modules table in the transaction the context carries,
// answering port.ErrNotFound for a module the account lacks.
//
// # Dependencies
//
// It imports pgx, the registry's port, internal/kernel and platform/crypt,
// sql, sql/migrate and tx.
package postgres
