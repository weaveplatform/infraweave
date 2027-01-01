-- The audit trail: an account's entries, each recorded in the transaction
-- of the change it describes. Entries with an organization and no account
-- belong to organization_audit_trail_entries, so account_id is never null
-- here. No foreign key to accounts: the platform stream references no
-- domain.
-- ref: decision 0015

-- Orders an account's entries as they ship.
CREATE SEQUENCE audit_positions;

CREATE TABLE audit_trail_entries (
    account_id        uuid        NOT NULL,
    id                uuid        NOT NULL,
    actor_username    text        NOT NULL,
    actor_run         uuid,
    actor_run_stack   uuid,
    action            text        NOT NULL,
    operation         text,
    event_type        text        NOT NULL,
    affected_type     text        NOT NULL,
    affected_id       text        NOT NULL,
    affected_metadata jsonb,
    related_type      text,
    related_id        text,
    related_metadata  jsonb,
    body              jsonb,
    remote_ip         text,
    identity_ulid     uuid,
    owner_login       text,
    session_id        uuid,
    oauth_scopes      text[],
    created_at        timestamptz NOT NULL,
    -- Its place among the account's entries as they ship. The shipper gives
    -- it under a lock of the account once it sees the entry, so that an
    -- entry that commits after a later one shipped is never passed over.
    position          bigint,
    PRIMARY KEY (account_id, id),
    CHECK ((related_type IS NULL) = (related_id IS NULL)),
    CHECK (related_type IS NOT NULL OR related_metadata IS NULL)
);

-- The search pages an account's entries in (created_at, id) order.
CREATE INDEX audit_trail_entries_created ON audit_trail_entries (account_id, created_at, id);

-- The search's narrow filters: one action, one resource by the ID the API
-- gives it, and one actor. The others read a page of the index above.
CREATE INDEX audit_trail_entries_action ON audit_trail_entries (account_id, action, created_at, id);
CREATE INDEX audit_trail_entries_affected
    ON audit_trail_entries (account_id, (coalesce(affected_metadata->>'id', affected_id)), created_at, id);
CREATE INDEX audit_trail_entries_actor ON audit_trail_entries (account_id, actor_username, created_at, id);

-- The shipper reads the entries without a place, and those after its own.
CREATE INDEX audit_trail_entries_unplaced ON audit_trail_entries (account_id) WHERE position IS NULL;
CREATE INDEX audit_trail_entries_position ON audit_trail_entries (account_id, position) WHERE position IS NOT NULL;

-- The retention job finds every account's oldest entries.
CREATE INDEX audit_trail_entries_age ON audit_trail_entries (created_at);
