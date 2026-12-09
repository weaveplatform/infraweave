package vcslive

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// openQueue is what psql prints for a queue with a report job still running
// and a session waiting on a lock another holds; the job's last error and the
// waiting query carry the token.
const openQueue = `{"jobs" : [{"id" : 53, "kind" : "vcs.report_check", "state" : "running", "attempt" : 1, ` +
	`"maxAttempts" : 5, "runAt" : "2026-12-09T09:00:46.49+00:00", "leaseUntil" : "2026-12-09T09:05:46.5+00:00", ` +
	`"lastError" : "token leaked-token refused"}], ` +
	`"sessions" : [{"pid" : 7, "state" : "active", "waitEventType" : "Lock", "waitEvent" : "tuple", "blockedBy" : [8], ` +
	`"query" : "SELECT 'leaked-token' FROM vcs_bindings FOR UPDATE"}], ` +
	`"locks" : [{"pid" : 7, "lockType" : "tuple", "mode" : "ExclusiveLock", "granted" : false, "relation" : "vcs_bindings"}]}` + "\n"

func readQueueEvidence(t *testing.T, dir, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, name)) //nolint:forbidigo // the evidence file the test just wrote
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "leaked-token") {
		t.Fatalf("%s holds the secret: %s", name, raw)
	}
	return string(raw)
}

// TestUnitFailureEvidenceKeepsTheQueuesOpenJobs checks that a failed
// scenario keeps each job that has not succeeded, with its kind, state,
// attempt, run time, lease and last error, and the sessions and locks of a
// waiting query, with the secrets replaced, read with its own deadline.
func TestUnitFailureEvidenceKeepsTheQueuesOpenJobs(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "scenario")
	var query string
	var deadline time.Time
	read := func(ctx context.Context, sql string) (string, error) {
		query = sql
		deadline, _ = ctx.Deadline()
		return openQueue, nil
	}
	spent, cancel := context.WithCancel(t.Context())
	cancel()
	if err := WriteFailureEvidence(spent, dir, nil, nil, "", nil, read, "leaked-token"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(query, "FROM jobs WHERE state <> 'succeeded'") || !strings.Contains(query, "pg_locks") ||
		!strings.Contains(query, "pg_blocking_pids") {
		t.Errorf("the read asks %s", query)
	}
	if deadline.IsZero() || time.Until(deadline) > queueReadBound {
		t.Errorf("the read's deadline is %s", deadline)
	}
	var got QueueJobsReport
	if err := json.Unmarshal([]byte(readQueueEvidence(t, dir, QueueJobsFile)), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Jobs) != 1 || got.Error != "" {
		t.Fatalf("report %+v", got)
	}
	job := got.Jobs[0]
	if job.ID != 53 || job.Kind != "vcs.report_check" || job.State != "running" || job.Attempt != 1 ||
		job.MaxAttempts != 5 || job.RunAt.IsZero() || job.LeaseUntil == nil ||
		job.LastError != "token [redacted] refused" {
		t.Errorf("job %+v", job)
	}
	if len(got.Sessions) != 1 || got.Sessions[0]["waitEventType"] != "Lock" ||
		len(got.Locks) != 1 || got.Locks[0]["granted"] != false {
		t.Errorf("sessions %+v, locks %+v", got.Sessions, got.Locks)
	}
}

// TestUnitFailureEvidenceRecordsAQueueItCannotRead checks that a read that
// fails or answers what is not the report is recorded in the file, with its
// secret replaced, and costs the listener's files nothing.
func TestUnitFailureEvidenceRecordsAQueueItCannotRead(t *testing.T) {
	for name, c := range map[string]struct {
		answer string
		err    error
		want   string
	}{
		"failed":    {"", errors.New("psql: connection to leaked-token refused"), "read the queue: psql: connection to [redacted] refused"},
		"malformed": {"ERROR: relation \"jobs\" does not exist", nil, "decode the queue"},
	} {
		t.Run(name, func(t *testing.T) {
			in, err := StartIngress(t.Context(), "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = in.Close(t.Context()) })
			dir := filepath.Join(t.TempDir(), "scenario")
			read := func(context.Context, string) (string, error) { return c.answer, c.err }
			if err := WriteFailureEvidence(t.Context(), dir, in, nil, "", nil, read, "leaked-token"); err != nil {
				t.Fatalf("a queue that cannot be read failed the evidence: %v", err)
			}
			var got QueueJobsReport
			if err := json.Unmarshal([]byte(readQueueEvidence(t, dir, QueueJobsFile)), &got); err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(got.Error, c.want) || got.Jobs != nil {
				t.Errorf("report %+v, want error %q", got, c.want)
			}
			for _, f := range []string{DeliveriesFile, ConnectionsFile} {
				if readQueueEvidence(t, dir, f) == "" {
					t.Errorf("%s is empty", f)
				}
			}
		})
	}
}

// TestUnitFailureEvidenceWithoutADatabaseWritesNoQueueFile checks that a
// scenario that took no database leaves no queue file.
func TestUnitFailureEvidenceWithoutADatabaseWritesNoQueueFile(t *testing.T) {
	dir := t.TempDir()
	n := gitlabFake(t, http.StatusOK)
	n.Provider = "github"
	if err := WriteFailureEvidence(t.Context(), dir, nil, n, "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, QueueJobsFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a queue file without a database: %v", err)
	}
}
