-- Schedules: each stack's scheduled runs, tasks and deletes.
-- ref: decisions 0004, 0011, 0013 and 0022

-- stack_id has no foreign key because stacks belong to the stacks domain:
-- a schedule holds its stack while it is written, and deleting the stack
-- deletes its schedules through the domain's StackGuard. A run or a task
-- fires on cron_schedule, read in timezone, or once at timestamp_schedule;
-- a delete fires once at timestamp_schedule. next_fire_at is the next time
-- the ticker fires the row, computed on each write, and null once a
-- timestamp has fired. fired_at is the latest fire time a fire job acted
-- on, so a fire job that runs again does nothing; a write clears it, since
-- a rewritten schedule may name an earlier time. runtime_config is a
-- run's custom runtime configuration without its variables' values, which
-- runtime_environment_sealed holds sealed to the row's account_id and id.
CREATE TABLE scheduled_jobs (
    account_id                 uuid        NOT NULL,
    id                         uuid        NOT NULL,
    stack_id                   uuid        NOT NULL,
    kind                       text        NOT NULL CHECK (kind IN ('run', 'task', 'delete')),
    name                       text,
    command                    text,
    cron_schedule              text[],
    timezone                   text,
    timestamp_schedule         timestamptz,
    next_fire_at               timestamptz,
    fired_at                   timestamptz,
    should_delete_resources    boolean     NOT NULL DEFAULT false,
    runtime_config             jsonb,
    runtime_environment_sealed bytea,
    created_at                 timestamptz NOT NULL DEFAULT now(),
    updated_at                 timestamptz NOT NULL DEFAULT now(),
    version                    bigint      NOT NULL DEFAULT 1,
    PRIMARY KEY (account_id, id),
    -- A run or a task fires on a non-empty cron list in a timezone, or at
    -- a timestamp with no timezone, never both.
    CHECK (kind = 'delete' OR (
        (cron_schedule IS NOT NULL AND cardinality(cron_schedule) > 0
            AND timezone IS NOT NULL AND timestamp_schedule IS NULL)
        OR (cron_schedule IS NULL AND timezone IS NULL AND timestamp_schedule IS NOT NULL))),
    -- A delete fires at a timestamp alone.
    CHECK (kind <> 'delete' OR (
        timestamp_schedule IS NOT NULL AND cron_schedule IS NULL AND timezone IS NULL)),
    -- A task runs a command; nothing else has one.
    CHECK ((kind = 'task') = (command IS NOT NULL)),
    -- Only a run has a name and a runtime configuration.
    CHECK (kind = 'run' OR (name IS NULL AND runtime_config IS NULL
        AND runtime_environment_sealed IS NULL)),
    -- Only a delete destroys resources.
    CHECK (kind = 'delete' OR NOT should_delete_resources)
);

CREATE INDEX scheduled_jobs_stack ON scheduled_jobs (account_id, stack_id);

-- The ticker's source reads the rows due next.
CREATE INDEX scheduled_jobs_next_fire ON scheduled_jobs (next_fire_at)
    WHERE next_fire_at IS NOT NULL;
