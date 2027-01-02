-- VCS: each account's integrations with its version control providers.
-- ref: decisions 0004, 0007, 0012 and 0013

-- A stack names an integration by its ULID. slug comes from the name,
-- which never changes, and is unique per provider. space_id has no foreign
-- key because spaces belong to the access domain: an integration holds
-- its space while it is written, and deleting a space asks whether an
-- integration lives in it, which vcs_integrations_space answers. The top
-- space's ID is the account's, so the CHECK keeps a default in the top
-- space, and vcs_integrations_default allows one default per provider.
-- settings are the provider's port.Settings as JSON. credentials_sealed,
-- webhook_secret_sealed and previous_webhook_secret_sealed are sealed to
-- the row's account_id and id, so a value copied to another row fails to
-- open; the previous secret still verifies deliveries until
-- previous_secret_valid_until.
CREATE TABLE vcs_integrations (
    account_id                     uuid        NOT NULL,
    id                             uuid        NOT NULL,
    provider                       text        NOT NULL,
    slug                           text        NOT NULL,
    name                           text        NOT NULL,
    space_id                       uuid        NOT NULL,
    description                    text        NOT NULL DEFAULT '',
    labels                         text[]      NOT NULL DEFAULT '{}',
    is_default                     boolean     NOT NULL DEFAULT false,
    vcs_checks                     text        NOT NULL DEFAULT 'INDIVIDUAL',
    individual_failures_only       boolean     NOT NULL DEFAULT false,
    individual_skip_unchanged      boolean     NOT NULL DEFAULT false,
    use_git_checkout               boolean     NOT NULL DEFAULT false,
    settings                       jsonb       NOT NULL DEFAULT '{}',
    credentials_sealed             bytea,
    webhook_secret_sealed          bytea,
    previous_webhook_secret_sealed bytea,
    previous_secret_valid_until    timestamptz,
    created_at                     timestamptz NOT NULL DEFAULT now(),
    updated_at                     timestamptz NOT NULL DEFAULT now(),
    version                        bigint      NOT NULL DEFAULT 1,
    PRIMARY KEY (account_id, id),
    UNIQUE (id),
    UNIQUE (account_id, provider, slug),
    CONSTRAINT vcs_integrations_default_top CHECK (NOT is_default OR space_id = account_id)
);

CREATE UNIQUE INDEX vcs_integrations_default ON vcs_integrations (account_id, provider)
    WHERE is_default;

CREATE INDEX vcs_integrations_space ON vcs_integrations (account_id, space_id);

-- A GitHub App manifest form an account has opened and not yet completed.
-- id is the form's state, which the App's host hands back with its code;
-- reading the row deletes it, so a state completes once. api_host and
-- user_facing_host are the host the form creates the App on, which the
-- completion converts the code through.
CREATE TABLE vcs_manifests (
    account_id       uuid        NOT NULL,
    id               uuid        NOT NULL,
    api_host         text        NOT NULL,
    user_facing_host text        NOT NULL,
    expires_at       timestamptz NOT NULL,
    PRIMARY KEY (account_id, id)
);

-- Verified deliveries and their jobs commit together. Provider is retained so
-- processing can finish after integration deletion; intake holds the live
-- integration in its insert transaction. Large bodies use unique inbox keys,
-- committed with the row, so a racing duplicate cannot remove the winner.
CREATE TABLE vcs_deliveries (
    account_id uuid NOT NULL,
    id uuid NOT NULL,
    integration_id uuid NOT NULL,
    provider text NOT NULL,
    delivery_id text NOT NULL,
    event text NOT NULL,
    received_at timestamptz NOT NULL,
    headers jsonb NOT NULL,
    signature bytea NOT NULL,
    body bytea,
    body_key text,
    repository text NOT NULL,
    state text NOT NULL CHECK (state IN ('received','dispatched','failed','expired')),
    deadline timestamptz NOT NULL,
    replays bigint NOT NULL DEFAULT 0 CHECK (replays >= 0),
    runs_created integer NOT NULL DEFAULT 0 CHECK (runs_created >= 0),
    last_error text NOT NULL DEFAULT '',
    PRIMARY KEY (account_id,id),
    UNIQUE (integration_id,delivery_id),
    CHECK ((body IS NULL) <> (body_key IS NULL)),
    CHECK (body IS NULL OR octet_length(body) <= 262144)
);

