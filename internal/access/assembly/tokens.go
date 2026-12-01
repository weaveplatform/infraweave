package assembly

import accessapi "github.com/weaveplatform/infraweave/internal/access/api"

// Tokens mints and verifies the worker protocol's tokens, and mints the
// runs' OIDC federation tokens.
func (d *Domain) Tokens() accessapi.Tokens { return d.authn }

// BindRuns makes runs the reader of an in-run API token's run. Until it
// is bound, every in-run API token is refused.
func (d *Domain) BindRuns(runs accessapi.Runs) { d.authn.BindRuns(runs) }

// FederationTrusts renders the claims a relying party trusts a caller's
// runs' OIDC federation tokens by, before those runs exist.
func (d *Domain) FederationTrusts() accessapi.FederationTrusts { return d.authn }

// PlatformAssertions signs the server's own client assertions, which a
// foreign cloud that trusts the platform's issuer accepts.
func (d *Domain) PlatformAssertions() accessapi.PlatformAssertions { return d.authn }
