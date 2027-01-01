-- Runs: each account's runs, the state transitions of each, the comments
-- Runs: each account's runs, the state transitions of each, the comments
-- on each, the runs each waits for, the external dependencies each
-- carries, the run that holds each stack's run lock, each stack's tracked
-- run, the outputs of its last applied run, the drift its last drift
-- detection run found, and the log chunks and other objects each run's
-- worker uploaded.
-- ref: decisions 0004, 0005 and 0008; report 08

-- stack_id has no foreign key because stacks belong to the stacks domain:
-- a run holds its stack while it is written, and deleting the stack
-- deletes its runs through the domain's StackGuard. A run belongs to a
-- stack or to a module, so exactly one of stack_id and module_id is set:
-- module_id has no foreign key either, as modules belong to the registry,
-- which deletes a module's runs through ModuleRuns; module is the module
-- as the request that created the run carried it, since the runs domain
-- cannot read the registry, and config_elements_sealed the environment
-- variables and mounted files it gave the run, sealed by the keyring as
-- they may hold secrets. A module's runs are TESTING runs and TASK runs.
-- title is the title a module's run was created with, empty when the run
-- is titled by its commit's message, as a stack's run always is.
-- state_version counts the run's transitions, and a transition that read
-- another fails, so two never both move a run; commit is the commit the run works on, as the
-- API's Commit, with the branch the run was created for; triggered_by is
-- the login or the trigger that created it; priority is low, normal or
-- high; runtime_config is the trigger's typed runtime configuration, with
-- variable values redacted and supplied through env_overrides_sealed,
-- which overrides the stack's, and force_apply_mode SINGLE or CASCADE when
-- it applies with no changes. resolved_config is the immutable envelope of its public
-- runtime configuration and private execution settings, written at its first
-- successful specification transaction, with its token, key and sealed
-- answer. The earlier claim is separate. It holds only variable keys, no values,
-- mounted files, identity or credentials; NULL until that handover succeeds.
-- local_workspace is the key, in the uploads
-- store, of the local workspace a run proposed from one previews instead
-- of a commit of the repository, NULL for a run on a commit. delta
-- is its plan's delta, {add, change, delete, import, move, forget,
-- resources, outputs}, which the plan decision read, absent until the run
-- planned.
-- priority_tier is kernel.RunTier of priority, type and drift_detection,
-- 1 first, the order a pool's workers claim waiting runs in.
-- worker_pool_id is the stack's private pool when the run was created,
-- NULL for the public pool, and worker_id the worker that last claimed it.
-- preparing_deadline is the deadline that claim issued, the claim's state
-- change plus the pool's preparing timeout at the time, rounded down to
-- the second; the reap fails a run still preparing after it, whatever the
-- pool's timeout is now.
-- Neither has a foreign key, because pools and workers belong to the
-- workers domain, and neither is a held key: a run keeps the pool it
-- waited in and the worker that ran it after either is gone.
-- artifact_key_sealed is the run's 256-bit artifact key, sealed by the
-- keyring, made the first time the run's specification is handed over;
-- the runner seals the run's artifacts with it.
-- env_overrides_sealed holds a proposed run's environment variable overrides
-- or a trigger's or repository file's runtime variables: a JSON array of {name, value},
-- sealed by the keyring as they may hold secrets. A plain trigger alone may
-- reuse an equal active run; custom configuration always creates another.
-- command and skip_initialization are a task's: the command it performs,
-- and whether it performs it without initializing the tool first. A TASK
-- run alone has a command.
-- replan_targets are the resource addresses the last runTargetedReplan of
-- a tracked run named, which the specification of the run claimed from
-- REPLAN_REQUESTED carries; NULL until one did. kernel.MaxTargets bounds
-- their number.
-- stop_* and kill_* are a caller's request to stop or to kill the run:
-- when it was made, the login that made it and its note, which the
-- transition the signal ends the run with records, and when a poll
-- delivered it to the run's worker, NULL until one did. A poll delivers
-- each once, as a second SIGINT makes the tool exit mid-operation.
-- logs_deleted_at is when a caller deleted the run's logs ahead of their
-- retention, NULL until one did.
-- workflow_id is the ID of the first run of the dependency chain an
-- upstream run created the run in, NULL for a run that starts its own
-- chain, whose workflow is its own ID; it has no foreign key, as the first
-- run may go with its stack while the chain's other runs stay. outputs_changed names the stack outputs the run's apply
-- created, changed or removed, which decide whether its dependants run;
-- NULL until the run wrote outputs. input_digests holds, by input name,
-- the SHA-256 of each upstream output reference's value the run's last
-- handover gave it, which decides whether a reference expression's result
-- changed when the stack's next upstream run ends; a sensitive value has
-- none, and the column is NULL until a handover gave the run one.
-- failed_in is the state a test run's first failed phase was in, NULL
-- while no phase failed; it tells the module's owner how the run ended.
-- destroy_skipped is set on a test run whose environment sets
-- INFRAWEAVE_SKIP_DESTROYING: it passes through DESTROYING, which destroys
-- nothing, and finishes.
-- expect_failure is whether a test run's test case is negative, expected
-- to fail; NULL for a run that is no test case.
CREATE TABLE runs (
    account_id       uuid        NOT NULL,
    id               uuid        NOT NULL,
    stack_id         uuid,
    module_id        uuid,
    module           jsonb,
    config_elements_sealed bytea,
    title            text        NOT NULL DEFAULT '',
    type             text        NOT NULL,
    state            text        NOT NULL,
    state_version    bigint      NOT NULL DEFAULT 1,
    state_changed_at timestamptz NOT NULL DEFAULT now(),
    commit           jsonb       NOT NULL,
    -- The hashes of every commit a push bundled into the run, its own
    -- included, oldest first. NULL on a run no push of several commits
    -- started, which bundles its own commit alone.
    commits          text[],
    triggered_by     text        NOT NULL,
    priority         text        NOT NULL DEFAULT 'normal',
    drift_detection  boolean     NOT NULL DEFAULT false,
    runtime_config   jsonb,
    resolved_config  jsonb,
    force_apply_mode text,
    local_workspace  text,
    delta            jsonb,
    priority_tier    smallint    NOT NULL DEFAULT 3,
    worker_pool_id   uuid,
    organization_id  uuid,
    public_worker_pool_id uuid,
    CHECK (worker_pool_id IS NULL OR public_worker_pool_id IS NULL),
    worker_id        uuid,
    preparing_deadline timestamptz,
    artifact_key_sealed bytea,
    env_overrides_sealed bytea,
    command          text,
    skip_initialization boolean NOT NULL DEFAULT false,
    replan_targets   text[],
    stop_requested_at timestamptz,
    stop_requested_by text,
    stop_note        text,
    stop_delivered_at timestamptz,
    kill_requested_at timestamptz,
    kill_requested_by text,
    kill_note        text,
    kill_delivered_at timestamptz,
    logs_deleted_at  timestamptz,
    workflow_id      uuid,
    outputs_changed  text[],
    input_digests    jsonb,
    failed_in        text,
    destroy_skipped  boolean     NOT NULL DEFAULT false,
    -- Whether a stack's deletion with its resources created the DESTROY
    -- run, whose finish deletes the stack. It is false on a run the deletion
    -- found unended and took as its own, which the stack's deleting mark
    -- tells.
    deletes_stack    boolean     NOT NULL DEFAULT false,
    expect_failure   boolean,
    -- The W3C trace context of the request or job that created the run, which
    -- its first execution on a worker continues.
    traceparent      text,
    tracestate       text,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, id),
    CHECK (priority IN ('low', 'normal', 'high')),
    CHECK (priority_tier BETWEEN 1 AND 7),
    CHECK (force_apply_mode IN ('SINGLE', 'CASCADE')),
    CHECK (commits IS NULL OR commits @> ARRAY[commit->>'hash']),
    CHECK (NOT deletes_stack OR type = 'DESTROY'),
    CHECK ((type = 'TASK') = (command IS NOT NULL)),
    CHECK (replan_targets IS NULL
        OR type = 'TRACKED' AND cardinality(replan_targets) BETWEEN 1 AND 100),
    CHECK (kill_requested_at IS NULL OR stop_requested_at IS NOT NULL),
    CHECK ((stack_id IS NULL) <> (module_id IS NULL)),
    CHECK ((module_id IS NULL) = (module IS NULL)),
    CHECK (module_id IS NULL OR type IN ('TESTING', 'TASK', 'PARSE'))
);

