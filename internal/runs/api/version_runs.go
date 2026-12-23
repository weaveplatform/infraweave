package api

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// VersionRuns reads the module version each of a module's test runs
// tests, a back edge internal/app binds after it constructs the registry
// domain, which keeps the versions' test runs: the runs domain is
// constructed before it.
type VersionRuns interface {
	// VersionsOf maps each of acct's runs that tests a module version to
	// that version's ID; a run that tests none, such as a local
	// workspace's or a stack's, is not in the map.
	VersionsOf(ctx context.Context, acct kernel.AccountID, runs []kernel.ULID) (map[kernel.ULID]kernel.ULID, error)
}
