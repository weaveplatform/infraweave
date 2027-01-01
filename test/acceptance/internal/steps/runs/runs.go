package runs

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// runSteps read runs, against the run IDs the scenario kept with "the
// answer's id names", which its requests name as {key}.
type runSteps struct {
	w *harness.World
}

func (r *runSteps) register(sc *godog.ScenarioContext) {
	sc.Before(func(ctx context.Context, scenario *godog.Scenario) (context.Context, error) {
		for _, tag := range scenario.Tags {
			if tag.Name == "@runtime-config-reject" {
				r.w.Settings["runs"] = map[string]any{
					"runtime_config": map[string]any{"unknown_keys": "reject"},
				}
			}
		}
		return ctx, nil
	})
	sc.Step(
		`^token "(\w+)" eventually reads the run "(\w+)" in the state "([A-Z_]+)" through ([AB])$`,
		r.eventually,
	)
	sc.Step(`^the answer's (items|edges) are the runs "([^"]*)"$`, r.lists)
	sc.Step(`^the answer's edge of the run "(\w+)" is '([^']*)'$`, r.edge)
	sc.Step(`^the answer's edge nodes are '([^']*)'$`, r.nodes)
	sc.Step(`^the answer's batch runs name "([^"]+)"$`, r.batch)
	sc.Step(`^the answer's first run names "(\w+)"$`, r.first)
	sc.Step(`^the answer's comment bodies are '([^']*)'$`, r.comments)
	sc.Step(`^the answer's external dependencies are "([^"]*)"$`, r.externals)
	harness.ProcessOnly(sc, `^two infraweave servers, A and B, on one database, that run no default-queue jobs`+
		`(?:, whose expensive budget is (\d+) at ([0-9.]+) a second)?$`, r.idle)
	sc.Step(`^a third infraweave server runs the default queue's jobs$`, r.third)
	harness.ProcessOnly(sc, `^two infraweave servers, A and B, on one database, keeping run logs for (\S+)$`,
		r.keeping)
	harness.ProcessOnly(sc, `^the "run.schedule" jobs are (\d+), (pending|succeeded)$`, r.scheduled)
	sc.Step(`^neither the answer nor a server's log names "([^"]+)"$`, r.unnamed)
	sc.Step(`^the answer's runtime configuration includes '([^']*)'$`, r.runtimeConfiguration)
	sc.Step(`^the answer's custom runtime configuration includes '([^']*)'$`, r.customRuntimeConfiguration)
	sc.Step(`^the answer's repository runtime configuration includes '([^']*)'$`, r.fileRuntimeConfiguration)
	sc.Step(`^the answer's runtime configuration YAML is '([^']*)'$`, r.runtimeYAML)
	sc.Step(`^token "(\w+)" records the run "(\w+)"'s repository refusal evidence through ([AB])$`, r.fileRefusalEvidence)
	sc.Step(`^the answer has no recorded runtime configuration$`, r.noRuntimeConfiguration)
	sc.Step(`^token "(\w+)" records the run "(\w+)"'s APPLYING release evidence through ([AB])$`, r.releaseEvidence)
	sc.Step(`^token "(\w+)" records the run "(\w+)"'s retry planning evidence through ([AB])$`, r.retryEvidence)
	sc.Step(`^token "(\w+)" records the run "(\w+)"'s PLANNING runtime evidence through ([AB])$`, r.runtimeEvidence)
	sc.Step(`^token "(\w+)" records the run "(\w+)"'s workspace layout evidence through ([AB])$`, r.workspaceEvidence)
}

// comments checks the bodies of the last answer's comments, a run's,
// oldest first, against want, a JSON array.
func (r *runSteps) comments(want string) error {
	var run struct {
		Comments []struct {
			Body string `json:"body"`
		} `json:"comments"`
	}
	var bodies []string
	last := r.w.Last()
	if err := json.Unmarshal([]byte(want), &bodies); err != nil {
		return fmt.Errorf("%w: %s is not a JSON array of strings", harness.ErrStep, want)
	}
	if err := json.Unmarshal(last.Body, &run); err != nil {
		return fmt.Errorf("%w: no run in %d %s", harness.ErrStep, last.Status, last.Body)
	}
	got := make([]string, len(run.Comments))
	for i, c := range run.Comments {
		got[i] = c.Body
	}
	if !slices.Equal(got, bodies) {
		return fmt.Errorf("%w: the comments are %q, want %q", harness.ErrStep, got, bodies)
	}
	return nil
}

