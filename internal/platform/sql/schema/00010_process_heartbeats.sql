-- The server processes that run, each by its latest check results. A process
-- writes its row every 15 seconds and deletes it as it stops.
-- ref: decision 0017 § "The installation's status"
CREATE TABLE process_heartbeats (
    id         uuid        PRIMARY KEY,
    -- The process mode, such as serve, or serve,scheduler for infraweave all.
    mode       text        NOT NULL,
    version    text        NOT NULL,
    commit     text        NOT NULL,
    started_at timestamptz NOT NULL,
    seen_at    timestamptz NOT NULL,
    -- An array of observe.Result.
    checks     jsonb       NOT NULL
);
COMMENT ON TABLE process_heartbeats IS 'global: the processes serve every account';