-- A stack's run lists read its runs of some types newest first, and its
-- runs in a time range by creation; a run search filters an account's runs
-- by state.
CREATE INDEX runs_stack ON runs (account_id, stack_id, type, id DESC);
-- Commit membership reads all types, states and triggers. Putting the hash
-- before type also serves event deduplication's full equality check under the
-- stack creation lock; an ended run suppresses another event of its type/commit.
CREATE INDEX runs_commit ON runs (account_id, stack_id, (commit->>'hash'), type);
CREATE INDEX runs_stack_created ON runs (account_id, stack_id, created_at, id);
CREATE INDEX runs_state ON runs (account_id, state);
-- A tracked run's neighbours are the tracked runs of its stack and branch
-- created before and after it.
CREATE INDEX runs_branch ON runs (account_id, stack_id, coalesce(commit->>'branch', ''), id)
    WHERE type = 'TRACKED';
-- A module's runs are read and deleted by the module.
CREATE INDEX runs_module ON runs (account_id, module_id, id DESC) WHERE module_id IS NOT NULL;
CREATE INDEX runs_module_created ON runs (account_id, module_id, created_at, id)
    WHERE module_id IS NOT NULL;

-- A run token names its run by ID alone, with no account, so an ID names
-- one run in the installation and the worker API finds the run by it.
CREATE UNIQUE INDEX runs_id ON runs (id);