CREATE INDEX vcs_deliveries_retention ON vcs_deliveries (received_at,id);
CREATE INDEX vcs_deliveries_received ON vcs_deliveries (id)
    WHERE state='received' OR (state='dispatched' AND last_error='');
CREATE INDEX vcs_deliveries_integration ON vcs_deliveries
    (account_id,integration_id,received_at DESC,id DESC);

-- Requests retain stable repository identity and a path projection so stack
-- reads need no provider call. Head membership is independent of run lifetime.
CREATE TABLE pull_requests (
    account_id uuid NOT NULL,
    id uuid NOT NULL,
    integration_id uuid NOT NULL,
    repository_id text NOT NULL,
    namespace text NOT NULL,
    repository text NOT NULL,
    provider_id text NOT NULL,
    base_branch text NOT NULL,
    head_branch text NOT NULL,
    head_sha text NOT NULL,
    author_login text NOT NULL,
    title text NOT NULL,
    url text NOT NULL,
    head_branch_url text NOT NULL,
    draft boolean NOT NULL,
    state text NOT NULL CHECK (state IN ('open','closed','merged')),
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    PRIMARY KEY (account_id,id),
    UNIQUE (integration_id,repository_id,provider_id),
    FOREIGN KEY (account_id,integration_id) REFERENCES vcs_integrations(account_id,id) ON DELETE CASCADE
);
CREATE INDEX pull_requests_integration ON pull_requests (account_id,integration_id);
CREATE INDEX pull_requests_commit_head ON pull_requests (account_id,integration_id,namespace,repository,head_sha);
CREATE INDEX pull_requests_stack_read ON pull_requests
    (account_id,integration_id,namespace,repository,base_branch,updated_at DESC,id DESC) WHERE state='open';
CREATE INDEX pull_requests_retention ON pull_requests (updated_at,id) WHERE state IN ('closed','merged');

CREATE TABLE pull_request_heads (
    account_id uuid NOT NULL,
    request_id uuid NOT NULL,
    sha text NOT NULL,
    became_head_at timestamptz NOT NULL,
    PRIMARY KEY (account_id,request_id,sha),
    FOREIGN KEY (account_id,request_id) REFERENCES pull_requests(account_id,id) ON DELETE CASCADE
);

-- An absent row means no account cap; the operator ceiling still applies.
CREATE TABLE vcs_account_settings (
    account_id uuid PRIMARY KEY,
    event_runs_limit integer NOT NULL CHECK (event_runs_limit >= 1)
);

-- Full diffs are shared by small per-stack job references and expire with their
-- delivery. Event order preserves every ref of a multi-ref provider delivery.
CREATE TABLE vcs_prepared_events (
    account_id uuid NOT NULL,
    delivery_id uuid NOT NULL,
    event_no integer NOT NULL CHECK(event_no >= 0),
    event jsonb NOT NULL,
    PRIMARY KEY(account_id,delivery_id,event_no),
    FOREIGN KEY(account_id,delivery_id) REFERENCES vcs_deliveries(account_id,id) ON DELETE CASCADE
);

-- A successful button intent survives replay, which clears prepared facts and
-- the cap counter. stack_id is historical identity, not a live held Stack or
-- Run reference. Delivery/account retention owns these markers' lifetime.
CREATE TABLE vcs_check_action_effects (
 account_id uuid NOT NULL,
 delivery_id uuid NOT NULL,
 stack_id uuid NOT NULL,
 PRIMARY KEY(account_id,delivery_id,stack_id),
 FOREIGN KEY(account_id,delivery_id) REFERENCES vcs_deliveries(account_id,id) ON DELETE CASCADE
);

