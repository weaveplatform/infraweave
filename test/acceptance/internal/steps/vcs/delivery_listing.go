package vcs

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// The listed states of a delivery a step waits on. A delivery is SETTLED
// once every job it dispatched has finished, so none of its stack
// evaluations can still create a run.
const (
	deliveryDispatched = "DISPATCHED"
	deliverySettled    = "SETTLED"
	deliveryFailed     = "FAILED"
	deliveryExpired    = "EXPIRED"
)

// listedDelivery is one delivery as the deliveries API lists it.
type listedDelivery struct {
	ID          string `json:"id"`
	DeliveryID  string `json:"deliveryId"`
	Event       string `json:"event"`
	State       string `json:"state"`
	RunsCreated int    `json:"runsCreated"`
}

// deliveryPageSize is the most deliveries one listing returns; a
// scenario's integration receives fewer.
const deliveryPageSize = 100

// listDeliveries is the integration's retained deliveries, newest first,
// as token's holder reads them through replica.
func listDeliveries(ctx context.Context, w *harness.World, replica, token, integration string) ([]listedDelivery, error) {
	input := url.QueryEscape(fmt.Sprintf(`{"first":%d}`, deliveryPageSize))
	r, err := w.Do(ctx, replica, token, http.MethodGet, "/api/v1/vcs-integrations/"+url.PathEscape(integration)+"/deliveries?input="+input, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: list the integration's deliveries: %w", harness.ErrStep, err)
	}
	var page struct {
		Edges []struct {
			Node listedDelivery `json:"node"`
		} `json:"edges"`
	}
	if r.Status != http.StatusOK || json.Unmarshal(r.Body, &page) != nil {
		return nil, fmt.Errorf("%w: the integration's deliveries answered %d", harness.ErrStep, r.Status)
	}
	out := make([]listedDelivery, 0, len(page.Edges))
	for _, e := range page.Edges {
		out = append(out, e.Node)
	}
	return out, nil
}

// settledDeliveries waits until the deliveries API lists every delivery
// that match selects SETTLED and complete holds of them, and returns
// them. A selected delivery that FAILED or EXPIRED ends the wait.
func settledDeliveries(
	ctx context.Context, w *harness.World, replica, token, integration, what string,
	match func(listedDelivery) bool, complete func([]listedDelivery) bool,
) ([]listedDelivery, error) {
	var settled []listedDelivery
	err := deps.Eventually(ctx, what+" settled", func(ctx context.Context) (bool, error) {
		listed, err := listDeliveries(ctx, w, replica, token, integration)
		if err != nil {
			return false, err
		}
		settled = settled[:0]
		for _, d := range listed {
			if !match(d) {
				continue
			}
			switch d.State {
			case deliverySettled:
				settled = append(settled, d)
			case deliveryFailed, deliveryExpired:
				return false, fmt.Errorf("%w: %s is listed %s", deps.ErrPermanent, what, d.State)
			default:
				return false, nil
			}
		}
		return complete(settled), nil
	})
	return settled, err
}
