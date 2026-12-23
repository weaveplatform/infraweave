package runs

import (
	"encoding/json"
	"fmt"
	"reflect"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// edge checks that the last answer's edges hold one whose node's run is
// the run kept as run, and that the node is want, a JSON object whose
// {key} placeholders the scenario resolves.
func (r *runSteps) edge(run, want string) error {
	var page struct {
		Edges []struct {
			Node json.RawMessage `json:"node"`
		} `json:"edges"`
	}
	last := r.w.Last()
	if err := json.Unmarshal(last.Body, &page); err != nil {
		return fmt.Errorf("%w: no edges in %d %s", harness.ErrStep, last.Status, last.Body)
	}
	var wanted any
	if err := json.Unmarshal([]byte(r.w.Resolve(want)), &wanted); err != nil {
		return fmt.Errorf("%w: the wanted node: %w", harness.ErrStep, err)
	}
	for _, e := range page.Edges {
		var node struct {
			Run struct {
				ID string `json:"id"`
			} `json:"run"`
		}
		if err := json.Unmarshal(e.Node, &node); err != nil || node.Run.ID != r.w.IDs[run] {
			continue
		}
		var got any
		if err := json.Unmarshal(e.Node, &got); err != nil {
			return fmt.Errorf("%w: the node: %w", harness.ErrStep, err)
		}
		if !reflect.DeepEqual(got, wanted) {
			return fmt.Errorf("%w: the edge of %s is %s, want %s", harness.ErrStep, run, e.Node, r.w.Resolve(want))
		}
		return nil
	}
	return fmt.Errorf("%w: no edge of the run %s in %s", harness.ErrStep, run, last.Body)
}

// nodes checks that the last answer's edges' nodes are want, a JSON array
// whose {key} placeholders the scenario resolves, in order.
func (r *runSteps) nodes(want string) error {
	var page struct {
		Edges []struct {
			Node any `json:"node"`
		} `json:"edges"`
	}
	last := r.w.Last()
	if err := json.Unmarshal(last.Body, &page); err != nil {
		return fmt.Errorf("%w: no edges in %d %s", harness.ErrStep, last.Status, last.Body)
	}
	var wanted []any
	if err := json.Unmarshal([]byte(r.w.Resolve(want)), &wanted); err != nil {
		return fmt.Errorf("%w: the wanted nodes: %w", harness.ErrStep, err)
	}
	got := make([]any, len(page.Edges))
	for i, e := range page.Edges {
		got[i] = e.Node
	}
	if !reflect.DeepEqual(got, wanted) {
		return fmt.Errorf("%w: the edges' nodes are %s, want %s", harness.ErrStep, last.Body, r.w.Resolve(want))
	}
	return nil
}
