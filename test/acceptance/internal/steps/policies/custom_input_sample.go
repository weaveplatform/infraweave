package policies

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

func registerCustomInputSample(sc *godog.ScenarioContext, w *harness.World) {
	sc.Step(
		`^token "(\w+)" eventually reads the custom inputs '([^']*)' in the PLAN sample of policy "([^"]+)" through ([AB])$`,
		func(ctx context.Context, token, expected, policy, replica string) error {
			var want any
			if err := json.Unmarshal([]byte(expected), &want); err != nil {
				return fmt.Errorf("decode expected custom inputs: %w", err)
			}
			return deps.Eventually(ctx, "PLAN sample with custom inputs", func(ctx context.Context) (bool, error) {
				var view api.Policy
				if err := readReplayJSON(ctx, w, replica, token, "/api/v1/policies/"+w.IDs[policy], &view); err != nil {
					return false, err
				}
				if len(view.EvaluationRecords) == 0 {
					return false, nil
				}
				var sample api.PolicyEvaluationSample
				path := "/api/v1/policies/" + view.Id + "/evaluation-sample?key=" + url.QueryEscape(view.EvaluationRecords[0].Key)
				if err := readReplayJSON(ctx, w, replica, token, path, &sample); err != nil {
					return false, err
				}
				var input map[string]any
				if err := json.Unmarshal([]byte(sample.Input), &input); err != nil {
					return false, fmt.Errorf("decode sampled plan input: %w", err)
				}
				if got := input["third_party_metadata"]; !reflect.DeepEqual(got, map[string]any{"custom": want}) {
					return false, fmt.Errorf("%w: sampled third-party metadata is %v, want the custom inputs %v", harness.ErrStep, got, want)
				}
				return true, nil
			})
		},
	)
}
