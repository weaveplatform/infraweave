-- The policies that decided an ignored trigger, as [{"id","name"}] at the time
-- of the evaluation: a later rename or delete leaves the history readable. Rows
-- of a default rule, and those recorded without the column, name none.
ALTER TABLE vcs_ignored_triggers ADD COLUMN policies jsonb NOT NULL DEFAULT '[]'
    CHECK (jsonb_typeof(policies) = 'array');
