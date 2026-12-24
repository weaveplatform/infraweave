-- commits are the hashes of every commit a push bundled into the run, its
-- own included, oldest first. NULL on a run no push of
-- several commits started, which bundles its own commit alone.
-- ref: decision 0008
ALTER TABLE runs ADD COLUMN commits text[]
    CHECK (commits IS NULL OR commits @> ARRAY[commit->>'hash']);
