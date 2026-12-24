-- deletes_stack is whether a stack's deletion with its resources created
-- the DESTROY run, whose finish deletes the stack. It is false on a run
-- the deletion found unended and took as its own, which the stack's
-- deleting mark tells.
-- ref: decision 0008
ALTER TABLE runs ADD COLUMN deletes_stack boolean NOT NULL DEFAULT false
    CHECK (NOT deletes_stack OR type = 'DESTROY');

-- A run's neighbours are the runs of its owner, type and branch created
-- before and after it. Proposed runs spread over many branches, so without
-- the branch the read walks every proposal between two runs of one.
CREATE INDEX runs_branch ON runs
    (account_id, coalesce(stack_id, module_id), type, coalesce(commit->>'branch', ''), id);