-- A stack owns these rows through its deletion guard, not a cross-domain FK.
-- Tags and path ignores for one commit remain independent observations.
CREATE TABLE vcs_ignored_triggers (
    account_id uuid NOT NULL,
    id uuid NOT NULL,
    stack_id uuid NOT NULL,
    commit_hash text NOT NULL,
    commit jsonb NOT NULL,
    reason text NOT NULL CHECK(reason IN ('NO_AFFECTED_FILES_IN_PROJECT_ROOT','TAGS_IGNORED_BY_DEFAULT','RUN_LIMIT_REACHED',
                                  'DISABLED_BY_LABEL','CUSTOM_POLICY','CUSTOM_POLICY_NO_TRIGGER')),
    -- The policies that decided it, as [{"id","name"}] at the time of the
    -- evaluation: a later rename or delete leaves the history readable. A
    -- default rule's row names none.
    policies jsonb NOT NULL DEFAULT '[]' CHECK(jsonb_typeof(policies) = 'array'),
    created_at timestamptz NOT NULL,
    PRIMARY KEY(account_id,id),
    UNIQUE(account_id,stack_id,commit_hash,reason)
);
CREATE INDEX vcs_ignored_triggers_stack ON vcs_ignored_triggers(account_id,stack_id,created_at DESC,id);
CREATE INDEX vcs_ignored_triggers_retention ON vcs_ignored_triggers(created_at,id);
-- Check bindings retain credential-free source identity. Integration deletion
-- removes their requests; stack deletion calls the VCS guard.
-- A run ID is historical identity, not a cross-domain foreign key. Cap bindings
-- have no run, and keep the failed stack/commit/type diagnosis instead.
CREATE TABLE vcs_check_bindings (
    account_id uuid NOT NULL,
    binding_key text NOT NULL,
    run_id uuid,
    stack_id uuid NOT NULL,
    integration_id uuid NOT NULL,
    namespace text NOT NULL,
    repository text NOT NULL,
    commit_hash text NOT NULL,
    run_type text NOT NULL,
    is_cap boolean NOT NULL DEFAULT false,
    is_policy boolean NOT NULL DEFAULT false,
    binding jsonb NOT NULL,
    PRIMARY KEY (account_id,binding_key),
    FOREIGN KEY (account_id,integration_id) REFERENCES vcs_integrations(account_id,id) ON DELETE CASCADE
);
CREATE INDEX vcs_check_bindings_integration ON vcs_check_bindings(account_id,integration_id);
CREATE INDEX vcs_check_bindings_stack ON vcs_check_bindings(account_id,stack_id);
CREATE INDEX vcs_check_bindings_no_run ON vcs_check_bindings(account_id,integration_id,namespace,repository,commit_hash,run_type) WHERE is_cap OR is_policy;
CREATE INDEX vcs_check_bindings_no_run_native ON vcs_check_bindings(account_id,integration_id,(binding->>'repositoryId'),commit_hash,run_type) WHERE is_cap OR is_policy;

-- The newest requested sequence prevents a late outbox event from replacing a
-- newer Coalesce payload before the worker reads it.
CREATE TABLE vcs_check_requests (
    account_id uuid NOT NULL,
    binding_key text NOT NULL,
    check_name text NOT NULL,
    is_aggregate boolean NOT NULL,
    sequence bigint NOT NULL,
    PRIMARY KEY (account_id,binding_key,check_name,is_aggregate),
    FOREIGN KEY (account_id,binding_key) REFERENCES vcs_check_bindings(account_id,binding_key) ON DELETE CASCADE
);

-- A resource is one GitHub run's individual check, or a shared native named
-- status/aggregate. The owner row is locked across bounded external effects.
-- binding_key and owner_id are historical cursor identities, retained after
-- a binding/stack disappears so an older run cannot reclaim its native status.
-- Account purge removes these credential-free cursors.
CREATE TABLE vcs_check_resources (
    account_id uuid NOT NULL,
    resource_key text NOT NULL,
    binding_key text NOT NULL,
    native_id text NOT NULL DEFAULT '',
    digest text NOT NULL DEFAULT '',
    owner_id uuid,
    owner_epoch timestamptz,
    sequence bigint NOT NULL DEFAULT 0,
    is_aggregate boolean NOT NULL DEFAULT false,
    PRIMARY KEY (account_id,resource_key)
);
CREATE INDEX vcs_check_resources_binding ON vcs_check_resources(account_id,binding_key);