// externals checks the last answer's externalDependencies against want,
// each id:STATUS separated by commas in the answer's order: each has a
// creation time, and a completion time unless it is PENDING.
func (r *runSteps) externals(want string) error {
	var run struct {
		External []struct {
			ID          string `json:"id"`
			Status      string `json:"status"`
			CreatedAt   int64  `json:"createdAt"`
			CompletedAt *int64 `json:"completedAt"`
		} `json:"externalDependencies"`
	}
	last := r.w.Last()
	if err := json.Unmarshal(last.Body, &run); err != nil {
		return fmt.Errorf("%w: no run in %d %s", harness.ErrStep, last.Status, last.Body)
	}
	got := make([]string, len(run.External))
	for i, d := range run.External {
		got[i] = d.ID + ":" + d.Status
		if d.CreatedAt == 0 || (d.CompletedAt == nil) != (d.Status == "PENDING") {
			return fmt.Errorf("%w: external dependency %s has created %d and completed %v",
				harness.ErrStep, d.ID, d.CreatedAt, d.CompletedAt)
		}
	}
	if g := strings.Join(got, ","); g != want {
		return fmt.Errorf("%w: the external dependencies are %q, want %q", harness.ErrStep, g, want)
	}
	return nil
}

// unnamed checks that neither the last answer nor any server's output
// holds value, such as an override's value that only a run's sealed
// specification may carry.
func (r *runSteps) unnamed(value string) error {
	if bytes.Contains(r.w.Last().Body, []byte(value)) {
		return fmt.Errorf("%w: the answer names %q: %s", harness.ErrStep, value, r.w.Last().Body)
	}
	for i, srv := range r.w.Servers {
		if bytes.Contains(srv.Stdout(), []byte(value)) {
			return fmt.Errorf("%w: server %d logged %q", harness.ErrStep, i+1, value)
		}
	}
	return nil
}

// idle starts the scenario's two servers with no worker on the default
// queue, so the run.schedule jobs a burst of triggers enqueues wait until
// a server that runs them starts. A burst, when given, sets the expensive
// budget, which run triggers and searches share.
func (r *runSteps) idle(ctx context.Context, burst, rate string) error {
	w := r.w
	w.Settings["queue"] = map[string]any{
		"queues": map[string]any{"default": map[string]any{"workers": 0}},
	}
	defer delete(w.Settings, "queue")
	var limit map[string]any
	if burst != "" {
		b, err := strconv.Atoi(burst)
		if err != nil {
			return fmt.Errorf("%w: burst %q", harness.ErrStep, burst)
		}
		per, err := strconv.ParseFloat(rate, 64)
		if err != nil {
			return fmt.Errorf("%w: rate %q", harness.ErrStep, rate)
		}
		limit = map[string]any{"expensive": map[string]any{"rate": per, "burst": b}}
	}
	for range 2 {
		if err := w.Start(ctx, limit); err != nil {
			return err
		}
	}
	return nil
}

// keeping starts the scenario's two servers with
// objectstore.retention.run-logs set to retention through its environment
// variable.
func (r *runSteps) keeping(ctx context.Context, retention string) error {
	r.w.Setenv("INFRAWEAVE_OBJECTSTORE_RETENTION_RUN_LOGS", retention)
	return r.w.TwoReplicas(ctx)
}

// third starts a server with the default queue's workers on the
// scenario's database.
func (r *runSteps) third(ctx context.Context) error {
	_, err := r.w.StartServer(ctx, nil)
	return err
}

// scheduled waits until every run.schedule job is in state and checks
// that there are want of them, so a burst that coalesced into one job
// shows as one, and one that did not as more.
func (r *runSteps) scheduled(ctx context.Context, want int, state string) error {
	var got string
	err := deps.Eventually(ctx, "run.schedule jobs to be "+state,
		func(ctx context.Context) (bool, error) {
			out, err := r.w.Query(ctx, `SELECT count(*) FILTER (WHERE state = `+
				harness.Literal(state)+`) || ' ' || count(*) FROM jobs WHERE kind = 'run.schedule'`)
			got = strings.TrimSpace(out)
			n := strings.Fields(got)
			return err == nil && len(n) == 2 && n[0] == n[1], err
		})
	if err != nil {
		return err //nolint:wrapcheck // names what it waited for
	}
	if want := fmt.Sprintf("%d %d", want, want); got != want {
		return fmt.Errorf(
			"%w: run.schedule jobs %s are %q, want %q",
			harness.ErrStep,
			state,
			got,
			want,
		)
	}
	return nil
}

// batch keeps the run IDs of the last answer, a runTriggerBatch result,
// under the comma-separated names of want, in the answer's order, and
// checks that each entry's run is the run its runId names.
func (r *runSteps) batch(want string) error {
	var out struct {
		Runs []struct {
			RunID string `json:"runId"`
			Run   struct {
				ID string `json:"id"`
			} `json:"run"`
		} `json:"runs"`
	}
	last := r.w.Last()
	names := strings.Split(want, ", ")
	if err := json.Unmarshal(last.Body, &out); err != nil || len(out.Runs) != len(names) {
		return fmt.Errorf("%w: not %d batch runs: %d %s", harness.ErrStep, len(names),
			last.Status, last.Body)
	}
	for i, run := range out.Runs {
		if run.RunID == "" || run.Run.ID != run.RunID {
			return fmt.Errorf("%w: batch run %d is %q, its run %q", harness.ErrStep, i,
				run.RunID, run.Run.ID)
		}
		r.w.IDs[names[i]] = run.RunID
	}
	return nil
}

