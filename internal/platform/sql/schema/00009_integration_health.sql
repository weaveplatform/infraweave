-- How the calls made for each integration have ended lately, which every
-- replica counts in. A row goes when its integration does. The rows of the
-- systems the whole installation depends on have the zero account and ID.
-- ref: decision 0017 § "Integration status"
CREATE TABLE integration_health (
    account_id      uuid        NOT NULL,
    -- The component kind of an internal error, such as vcs_integration, or
    -- the name of an installation's dependency, such as kek.
    kind            text        NOT NULL,
    id              uuid        NOT NULL,
    status          text        NOT NULL CHECK (status IN ('UNKNOWN', 'HEALTHY', 'FAILING')),
    -- Failures since the last success.
    failures        integer     NOT NULL,
    last_success_at timestamptz,
    last_failure_at timestamptz,
    error_code      text,
    error_message   text,
    PRIMARY KEY (account_id, kind, id)
);
