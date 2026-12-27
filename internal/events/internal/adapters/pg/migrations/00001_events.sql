CREATE TABLE event_deliveries (
    account_id uuid NOT NULL,
    event_id uuid NOT NULL,
    sink text NOT NULL CHECK (sink <> ''),
    target_key text NOT NULL CHECK (target_key <> ''),
    rule_index integer NOT NULL CHECK (rule_index >= 0),
    policy_id uuid,
    state text NOT NULL DEFAULT 'enqueued' CHECK (state IN ('enqueued', 'delivered', 'failed', 'skipped')),
    reason text,
    created_at timestamptz NOT NULL DEFAULT now(),
    settled_at timestamptz,
    PRIMARY KEY (account_id, event_id, sink, target_key, rule_index),
    CHECK ((state IN ('failed', 'skipped')) = (reason IS NOT NULL)),
    CHECK ((state = 'enqueued') = (settled_at IS NULL))
);

CREATE INDEX event_deliveries_created_at ON event_deliveries (created_at);

COMMENT ON COLUMN event_deliveries.account_id IS
    'Plain account identity; events.purge removes its records after account.deleted.';
COMMENT ON COLUMN event_deliveries.event_id IS
    'Plain outbox event identity within the account; delivery records intentionally outlive outbox retention.';
COMMENT ON COLUMN event_deliveries.policy_id IS
    'The notification policy that asked for the delivery, null for one no policy asked for; a deleted policy keeps its records.';

-- One row per event the notification router has handled, so an event that
-- is fanned out twice is evaluated once.
CREATE TABLE routed_events (
    account_id uuid NOT NULL,
    event_id uuid NOT NULL,
    occurrence_sealed bytea,
    created_at timestamptz NOT NULL,
    PRIMARY KEY (account_id, event_id)
);

CREATE INDEX routed_events_created_at ON routed_events (created_at);

COMMENT ON COLUMN routed_events.occurrence_sealed IS
    'The event, its policy input and the rules it matched, null when it has no delivery.';

CREATE TABLE worker_usage_assessments (
    account_id uuid PRIMARY KEY,
    assessed_on date,
    concurrency bigint NOT NULL DEFAULT 0 CHECK (concurrency >= 0),
    over boolean NOT NULL DEFAULT false
);

COMMENT ON COLUMN worker_usage_assessments.assessed_on IS
    'The day in UTC of the last assessment, null while the first is being made.';

CREATE TABLE notifications (
    account_id uuid NOT NULL,
    id uuid NOT NULL,
    type text NOT NULL CHECK (type IN ('ACCOUNT', 'AWS_INTEGRATION', 'MODULE', 'POLICY', 'STACK', 'WORKER_POOL')),
    target text NOT NULL CHECK (target <> ''),
    component_id uuid,
    severity text NOT NULL CHECK (severity IN ('INFO', 'WARNING', 'ERROR')),
    title text NOT NULL,
    body text NOT NULL,
    text_hash bytea NOT NULL CHECK (octet_length(text_hash) = 32),
    grouping_key text NOT NULL CHECK (grouping_key <> ''),
    occurrences_count bigint NOT NULL DEFAULT 1 CHECK (occurrences_count > 0),
    dismissed boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL,
    last_occurrence_at timestamptz NOT NULL,
    PRIMARY KEY (account_id, id)
);

-- A repeat finds its open entry here, also when two servers record it at
-- once.
CREATE UNIQUE INDEX notifications_open ON notifications (account_id, target, grouping_key, text_hash) WHERE NOT dismissed;
CREATE INDEX notifications_open_component ON notifications (account_id, component_id) WHERE NOT dismissed;
CREATE INDEX notifications_latest ON notifications (account_id, last_occurrence_at DESC, id);
CREATE INDEX notifications_last_occurrence_at ON notifications (last_occurrence_at);

COMMENT ON COLUMN notifications.component_id IS
    'The entity the entry concerns, which target names for people, null when the event names none; a deleted entity keeps its entries.';
COMMENT ON COLUMN notifications.text_hash IS
    'SHA-256 of title and body, which are too long for an index together.';
