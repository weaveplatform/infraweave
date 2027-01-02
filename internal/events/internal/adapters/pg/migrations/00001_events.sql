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

CREATE TABLE webhooks (
    account_id uuid NOT NULL,
    id uuid NOT NULL,
    kind text NOT NULL CHECK (kind IN ('named', 'stack', 'audit')),
    space_id uuid,
    stack_id uuid,
    module_id uuid,
    slug text,
    name text,
    endpoint text NOT NULL CHECK (endpoint <> ''),
    secret_sealed bytea,
    enabled boolean NOT NULL,
    retry_on_failure boolean NOT NULL DEFAULT false,
    include_runs boolean NOT NULL DEFAULT false,
    labels text[] NOT NULL DEFAULT '{}',
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    version bigint NOT NULL DEFAULT 1,
    PRIMARY KEY (account_id, id),
    CHECK ((kind = 'named') = (space_id IS NOT NULL AND slug IS NOT NULL AND name IS NOT NULL)),
    CHECK ((kind = 'stack') = (num_nonnulls(stack_id, module_id) = 1)),
    CHECK (kind = 'audit' OR NOT include_runs)
);

CREATE UNIQUE INDEX webhooks_name ON webhooks (account_id, name) WHERE kind = 'named';
CREATE UNIQUE INDEX webhooks_slug ON webhooks (account_id, slug) WHERE kind = 'named';
CREATE UNIQUE INDEX webhooks_stack_endpoint ON webhooks (account_id, stack_id, endpoint) WHERE stack_id IS NOT NULL;
CREATE UNIQUE INDEX webhooks_module_endpoint ON webhooks (account_id, module_id, endpoint) WHERE module_id IS NOT NULL;
CREATE UNIQUE INDEX webhooks_audit ON webhooks (account_id) WHERE kind = 'audit';
CREATE INDEX webhooks_space ON webhooks (account_id, space_id) WHERE space_id IS NOT NULL;

COMMENT ON COLUMN webhooks.kind IS
    'named lives in a space and is named by policies, stack belongs to one stack or module, audit is the account''s own.';
COMMENT ON COLUMN webhooks.slug IS
    'The ID of a named webhook, made from its first name and kept when it is renamed.';

-- A name keeps its case, and two that differ in case are two headers.
CREATE TABLE webhook_secret_headers (
    account_id uuid NOT NULL,
    webhook_id uuid NOT NULL,
    name text NOT NULL CHECK (name <> ''),
    value_sealed bytea NOT NULL,
    PRIMARY KEY (account_id, webhook_id, name),
    FOREIGN KEY (account_id, webhook_id) REFERENCES webhooks (account_id, id) ON DELETE CASCADE
);

-- One row per request sent. It outlives its webhook, so that retention finds
-- and deletes the bodies it names.
CREATE TABLE webhook_deliveries (
    account_id uuid NOT NULL,
    id uuid NOT NULL,
    webhook_id uuid NOT NULL,
    delivery_id uuid NOT NULL,
    status integer NOT NULL CHECK (status >= 0),
    exchange_sealed bytea NOT NULL,
    request_kept boolean NOT NULL,
    response_kept boolean NOT NULL,
    created_at timestamptz NOT NULL,
    PRIMARY KEY (account_id, id)
);

CREATE INDEX webhook_deliveries_latest ON webhook_deliveries (account_id, webhook_id, created_at DESC, id DESC);
CREATE INDEX webhook_deliveries_delivery ON webhook_deliveries (account_id, delivery_id);
CREATE INDEX webhook_deliveries_created_at ON webhook_deliveries (created_at);

COMMENT ON COLUMN webhook_deliveries.delivery_id IS
    'The ID the receiver was given, which every attempt of one delivery shares.';
COMMENT ON COLUMN webhook_deliveries.status IS
    'The answer''s HTTP status, 0 without an answer.';
COMMENT ON COLUMN webhook_deliveries.exchange_sealed IS
    'The headers sent and answered, with the webhook''s secrets left out, and why there is no answer.';

CREATE TABLE webhook_failure_counts (
    account_id uuid NOT NULL,
    webhook_id uuid NOT NULL,
    failures integer NOT NULL CHECK (failures > 0),
    PRIMARY KEY (account_id, webhook_id),
    FOREIGN KEY (account_id, webhook_id) REFERENCES webhooks (account_id, id) ON DELETE CASCADE
);

COMMENT ON COLUMN webhook_failure_counts.failures IS
    'Deliveries that failed since the last one that did not; no row when there are none.';