-- Native comment identities survive lost HTTP responses and queue completion.
-- Historical stack/run IDs are routing facts, not cross-domain foreign keys;
-- no credentials or worker configuration enters a binding. Policy bodies live
-- here so provider-sized comments do not enter the queue's small JSON payload.
CREATE TABLE vcs_pr_comments (
    account_id uuid NOT NULL,
    id uuid NOT NULL,
    integration_id uuid NOT NULL,
    repository_id text NOT NULL,
    pull_request text NOT NULL,
    request_id uuid NOT NULL,
    dedup_key text NOT NULL,
    stack_id uuid,
    run_id uuid,
    run_created_at timestamptz,
    binding jsonb NOT NULL,
    reference jsonb NOT NULL DEFAULT '{}',
    revision bigint NOT NULL DEFAULT 1 CHECK(revision>0),
    reported_revision bigint NOT NULL DEFAULT 0 CHECK(reported_revision>=0 AND reported_revision<=revision),
    minimized boolean NOT NULL DEFAULT false,
    PRIMARY KEY(account_id,id),
    UNIQUE(account_id,integration_id,repository_id,pull_request,dedup_key),
    CHECK((run_id IS NULL AND stack_id IS NULL AND run_created_at IS NULL) OR
          (run_id IS NOT NULL AND stack_id IS NOT NULL AND run_created_at IS NOT NULL))
);
CREATE INDEX vcs_pr_comments_stack ON vcs_pr_comments
    (account_id,integration_id,repository_id,pull_request,stack_id,run_created_at DESC,run_id DESC)
    WHERE stack_id IS NOT NULL;
-- Native repository identity survives provider path changes. Paths remain
-- exclusive until an unambiguous event moves the previous occupant. All rows
-- are owned by the integration and disappear with its deletion/account purge.
CREATE TABLE vcs_repository_map (
    account_id uuid NOT NULL,
    integration_id uuid NOT NULL,
    repository_id text NOT NULL,
    namespace text NOT NULL,
    name text NOT NULL,
    owner_id text NOT NULL DEFAULT '',
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (account_id,integration_id,repository_id),
    UNIQUE (account_id,integration_id,namespace,name),
    FOREIGN KEY (account_id,integration_id) REFERENCES vcs_integrations(account_id,id) ON DELETE CASCADE
);
CREATE INDEX vcs_repository_owner ON vcs_repository_map(account_id,integration_id,owner_id);

CREATE TABLE vcs_installations (
    account_id uuid NOT NULL,
    integration_id uuid NOT NULL,
    installation_id text NOT NULL,
    owner_id text NOT NULL,
    owner_login text NOT NULL,
    state text NOT NULL CHECK(state IN ('active','suspended','deleted')),
    is_current boolean NOT NULL DEFAULT true,
    is_superseded boolean NOT NULL DEFAULT false,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY(account_id,integration_id,installation_id),
    FOREIGN KEY(account_id,integration_id) REFERENCES vcs_integrations(account_id,id) ON DELETE CASCADE
);

CREATE UNIQUE INDEX vcs_installation_current_owner ON vcs_installations(account_id,integration_id,owner_id) WHERE is_current;

-- Membership remains after removal drops the current map row, so stack.changed
-- cannot accidentally restore a repository the App no longer reaches.
CREATE TABLE vcs_installation_repositories (
    account_id uuid NOT NULL,
    integration_id uuid NOT NULL,
    installation_id text NOT NULL,
    repository_id text NOT NULL,
    namespace text NOT NULL,
    name text NOT NULL,
    present boolean NOT NULL,
    observed_at timestamptz NOT NULL,
    coordinates_at timestamptz NOT NULL,
    PRIMARY KEY(account_id,integration_id,repository_id),
    FOREIGN KEY(account_id,integration_id,installation_id)
        REFERENCES vcs_installations(account_id,integration_id,installation_id) ON DELETE CASCADE
);
CREATE INDEX vcs_installation_repository_path ON vcs_installation_repositories(account_id,integration_id,namespace,name);
CREATE INDEX vcs_installation_repository_installation ON vcs_installation_repositories(account_id,integration_id,installation_id);

-- The tags of the repositories an account's stacks and modules read through
-- an integration, newest first and bounded by the writer, so that a page of
-- stacks reads them without a provider call. listed_at is NULL until the
-- provider first lists them, and due_at is when a sweep next asks for the
-- listing again. revision rises with every change a webhook makes: a listing
-- that began before one of them is not stored over it. Rows disappear with
-- their integration.
CREATE TABLE vcs_repository_tags (
    account_id uuid NOT NULL,
    integration_id uuid NOT NULL,
    namespace text NOT NULL,
    name text NOT NULL,
    tags text[] NOT NULL DEFAULT '{}',
    revision bigint NOT NULL DEFAULT 0,
    listed_at timestamptz,
    due_at timestamptz NOT NULL,
    PRIMARY KEY (account_id,integration_id,namespace,name),
    FOREIGN KEY (account_id,integration_id) REFERENCES vcs_integrations(account_id,id) ON DELETE CASCADE
);
