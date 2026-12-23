package policies

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// registerModulePushSample reads the sample a GIT_PUSH policy attached to
// a module retains of a push, which names the module in input.module and
// no stack.
func registerModulePushSample(sc *godog.ScenarioContext, w *harness.World) {
	sc.Step(
		`^token "(\w+)" eventually reads a GIT_PUSH sample of policy "(\w+)" whose input's module id is "([^"]+)" through ([AB])$`,
		func(ctx context.Context, token, policy, module, replica string) error {
			return deps.Eventually(ctx, "GIT_PUSH sample of a module", func(ctx context.Context) (bool, error) {
				var view api.Policy
				if err := readReplayJSON(ctx, w, replica, token, "/api/v1/policies/"+w.IDs[policy], &view); err != nil {
					return false, err
				}
				if len(view.EvaluationRecords) == 0 {
					return false, nil
				}
				var sample api.PolicyEvaluationSample
				if err := readReplayJSON(ctx, w, replica, token,
					"/api/v1/policies/"+view.Id+"/evaluation-sample?key="+url.QueryEscape(view.EvaluationRecords[0].Key), &sample); err != nil {
					return false, err
				}
				var input struct {
					Module *struct {
						ID string `json:"id"`
					} `json:"module"`
					Stack json.RawMessage `json:"stack"`
				}
				if json.Unmarshal([]byte(sample.Input), &input) != nil || input.Module == nil || input.Module.ID != module || input.Stack != nil {
					return false, fmt.Errorf("%w: the sample's input names no module %s alone: %s", harness.ErrStep, module, sample.Input)
				}
				return true, nil
			})
		},
	)
	sc.Step(`^token "(\w+)" reads no evaluation record of policy "(\w+)" through ([AB])$`, func(ctx context.Context, token, policy, replica string) error {
		var view api.Policy
		if err := readReplayJSON(ctx, w, replica, token, "/api/v1/policies/"+w.IDs[policy], &view); err != nil {
			return err
		}
		if len(view.EvaluationRecords) != 0 {
			return fmt.Errorf("%w: policy %s has %d evaluation records, want none", harness.ErrStep, policy, len(view.EvaluationRecords))
		}
		return nil
	})
}
