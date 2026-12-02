package app

import (
	"context"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stateapi "github.com/weaveplatform/infraweave/internal/state/api"
)

// stateOutputs is the state domain's versions as the runs domain reads a
// dependant's upstream's state outputs, the back edge runs declares in
// its own api/, since runs is built before state and imports none of it.
type stateOutputs struct{ versions stateapi.Versions }

var _ runsapi.StateOutputs = stateOutputs{}

func (s stateOutputs) Outputs(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) ([]runsapi.StateOutput, error) {
	outs, err := s.versions.Outputs(ctx, acct, stack)
	if err != nil {
		return nil, fmt.Errorf("state outputs of stack %s: %w", stack, err)
	}
	out := make([]runsapi.StateOutput, len(outs))
	for i, o := range outs {
		out[i] = runsapi.StateOutput{Name: o.Name, Value: o.Value, Sensitive: o.Sensitive}
	}
	return out, nil
}