-- A worker's claim takes the first of its pool's waiting runs in this
-- order; the states are the ones a claim moves a run out of.
CREATE INDEX runs_claimable ON runs (worker_pool_id, priority_tier, created_at, id)
    WHERE state IN ('READY', 'CONFIRMED', 'REPLAN_REQUESTED');

-- A claim reads whether its worker holds a run already, and how many of
-- its pool's drift runs workers hold.
-- Public selection is FIFO across organizations; usage reads hold the owning
-- entitlement lock and count only active states of public-bound executions.
CREATE INDEX runs_public_queue ON runs (created_at, id)
    WHERE worker_pool_id IS NULL AND organization_id IS NOT NULL
      AND NOT drift_detection AND priority = 'normal';
CREATE INDEX runs_public_usage ON runs (organization_id, account_id, state)
    WHERE public_worker_pool_id IS NOT NULL;
CREATE INDEX runs_public_pool ON runs (public_worker_pool_id, state)
    WHERE public_worker_pool_id IS NOT NULL;
CREATE INDEX runs_worker ON runs (worker_id, state) WHERE worker_id IS NOT NULL;
CREATE INDEX runs_drift ON runs (worker_pool_id, state) WHERE drift_detection;

-- The reap reads the runs a claim moved to a preparing state, earliest
-- deadline first, to fail those no started report moved on before the
-- preparing deadline their claim issued.
CREATE INDEX runs_preparing ON runs (preparing_deadline, id)
    WHERE state IN ('PREPARING', 'PREPARING_APPLY', 'PREPARING_REPLAN');

-- run.timers reads the runs in the states it ends, oldest state change
-- first.
CREATE INDEX runs_waiting ON runs (state, state_changed_at, id);

-- Each transition a run went through, sequence being the state_version it
-- moved the run to. until is when a timed state ends; username is who
-- moved it, absent for the server; terminal is whether the state ends the
-- run, has_logs whether the state wrote logs, and log_chunks how many log
-- chunks the worker's report of the state's end says it cut, absent until
-- that report.
CREATE TABLE run_state_transitions (
    account_id uuid        NOT NULL,
    run_id     uuid        NOT NULL,
    sequence   bigint      NOT NULL,
    state      text        NOT NULL,
    timestamp  timestamptz NOT NULL DEFAULT now(),
    until      timestamptz,
    username   text,
    note       text,
    terminal   boolean     NOT NULL,
    has_logs   boolean     NOT NULL DEFAULT false,
    log_chunks bigint      CHECK (log_chunks >= 0),
    PRIMARY KEY (account_id, run_id, sequence),
    FOREIGN KEY (account_id, run_id) REFERENCES runs (account_id, id) ON DELETE CASCADE
);