-- How far each receiver of the audit trail has come.
CREATE TABLE audit_ship_cursors (
    account_id uuid NOT NULL,
    receiver_id uuid NOT NULL,
    kind text NOT NULL CHECK (kind IN ('webhook', 'destination')),
    position bigint NOT NULL,
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    retry_at timestamptz,
    held boolean NOT NULL DEFAULT false,
    PRIMARY KEY (account_id, receiver_id)
);

COMMENT ON COLUMN audit_ship_cursors.held IS
    'Whether the receiver is paused: nothing is sent, and position stays for when it is resumed.';
COMMENT ON COLUMN audit_ship_cursors.position IS
    'The position of the last entry or run state change that was sent or given up.';
COMMENT ON COLUMN audit_ship_cursors.attempts IS
    'Failed attempts at what follows position, which is next tried at retry_at.';

-- OpenTelemetry collectors that get an account's audit trail.
CREATE TABLE audit_trail_destinations (
    account_id uuid NOT NULL,
    id uuid NOT NULL,
    endpoint text NOT NULL CHECK (endpoint <> ''),
    header_names text[] NOT NULL DEFAULT '{}',
    headers_sealed bytea,
    batch_size integer NOT NULL CHECK (batch_size BETWEEN 1 AND 1000),
    pause_reason text CHECK (pause_reason IN ('REQUESTED', 'SETTINGS_REJECTED', 'DELIVERY_FAILING')),
    pause_error_status integer,
    pause_error_message text,
    pause_error_at timestamptz,
    rejections integer NOT NULL DEFAULT 0 CHECK (rejections >= 0),
    created_at timestamptz NOT NULL,
    state_changed_at timestamptz NOT NULL,
    last_delivered_at timestamptz,
    version bigint NOT NULL DEFAULT 1,
    PRIMARY KEY (account_id, id),
    CHECK ((cardinality(header_names) = 0) = (headers_sealed IS NULL)),
    CHECK (pause_error_message IS NULL OR pause_reason <> 'REQUESTED'),
    CHECK ((pause_error_message IS NULL) = (pause_error_at IS NULL))
);

COMMENT ON COLUMN audit_trail_destinations.pause_reason IS
    'Why nothing is sent; null for an active destination.';
COMMENT ON COLUMN audit_trail_destinations.headers_sealed IS
    'A JSON object of the values of header_names.';
COMMENT ON COLUMN audit_trail_destinations.rejections IS
    'Answers of 400, 401 or 403 in a row.';

CREATE TABLE audit_run_state_changes (
    account_id uuid NOT NULL,
    id uuid NOT NULL,
    payload jsonb NOT NULL,
    created_at timestamptz NOT NULL,
    position bigint,
    PRIMARY KEY (account_id, id)
);

CREATE INDEX audit_run_state_changes_unplaced ON audit_run_state_changes (account_id) WHERE position IS NULL;
CREATE INDEX audit_run_state_changes_position ON audit_run_state_changes (account_id, position) WHERE position IS NOT NULL;
CREATE INDEX audit_run_state_changes_created_at ON audit_run_state_changes (created_at);

COMMENT ON TABLE audit_run_state_changes IS
    'What an audit webhook that includes runs is still to be sent, by the ID of the event. It is no part of the audit trail, whose search never shows it.';
COMMENT ON COLUMN audit_run_state_changes.position IS
    'As audit_trail_entries.position, from the same sequence.';

CREATE TABLE slack_app_config (
    account_id uuid PRIMARY KEY,
    id uuid NOT NULL UNIQUE,
    client_id text CHECK (client_id <> ''),
    client_secret_sealed bytea,
    signing_secret_sealed bytea,
    CHECK (num_nonnulls(client_id, client_secret_sealed, signing_secret_sealed) IN (0, 3))
);

COMMENT ON COLUMN slack_app_config.id IS
    'Names the app in the address Slack sends requests to. It outlives the credentials, because an app is made from an address before it has any.';

CREATE TABLE slack_oauth_states (
    state_hash bytea PRIMARY KEY,
    account_id uuid NOT NULL,
    actor_id uuid NOT NULL,
    app_id text NOT NULL,
    environment text NOT NULL CHECK (environment IN ('COMMERCIAL', 'GOVSLACK')),
    expires_at timestamptz NOT NULL
);

CREATE INDEX slack_oauth_states_expires_at ON slack_oauth_states (expires_at);
CREATE INDEX slack_oauth_states_account ON slack_oauth_states (account_id);

COMMENT ON TABLE slack_oauth_states IS
    'Attempts to connect a workspace, by the SHA-256 of the state Slack sends back. Finishing one deletes it.';

