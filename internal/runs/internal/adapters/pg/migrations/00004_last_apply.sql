-- last_apply_at is when a tracked run of the stack last entered APPLYING,
-- NULL while none has. It is kept beside the tracked run because finding it
-- in the transitions reads every run of the stack, and a page of stacks
-- shows it for each.
ALTER TABLE stack_run_state ADD COLUMN last_apply_at timestamptz;

UPDATE stack_run_state s SET last_apply_at = a.at
FROM (
    SELECT r.account_id, r.stack_id, max(t.timestamp) AS at
    FROM run_state_transitions t
    JOIN runs r ON r.account_id = t.account_id AND r.id = t.run_id
    WHERE t.state = 'APPLYING' AND r.type = 'TRACKED'
    GROUP BY r.account_id, r.stack_id
) a
WHERE a.account_id = s.account_id AND a.stack_id = s.stack_id;