-- Usage reads an account's transitions in a window of days.
CREATE INDEX run_state_transitions_at ON run_state_transitions (account_id, timestamp);

-- Historical policy IDs are account-qualified snapshots, not live cross-domain
-- foreign keys: deleting a policy keeps the evidence for an existing run.
CREATE TABLE run_policy_receipts (
    account_id uuid NOT NULL,
    run_id uuid NOT NULL,
    id uuid NOT NULL,
    state_version bigint NOT NULL,
    ordinal bigint NOT NULL,
    policy_id uuid NOT NULL,
    policy_name text NOT NULL,
    policy_version bigint NOT NULL CHECK (policy_version > 0),
    policy_type text NOT NULL,
    engine_type text NOT NULL,
    outcome text NOT NULL,
    decision jsonb NOT NULL,
    flags text[] NOT NULL DEFAULT '{}',
    reset_flags text[] NOT NULL DEFAULT '{}',
    sample_requested boolean NOT NULL DEFAULT false,
    sample_evaluation_id uuid,
    error_code text,
    error_message text,
    created_at timestamptz NOT NULL,
    PRIMARY KEY (account_id, run_id, id),
    UNIQUE (account_id, id),
    UNIQUE (account_id, run_id, ordinal),
    FOREIGN KEY (account_id, run_id, state_version)
        REFERENCES run_state_transitions (account_id, run_id, sequence) ON DELETE CASCADE,
    CHECK ((error_code IS NULL) = (error_message IS NULL))
);
CREATE INDEX run_policy_receipts_transition ON run_policy_receipts (account_id, run_id, state_version);

-- A flag remains visible while any policy owns it. Reset deletes one policy's
-- rows before adding that same evaluation's new flags.
CREATE TABLE run_flags (
    account_id uuid NOT NULL,
    run_id uuid NOT NULL,
    policy_id uuid NOT NULL,
    flag text NOT NULL,
    created_at timestamptz NOT NULL,
    PRIMARY KEY (account_id, run_id, flag, policy_id),
    FOREIGN KEY (account_id, run_id) REFERENCES runs (account_id, id) ON DELETE CASCADE
);

-- Each comment on a run: id is a ULID, so the comments read oldest first
-- by it; username is the login that wrote it, and body its Markdown, at
-- most as many characters as control.MaxComment.
CREATE TABLE run_comments (
    account_id uuid        NOT NULL,
    run_id     uuid        NOT NULL,
    id         uuid        NOT NULL,
    username   text        NOT NULL,
    body       text        NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, run_id, id),
    FOREIGN KEY (account_id, run_id) REFERENCES runs (account_id, id) ON DELETE CASCADE,
    CHECK (char_length(body) BETWEEN 1 AND 10000)
);

-- Each upstream run a dependant run waits for: run_id waits in QUEUED until
-- depends_on_run_id has ended, and both belong to the chain workflow_id
-- names. id identifies the edge as the API answers it. A run and its
-- upstream are created in one transaction, so neither row outlives the
-- other's creation.
CREATE TABLE run_dependencies (
    account_id        uuid NOT NULL,
    id                uuid NOT NULL,
    run_id            uuid NOT NULL,
    depends_on_run_id uuid NOT NULL,
    workflow_id       uuid NOT NULL,
    PRIMARY KEY (account_id, run_id, depends_on_run_id),
    UNIQUE (account_id, id),
    FOREIGN KEY (account_id, run_id) REFERENCES runs (account_id, id) ON DELETE CASCADE,
    FOREIGN KEY (account_id, depends_on_run_id) REFERENCES runs (account_id, id) ON DELETE CASCADE,
    CHECK (run_id <> depends_on_run_id)
);

-- An upstream run's end reads the runs waiting for it.
CREATE INDEX run_dependencies_upstream ON run_dependencies (account_id, depends_on_run_id);

