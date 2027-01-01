package runs

import (
	"context"
	"fmt"
	"net/http"
	"net/url"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// diagnosticSteps read what a run that ended measured.
type diagnosticSteps struct{ w *harness.World }

func (s *diagnosticSteps) register(sc *godog.ScenarioContext) {
	sc.Step(`^token "(\w+)" eventually reads the worker metrics of the run "(\w+)" through ([AB])$`, s.measured)
	sc.Step(`^token "(\w+)" reads the worker metrics of the run "(\w+)" over (\d+) days through ([AB])$`, s.over)
}

func (s *diagnosticSteps) get(ctx context.Context, token, run, query, replica string) (harness.Response, error) {
	r, err := s.w.Do(ctx, replica, token, http.MethodGet, "/api/v1/runs/"+s.w.Resolve("{"+run+"}")+"/worker-metrics"+query, nil)
	if err != nil && r.Status == 0 {
		return r, err //nolint:wrapcheck // names the request
	}
	return r, nil
}

// measured waits for the job that measures the run.
func (s *diagnosticSteps) measured(ctx context.Context, token, run, replica string) error {
	//nolint:wrapcheck // names what it waited for
	return deps.Eventually(ctx, "the worker metrics of run "+run, func(ctx context.Context) (bool, error) {
		r, err := s.get(ctx, token, run, "", replica)
		if err == nil && r.Status != http.StatusOK {
			err = fmt.Errorf("%w: the worker metrics answered %d %s", harness.ErrStep, r.Status, r.Body)
		}
		return err == nil, err
	})
}

func (s *diagnosticSteps) over(ctx context.Context, token, run, days, replica string) error {
	_, err := s.get(ctx, token, run, "?input="+url.QueryEscape(`{"comparisonWindowDays":`+days+`}`), replica)
	return err
}
