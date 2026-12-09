package vcslive

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// DatabaseReader runs one query on the database the platform under test
// uses and returns psql's unaligned output. It is how the evidence reaches
// the queue the server works.
type DatabaseReader func(ctx context.Context, sql string) (string, error)

// queueReadBound limits the database read, so a database that cannot
// answer costs the other evidence nothing.
const queueReadBound = 15 * time.Second

// QueueJob is a job that had not succeeded when the scenario failed.
type QueueJob struct {
	ID          int64      `json:"id"`
	Kind        string     `json:"kind"`
	State       string     `json:"state"`
	Attempt     int        `json:"attempt"`
	MaxAttempts int        `json:"maxAttempts"`
	RunAt       time.Time  `json:"runAt"`
	LeaseUntil  *time.Time `json:"leaseUntil"`
	LastError   string     `json:"lastError"`
}

// QueueJobsReport is QueueJobsFile's content: the jobs, the sessions
// waiting on a lock with the sessions blocking them, and the locks either
// holds or waits for. A read that fails leaves Error alone.
type QueueJobsReport struct {
	Jobs     []QueueJob       `json:"jobs"`
	Sessions []map[string]any `json:"sessions"`
	Locks    []map[string]any `json:"locks"`
	Error    string           `json:"error,omitempty"`
}

// queueJobsQuery reads the report in one statement, as one JSON document.
// A session's query text is kept whole; WriteFailureEvidence replaces each
// secret in it as in every other file.
const queueJobsQuery = `WITH waiting AS (
  SELECT pid FROM pg_stat_activity
  WHERE datname = current_database() AND wait_event_type = 'Lock'
), involved AS (
  SELECT pid FROM waiting
  UNION SELECT unnest(pg_blocking_pids(pid)) FROM waiting
)
SELECT json_build_object(
  'jobs', coalesce((SELECT json_agg(json_build_object(
      'id', id, 'kind', kind, 'state', state, 'attempt', attempt,
      'maxAttempts', max_attempts, 'runAt', run_at, 'leaseUntil', lease_until,
      'lastError', coalesce(last_error, '')) ORDER BY id)
    FROM jobs WHERE state <> 'succeeded'), '[]'::json),
  'sessions', coalesce((SELECT json_agg(json_build_object(
      'pid', a.pid, 'state', a.state, 'waitEventType', a.wait_event_type,
      'waitEvent', a.wait_event, 'blockedBy', pg_blocking_pids(a.pid),
      'transactionStart', a.xact_start, 'queryStart', a.query_start,
      'query', a.query) ORDER BY a.pid)
    FROM pg_stat_activity a WHERE a.pid IN (SELECT pid FROM involved)), '[]'::json),
  'locks', coalesce((SELECT json_agg(json_build_object(
      'pid', l.pid, 'lockType', l.locktype, 'mode', l.mode, 'granted', l.granted,
      'relation', l.relation::regclass::text, 'transactionID', l.transactionid::text)
      ORDER BY l.pid, l.granted)
    FROM pg_locks l WHERE l.pid IN (SELECT pid FROM involved)), '[]'::json)
)`

// QueueJobs reads the queue's jobs that have not succeeded and the
// sessions and locks that show a waiting query. A read that fails or
// answers what is not the report returns a report with Error.
func QueueJobs(ctx context.Context, read DatabaseReader) QueueJobsReport {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), queueReadBound)
	defer cancel()
	raw, err := read(ctx, queueJobsQuery)
	if err != nil {
		return QueueJobsReport{Error: fmt.Sprintf("read the queue: %v", err)}
	}
	var report QueueJobsReport
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &report); err != nil {
		return QueueJobsReport{Error: fmt.Sprintf("decode the queue: %v", err)}
	}
	return report
}
