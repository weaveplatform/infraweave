// Package postgres is the cloud domain's PostgreSQL store: aws_integrations,
// one row per AWS integration with its role ARN, region, session duration,
// custom external ID and labels, and aws_integration_attachments, which
// stacks each integration serves for read, write or both. Store implements
// integration.Store; a unique key a write breaks answers integration.NameTaken or
// integration.Conflict, and the partial unique indexes keep a stack at one read
// and one write attachment. AzureStore implements integration.AzureStore over
// azure_integrations, one row per Azure integration with its tenant, its
// Entra application's client and object IDs, its default subscription and
// its consent statement, its credential type and its client secrets, and
// azure_integration_attachments, with each attachment's subscription,
// keyed and checked as the AWS tables are. A client secret is sealed to
// its row through Sealer, in client_secret_sealed and, once a rotation
// replaces it, previous_client_secret_sealed, which SealedColumns lists
// for secrets.reseal; Rotate opens the current one and reseals it as the
// previous, since the column's name is part of the associated data, and
// Maintainable finds the integrations of every account that maintenance
// is due for. Store implements integration.GCPStore over gcp_integrations too,
// one row per stack with a Google Cloud integration, keyed by the stack,
// with its service account's email and unique ID, its token scopes, and
// for one generated in the worker its workload identity provider and
// audience;
// no column holds a token.
// Stream is the cloud migration stream, Held the
// columns that hold other domains' rows for the nightly orphan count, and
// Purge deletes a deleted account's rows in batches. Audit records an
// entry through platform/audit in the caller's transaction.
//
// # Input and output
//
// It reads and writes the cloud stream's tables and audit_trail_entries,
// through the pool or the transaction the context carries. A secret is
// plaintext only in memory, between the Sealer and its caller.
//
// # Dependencies
//
// It imports the domain's core package, internal/kernel, pgx,
// platform/audit, platform/crypt for its columns and values, platform/sql
// with its integrity and migrate packages, and platform/tx.
package postgres
