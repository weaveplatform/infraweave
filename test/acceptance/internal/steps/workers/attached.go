package workers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// attachedSteps address the worker pools a cloud run attached, as the
// deployment manifest's workers section names them: a name keeps a pool's
// ID, which {name} expands to, and its cluster's kubeconfig, which
// {name.kubeconfig} expands to. They read the manifest on either target
// and fail, never skip, when it attached no such pool.
type attachedSteps struct {
	w *harness.World
}

func (a *attachedSteps) register(sc *godog.ScenarioContext) {
	sc.Step(`^the worker pool "(\w+)" is attached pool (\d+) on the worker pool cloud "(aws|azure|gcp)"$`, a.attached)
	sc.Step(`^token "(\w+)" eventually reads (\d+) connected workers? of the pool "(\w+)" through ([AB])$`, a.connected)
}

// attached keeps under name the n-th pool of the first workers entry of
// cloud, counting from 1, and that entry's kubeconfig.
func (a *attachedSteps) attached(name string, n int, cloud string) error {
	hosting, err := a.w.Suite.Deployment.WorkerHosting()
	if err != nil {
		return fmt.Errorf("%w: attached pool %d on %s: %w", harness.ErrStep, n, cloud, err)
	}
	for _, h := range hosting {
		if h.Provider != cloud {
			continue
		}
		if n < 1 || n > len(h.Pools) {
			return fmt.Errorf("%w: the worker pool cloud %s attached %d pools, so no pool %d", harness.ErrStep, cloud, len(h.Pools), n)
		}
		if a.w.IDs == nil {
			a.w.IDs = map[string]string{}
		}
		a.w.IDs[name], a.w.IDs[name+".kubeconfig"] = h.Pools[n-1], h.Kubeconfig
		return nil
	}
	return fmt.Errorf("%w: the run attached no pool on the worker pool cloud %s, so no pool %d", harness.ErrStep, cloud, n)
}

// connected waits until the pool name keeps reads want workers through
// replica with token.
func (a *attachedSteps) connected(ctx context.Context, token string, want int, name, replica string) error {
	pool, ok := a.w.IDs[name]
	if !ok {
		return fmt.Errorf("%w: no pool %q is kept", harness.ErrStep, name)
	}
	path := "/api/v1/worker-pools/" + pool
	return deps.Eventually(ctx, "the pool "+name+" to read "+strconv.Itoa(want)+" connected workers",
		func(ctx context.Context) (bool, error) {
			r, err := a.w.Do(ctx, replica, token, http.MethodGet, path, nil)
			if err != nil {
				return false, err //nolint:wrapcheck // the harness names the request
			}
			var read struct {
				WorkersCount *int `json:"workersCount"`
			}
			if r.Status != http.StatusOK || json.Unmarshal(r.Body, &read) != nil || read.WorkersCount == nil {
				return false, nil
			}
			return *read.WorkersCount == want, nil
		})
}
