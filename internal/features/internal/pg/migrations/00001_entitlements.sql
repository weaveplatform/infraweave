-- Tiers and entitlements. The features domain sits below access, which
-- owns organizations and accounts, so their IDs appear here without a
-- foreign key; access creates and deletes these rows through featuresapi
-- in the transaction that creates or deletes the organization or account.
-- ref: decisions 0004 and 0021

-- A tier is data: a name, a set of features and a set of limit values.
CREATE TABLE tiers (
    name       text        PRIMARY KEY,
    created_at timestamptz NOT NULL DEFAULT now()
);
COMMENT ON TABLE tiers IS
    'global: tiers belong to the installation, which the operator edits';

CREATE TABLE tier_features (
    tier    text NOT NULL REFERENCES tiers ON DELETE RESTRICT,
    feature text NOT NULL,
    PRIMARY KEY (tier, feature)
);
COMMENT ON TABLE tier_features IS
    'global: a tier''s features';

-- A limit the tier has no row for has no limit.
CREATE TABLE tier_limits (
    tier       text   NOT NULL REFERENCES tiers ON DELETE RESTRICT,
    limit_name text   NOT NULL,
    value      bigint NOT NULL CHECK (value >= 0),
    PRIMARY KEY (tier, limit_name)
);
COMMENT ON TABLE tier_limits IS
    'global: a tier''s limit values';

-- One row per organization. Its lock serializes the limit checks of every
-- account of the organization, and entitlement_version, bumped by every
-- change to the tier or grants, tells replicas their snapshot is stale.
CREATE TABLE organization_entitlements (
    organization_id     uuid        PRIMARY KEY,
    -- Deleting a tier an organization holds is refused.
    tier                text        NOT NULL REFERENCES tiers ON DELETE RESTRICT,
    entitlement_version bigint      NOT NULL DEFAULT 0,
    created_at          timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX organization_entitlements_tier ON organization_entitlements (tier);
COMMENT ON TABLE organization_entitlements IS
    'global: an organization''s tier, which every account of it inherits';

-- A feature the operator grants an organization beyond its tier.
CREATE TABLE organization_feature_grants (
    organization_id uuid        NOT NULL REFERENCES organization_entitlements ON DELETE RESTRICT,
    feature         text        NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (organization_id, feature)
);
COMMENT ON TABLE organization_feature_grants IS
    'global: grants belong to the organization and survive a change of tier';

-- A limit value the operator sets for an organization above or below its
-- tier's; NULL lifts the limit.
CREATE TABLE organization_limit_grants (
    organization_id uuid        NOT NULL REFERENCES organization_entitlements ON DELETE RESTRICT,
    limit_name      text        NOT NULL,
    value           bigint      CHECK (value >= 0),
    created_at      timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (organization_id, limit_name)
);
COMMENT ON TABLE organization_limit_grants IS
    'global: grants belong to the organization and survive a change of tier';

-- An account's ceiling below its organization's pool. The sum of an
-- organization's account limits may pass the pool: a ceiling, not a
-- reservation.
CREATE TABLE account_limits (
    organization_id uuid        NOT NULL REFERENCES organization_entitlements ON DELETE RESTRICT,
    account_id      uuid        NOT NULL,
    limit_name      text        NOT NULL,
    value           bigint      NOT NULL CHECK (value >= 0),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, limit_name)
);
CREATE INDEX account_limits_organization ON account_limits (organization_id);

-- An account's opt-in to feature previews, which its account admins set; an
-- account without a row has not opted in. A write notifies
-- infraweave_invalidate, since every replica's feature lookup keeps a
-- snapshot of it.
CREATE TABLE account_feature_previews (
    account_id uuid        PRIMARY KEY,
    enabled    boolean     NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- A member's personal opt-out of feature previews in one account; a member
-- without a row has not opted out. It changes only what the member's
-- clients show, so no feature lookup reads it.
CREATE TABLE member_feature_preview_opt_outs (
    account_id uuid        NOT NULL,
    member_id  uuid        NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, member_id)
);

-- A member's personal opt-out of one feature preview in one account, by
-- the feature's catalogue name; a member without a row for a preview has
-- not opted out of it. It is independent of the opt-out of every preview
-- and, like it, changes only what the member's clients show.
CREATE TABLE member_preview_feature_opt_outs (
    account_id uuid        NOT NULL,
    member_id  uuid        NOT NULL,
    feature    text        NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, member_id, feature)
);
