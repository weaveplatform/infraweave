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
