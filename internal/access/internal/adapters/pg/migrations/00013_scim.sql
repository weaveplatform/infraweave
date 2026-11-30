-- SCIM v2 provisioning: an identity provider's SCIM client, and the users
-- and groups it provisions into the provider's organization.
-- ref: decision 0006 § "Human login"

-- The SCIM client of an identity provider, at most one per provider. Its
-- secret is answered once and kept as its SHA-256, compared in constant
-- time, as an API key's is; its tokens are sessions of actor kind scim
-- whose actor_id is the client's id.
-- ref: decision 0013 § "Sealed columns"
CREATE TABLE scim_clients (
    organization_id      uuid        NOT NULL,
    id                   uuid        PRIMARY KEY,
    identity_provider_id uuid        NOT NULL UNIQUE,
    secret_hash          bytea       NOT NULL CHECK (octet_length(secret_hash) = 32),
    created_at           timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (organization_id, identity_provider_id)
        REFERENCES identity_providers (organization_id, id) ON DELETE RESTRICT
);
COMMENT ON TABLE scim_clients IS
    'global: a SCIM client provisions the organization''s members, whichever accounts admit them';
CREATE INDEX scim_clients_provider ON scim_clients (organization_id, identity_provider_id);

-- The users a provider's SCIM client provisions, each a member with an
-- identity at the provider whose subject is subject: the userName, or
-- the externalId when the provider's scimSubject says so. active mirrors
-- what the client last set; the member's own status decides sign-in.
-- version is raised by every change, so a PUT or PATCH applied to a row
-- that changed meanwhile is retried.
CREATE TABLE scim_users (
    organization_id      uuid        NOT NULL,
    member_id            uuid        NOT NULL,
    identity_provider_id uuid        NOT NULL,
    id                   uuid        PRIMARY KEY,
    subject              text        NOT NULL,
    external_id          text,
    user_name            text        NOT NULL,
    given_name           text        NOT NULL DEFAULT '',
    family_name          text        NOT NULL DEFAULT '',
    formatted_name       text        NOT NULL DEFAULT '',
    display_name         text        NOT NULL DEFAULT '',
    email                text        NOT NULL DEFAULT '',
    active               boolean     NOT NULL DEFAULT true,
    provisioned_at       timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    version              bigint      NOT NULL DEFAULT 1,
    UNIQUE (identity_provider_id, member_id),
    FOREIGN KEY (organization_id, member_id)
        REFERENCES members (organization_id, id) ON DELETE RESTRICT,
    FOREIGN KEY (organization_id, identity_provider_id)
        REFERENCES identity_providers (organization_id, id) ON DELETE RESTRICT
);
COMMENT ON TABLE scim_users IS
    'global: a provisioned user is a member of the organization, whichever accounts admit it';
-- userName is unique per provider, ignoring case (RFC 7643 § 4.1.1).
CREATE UNIQUE INDEX scim_users_user_name ON scim_users (identity_provider_id, lower(user_name));
CREATE INDEX scim_users_member ON scim_users (organization_id, member_id);
CREATE INDEX scim_users_provider ON scim_users (organization_id, identity_provider_id);

-- The groups a provider's SCIM client provisions. Each projects onto
-- every account's managed user group of the same name; the groups a
-- member reports at sign-in still decide its membership.
CREATE TABLE scim_groups (
    organization_id      uuid        NOT NULL,
    identity_provider_id uuid        NOT NULL,
    id                   uuid        PRIMARY KEY,
    display_name         text        NOT NULL,
    external_id          text,
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    version              bigint      NOT NULL DEFAULT 1,
    FOREIGN KEY (organization_id, identity_provider_id)
        REFERENCES identity_providers (organization_id, id) ON DELETE RESTRICT
);
COMMENT ON TABLE scim_groups IS
    'global: a provisioned group belongs to the organization and projects onto each account''s groups';
CREATE UNIQUE INDEX scim_groups_display_name ON scim_groups (identity_provider_id, display_name);
CREATE INDEX scim_groups_name ON scim_groups (organization_id, display_name);
CREATE INDEX scim_groups_provider ON scim_groups (organization_id, identity_provider_id);

-- The members of each SCIM group.
CREATE TABLE scim_group_members (
    group_id  uuid NOT NULL REFERENCES scim_groups ON DELETE CASCADE,
    member_id uuid NOT NULL REFERENCES members ON DELETE RESTRICT,
    PRIMARY KEY (group_id, member_id)
);
COMMENT ON TABLE scim_group_members IS
    'global: a provisioned group''s membership belongs to the organization';
CREATE INDEX scim_group_members_member ON scim_group_members (member_id);