-- Each external dependency an account's runs carry or a caller marked:
-- PENDING until a mark completes it as FINISHED, FAILED or SKIPPED, when
-- completed_at is set, after which no mark changes it. The mark of an ID
-- no run carries is kept, so a run created later with the ID starts with
-- its status. A creation and a mark of one ID both lock its row, so a mark
-- reaches every run whose creation committed before it.
CREATE TABLE external_dependencies (
    account_id    uuid        NOT NULL,
    dependency_id text        NOT NULL,
    status        text        NOT NULL,
    created_at    timestamptz NOT NULL,
    completed_at  timestamptz,
    PRIMARY KEY (account_id, dependency_id),
    CHECK (char_length(dependency_id) BETWEEN 1 AND 255),
    CHECK (status IN ('PENDING', 'FINISHED', 'FAILED', 'SKIPPED')),
    CHECK ((status = 'PENDING') = (completed_at IS NULL))
);

-- The external dependencies each run carries, from the push decision that
-- created it, with the dependency's status as the run sees it: the
-- run.schedule walk keeps a QUEUED run waiting while one is PENDING, and
-- fails it once one is FAILED. created_at is the run's creation.
CREATE TABLE run_external_dependencies (
    account_id    uuid        NOT NULL,
    run_id        uuid        NOT NULL,
    dependency_id text        NOT NULL,
    status        text        NOT NULL,
    created_at    timestamptz NOT NULL,
    completed_at  timestamptz,
    PRIMARY KEY (account_id, run_id, dependency_id),
    FOREIGN KEY (account_id, run_id) REFERENCES runs (account_id, id) ON DELETE CASCADE,
    FOREIGN KEY (account_id, dependency_id) REFERENCES external_dependencies (account_id, dependency_id),
    CHECK (status IN ('PENDING', 'FINISHED', 'FAILED', 'SKIPPED')),
    CHECK ((status = 'PENDING') = (completed_at IS NULL))
);

-- A mark reads and resolves every run that carries its ID.
CREATE INDEX run_external_dependencies_dependency
    ON run_external_dependencies (account_id, dependency_id);

-- The run that holds each stack's run lock, which one blocking run at a
-- time takes; a stack without a row is unlocked. stack_id has no foreign
-- key, as in runs.
CREATE TABLE stack_run_locks (
    account_id uuid        NOT NULL,
    stack_id   uuid        NOT NULL,
    run_id     uuid        NOT NULL,
    locked_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, stack_id),
    FOREIGN KEY (account_id, run_id) REFERENCES runs (account_id, id) ON DELETE CASCADE
);

CREATE UNIQUE INDEX stack_run_locks_run ON stack_run_locks (account_id, run_id);

-- The run that holds each module's run lock, which one of its TASK runs at
-- a time takes, as a stack's tasks take the stack's; a module's TESTING
-- runs take none. module_id has no foreign key, as in runs.
CREATE TABLE module_run_locks (
    account_id uuid        NOT NULL,
    module_id  uuid        NOT NULL,
    run_id     uuid        NOT NULL,
    locked_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, module_id),
    FOREIGN KEY (account_id, run_id) REFERENCES runs (account_id, id) ON DELETE CASCADE
);

CREATE UNIQUE INDEX module_run_locks_run ON module_run_locks (account_id, run_id);

-- Each stack's tracked run, the run whose state is the stack's state; a
-- stack without a row has had none. stack_id has no foreign key, as in
-- runs.
CREATE TABLE stack_run_state (
    account_id     uuid NOT NULL,
    stack_id       uuid NOT NULL,
    tracked_run_id uuid NOT NULL,
    -- When a tracked run of the stack last entered APPLYING, NULL while none
    -- has. It is kept here because finding it in the transitions reads every
    -- run of the stack, and a page of stacks shows it for each.
    last_apply_at  timestamptz,
    PRIMARY KEY (account_id, stack_id),
    FOREIGN KEY (account_id, tracked_run_id) REFERENCES runs (account_id, id) ON DELETE CASCADE
);

CREATE INDEX stack_run_state_run ON stack_run_state (account_id, tracked_run_id);