CREATE TABLE slack_integrations (
    account_id uuid PRIMARY KEY,
    app_id text NOT NULL,
    environment text NOT NULL CHECK (environment IN ('COMMERCIAL', 'GOVSLACK')),
    team_id text NOT NULL CHECK (team_id <> ''),
    team_name text NOT NULL,
    bot_token_sealed bytea NOT NULL,
    connected_at timestamptz NOT NULL,
    CONSTRAINT slack_integrations_workspace UNIQUE (app_id, team_id)
);

COMMENT ON COLUMN slack_integrations.app_id IS
    'The app''s name in its inbound address: default, default-gov, or slack_app_config.id. With the workspace it names one account, so that a request of an app that several accounts share acts in one of them only.';

CREATE TABLE slack_messages (
    account_id uuid NOT NULL,
    team_id text NOT NULL,
    channel_id text NOT NULL,
    subject text NOT NULL CHECK (subject <> ''),
    run_id uuid,
    ts text CHECK (ts <> ''),
    last_state_version bigint NOT NULL DEFAULT 0,
    show_changes boolean NOT NULL DEFAULT false,
    mention_users text[] NOT NULL DEFAULT '{}',
    mention_groups text[] NOT NULL DEFAULT '{}',
    updated_at timestamptz NOT NULL,
    PRIMARY KEY (account_id, team_id, channel_id, subject)
);

CREATE INDEX slack_messages_run ON slack_messages (account_id, run_id) WHERE run_id IS NOT NULL;
CREATE INDEX slack_messages_updated_at ON slack_messages (updated_at);

COMMENT ON COLUMN slack_messages.team_id IS
    'The workspace the message is in, so that an account that connects another one starts anew there.';
COMMENT ON COLUMN slack_messages.subject IS
    'run: and the run''s ID, or thread: and the SHA-256 of a policy''s thread key.';
COMMENT ON COLUMN slack_messages.run_id IS
    'The run the message shows, null for the first message of a thread; a deleted run keeps its message.';
COMMENT ON COLUMN slack_messages.ts IS
    'Slack''s ID of the message, null until it is posted.';

CREATE TABLE stack_slack_subscriptions (
    account_id uuid NOT NULL,
    team_id text NOT NULL,
    channel_id text NOT NULL,
    channel_name text NOT NULL,
    stack_id uuid,
    module_id uuid,
    created_at timestamptz NOT NULL,
    CHECK (num_nonnulls(stack_id, module_id) = 1)
);

CREATE UNIQUE INDEX stack_slack_subscriptions_stack ON stack_slack_subscriptions (account_id, stack_id, team_id, channel_id) WHERE stack_id IS NOT NULL;
CREATE UNIQUE INDEX stack_slack_subscriptions_module ON stack_slack_subscriptions (account_id, module_id, team_id, channel_id) WHERE module_id IS NOT NULL;

COMMENT ON COLUMN stack_slack_subscriptions.team_id IS
    'The workspace the channel is in: a subscription counts only while the account is connected to it.';

CREATE TABLE slack_requests (
    account_id uuid NOT NULL,
    digest text NOT NULL CHECK (digest <> ''),
    request_sealed bytea NOT NULL,
    done boolean NOT NULL DEFAULT false,
    answer text NOT NULL DEFAULT '',
    answer_public boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL,
    PRIMARY KEY (account_id, digest)
);

CREATE INDEX slack_requests_created_at ON slack_requests (created_at);

COMMENT ON TABLE slack_requests IS
    'Commands and buttons Slack sent, each once however often it was sent.';
COMMENT ON COLUMN slack_requests.digest IS
    'SHA-256 of the request''s body, which names each command and press.';
COMMENT ON COLUMN slack_requests.request_sealed IS
    'What was asked, by whom, and the address that takes the answer, which anybody who knows it can write to.';

CREATE TABLE teams_app_config (
    account_id uuid PRIMARY KEY,
    id uuid NOT NULL UNIQUE,
    tenant_id text CHECK (tenant_id <> ''),
    app_id text CHECK (app_id <> ''),
    client_secret_sealed bytea,
    cloud text CHECK (cloud IN ('COMMERCIAL', 'GCC')),
    CHECK (num_nonnulls(tenant_id, app_id, client_secret_sealed, cloud) IN (0, 4))
);

COMMENT ON COLUMN teams_app_config.id IS
    'Names the bot in the address Teams sends requests to. It outlives the credentials, because a bot is registered with an address before they are entered here.';
COMMENT ON COLUMN teams_app_config.app_id IS
    'Microsoft''s ID of the bot, which the token of each request is for.';

CREATE TABLE teams_connect_codes (
    code_hash bytea PRIMARY KEY,
    account_id uuid NOT NULL,
    expires_at timestamptz NOT NULL
);

