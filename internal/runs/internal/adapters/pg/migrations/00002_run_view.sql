-- deletes_stack is whether a stack's deletion with its resources created
-- the DESTROY run, whose finish deletes the stack. It is false on a run
-- the deletion found unended and took as its own, which the stack's
-- deleting mark tells.
-- ref: decision 0008
ALTER TABLE runs ADD COLUMN deletes_stack boolean NOT NULL DEFAULT false
    CHECK (NOT deletes_stack OR type = 'DESTROY');

-- A tracked run's neighbours are the tracked runs of its stack and branch
-- created before and after it.
CREATE INDEX runs_branch ON runs (account_id, stack_id, coalesce(commit->>'branch', ''), id)
    WHERE type = 'TRACKED';