-- The outputs of each stack's last applied run, by name, with the run that
-- wrote them. stack_id has no foreign key, as in runs. value_sealed is the
-- output's value as JSON, sealed to its row whether or not it is
-- sensitive. A sensitive output's is NULL unless both its stack and the
-- launcher that applied it allow its value to be kept, so no row holds a
-- value they did not allow, sealed or not.
CREATE TABLE stack_outputs (
    account_id   uuid    NOT NULL,
    stack_id     uuid    NOT NULL,
    name         text    NOT NULL,
    run_id       uuid    NOT NULL,
    value_sealed bytea,
    sensitive    boolean NOT NULL DEFAULT false,
    description  text,
    PRIMARY KEY (account_id, stack_id, name),
    FOREIGN KEY (account_id, run_id) REFERENCES runs (account_id, id) ON DELETE CASCADE,
    CHECK (value_sealed IS NOT NULL OR sensitive)
);

CREATE INDEX stack_outputs_run ON stack_outputs (account_id, run_id);

-- The stacks whose last drift detection run found drift, one row each,
-- with that run and when it finished; a stack without a row is not
-- drifted. stack_id has no foreign key, as in runs.
CREATE TABLE stack_drift (
    account_id         uuid        NOT NULL,
    stack_id           uuid        NOT NULL,
    detected_by_run_id uuid        NOT NULL,
    detected_at        timestamptz NOT NULL,
    PRIMARY KEY (account_id, stack_id),
    FOREIGN KEY (account_id, detected_by_run_id) REFERENCES runs (account_id, id) ON DELETE CASCADE
);

CREATE INDEX stack_drift_run ON stack_drift (account_id, detected_by_run_id);

-- The resources of each drifted stack its last drift detection run's
-- plan would change, by address. drifted_at is when drift was
-- first detected on the address and run_id the run that detected it
-- then: a later detection that finds the address still drifted keeps
-- both. stack_id has no foreign key, as in runs.
CREATE TABLE stack_drifted_resources (
    account_id uuid        NOT NULL,
    stack_id   uuid        NOT NULL,
    address    text        NOT NULL,
    drifted_at timestamptz NOT NULL,
    run_id     uuid        NOT NULL,
    PRIMARY KEY (account_id, stack_id, address),
    FOREIGN KEY (account_id, run_id) REFERENCES runs (account_id, id) ON DELETE CASCADE
);

CREATE INDEX stack_drifted_resources_run ON stack_drifted_resources (account_id, run_id);

-- The log chunks each run's worker uploaded and indexed, by the state
-- version they were written in and their sequence number there, which
-- readers tail. state is the state of that state version; object_key is
-- the chunk's key in the run-logs store,
-- <account>/<run>/<state>-<state_version>/<seq>; bytes is its size, and
-- first_at and last_at when its first and last lines were written. A lost
-- chunk is one the worker gave up uploading: it has no object, and
-- readers find a line in its place. An account's purge deletes each
-- chunk's object with its row; a run deleted with its stack leaves its
-- objects to the store's retention.
CREATE TABLE run_log_chunks (
    account_id    uuid        NOT NULL,
    run_id        uuid        NOT NULL,
    state_version bigint      NOT NULL,
    seq           bigint      NOT NULL,
    state         text        NOT NULL,
    object_key    text,
    bytes         bigint      NOT NULL,
    first_at      timestamptz NOT NULL,
    last_at       timestamptz NOT NULL,
    lost          boolean     NOT NULL DEFAULT false,
    PRIMARY KEY (account_id, run_id, state_version, seq),
    FOREIGN KEY (account_id, run_id) REFERENCES runs (account_id, id) ON DELETE CASCADE,
    CHECK (seq >= 0 AND bytes >= 0 AND last_at >= first_at),
    CHECK ((object_key IS NULL) = lost)
);