// first keeps the ID of the first run of the last answer, a page of
// runs, as name, for a run the scenario's requests did not create
// themselves.
func (r *runSteps) first(name string) error {
	var page struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	last := r.w.Last()
	if err := json.Unmarshal(last.Body, &page); err != nil || len(page.Items) == 0 {
		return fmt.Errorf("%w: no run in %d %s", harness.ErrStep, last.Status, last.Body)
	}
	r.w.IDs[name] = page.Items[0].ID
	return nil
}

// deployedRunLimit bounds the wait for a run on a deployed server. Its pools
// have a slot or two, which the scenarios share, so the limit covers a run
// that queues behind another one whose script tries for five minutes to read
// what a grant made at run time gives (FEDERATION_READ_ATTEMPTS).
const deployedRunLimit = 10 * time.Minute

// eventually reads the run kept as key until it is in state, which the
// scheduler's job moves it to after the write that queued it commits. A
// run that ends in another terminal state fails the wait at once, naming
// that state and its last transition's note.
func (r *runSteps) eventually(ctx context.Context, token, key, state, replica string) error {
	if slices.Contains(r.w.Tags, "@vcs-provider-integration") {
		return waitLabRun(ctx, "run "+key+" to be "+state, state, func(ctx context.Context) (harness.Response, error) {
			err := r.w.SendAs(ctx, `token "`+token+`"`, "GET", "/api/v1/runs/"+r.w.IDs[key], "", replica)
			return r.w.Last(), err
		})
	}
	limit := deps.WaitLimit
	if r.w.Deployed() {
		limit = deployedRunLimit
	}
	//nolint:wrapcheck // names what it waited for
	return deps.EventuallyWithin(
		ctx,
		limit,
		"run "+key+" to be "+state,
		func(ctx context.Context) (bool, error) {
			if err := r.w.SendAs(ctx, `token "`+token+`"`, "GET", "/api/v1/runs/"+r.w.IDs[key], "",
				replica); err != nil {
				return false, err
			}
			var run struct {
				State   kernel.RunState `json:"state"`
				History json.RawMessage `json:"history"`
			}
			last := r.w.Last()
			if err := json.Unmarshal(last.Body, &run); err != nil || last.Status != 200 {
				return false, fmt.Errorf(
					"%w: no run in %d %s",
					harness.ErrStep,
					last.Status,
					last.Body,
				)
			}
			if string(run.State) != state && run.State.Terminal() {
				return false, r.refused(ctx, token, replica, r.w.IDs[key], ended(run.State, terminalNote(run.History)))
			}
			if string(run.State) != state {
				return false, fmt.Errorf("%w: the run is %s", harness.ErrStep, run.State)
			}
			return true, nil
		},
	)
}

// refusals are the log lines that say why federation-read.sh failed.
var refusals = regexp.MustCompile(`^(?:federation: refused .*|curl: \(\d+\) .*)$`)

// refused is cause with what the run's planning log says federation-read.sh
// was refused with. The rest of the log stays out of it: the message goes to
// CI's public log, and the log names the clouds' accounts.
func (r *runSteps) refused(ctx context.Context, token, replica, run string, cause error) error {
	resp, err := r.w.Do(ctx, replica, token, http.MethodGet, "/api/v1/runs/"+run+"/logs?sanitize=true&state=PLANNING", nil)
	if err != nil {
		return cause
	}
	var page struct {
		Messages []struct {
			Message string `json:"message"`
		} `json:"messages"`
	}
	if resp.Status != http.StatusOK || json.Unmarshal(resp.Body, &page) != nil {
		return cause
	}
	var why []string
	for _, m := range page.Messages {
		if line := strings.TrimSpace(m.Message); refusals.MatchString(line) {
			why = append(why, line)
		}
	}
	if len(why) == 0 {
		return cause
	}
	return fmt.Errorf("%w; its log says: %s", cause, strings.Join(why, "; "))
}

// lists checks the last answer, a page of runs or a run search, against
// want: the keys of the runs it holds, comma-separated, in its order.
func (r *runSteps) lists(field, want string) error {
	var page struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
		Edges []struct {
			Node struct {
				Run struct {
					ID string `json:"id"`
				} `json:"run"`
			} `json:"node"`
		} `json:"edges"`
	}
	last := r.w.Last()
	if err := json.Unmarshal(last.Body, &page); err != nil {
		return fmt.Errorf("%w: no runs in %d %s", harness.ErrStep, last.Status, last.Body)
	}
	var ids []string
	for _, it := range page.Items {
		ids = append(ids, it.ID)
	}
	if field == "edges" {
		for _, e := range page.Edges {
			ids = append(ids, e.Node.Run.ID)
		}
	}
	got := make([]string, len(ids))
	for i, id := range ids {
		got[i] = id
		for key, kept := range r.w.IDs {
			if kept == id {
				got[i] = key
			}
		}
	}
	wanted := []string{}
	if want != "" {
		wanted = strings.Split(want, ", ")
	}
	if !slices.Equal(got, wanted) {
		return fmt.Errorf("%w: the runs are %q, not %q", harness.ErrStep, got, wanted)
	}
	return nil
}