CREATE INDEX teams_connect_codes_expires_at ON teams_connect_codes (expires_at);
CREATE INDEX teams_connect_codes_account ON teams_connect_codes (account_id);

COMMENT ON TABLE teams_connect_codes IS
    'Codes that connect a team of the installation''s bot to an account, by their SHA-256. Using one deletes it.';

CREATE TABLE teams_integrations (
    account_id uuid NOT NULL,
    team_id text NOT NULL CHECK (team_id <> ''),
    app_id text NOT NULL,
    name text NOT NULL,
    renamed_at timestamptz NOT NULL,
    service_url text NOT NULL CHECK (service_url <> ''),
    connected_at timestamptz NOT NULL,
    PRIMARY KEY (account_id, team_id),
    CONSTRAINT teams_integrations_team UNIQUE (app_id, team_id)
);

COMMENT ON COLUMN teams_integrations.app_id IS
    'The bot''s name in its inbound address: default, or teams_app_config.id. With the team it names one account, so that a request of a bot that several accounts share acts in one of them only.';
COMMENT ON COLUMN teams_integrations.service_url IS
    'Where the team''s bot API is. The bot''s token goes there, so only an address that a token of Microsoft''s named is stored.';

CREATE TABLE teams_channels (
    account_id uuid NOT NULL,
    team_id text NOT NULL,
    channel_id text NOT NULL CHECK (channel_id <> ''),
    name text NOT NULL,
    changed_at timestamptz NOT NULL,
    PRIMARY KEY (account_id, channel_id, team_id),
    FOREIGN KEY (account_id, team_id) REFERENCES teams_integrations (account_id, team_id) ON DELETE CASCADE
);

CREATE INDEX teams_channels_team ON teams_channels (account_id, team_id);

COMMENT ON COLUMN teams_channels.changed_at IS
    'When Microsoft says the name last changed, so that events that arrive out of order leave the last one.';

CREATE TABLE teams_messages (
    account_id uuid NOT NULL,
    channel_id text NOT NULL,
    subject text NOT NULL CHECK (subject <> ''),
    run_id uuid,
    message_id text CHECK (message_id <> ''),
    last_state_version bigint NOT NULL DEFAULT 0,
    show_changes boolean NOT NULL DEFAULT false,
    mention_users text[] NOT NULL DEFAULT '{}',
    updated_at timestamptz NOT NULL,
    PRIMARY KEY (account_id, channel_id, subject)
);

CREATE INDEX teams_messages_run ON teams_messages (account_id, run_id) WHERE run_id IS NOT NULL;
CREATE INDEX teams_messages_updated_at ON teams_messages (updated_at);

COMMENT ON COLUMN teams_messages.subject IS
    'run: and the run''s ID, or thread: and the SHA-256 of a policy''s thread key.';
COMMENT ON COLUMN teams_messages.run_id IS
    'The run the message shows, null for the first message of a thread; a deleted run keeps its message.';
COMMENT ON COLUMN teams_messages.message_id IS
    'Teams'' ID of the message, null until it is posted.';

CREATE TABLE teams_requests (
    account_id uuid NOT NULL,
    digest text NOT NULL CHECK (digest <> ''),
    request_sealed bytea NOT NULL,
    done boolean NOT NULL DEFAULT false,
    answer text NOT NULL DEFAULT '',
    answer_public boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL,
    PRIMARY KEY (account_id, digest)
);

CREATE INDEX teams_requests_created_at ON teams_requests (created_at);

COMMENT ON TABLE teams_requests IS
    'Commands and buttons Teams sent, each once however often it was sent.';
COMMENT ON COLUMN teams_requests.digest IS
    'SHA-256 of what names the command or press in Teams.';
COMMENT ON COLUMN teams_requests.request_sealed IS
    'What was asked, by whom, and where it is answered.';

CREATE TABLE stack_teams_subscriptions (
    account_id uuid NOT NULL,
    channel_id text NOT NULL,
    stack_id uuid,
    module_id uuid,
    created_at timestamptz NOT NULL,
    CHECK (num_nonnulls(stack_id, module_id) = 1)
);

CREATE UNIQUE INDEX stack_teams_subscriptions_stack ON stack_teams_subscriptions (account_id, stack_id, channel_id) WHERE stack_id IS NOT NULL;
CREATE UNIQUE INDEX stack_teams_subscriptions_module ON stack_teams_subscriptions (account_id, module_id, channel_id) WHERE module_id IS NOT NULL;

COMMENT ON COLUMN stack_teams_subscriptions.channel_id IS
    'Counts only while a team connected to the account has the channel, which names it.';