-- The other objects each run's worker uploaded and recorded, by the state
-- version they were uploaded in, their kind and their name: an artifact,
-- in run-artifacts, sealed with the run's artifact key; the workspace, in
-- workspaces, encrypted to the pool's key; or an observability artifact,
-- in run-observability. object_key is <account>/<run>/<state>-<state_version>/<name>
-- in that store, and size and sha256 the bytes as uploaded. Objects go as
-- a log chunk's do.
CREATE TABLE run_artifacts (
    account_id    uuid        NOT NULL,
    run_id        uuid        NOT NULL,
    state_version bigint      NOT NULL,
    kind          text        NOT NULL,
    name          text        NOT NULL,
    object_key    text        NOT NULL,
    size          bigint      NOT NULL,
    sha256        bytea       NOT NULL,
    recorded_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, run_id, state_version, kind, name),
    FOREIGN KEY (account_id, run_id) REFERENCES runs (account_id, id) ON DELETE CASCADE,
    CHECK (kind IN ('artifact', 'workspace', 'observability'))
);

-- What the spans of a run that ended measured: figures, as the diagnostics
-- encode them, its outcome and its findings, all NULL for a run that had no
-- spans or whose logs were deleted. durations names the seconds later runs of
-- the stack are compared with, and outlives a deletion of the run's logs,
-- which holds no text of theirs.
CREATE TABLE run_measurements (
    account_id  uuid        NOT NULL,
    run_id      uuid        NOT NULL,
    figures     jsonb,
    category    text,
    findings    jsonb,
    durations   jsonb,
    measured_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, run_id),
    FOREIGN KEY (account_id, run_id) REFERENCES runs (account_id, id) ON DELETE CASCADE,
    CHECK ((figures IS NULL) = (category IS NULL) AND (figures IS NULL) = (findings IS NULL)),
    CHECK (category IN ('Healthy', 'Finished', 'Slow', 'Interrupted', 'Failed'))
);

-- A review is bound to the exact state transition in which it was made. The
-- credential and person IDs are historical metadata, not held access-domain
-- references. Deleting or renaming a reviewer never rewrites a policy's facts.
-- Only the latest review per author_key and state_version counts; earlier
-- votes remain history so a reviewer may change their mind without losing it.
CREATE TABLE run_reviews (
    account_id uuid NOT NULL,
    run_id uuid NOT NULL,
    id uuid NOT NULL,
    author_key text NOT NULL,
    caller text NOT NULL,
    session_id uuid NOT NULL,
    decision text NOT NULL CHECK (decision IN ('APPROVE','REJECT')),
    note text,
    state text NOT NULL CHECK (state IN ('QUEUED','UNCONFIRMED','PENDING_REVIEW')),
    state_version bigint NOT NULL CHECK (state_version > 0),
    created_at timestamptz NOT NULL,
    request_id text NOT NULL,
    facts jsonb NOT NULL CHECK (jsonb_typeof(facts)='object'),
    PRIMARY KEY (account_id,id),
    FOREIGN KEY (account_id,run_id,state_version)
        REFERENCES run_state_transitions (account_id,run_id,sequence) ON DELETE CASCADE
);

CREATE INDEX run_reviews_history ON run_reviews (account_id,run_id,state_version,created_at,id);

-- A new evaluation replaces this state's aggregate, including NO_POLICIES
-- after removal. Per-policy receipts remain immutable evidence of each attempt.
CREATE TABLE run_approval_gates (
    account_id uuid NOT NULL,
    run_id uuid NOT NULL,
    state_version bigint NOT NULL CHECK (state_version > 0),
    state text NOT NULL CHECK (state IN ('QUEUED','UNCONFIRMED','PENDING_REVIEW')),
    has_policies boolean NOT NULL,
    outcome text NOT NULL,
    evaluated_at timestamptz NOT NULL,
    PRIMARY KEY (account_id,run_id,state_version),
    FOREIGN KEY (account_id,run_id,state_version)
        REFERENCES run_state_transitions (account_id,run_id,sequence) ON DELETE CASCADE,
    CHECK ((has_policies AND outcome IN ('APPROVE','REJECT','UNDECIDED'))
        OR (NOT has_policies AND outcome='NO_POLICIES'))
);

CREATE INDEX runs_waiting_approval ON runs (account_id,stack_id)
    WHERE state IN ('QUEUED','UNCONFIRMED','PENDING_REVIEW');
