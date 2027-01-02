package events

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// Register installs the events steps.
func Register(sc *godog.ScenarioContext, w *harness.World) {
	registerInbox(sc, w)
	registerDeliveries(sc, w)
	registerStreams(sc, w)
	registerSlack(sc, w)
	registerSlackLive(sc, w)
	registerTeams(sc, w)
	registerTeamsLive(sc, w)
	sc.Step(`^token "(\w+)" eventually reads that an evaluation of the policy "(\w+)" failed with "([^"]+)" through ([AB])$`,
		func(ctx context.Context, token, policy, message, replica string) error {
			// The searches and the samples spend one small budget of expensive
			// requests, so the evaluation is found first and then asked alone.
			var key string
			if err := deps.Eventually(ctx, "an evaluation of the policy", func(ctx context.Context) (bool, error) {
				records, err := evaluations(ctx, w, token, policy, replica)
				if err != nil || len(records) == 0 {
					return false, err
				}
				key = records[0].Node.Key
				return true, nil
			}); err != nil {
				return err
			}
			var last string
			if err := deps.Eventually(ctx, "the evaluation's error", func(ctx context.Context) (bool, error) {
				got, err := failure(ctx, w, token, policy, key, replica)
				last = cmp.Or(got, last)
				return strings.Contains(last, message), err
			}); err != nil {
				return fmt.Errorf("%w; the evaluation's error was %q", err, last)
			}
			return nil
		})
	harness.ProcessOnly(sc, `^the policy "(\w+)" was never evaluated$`, func(ctx context.Context, policy string) error {
		var evaluated int
		if err := w.Row(ctx, `SELECT count(*) FROM events WHERE account_id = $1 AND kind = 'policy_evaluated' AND document->>'policy' = $2`,
			[]any{harness.UUIDOf(harness.AccountAdmin.Account), w.IDs[policy]}, &evaluated); err != nil {
			return err
		}
		if evaluated != 0 {
			return fmt.Errorf("%w: the policy was evaluated %d times", harness.ErrStep, evaluated)
		}
		return nil
	})
	harness.ProcessOnly(sc, `^every event of the account has been routed$`, func(ctx context.Context) error {
		return deps.Eventually(ctx, "every event of the account is routed", func(ctx context.Context) (bool, error) {
			var waiting, routed int
			err := w.Row(ctx, `SELECT
				(SELECT count(*) FROM jobs WHERE account_id = $1 AND kind IN ('events.fanout', 'events.consume') AND state IN ('pending', 'running')),
				(SELECT count(*) FROM jobs WHERE account_id = $1 AND kind = 'events.consume' AND payload->>'consumer' = 'events.notifications' AND state = 'succeeded')`,
				[]any{harness.UUIDOf(harness.AccountAdmin.Account)}, &waiting, &routed)
			return waiting == 0 && routed > 0, err
		})
	})
	// A server that stops while it claims a job leaves the job to its lease,
	// which outlasts a scenario.
	harness.ProcessOnly(sc, `^no event of the account is being routed$`, func(ctx context.Context) error {
		return deps.Eventually(ctx, "no event of the account is being routed", func(ctx context.Context) (bool, error) {
			var waiting int
			err := w.Row(ctx, `SELECT count(*) FROM jobs WHERE account_id = $1 AND kind IN ('events.fanout', 'events.consume') AND state IN ('pending', 'running')`,
				[]any{harness.UUIDOf(harness.AccountAdmin.Account)}, &waiting)
			return waiting == 0, err
		})
	})
	harness.ProcessOnly(sc, `^both servers restart with the features "([^"]+)" switched off$`, w.RestartWithout)
	harness.ProcessOnly(sc, `^both servers restart with every feature switched on$`, func(ctx context.Context) error { return w.RestartWithout(ctx, "") })
}

// evaluations are the records of policy's evaluations, newest first, none
// while the server asks the caller to wait.
func evaluations(ctx context.Context, w *harness.World, token, policy, replica string) ([]api.PolicyEvaluationRecordConnection, error) {
	var records api.SearchPolicyEvaluationRecordOutput
	err := read(ctx, w, token, replica, "/api/v1/policies/"+w.IDs[policy]+"/search-evaluation-records?input="+url.QueryEscape(`{}`), &records)
	return records.Edges, err
}

// failure is the error of policy's evaluation key, empty until its sample
// is uploaded, which follows the evaluation.
func failure(ctx context.Context, w *harness.World, token, policy, key, replica string) (string, error) {
	var sample api.PolicyEvaluationSample
	err := read(ctx, w, token, replica, "/api/v1/policies/"+w.IDs[policy]+"/evaluation-sample?key="+url.QueryEscape(key), &sample)
	return sample.Error, err
}

// read decodes path's answer into v, which it leaves alone when there is
// none yet or the server asks the caller to wait.
func read(ctx context.Context, w *harness.World, token, replica, path string, v any) error {
	answer, err := w.Do(ctx, replica, token, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	switch answer.Status {
	case http.StatusNotFound, http.StatusTooManyRequests:
		return nil
	case http.StatusOK:
		if err := json.Unmarshal(answer.Body, v); err != nil {
			return fmt.Errorf("decode %s: %w", path, err)
		}
		return nil
	default:
		return fmt.Errorf("%w: GET %s answered %d: %s", harness.ErrStep, path, answer.Status, answer.Body)
	}
}
