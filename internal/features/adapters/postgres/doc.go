// Package postgres is the features domain's PostgreSQL storage: Stream, its
// migration stream of tiers, tier features and limit values, organization
// entitlements, the organization's feature and limit grants, account limits,
// each account's opt-in to feature previews and each member's personal
// opt-outs, of every preview and of each one, the seeded tiers' record and the billing switch with its default tier,
// NULL for Enterprise; the organization and account IDs carry no foreign
// keys, since no key crosses domains. Store creates and deletes an
// organization's and account's rows, reads an entitlement, under FOR UPDATE
// for a limit check, reads the billing switch and every tier, and seeds the
// tiers a release ships, leaving any the operator changed. A new
// organization gets the default tier. For the operator it lists the tiers
// with how many organizations hold each, creates, replaces and deletes a
// tier, under the seed's lock, sets the switch and the default tier, and
// sets an organization's tier and its feature and limit grants; each change
// bumps the entitlement version of every organization it touches. A tier an
// organization holds or the default names cannot be deleted
// (entitlement.ErrInvalidState). It reads and sets an account's opt-in and a
// member's personal settings, each opt-out being a row, and deletes a
// member's rows and, with the account, every row of the account. Every
// method joins the transaction its context carries. Held names the columns that hold the access domain's
// organizations and accounts.
//
// ref: decisions 0004 and 0021
//
// # Input and output
//
// It reads and writes PostgreSQL through the DB it is given. A seed, an
// operator change or an organization's deletion sends the payload of what
// it changed, an organization, the tiers or the billing switch, on
// infraweave_invalidate when it commits, as does a write or deletion of
// an account's opt-in, and hands the same payload to OnCommit's drop on
// its own replica once it commits. A new organization, an account's
// limits and a member's setting, which no snapshot holds, send none.
//
// # Dependencies
//
// It imports the catalogue (internal/features) for Tier, featuresapi, the
// domain's core package for the payload, internal/kernel,
// platform/sql, platform/sql/integrity, platform/sql/migrate,
// platform/sql/notify, platform/tx and
// pgx. The features domain's root constructs it.
package postgres
